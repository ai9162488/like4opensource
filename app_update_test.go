package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"like4likes-tool/internal/engine"
	"like4likes-tool/internal/fb"
	"like4likes-tool/internal/l4l"
	"like4likes-tool/internal/netx"
	"like4likes-tool/internal/selfupdate"
	"like4likes-tool/internal/vault"
)

func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// The update check runs after connecting (and at startup when a token is
// saved), then every updateEvery; one loop only. A newer release is kept in
// State and sent once as an "update" event.
func TestUpdateCheckAfterConnect(t *testing.T) {
	h := newHarness(t)
	var calls atomic.Int32
	h.app.updateEvery = 20 * time.Millisecond
	h.app.d.CheckUpdate = func(context.Context) (*selfupdate.Release, error) {
		if calls.Add(1) == 1 {
			return nil, errors.New("offline") // a failed check is only logged
		}
		return &selfupdate.Release{Version: "0.2.0", URL: "https://example.test/s.exe"}, nil
	}
	if _, err := h.app.Connect("l4l_token_one_abcdef"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.app.Connect("l4l_token_two_abcdef"); err != nil { // no second loop
		t.Fatal(err)
	}
	h.app.startup(context.Background())
	waitUntil(t, "update event", func() bool { return len(h.ui.named(eventUpdate)) > 0 })
	waitUntil(t, "more checks", func() bool { return calls.Load() >= 5 })
	ev := h.ui.named(eventUpdate)
	if len(ev) != 1 || ev[0].(*selfupdate.Release).Version != "0.2.0" {
		t.Fatalf("update events %+v", ev)
	}
	if st := h.app.State(); st.Update == nil || st.Update.Version != "0.2.0" {
		t.Fatalf("State().Update = %+v", st.Update)
	}
	// One loop: checks come about every 20 ms, not two at a time.
	n := calls.Load()
	time.Sleep(100 * time.Millisecond)
	if d := calls.Load() - n; d > 8 {
		t.Errorf("%d checks in 100 ms: more than one loop", d)
	}
	h.app.stopBase()
	time.Sleep(30 * time.Millisecond)
	n = calls.Load()
	time.Sleep(60 * time.Millisecond)
	if calls.Load() != n {
		t.Error("update checks go on after exit")
	}
}

func TestStartupChecksForUpdatesWhenConnected(t *testing.T) {
	h := newHarness(t)
	var calls atomic.Int32
	h.app.d.CheckUpdate = func(context.Context) (*selfupdate.Release, error) {
		calls.Add(1)
		return nil, nil
	}
	h.app.startup(context.Background())
	waitUntil(t, "update check", func() bool { return calls.Load() == 1 })
	if len(h.ui.named(eventUpdate)) != 0 {
		t.Error("update event without a newer release")
	}

	// Not connected: no check until Connect.
	h2 := newHarness(t)
	h2.app.Disconnect()
	var calls2 atomic.Int32
	h2.app.d.CheckUpdate = func(context.Context) (*selfupdate.Release, error) {
		calls2.Add(1)
		return nil, nil
	}
	h2.app.startup(context.Background())
	time.Sleep(50 * time.Millisecond)
	if calls2.Load() != 0 {
		t.Error("update check before connecting")
	}
}

// When the engine stops everything because like4likes refused the token,
// the app disconnects and says why; a new token clears the stop.
func TestRefusedTokenGoesToConnectScreen(t *testing.T) {
	h := newHarness(t)
	h.app.emitStatus()
	h.eng.mu.Lock()
	h.eng.block = l4l.CodeDenied
	h.eng.mu.Unlock()
	h.app.emitStatus()
	g := h.ui.named(eventGlobal)
	last := g[len(g)-1].(GlobalView)
	if last.Connected || !last.Refused || last.GlobalBlock != l4l.CodeDenied {
		t.Fatalf("global after DENIED %+v", last)
	}
	if st := h.app.State(); st.Connected || !st.Refused {
		t.Fatalf("State after DENIED: connected %v refused %v", st.Connected, st.Refused)
	}
	h.app.RunAll()
	if len(h.eng.startedUIDs()) != 0 {
		t.Error("RunAll ran with a refused token")
	}
	if _, err := h.app.Connect("l4l_new_token_abcdef"); err != nil {
		t.Fatal(err)
	}
	st := h.app.State()
	if !st.Connected || st.Refused || st.GlobalBlock != "" || h.eng.cleared != 1 {
		t.Fatalf("after Connect: %+v cleared %d", st, h.eng.cleared)
	}

	// The balance refresh seeing DENIED also marks the token refused.
	h.api.setMe(l4l.Profile{}, &l4l.APIError{Code: l4l.CodeDenied, HTTP: 403})
	h.app.profMu.Lock()
	gen := h.app.gen
	h.app.profMu.Unlock()
	h.app.refreshProfile(context.Background(), gen)
	if st := h.app.State(); st.Connected || !st.Refused {
		t.Fatalf("after refused refresh: connected %v refused %v", st.Connected, st.Refused)
	}
	h.app.Disconnect()
	if st := h.app.State(); st.Refused {
		t.Error("Disconnect kept the refused note")
	}
}

func TestProbeMessages(t *testing.T) {
	px := netx.ProxySpec{Scheme: "http", Host: "1.2.3.4", Port: 8080}
	sx := netx.ProxySpec{Scheme: "socks5", Host: "1.2.3.4", Port: 1080}
	dial := &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connectex: refused")}
	cases := []struct {
		name string
		p    netx.ProxySpec
		err  error
		want string
	}{
		{"http 407", px, fmt.Errorf("get: %w", &netx.ProxyError{Status: 407}), msgProxyLogin},
		{"http 502", px, &netx.ProxyError{Status: 502}, msgProxyNoInternet},
		{"http dial", px, fmt.Errorf("get: %w", &net.OpError{Op: "proxyconnect", Net: "tcp", Err: dial}), msgProxyNoAnswer},
		{"socks dial", sx, &net.OpError{Op: "socks connect", Net: "tcp", Err: dial}, msgProxyNoAnswer},
		{"socks auth", sx, &net.OpError{Op: "socks connect", Net: "tcp", Err: errors.New("username/password authentication failed")}, msgProxyLogin},
		{"socks no route", sx, &net.OpError{Op: "socks connect", Net: "tcp", Err: errors.New("host unreachable")}, msgProxyNoInternet},
		{"timeout", px, fmt.Errorf("get: %w", context.DeadlineExceeded), msgProxyNoAnswer},
		{"bad answer", px, errors.New("unexpected status 503 Service Unavailable"), msgProxyNoInternet},
		{"direct", netx.ProxySpec{}, context.DeadlineExceeded, msgDirectNoNet},
	}
	for _, c := range cases {
		if got := probeMessage(c.p, c.err); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	// CheckProxy returns the sentence, never the Go error text.
	h := newHarness(t)
	h.app.d.Probe = func(context.Context, netx.ProxySpec) (netx.ProbeResult, error) {
		return netx.ProbeResult{}, &net.OpError{Op: "proxyconnect", Net: "tcp", Err: dial}
	}
	if _, err := h.app.CheckProxy("1.2.3.4:8080"); err == nil || err.Error() != msgProxyNoAnswer {
		t.Errorf("CheckProxy err = %v", err)
	}
}

// Shutdown waits long enough for a job in hand: 20 s to finish it on
// Facebook plus 20 s to report it.
func TestShutdownWaitCoversGraceAndReport(t *testing.T) {
	if shutdownWait < 45*time.Second {
		t.Fatalf("shutdownWait %v < 45s", shutdownWait)
	}
}

func TestSetAccountDailyCap(t *testing.T) {
	h := newHarness(t)
	h.save(t,
		vault.Account{UID: "1001", Login: fb.LoginToken, Secret: tok(1), Enabled: true},
		vault.Account{UID: "1002", Login: fb.LoginToken, Secret: tok(2), Enabled: true},
	)
	h.eng.setSnap(engine.AccountStatus{UID: "1001", State: engine.Running})
	limit := 25
	if err := h.app.SetAccountDailyCap([]string{"1001", "1002"}, &limit); err != nil {
		t.Fatal(err)
	}
	limit = 99 // the saved value is a copy
	accs := h.accounts(t)
	if accs["1001"].DailyCap == nil || *accs["1001"].DailyCap != 25 || *accs["1002"].DailyCap != 25 {
		t.Fatalf("caps %v %v", accs["1001"].DailyCap, accs["1002"].DailyCap)
	}
	// The running account restarts so the limit applies now.
	if len(h.eng.stopped) != 1 || h.eng.stopped[0][0] != "1001" || len(h.eng.startedUIDs()) != 1 || h.eng.startedUIDs()[0] != "1001" {
		t.Errorf("stopped %v started %v", h.eng.stopped, h.eng.startedUIDs())
	}
	if v := h.app.State().Accounts; v[0].DailyCap == nil || *v[0].DailyCap != 25 {
		t.Errorf("view cap %v", v[0].DailyCap)
	}
	zero := 0
	if err := h.app.SetAccountDailyCap([]string{"1002"}, &zero); err != nil || *h.accounts(t)["1002"].DailyCap != 0 {
		t.Errorf("unlimited: %v", err)
	}
	if err := h.app.SetAccountDailyCap([]string{"1001"}, nil); err != nil || h.accounts(t)["1001"].DailyCap != nil {
		t.Errorf("use run settings: %v", err)
	}
	neg := -1
	if err := h.app.SetAccountDailyCap([]string{"1001"}, &neg); err == nil {
		t.Error("negative limit accepted")
	}
	if err := h.app.SetAccountDailyCap([]string{"nope"}, nil); err == nil {
		t.Error("unknown account accepted")
	}
}

// deniedAPI refuses every call with code.
type deniedAPI struct {
	fakeAPI
	code string
}

func (d *deniedAPI) FetchTasks(context.Context, string, []string, int) ([]l4l.Task, error) {
	return nil, &l4l.APIError{Code: d.code}
}

func (d *deniedAPI) ReportTask(context.Context, string, bool, bool) error {
	return &l4l.APIError{Code: d.code}
}

func (d *deniedAPI) AddAccounts(context.Context, []string) (l4l.AddResult, error) {
	return l4l.AddResult{}, &l4l.APIError{Code: d.code}
}

// A refusal of the old token (a job in hand reported after a new token was
// connected) must not stop everything under the new token.
func TestOldTokenRefusalIsNotGlobal(t *testing.T) {
	for _, code := range []string{l4l.CodeDenied, l4l.CodeAccountLocked} {
		s := &apiSwitch{}
		old := &deniedAPI{code: code}
		s.set(old)
		var ae *l4l.APIError
		if err := s.ReportTask(context.Background(), "j1", true, false); !errors.As(err, &ae) || ae.Code != code {
			t.Fatalf("%s: current token's refusal hidden: %v", code, err)
		}
		// The new token is set while the old client's call is under way.
		slow := &swapOnCall{deniedAPI: deniedAPI{code: code}, s: s, next: &fakeAPI{}}
		s.set(slow)
		if err := s.ReportTask(context.Background(), "j1", true, false); errors.As(err, &ae) || err == nil {
			t.Fatalf("%s: old token's report error = %v, want a plain error", code, err)
		}
		s.set(slow)
		if _, err := s.FetchTasks(context.Background(), "1", nil, 1); errors.As(err, &ae) {
			t.Fatalf("%s: old token's fetch error = %v", code, err)
		}
		s.set(slow)
		if _, err := s.AddAccounts(context.Background(), []string{"1"}); errors.As(err, &ae) {
			t.Fatalf("%s: old token's add error = %v", code, err)
		}
		// Other errors pass through unchanged.
		s.set(&swapOnCall{deniedAPI: deniedAPI{code: l4l.CodeBusy}, s: s, next: &fakeAPI{}})
		if err := s.ReportTask(context.Background(), "j1", true, false); !errors.As(err, &ae) || ae.Code != l4l.CodeBusy {
			t.Fatalf("BUSY changed: %v", err)
		}
	}
}

// swapOnCall answers like deniedAPI but switches s to next first, as a
// Connect landing while the call is under way.
type swapOnCall struct {
	deniedAPI
	s    *apiSwitch
	next likeAPI
}

func (w *swapOnCall) FetchTasks(ctx context.Context, a string, k []string, n int) ([]l4l.Task, error) {
	w.s.set(w.next)
	return w.deniedAPI.FetchTasks(ctx, a, k, n)
}

func (w *swapOnCall) ReportTask(ctx context.Context, j string, ok, dead bool) error {
	w.s.set(w.next)
	return w.deniedAPI.ReportTask(ctx, j, ok, dead)
}

func (w *swapOnCall) AddAccounts(ctx context.Context, u []string) (l4l.AddResult, error) {
	w.s.set(w.next)
	return w.deniedAPI.AddAccounts(ctx, u)
}

const manifestJSON = `{"version":"0.1.2","url":"https://example.test/s.exe","sha256":"ab","min_version":"0.1.2","generations":[{"name":"like4likes_2","from":"0.1.2"}]}`

func manifestRel() *selfupdate.Release {
	return &selfupdate.Release{Version: "0.1.2", URL: "https://example.test/s.exe", SHA256: "ab", MinVersion: "0.1.2",
		Generations: []selfupdate.Generation{{Name: "like4likes_2", From: "0.1.2"}}}
}

// The manifest of every update check is kept in the vault, so the tool
// still sends its generation after a restart without network.
func TestManifestPersistsAndDrivesGeneration(t *testing.T) {
	dir := t.TempDir()
	store, err := vault.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	var offline atomic.Bool
	newTestApp := func(st *vault.Store, cur string) *App {
		return newApp(appDeps{
			Store:   st,
			Version: cur,
			UI:      &fakeUI{},
			FetchManifest: func(context.Context) (*selfupdate.Release, error) {
				if offline.Load() {
					return nil, errors.New("offline")
				}
				return manifestRel(), nil
			},
			NewRunner: func(engine.Deps) runner { return &fakeRunner{} },
		})
	}
	a := newTestApp(store, "0.1.2")
	if g := a.generation(); g != l4l.ToolAPI {
		t.Fatalf("before any manifest: %q", g)
	}
	rel, err := a.CheckUpdate()
	if err != nil || rel != nil { // 0.1.2 is not newer than 0.1.2
		t.Fatalf("CheckUpdate: %v %v", rel, err)
	}
	if g := a.generation(); g != "like4likes_2" {
		t.Fatalf("after manifest: %q", g)
	}
	// The client the app builds sends that generation.
	cl := a.d.NewAPI("tok").(*l4l.Client)
	if g := cl.Generation(); g != "like4likes_2" {
		t.Fatalf("client generation %q", g)
	}
	a.stopBase()
	store.Close()

	// Restart, no network: the saved manifest still decides.
	offline.Store(true)
	store2, err := vault.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store2.Close()
	b := newTestApp(store2, "0.1.2")
	defer b.stopBase()
	if g := b.generation(); g != "like4likes_2" {
		t.Fatalf("after restart offline: %q", g)
	}
	if _, err := b.CheckUpdate(); err == nil {
		t.Fatal("offline check should fail")
	}
	if g := b.generation(); g != "like4likes_2" { // a failed fetch keeps the saved manifest
		t.Fatalf("after failed fetch: %q", g)
	}
	// An older tool of the same install sees its own generation.
	c := newTestApp(store2, "0.1.1")
	defer c.stopBase()
	if g := c.generation(); g != l4l.ToolAPI {
		t.Fatalf("older version: %q", g)
	}
	if !c.mandatory() {
		t.Fatal("0.1.1 should be below min_version 0.1.2")
	}
	if b.mandatory() {
		t.Fatal("0.1.2 is not below min_version 0.1.2")
	}
}

// A newer release is still reported as the update when the manifest has one.
func TestManifestNewerStillOffered(t *testing.T) {
	h := newHarness(t)
	h.app.d.CheckUpdate = nil
	h.app.d.Version = "0.1.1"
	h.app.d.FetchManifest = func(context.Context) (*selfupdate.Release, error) { return manifestRel(), nil }
	rel, err := h.app.CheckUpdate()
	if err != nil || rel == nil || rel.Version != "0.1.2" {
		t.Fatalf("CheckUpdate: %+v %v", rel, err)
	}
	if st := h.app.State(); st.Update == nil || st.Update.Version != "0.1.2" {
		t.Fatalf("State().Update = %+v", st.Update)
	}
}

// A reply without a valid version (e.g. "{}") never replaces a good manifest.
func TestInvalidManifestKeepsSaved(t *testing.T) {
	store, err := vault.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	reply := manifestRel()
	a := newApp(appDeps{Store: store, Version: "0.1.2", UI: &fakeUI{},
		FetchManifest: func(context.Context) (*selfupdate.Release, error) { return reply, nil },
		NewRunner:     func(engine.Deps) runner { return &fakeRunner{} }})
	defer a.stopBase()
	if _, err := a.CheckUpdate(); err != nil {
		t.Fatal(err)
	}
	reply = &selfupdate.Release{}
	if _, err := a.CheckUpdate(); err == nil {
		t.Fatal("empty manifest accepted")
	}
	if g := a.generation(); g != "like4likes_2" {
		t.Fatalf("generation %q", g)
	}
	raw, _ := store.LoadManifest()
	if !strings.Contains(string(raw), "like4likes_2") {
		t.Fatalf("saved manifest overwritten: %s", raw)
	}
}

// A corrupt manifest.json is set aside and the app starts on the default.
func TestCorruptManifestFileStartsDefault(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := vault.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	a := newApp(appDeps{Store: store, Version: "0.1.2", UI: &fakeUI{},
		NewRunner: func(engine.Deps) runner { return &fakeRunner{} }})
	defer a.stopBase()
	if g := a.generation(); g != l4l.ToolAPI {
		t.Fatalf("generation %q", g)
	}
}

func TestRecheckUpdate(t *testing.T) {
	var offline atomic.Bool
	mk := func(cur string) *App {
		store, err := vault.Open(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(store.Close)
		a := newApp(appDeps{Store: store, Version: cur, UI: &fakeUI{},
			FetchManifest: func(context.Context) (*selfupdate.Release, error) {
				if offline.Load() {
					return nil, errors.New("offline")
				}
				return manifestRel(), nil
			},
			NewRunner: func(engine.Deps) runner { return &fakeRunner{} }})
		t.Cleanup(a.stopBase)
		return a
	}
	ctx := context.Background()

	// Current release, no cached manifest (it sends like4likes_1): the
	// manifest moves it to like4likes_2, the engine retries.
	a := mk("0.1.2")
	if changed, err := a.recheckUpdate(ctx, ""); !changed || err != nil {
		t.Fatalf("current tool, no cache: %v %v", changed, err)
	}
	// Asked again with the new generation already sent: nothing newer exists.
	if changed, err := a.recheckUpdate(ctx, "like4likes_2"); changed || !errors.Is(err, errNoNewerRelease) {
		t.Fatalf("no newer release: %v %v", changed, err)
	}
	// Outdated tool: the generation cannot change, update mode.
	b := mk("0.1.1")
	if changed, err := b.recheckUpdate(ctx, ""); changed || err != nil {
		t.Fatalf("outdated tool: %v %v", changed, err)
	}
	// Offline: unknown without a saved manifest, update mode with one.
	offline.Store(true)
	c := mk("0.1.1")
	if _, err := c.recheckUpdate(ctx, ""); err == nil {
		t.Fatal("offline, no manifest: want an error")
	}
	if changed, err := b.recheckUpdate(ctx, ""); changed || err != nil {
		t.Fatalf("offline, saved mandatory manifest: %v %v", changed, err)
	}
}

// The startup check moved the manifest on after the refused request was
// sent: the re-check answers "changed" from the generation that was sent,
// without waiting or fetching.
func TestRecheckUpdateComparesWithSentGeneration(t *testing.T) {
	var fetches atomic.Int32
	store, err := vault.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	a := newApp(appDeps{Store: store, Version: "0.1.2", UI: &fakeUI{},
		FetchManifest: func(context.Context) (*selfupdate.Release, error) {
			fetches.Add(1)
			return manifestRel(), nil
		},
		NewRunner: func(engine.Deps) runner { return &fakeRunner{} }})
	defer a.stopBase()
	if _, err := a.CheckUpdate(); err != nil { // the startup check
		t.Fatal(err)
	}
	fetches.Store(0)
	changed, err := a.recheckUpdate(context.Background(), l4l.ToolAPI) // the refused request sent like4likes_1
	if !changed || err != nil || fetches.Load() != 0 {
		t.Fatalf("changed=%v err=%v fetches=%d", changed, err, fetches.Load())
	}
}

// A cancelled context ends a hung manifest fetch at once.
func TestRecheckUpdateHonoursContext(t *testing.T) {
	store, err := vault.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	a := newApp(appDeps{Store: store, Version: "0.1.2", UI: &fakeUI{},
		FetchManifest: func(ctx context.Context) (*selfupdate.Release, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		},
		NewRunner: func(engine.Deps) runner { return &fakeRunner{} }})
	defer a.stopBase()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _, _ = a.recheckUpdate(ctx, l4l.ToolAPI); close(done) }()
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("recheck ignored the cancelled context")
	}
}

// ---- automatic update (mandatory) and resume after an update ----

// fakeAfter is the update flow's clock: every wait is recorded and ends
// only when the test fires it.
type fakeAfter struct {
	mu    sync.Mutex
	waits []time.Duration
	chans []chan time.Time
}

func (f *fakeAfter) After(d time.Duration) <-chan time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	ch := make(chan time.Time, 1)
	f.waits = append(f.waits, d)
	f.chans = append(f.chans, ch)
	return ch
}

func (f *fakeAfter) list() []time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]time.Duration(nil), f.waits...)
}

// fire ends wait number i.
func (f *fakeAfter) fire(i int) {
	f.mu.Lock()
	ch := f.chans[i]
	f.mu.Unlock()
	ch <- time.Now()
}

// waitFor waits until the clock was asked for n waits.
func (f *fakeAfter) waitFor(t *testing.T, n int) []time.Duration {
	t.Helper()
	waitUntil(t, fmt.Sprintf("%d waits", n), func() bool { return len(f.list()) >= n })
	return f.list()
}

// updEnv is an app on a real data folder with fake update collaborators.
type updEnv struct {
	dir   string
	store *vault.Store
	app   *App
	eng   *fakeRunner
	ui    *fakeUI
	clk   *fakeAfter

	mu         sync.Mutex
	manifest   *selfupdate.Release
	dlErrs     []error // answers of successive downloads (nil = success)
	dlBlock    chan struct{}
	downloads  int
	installs   []string
	installErr error
	// resumeAtInstall is the saved resume record when the installer ran.
	resumeAtInstall *vault.Resume
}

// seedDir saves a connected token and the accounts into a new data folder.
func seedDir(t *testing.T, accs ...vault.Account) string {
	t.Helper()
	dir := t.TempDir()
	store, err := vault.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	set := vault.DefaultSettings()
	set.APIToken = "l4l_test_token_0123456789"
	set.DailyCap = 3
	if err := store.SaveSettings(set); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveAccounts(accs); err != nil {
		t.Fatal(err)
	}
	return dir
}

// mandatoryManifest requires 0.1.2; a 0.1.1 tool must update.
func mandatoryManifest() *selfupdate.Release { return manifestRel() }

func newUpdEnv(t *testing.T, dir, ver string, eng *fakeRunner, saved *selfupdate.Release) *updEnv {
	t.Helper()
	store, err := vault.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	if saved != nil { // the manifest an earlier run kept
		raw, _ := json.Marshal(saved)
		if err := store.SaveManifest(raw); err != nil {
			t.Fatal(err)
		}
	}
	e := &updEnv{dir: dir, store: store, eng: eng, ui: &fakeUI{}, clk: &fakeAfter{}, manifest: saved}
	e.app = newApp(appDeps{
		Store:     store,
		Version:   ver,
		NewAPI:    func(string) likeAPI { return &fakeAPI{} },
		NewRunner: func(engine.Deps) runner { return eng },
		WhoAmI:    (&whoami{}).fn,
		UI:        e.ui,
		FetchManifest: func(context.Context) (*selfupdate.Release, error) {
			e.mu.Lock()
			defer e.mu.Unlock()
			if e.manifest == nil {
				return nil, errors.New("offline")
			}
			return e.manifest, nil
		},
		DownloadUpdate: func(_ context.Context, rel *selfupdate.Release, progress func(int64, int64)) (string, error) {
			e.mu.Lock()
			n := e.downloads
			e.downloads++
			var err error
			if n < len(e.dlErrs) {
				err = e.dlErrs[n]
			}
			e.mu.Unlock()
			if err != nil {
				return "", err
			}
			if e.dlBlock != nil {
				<-e.dlBlock
			}
			progress(50, 100)
			progress(100, 100)
			return "setup-" + rel.Version + ".exe", nil
		},
		RunInstaller: func(path, dir string) error {
			rec, found, _ := store.LoadResume()
			e.mu.Lock()
			defer e.mu.Unlock()
			if found {
				e.resumeAtInstall = &rec
			}
			e.installs = append(e.installs, path+"@"+dir)
			return e.installErr
		},
		InstallDir: func() (string, error) { return `C:\app`, nil },
		After:      e.clk.After,
	})
	t.Cleanup(func() {
		e.app.statusTh.stop()
		e.app.persistTh.stop()
		e.app.stopBase()
	})
	return e
}

func (e *updEnv) installCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.installs)
}

func (e *updEnv) downloadCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.downloads
}

func (u *fakeUI) quitCount() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.quits
}

func (r *fakeRunner) enteredCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.entered
}

func (e *updEnv) savedAtInstall() *vault.Resume {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.resumeAtInstall
}

// phases lists the updateState phases sent, repeats of a phase merged.
func phases(u *fakeUI) []string {
	var out []string
	for _, ev := range u.named(eventUpdateState) {
		s, ok := ev.(UpdateState)
		if !ok {
			out = append(out, "none")
			continue
		}
		if len(out) == 0 || out[len(out)-1] != s.Phase {
			out = append(out, s.Phase)
		}
	}
	return out
}

func lastState(t *testing.T, u *fakeUI) UpdateState {
	t.Helper()
	ev := u.named(eventUpdateState)
	if len(ev) == 0 {
		t.Fatal("no updateState event")
	}
	s, ok := ev[len(ev)-1].(UpdateState)
	if !ok {
		t.Fatalf("last updateState %v", ev[len(ev)-1])
	}
	return s
}

func acc(uid string) vault.Account {
	return vault.Account{UID: uid, Login: fb.LoginToken, Secret: tok(len(uid)), Enabled: true}
}

// A saved manifest that requires a newer tool: at startup no account
// starts (not even the ones saved by an earlier update); the tool goes
// finishing -> downloading -> installing, runs the installer once and quits.
// The accounts to restart are carried over to the next start.
func TestMandatoryAtStartNoAccountStarts(t *testing.T) {
	dir := seedDir(t, acc("1001"), acc("1002"))
	pre, err := vault.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	// Left by the update from 0.1.0 to this version.
	if err := pre.SaveResume(vault.Resume{UIDs: []string{"1001"}, FromVersion: "0.1.0", ToVersion: "0.1.1", SavedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	pre.Close()
	e := newUpdEnv(t, dir, "0.1.1", &fakeRunner{}, mandatoryManifest())
	e.app.startup(context.Background())
	waitUntil(t, "installer", func() bool { return e.installCount() == 1 })
	waitUntil(t, "quit", func() bool { return e.ui.quitCount() == 1 })
	if got := e.eng.startedUIDs(); len(got) != 0 {
		t.Fatalf("accounts started while a mandatory update is due: %v", got)
	}
	if got := strings.Join(phases(e.ui), ","); got != "finishing,downloading,installing" {
		t.Fatalf("phases %s", got)
	}
	st := lastState(t, e.ui)
	if st.Version != "0.1.2" || !st.Mandatory {
		t.Fatalf("state %+v", st)
	}
	if e.eng.enteredCount() == 0 {
		t.Error("engine not put in update mode")
	}
	if rec := e.savedAtInstall(); rec == nil || strings.Join(rec.UIDs, ",") != "1001" || rec.FromVersion != "0.1.1" || rec.ToVersion != "0.1.2" || !rec.InstallerRan {
		t.Fatalf("resume record at install %+v", rec)
	}
	if err := e.app.RunAll(); !errors.Is(err, errUpdating) {
		t.Errorf("RunAll while updating: %v", err)
	}
	time.Sleep(30 * time.Millisecond)
	if e.installCount() != 1 {
		t.Errorf("installer ran %d times", e.installCount())
	}
}

// The 30-minute check (or the startup check) finds a mandatory release
// while accounts run: Run / Start / Add are refused, the jobs in hand are
// finished (UpdateIdle), every account is stopped, then the download is
// retried at 1 then 2 minutes; Try again skips the 2-minute wait.
func TestMandatoryFromCheckRetriesDownload(t *testing.T) {
	dir := seedDir(t, acc("1001"), acc("1002"), acc("1003"))
	eng := &fakeRunner{holdIdle: true}
	eng.setSnap(
		engine.AccountStatus{UID: "1001", State: engine.Running, CurrentKind: "like"},
		engine.AccountStatus{UID: "1002", State: engine.Waiting},
	)
	e := newUpdEnv(t, dir, "0.1.1", eng, nil)
	e.manifest = mandatoryManifest()
	e.dlErrs = []error{errors.New("offline"), errors.New("offline")}
	e.app.startup(context.Background()) // startup check finds the mandatory release
	waitUntil(t, "finishing", func() bool { return len(phases(e.ui)) > 0 })
	if st := lastState(t, e.ui); st.Phase != phaseFinishing || st.InFlight != 1 || st.Version != "0.1.2" {
		t.Fatalf("finishing state %+v", st)
	}
	if st := e.app.State(); st.UpdateState == nil || st.UpdateState.Phase != phaseFinishing {
		t.Fatalf("State().UpdateState %+v", st.UpdateState)
	}
	// Locked while updating.
	if err := e.app.RunAll(); !errors.Is(err, errUpdating) {
		t.Errorf("RunAll: %v", err)
	}
	if err := e.app.StartAccounts([]string{"1003"}); !errors.Is(err, errUpdating) {
		t.Errorf("StartAccounts: %v", err)
	}
	if _, err := e.app.AddImported(tok(7), "auto", nil, proxyModeLine, ""); !errors.Is(err, errUpdating) {
		t.Errorf("AddImported: %v", err)
	}
	if got := e.eng.startedUIDs(); len(got) != 0 {
		t.Fatalf("started %v", got)
	}
	// The job in hand is not cut: nothing is stopped or downloaded yet.
	time.Sleep(30 * time.Millisecond)
	e.eng.mu.Lock()
	stopAll := e.eng.stopAll
	e.eng.mu.Unlock()
	if stopAll != 0 || e.downloadCount() != 0 {
		t.Fatalf("stopAll %d downloads %d before the job in hand ended", stopAll, e.downloads)
	}
	e.eng.closeIdle()
	// Download fails: retry in 1 min, then in 2 min.
	waits := e.clk.waitFor(t, 2)
	if waits[0] != updateDrainWait || waits[1] != time.Minute {
		t.Fatalf("waits %v", waits)
	}
	e.eng.mu.Lock()
	stopAll = e.eng.stopAll
	e.eng.mu.Unlock()
	if stopAll != 1 {
		t.Errorf("stopAll %d after the jobs in hand ended", stopAll)
	}
	if st := lastState(t, e.ui); st.Phase != phaseRetrying || st.RetryInSec != 60 {
		t.Fatalf("retry state %+v", st)
	}
	e.clk.fire(1)
	waits = e.clk.waitFor(t, 3)
	if waits[2] != 2*time.Minute {
		t.Fatalf("second retry wait %v", waits[2])
	}
	if st := lastState(t, e.ui); st.Phase != phaseRetrying || st.RetryInSec != 120 {
		t.Fatalf("retry state %+v", st)
	}
	if err := e.app.RetryUpdateNow(); err != nil { // Try again: no 2-minute wait
		t.Fatal(err)
	}
	waitUntil(t, "installer", func() bool { return e.installCount() == 1 })
	waitUntil(t, "quit", func() bool { return e.ui.quitCount() == 1 })
	want := "finishing,downloading,retrying,downloading,retrying,downloading,installing"
	if got := strings.Join(phases(e.ui), ","); got != want {
		t.Fatalf("phases %s\nwant   %s", got, want)
	}
	pct := []int{}
	for _, ev := range e.ui.named(eventUpdateState) {
		if s, ok := ev.(UpdateState); ok && s.Phase == phaseDownloading {
			pct = append(pct, s.Percent)
		}
	}
	if fmt.Sprint(pct) != "[0 0 0 50 100]" {
		t.Errorf("download percents %v", pct)
	}
	if rec := e.savedAtInstall(); rec == nil || strings.Join(rec.UIDs, ",") != "1001,1002" {
		t.Fatalf("resume record %+v", rec)
	}
	if len(e.clk.list()) != 3 {
		t.Errorf("waits %v", e.clk.list())
	}
	if err := e.app.RetryUpdateNow(); err == nil {
		t.Error("RetryUpdateNow accepted while no retry is waiting")
	}
}

// Retry delays: 1, 2, 5, 10 minutes, then every 10 minutes.
func TestRetrySchedule(t *testing.T) {
	want := []time.Duration{1, 2, 5, 10, 10, 10}
	for i, w := range want {
		if got := retryDelay(i); got != w*time.Minute {
			t.Errorf("retry %d: %v, want %v", i, got, w*time.Minute)
		}
	}
}

// A job in hand is waited for at most updateDrainWait (the 10-minute report
// deadline plus a margin), then the update goes on anyway.
func TestMandatoryDrainWaitIsBounded(t *testing.T) {
	if updateDrainWait <= 10*time.Minute || updateDrainWait > 15*time.Minute {
		t.Fatalf("updateDrainWait %v", updateDrainWait)
	}
	dir := seedDir(t, acc("1001"))
	eng := &fakeRunner{holdIdle: true}
	eng.setSnap(engine.AccountStatus{UID: "1001", State: engine.Running, CurrentKind: "like"})
	e := newUpdEnv(t, dir, "0.1.1", eng, mandatoryManifest())
	e.app.startup(context.Background())
	e.clk.waitFor(t, 1)
	e.clk.fire(0) // the job in hand never ended
	waitUntil(t, "installer", func() bool { return e.installCount() == 1 })
}

// The engine entered update mode itself (like4likes answered
// UPDATE_REQUIRED): the app starts the same flow. An account the farmer
// stops while jobs finish is not started again after the update.
func TestEngineUpdateModeStartsFlowAndStopDropsAccount(t *testing.T) {
	dir := seedDir(t, acc("1001"), acc("1002"))
	eng := &fakeRunner{holdIdle: true}
	eng.setSnap(
		engine.AccountStatus{UID: "1001", State: engine.Running, CurrentKind: "like"},
		engine.AccountStatus{UID: "1002", State: engine.Waiting},
	)
	e := newUpdEnv(t, dir, "0.1.1", eng, mandatoryManifest())
	e.app.d.FetchManifest = func(context.Context) (*selfupdate.Release, error) { return mandatoryManifest(), nil }
	eng.EnterUpdateMode() // as T2's UPDATE_REQUIRED path does
	e.app.onEngineChange()
	waitUntil(t, "finishing", func() bool { return len(phases(e.ui)) > 0 })
	e.app.StopAccounts([]string{"1001"})
	e.eng.closeIdle()
	waitUntil(t, "installer", func() bool { return e.installCount() == 1 })
	if rec := e.savedAtInstall(); rec == nil || strings.Join(rec.UIDs, ",") != "1002" {
		t.Fatalf("resume record %+v", rec)
	}
	e.app.onEngineChange() // more changes never start a second flow
	time.Sleep(30 * time.Millisecond)
	if e.installCount() != 1 {
		t.Errorf("installs %d", e.installCount())
	}
}

// After the update the new version starts exactly the saved accounts once
// (after its first update check), then forgets them: a crash and restart
// does not start them again.
func TestResumeAfterMandatoryUpdate(t *testing.T) {
	dir := seedDir(t, acc("1001"), acc("1002"), acc("1003"))
	eng := &fakeRunner{}
	eng.setSnap(
		engine.AccountStatus{UID: "1001", State: engine.Running},
		engine.AccountStatus{UID: "1003", State: engine.Paused},
	)
	old := newUpdEnv(t, dir, "0.1.1", eng, mandatoryManifest())
	old.app.startup(context.Background())
	waitUntil(t, "installer", func() bool { return old.installCount() == 1 })
	old.app.shutdown(context.Background())

	eng2 := &fakeRunner{}
	nw := newUpdEnv(t, dir, "0.1.2", eng2, nil)
	nw.manifest = mandatoryManifest() // 0.1.2 is not below min_version 0.1.2
	nw.app.startup(context.Background())
	waitUntil(t, "restart", func() bool { return len(eng2.startedUIDs()) > 0 })
	if got := strings.Join(eng2.startedUIDs(), ","); got != "1001,1003" {
		t.Fatalf("restarted %q", got)
	}
	if _, found, _ := nw.store.LoadResume(); found {
		t.Error("resume record kept")
	}
	if len(phases(nw.ui)) != 0 {
		t.Errorf("update phases on the new version: %v", phases(nw.ui))
	}
	nw.app.shutdown(context.Background())

	eng3 := &fakeRunner{}
	again := newUpdEnv(t, dir, "0.1.2", eng3, nil)
	again.manifest = mandatoryManifest()
	again.app.startup(context.Background())
	time.Sleep(80 * time.Millisecond)
	if got := eng3.startedUIDs(); len(got) != 0 {
		t.Fatalf("second start restarted %v", got)
	}
}

// A record left by an update that did not apply (same version as the
// running one), or an old one, still restarts its accounts once, and is
// cleared. Without a connection it is kept until Connect.
func TestResumeRecordStaleOrNotApplied(t *testing.T) {
	for _, c := range []struct {
		name      string
		rec       vault.Resume
		connected bool
		want      string
	}{
		{"same version", vault.Resume{UIDs: []string{"1001"}, FromVersion: "0.1.2", ToVersion: "0.1.3", SavedAt: time.Now()}, true, "1001"},
		{"two days old", vault.Resume{UIDs: []string{"1001"}, FromVersion: "0.1.1", ToVersion: "0.1.2", SavedAt: time.Now().Add(-48 * time.Hour)}, true, "1001"},
		{"not connected: waits for Connect", vault.Resume{UIDs: []string{"1001"}, FromVersion: "0.1.1", ToVersion: "0.1.2", SavedAt: time.Now()}, false, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := seedDir(t, acc("1001"), acc("1002"))
			pre, err := vault.Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			if err := pre.SaveResume(c.rec); err != nil {
				t.Fatal(err)
			}
			if !c.connected {
				set, _ := pre.LoadSettings()
				set.APIToken = ""
				if err := pre.SaveSettings(set); err != nil {
					t.Fatal(err)
				}
			}
			pre.Close()
			eng := &fakeRunner{}
			e := newUpdEnv(t, dir, "0.1.2", eng, nil)
			e.manifest = &selfupdate.Release{Version: "0.1.2", URL: "https://example.test/s.exe", SHA256: "ab"}
			e.app.startup(context.Background())
			if c.want != "" {
				waitUntil(t, "restart", func() bool { return len(eng.startedUIDs()) > 0 })
			} else {
				time.Sleep(50 * time.Millisecond)
			}
			if got := strings.Join(eng.startedUIDs(), ","); got != c.want {
				t.Fatalf("restarted %q, want %q", got, c.want)
			}
			if _, found, _ := e.store.LoadResume(); found != !c.connected {
				t.Errorf("record on disk: %v", found)
			}
		})
	}
}

// The same mandatory update already failed to apply once (the record comes
// from this version and names the same target): the next try waits first,
// so a broken install does not loop at full speed.
func TestMandatoryNotAppliedWaitsBeforeTrying(t *testing.T) {
	dir := seedDir(t, acc("1001"))
	pre, err := vault.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := pre.SaveResume(vault.Resume{UIDs: []string{"1001"}, FromVersion: "0.1.1", ToVersion: "0.1.2", SavedAt: time.Now(), InstallerRan: true}); err != nil {
		t.Fatal(err)
	}
	pre.Close()
	e := newUpdEnv(t, dir, "0.1.1", &fakeRunner{}, mandatoryManifest())
	e.app.startup(context.Background())
	waits := e.clk.waitFor(t, 2)
	if waits[1] != time.Minute {
		t.Fatalf("waits %v", waits)
	}
	if e.installCount() != 0 || len(e.eng.startedUIDs()) != 0 {
		t.Fatal("installed or started before the wait")
	}
	e.clk.fire(1)
	waitUntil(t, "installer", func() bool { return e.installCount() == 1 })
	if rec := e.savedAtInstall(); rec == nil || rec.Tries != 1 || strings.Join(rec.UIDs, ",") != "1001" {
		t.Fatalf("record %+v", rec)
	}
}

// A normal (not mandatory) newer release only sends "update": no automatic
// update, nothing locked.
func TestNormalReleaseOnlyOffersUpdate(t *testing.T) {
	dir := seedDir(t, acc("1001"))
	e := newUpdEnv(t, dir, "0.1.1", &fakeRunner{}, nil)
	e.manifest = &selfupdate.Release{Version: "0.1.2", URL: "https://example.test/s.exe", SHA256: "ab"}
	e.app.startup(context.Background())
	waitUntil(t, "update event", func() bool { return len(e.ui.named(eventUpdate)) == 1 })
	time.Sleep(50 * time.Millisecond)
	if len(e.ui.named(eventUpdateState)) != 0 || e.eng.enteredCount() != 0 || e.installCount() != 0 {
		t.Fatalf("automatic update for a normal release: %v entered %d", phases(e.ui), e.eng.enteredCount())
	}
	if err := e.app.RunAll(); err != nil {
		t.Fatalf("RunAll: %v", err)
	}
	if err := e.app.RetryUpdateNow(); err == nil {
		t.Error("RetryUpdateNow without an update")
	}
}

// "Update now" pressed while the saved manifest makes the update mandatory
// goes through the automatic flow (one installer run).
func TestInstallUpdateWhenMandatoryUsesFlow(t *testing.T) {
	dir := seedDir(t, acc("1001"))
	e := newUpdEnv(t, dir, "0.1.1", &fakeRunner{}, mandatoryManifest())
	if err := e.app.InstallUpdate(); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "installer", func() bool { return e.installCount() == 1 })
	if err := e.app.InstallUpdate(); err == nil {
		t.Error("second InstallUpdate accepted during the update")
	}
}

// okWorker passes every login check; no job is ever performed.
type okWorker struct{ uid string }

func (w okWorker) WhoAmI(context.Context) (fb.Identity, error) { return fb.Identity{UID: w.uid}, nil }
func (w okWorker) Perform(context.Context, string, string, string) fb.Result {
	return fb.Result{Outcome: fb.Done}
}

// The owner's rule for every update ("Update now" here, on the real engine
// and data folder): settings, today's totals, the daily limits already used
// and the paused accounts are the same after the update, and the accounts
// that were running start again by themselves, once.
func TestUpdateNowKeepsProgressAndResumes(t *testing.T) {
	dir := seedDir(t, acc("1001"), acc("1002"), acc("1003"))
	day := time.Now().Format("2006-01-02")
	pre, err := vault.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ { // 1002 used its daily limit of 3
		if err := pre.AddEarning(day, "1002", 0.01, "done"); err != nil {
			t.Fatal(err)
		}
	}
	if err := pre.AddEarning(day, "1001", 0.02, "done"); err != nil {
		t.Fatal(err)
	}
	pause := vault.Pause{Until: time.Now().Add(20 * time.Minute).Round(time.Second), Note: "Paused after 10 failed jobs in a row"}
	block := time.Now().Add(3 * time.Hour).Round(time.Second) // Facebook limited 1003's likes
	if err := pre.SaveHolds(vault.Holds{
		Pauses: map[string]vault.Pause{"1001": pause},
		Blocks: map[string]map[string]time.Time{"1003": {"like": block}},
	}); err != nil {
		t.Fatal(err)
	}
	setBefore, _ := pre.LoadSettings()
	pre.Close()

	mk := func(ver string) (*App, *vault.Store, *fakeUI, *[]string) {
		store, err := vault.Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(store.Close)
		ui := &fakeUI{}
		var installs []string
		a := newApp(appDeps{
			Store:   store,
			Version: ver,
			NewAPI:  func(string) likeAPI { return &fakeAPI{} },
			NewRunner: func(ed engine.Deps) runner {
				ed.NewWorker = func(acc vault.Account) engine.Worker { return okWorker{acc.UID} }
				return engine.NewRunner(ed)
			},
			UI: ui,
			FetchManifest: func(context.Context) (*selfupdate.Release, error) {
				return &selfupdate.Release{Version: "0.1.2", URL: "https://example.test/s.exe", SHA256: "ab"}, nil
			},
			DownloadUpdate: func(context.Context, *selfupdate.Release, func(int64, int64)) (string, error) {
				return "setup.exe", nil
			},
			RunInstaller: func(path, dir string) error { installs = append(installs, path); return nil },
			InstallDir:   func() (string, error) { return `C:\app`, nil },
		})
		t.Cleanup(func() { a.shutdown(context.Background()) })
		return a, store, ui, &installs
	}
	stateOf := func(a *App, uid string) AccountView {
		for _, v := range a.State().Accounts {
			if v.UID == uid {
				return v
			}
		}
		t.Fatalf("no account %s", uid)
		return AccountView{}
	}
	waitStates := func(a *App) {
		waitUntil(t, "paused and limit states", func() bool {
			return stateOf(a, "1001").State == engine.Paused && stateOf(a, "1002").Note == "Daily limit reached"
		})
	}

	oldApp, _, oldUI, installs := mk("0.1.1")
	if err := oldApp.StartAccounts([]string{"1001", "1002"}); err != nil {
		t.Fatal(err)
	}
	waitStates(oldApp)
	if rel, err := oldApp.CheckUpdate(); err != nil || rel == nil {
		t.Fatalf("CheckUpdate %v %v", rel, err)
	}
	if err := oldApp.InstallUpdate(); err != nil {
		t.Fatal(err)
	}
	if len(*installs) != 1 || oldUI.quitCount() != 1 {
		t.Fatalf("installs %v quits %d", *installs, oldUI.quitCount())
	}
	if got := strings.Join(phases(oldUI), ","); got != "downloading,finishing,installing" {
		t.Errorf("phases %s", got)
	}
	oldApp.shutdown(context.Background()) // Wails calls it on quit

	newApp2, store2, _, _ := mk("0.1.2")
	newApp2.startup(context.Background())
	waitStates(newApp2)
	if v := stateOf(newApp2, "1003"); v.Active {
		t.Errorf("1003 was not running but started: %+v", v)
	}
	st := newApp2.State()
	if st.Today.Done != 4 || st.Today.JobsByUID["1002"] != 3 || st.Today.JobsByUID["1001"] != 1 {
		t.Errorf("today %+v", st.Today)
	}
	if v := stateOf(newApp2, "1002"); v.JobsToday != 3 {
		t.Errorf("1002 jobs today %d", v.JobsToday)
	}
	h, _ := store2.LoadHolds()
	if b := h.Blocks["1003"]["like"]; !b.Equal(block) {
		t.Errorf("kind block %v, want %v", b, block)
	}
	if p := h.Pauses["1001"]; !p.Until.Equal(pause.Until) || p.Note != pause.Note {
		t.Errorf("pause %+v, want %+v", p, pause)
	}
	if v := stateOf(newApp2, "1001"); v.Note != pause.Note {
		t.Errorf("1001 note %q", v.Note)
	}
	if set, _ := store2.LoadSettings(); !reflect.DeepEqual(set, setBefore) {
		t.Errorf("settings %+v, want %+v", set, setBefore)
	}
	if _, found, _ := store2.LoadResume(); found {
		t.Error("resume record kept")
	}
}

// The tool is closed while the automatic update waits to retry (or the
// farmer installs by hand with Download manually): the accounts that were
// running are already saved, so the next version starts them once. A Stop
// during the update is saved too.
func TestMandatoryClosedMidUpdateKeepsAccounts(t *testing.T) {
	dir := seedDir(t, acc("1001"), acc("1002"))
	eng := &fakeRunner{}
	eng.setSnap(
		engine.AccountStatus{UID: "1001", State: engine.Running},
		engine.AccountStatus{UID: "1002", State: engine.Waiting},
		engine.AccountStatus{UID: "1003", State: engine.Ready},
	)
	e := newUpdEnv(t, dir, "0.1.1", eng, mandatoryManifest())
	e.dlErrs = []error{errors.New("offline")}
	e.app.startup(context.Background())
	e.clk.waitFor(t, 2) // the drain bound, then the 1-minute retry wait
	if st := lastState(t, e.ui); st.Phase != phaseRetrying {
		t.Fatalf("state %+v", st)
	}
	rec, found, _ := e.store.LoadResume()
	if !found || strings.Join(rec.UIDs, ",") != "1001,1002" || rec.InstallerRan || rec.ToVersion != "0.1.2" {
		t.Fatalf("record while retrying %+v found=%v", rec, found)
	}
	e.app.StopAccounts([]string{"1002"})
	e.app.shutdown(context.Background()) // the farmer closes the tool
	rec, found, _ = e.store.LoadResume()
	if !found || strings.Join(rec.UIDs, ",") != "1001" || rec.InstallerRan {
		t.Fatalf("record after close %+v found=%v", rec, found)
	}
	if e.installCount() != 0 {
		t.Fatal("installed")
	}

	// Installed by hand: the new version starts 1001 once.
	eng2 := &fakeRunner{}
	nw := newUpdEnv(t, dir, "0.1.2", eng2, nil)
	nw.manifest = mandatoryManifest()
	nw.app.startup(context.Background())
	waitUntil(t, "restart", func() bool { return len(eng2.startedUIDs()) > 0 })
	if got := strings.Join(eng2.startedUIDs(), ","); got != "1001" {
		t.Fatalf("restarted %q", got)
	}
}

// Reopened on the same version before installing (closed mid-update): the
// update goes on at once (no retry pause: no install failed) and still
// carries the saved accounts.
func TestMandatoryReopenedBeforeInstallCarriesAccounts(t *testing.T) {
	dir := seedDir(t, acc("1001"), acc("1002"))
	pre, err := vault.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := pre.SaveResume(vault.Resume{UIDs: []string{"1001"}, FromVersion: "0.1.1", ToVersion: "0.1.2", SavedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	pre.Close()
	e := newUpdEnv(t, dir, "0.1.1", &fakeRunner{}, mandatoryManifest())
	e.app.startup(context.Background())
	waitUntil(t, "installer", func() bool { return e.installCount() == 1 })
	if w := e.clk.list(); len(w) != 1 || w[0] != updateDrainWait {
		t.Fatalf("waits %v, want only the drain bound", w)
	}
	if rec := e.savedAtInstall(); rec == nil || strings.Join(rec.UIDs, ",") != "1001" || rec.Tries != 0 || !rec.InstallerRan {
		t.Fatalf("record %+v", rec)
	}
	if got := e.eng.startedUIDs(); len(got) != 0 {
		t.Fatalf("started %v", got)
	}
}

// The saved manifest says this tool is outdated, but the owner rolled the
// release back meanwhile: Run / Start / Add wait for the first update check,
// which finds no mandatory release, so nothing updates and the accounts of
// the last update start.
func TestSavedMandatoryRolledBackAtStart(t *testing.T) {
	dir := seedDir(t, acc("1001"), acc("1002"))
	pre, err := vault.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := pre.SaveResume(vault.Resume{UIDs: []string{"1001"}, FromVersion: "0.1.0", ToVersion: "0.1.1", SavedAt: time.Now(), InstallerRan: true}); err != nil {
		t.Fatal(err)
	}
	pre.Close()
	eng := &fakeRunner{}
	e := newUpdEnv(t, dir, "0.1.1", eng, mandatoryManifest())
	release := make(chan struct{})
	e.app.d.FetchManifest = func(ctx context.Context) (*selfupdate.Release, error) {
		select {
		case <-release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return &selfupdate.Release{Version: "0.1.1", URL: "https://example.test/s.exe", SHA256: "ab"}, nil
	}
	e.app.startup(context.Background())
	if err := e.app.RunAll(); !errors.Is(err, errUpdating) {
		t.Fatalf("RunAll before the first check: %v", err)
	}
	if len(eng.startedUIDs()) != 0 || e.eng.enteredCount() != 0 {
		t.Fatal("started or updating before the first check")
	}
	close(release)
	waitUntil(t, "restart", func() bool { return len(eng.startedUIDs()) > 0 })
	if got := strings.Join(eng.startedUIDs(), ","); got != "1001" {
		t.Fatalf("restarted %q", got)
	}
	if err := e.app.RunAll(); err != nil {
		t.Fatalf("RunAll after the check: %v", err)
	}
	time.Sleep(30 * time.Millisecond)
	if e.eng.enteredCount() != 0 || len(e.ui.named(eventUpdateState)) != 0 || e.installCount() != 0 {
		t.Fatal("updated after a rollback")
	}
}

// The new version is closed before its first update check started the
// saved accounts: they are saved again (no install pending, so the next
// start does not count a failed install) and the next start runs them once.
func TestResumeKeptWhenClosedBeforeFirstCheck(t *testing.T) {
	dir := seedDir(t, acc("1001"), acc("1002"))
	pre, err := vault.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := pre.SaveResume(vault.Resume{UIDs: []string{"1001"}, FromVersion: "0.1.1", ToVersion: "0.1.2", SavedAt: time.Now(), InstallerRan: true}); err != nil {
		t.Fatal(err)
	}
	pre.Close()
	eng := &fakeRunner{}
	e := newUpdEnv(t, dir, "0.1.2", eng, nil)
	e.app.d.FetchManifest = func(ctx context.Context) (*selfupdate.Release, error) {
		<-ctx.Done() // the check never answers before the farmer closes the tool
		return nil, ctx.Err()
	}
	e.app.startup(context.Background())
	e.app.shutdown(context.Background())
	if got := eng.startedUIDs(); len(got) != 0 {
		t.Fatalf("started %v", got)
	}
	rec, found, _ := e.store.LoadResume()
	if !found || strings.Join(rec.UIDs, ",") != "1001" || rec.FromVersion != "0.1.2" || rec.InstallerRan || rec.Tries != 0 {
		t.Fatalf("record after close %+v found=%v", rec, found)
	}
	eng2 := &fakeRunner{}
	nw := newUpdEnv(t, dir, "0.1.2", eng2, nil)
	nw.manifest = &selfupdate.Release{Version: "0.1.2", URL: "https://example.test/s.exe", SHA256: "ab"}
	nw.app.startup(context.Background())
	waitUntil(t, "restart", func() bool { return len(eng2.startedUIDs()) > 0 })
	if got := strings.Join(eng2.startedUIDs(), ","); got != "1001" {
		t.Fatalf("restarted %q", got)
	}
}

// The saved accounts are due to start while an "Update now" holds the
// accounts: they are kept, and that update saves them for the next start.
func TestResumeWhileUpdateNowLockedIsKept(t *testing.T) {
	dir := seedDir(t, acc("1001"), acc("1002"))
	eng := &fakeRunner{}
	eng.setSnap(engine.AccountStatus{UID: "1001", State: engine.Running})
	e := newUpdEnv(t, dir, "0.1.1", eng, nil)
	e.manifest = &selfupdate.Release{Version: "0.1.2", URL: "https://example.test/s.exe", SHA256: "ab"}
	e.app.flowMu.Lock()
	e.app.carry = []string{"1002"}
	e.app.flow = &updateFlow{locked: true, dropped: map[string]bool{}}
	e.app.flowMu.Unlock()
	e.app.resumeAccounts()
	if got := eng.startedUIDs(); len(got) != 0 {
		t.Fatalf("started while locked %v", got)
	}
	e.app.flowMu.Lock()
	kept := strings.Join(e.app.carry, ",")
	e.app.flow = nil
	e.app.flowMu.Unlock()
	if kept != "1002" {
		t.Fatalf("carry %q", kept)
	}
	if _, err := e.app.checkUpdate(e.app.base); err != nil {
		t.Fatal(err)
	}
	if err := e.app.InstallUpdate(); err != nil {
		t.Fatal(err)
	}
	if rec := e.savedAtInstall(); rec == nil || strings.Join(rec.UIDs, ",") != "1001,1002" {
		t.Fatalf("record %+v", rec)
	}
}

// "Update now" waits for the jobs in hand as long as the automatic update
// (drainWait, not the 45 s of an exit), then installs; the bound still ends
// a job that never finishes.
func TestUpdateNowWaitsForJobsInHand(t *testing.T) {
	for _, bound := range []bool{false, true} {
		dir := seedDir(t, acc("1001"))
		eng := &fakeRunner{waitCh: make(chan struct{})}
		eng.setSnap(engine.AccountStatus{UID: "1001", State: engine.Running, CurrentKind: "like"})
		e := newUpdEnv(t, dir, "0.1.1", eng, nil)
		e.manifest = &selfupdate.Release{Version: "0.1.2", URL: "https://example.test/s.exe", SHA256: "ab"}
		if _, err := e.app.CheckUpdate(); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- e.app.InstallUpdate() }()
		waits := e.clk.waitFor(t, 1)
		if waits[0] != updateDrainWait {
			t.Fatalf("wait %v", waits[0])
		}
		time.Sleep(30 * time.Millisecond)
		if e.installCount() != 0 {
			t.Fatal("installed while a job is in hand")
		}
		if st := lastState(t, e.ui); st.Phase != phaseFinishing || st.InFlight != 1 || st.Mandatory {
			t.Fatalf("state %+v", st)
		}
		if bound {
			e.clk.fire(0)
		} else {
			close(eng.waitCh)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if e.installCount() != 1 {
			t.Fatalf("bound=%v installs %d", bound, e.installCount())
		}
		if bound {
			close(eng.waitCh)
		}
	}
}

// A Stop during the "Update now" download is not remembered: the farmer
// may start the account again before the accounts are read.
func TestStopDuringUpdateNowDownloadNotKept(t *testing.T) {
	dir := seedDir(t, acc("1001"))
	eng := &fakeRunner{}
	eng.setSnap(engine.AccountStatus{UID: "1001", State: engine.Running})
	e := newUpdEnv(t, dir, "0.1.1", eng, nil)
	e.manifest = &selfupdate.Release{Version: "0.1.2", URL: "https://example.test/s.exe", SHA256: "ab"}
	e.dlBlock = make(chan struct{})
	if _, err := e.app.CheckUpdate(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- e.app.InstallUpdate() }()
	waitUntil(t, "downloading", func() bool { return len(phases(e.ui)) > 0 })
	e.app.StopAccounts([]string{"1001"})
	if err := e.app.StartAccounts([]string{"1001"}); err != nil { // not locked while downloading
		t.Fatal(err)
	}
	close(e.dlBlock)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if rec := e.savedAtInstall(); rec == nil || strings.Join(rec.UIDs, ",") != "1001" {
		t.Fatalf("record %+v", rec)
	}
}

// A manual "check for updates" that finds a mandatory release starts the
// automatic update.
func TestManualCheckStartsMandatory(t *testing.T) {
	dir := seedDir(t, acc("1001"))
	e := newUpdEnv(t, dir, "0.1.1", &fakeRunner{}, nil)
	e.manifest = mandatoryManifest()
	if _, err := e.app.CheckUpdate(); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "installer", func() bool { return e.installCount() == 1 })
}

// Engine changes with no update under way do not read the engine again.
func TestRefreshFinishingIdleSkipsSnapshot(t *testing.T) {
	h := newHarness(t)
	h.eng.mu.Lock()
	h.eng.snapCalls = 0
	h.eng.mu.Unlock()
	h.app.refreshFinishing()
	h.eng.mu.Lock()
	n := h.eng.snapCalls
	h.eng.mu.Unlock()
	if n != 0 {
		t.Fatalf("snapshots %d", n)
	}
}

// Started without a connection (no API token): the saved accounts are kept,
// written back at exit, and start once right after the first Connect.
func TestResumeWaitsForConnect(t *testing.T) {
	dir := seedDir(t, acc("1001"), acc("1002"))
	pre, err := vault.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := pre.SaveResume(vault.Resume{UIDs: []string{"1001"}, FromVersion: "0.1.1", ToVersion: "0.1.2", SavedAt: time.Now(), InstallerRan: true}); err != nil {
		t.Fatal(err)
	}
	set, _ := pre.LoadSettings()
	set.APIToken = ""
	if err := pre.SaveSettings(set); err != nil {
		t.Fatal(err)
	}
	pre.Close()
	normal := &selfupdate.Release{Version: "0.1.2", URL: "https://example.test/s.exe", SHA256: "ab"}

	// First start: closed before connecting; the accounts are saved again.
	eng := &fakeRunner{}
	e := newUpdEnv(t, dir, "0.1.2", eng, nil)
	e.manifest = normal
	e.app.startup(context.Background())
	e.app.shutdown(context.Background())
	if len(eng.startedUIDs()) != 0 {
		t.Fatal("started without a connection")
	}
	if rec, found, _ := e.store.LoadResume(); !found || strings.Join(rec.UIDs, ",") != "1001" || rec.InstallerRan {
		t.Fatalf("record after close %+v found=%v", rec, found)
	}

	// Next start: still not connected, then Connect starts 1001 once.
	eng2 := &fakeRunner{}
	n := newUpdEnv(t, dir, "0.1.2", eng2, nil)
	n.manifest = normal
	n.app.startup(context.Background())
	time.Sleep(30 * time.Millisecond)
	if len(eng2.startedUIDs()) != 0 {
		t.Fatal("started without a connection")
	}
	if _, err := n.app.Connect("l4l_test_token_0123456789"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "restart after Connect", func() bool { return len(eng2.startedUIDs()) > 0 })
	if got := strings.Join(eng2.startedUIDs(), ","); got != "1001" {
		t.Fatalf("restarted %q", got)
	}
	// Reconnecting does not start them again.
	n.app.Disconnect()
	if _, err := n.app.Connect("l4l_test_token_0123456789"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if got := strings.Join(eng2.startedUIDs(), ","); got != "1001" {
		t.Fatalf("after reconnect %q", got)
	}
}

// Connected later while a mandatory release is due: the saved accounts do
// not start; the automatic update carries them.
func TestResumeAfterConnectRespectsMandatory(t *testing.T) {
	dir := seedDir(t, acc("1001"))
	pre, err := vault.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := pre.SaveResume(vault.Resume{UIDs: []string{"1001"}, FromVersion: "0.1.0", ToVersion: "0.1.1", SavedAt: time.Now(), InstallerRan: true}); err != nil {
		t.Fatal(err)
	}
	set, _ := pre.LoadSettings()
	set.APIToken = ""
	if err := pre.SaveSettings(set); err != nil {
		t.Fatal(err)
	}
	pre.Close()
	eng := &fakeRunner{}
	e := newUpdEnv(t, dir, "0.1.1", eng, nil)
	e.manifest = mandatoryManifest()
	e.app.startup(context.Background())
	if _, err := e.app.Connect("l4l_test_token_0123456789"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "installer", func() bool { return e.installCount() == 1 })
	if len(eng.startedUIDs()) != 0 {
		t.Fatalf("started %v", eng.startedUIDs())
	}
	if rec := e.savedAtInstall(); rec == nil || strings.Join(rec.UIDs, ",") != "1001" {
		t.Fatalf("record %+v", rec)
	}
}

// A crash after startup, before the saved accounts start, keeps them: the
// record stays on disk (as "no install pending", the failed install counted
// once). Once they start the record is gone, so a crash after that does not
// start them twice.
func TestResumeRecordSurvivesCrashBeforeStart(t *testing.T) {
	dir := seedDir(t, acc("1001"), acc("1002"))
	pre, err := vault.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	// The install of 0.1.3 did not apply: this is still 0.1.2.
	if err := pre.SaveResume(vault.Resume{UIDs: []string{"1001"}, FromVersion: "0.1.2", ToVersion: "0.1.3", SavedAt: time.Now(), InstallerRan: true}); err != nil {
		t.Fatal(err)
	}
	pre.Close()
	blocked := func(ctx context.Context) (*selfupdate.Release, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	for i := 0; i < 2; i++ { // two crashes in a row before the first check answers
		eng := &fakeRunner{}
		e := newUpdEnv(t, dir, "0.1.2", eng, nil)
		e.app.d.FetchManifest = blocked
		e.app.startup(context.Background())
		rec, found, _ := e.store.LoadResume()
		if !found || strings.Join(rec.UIDs, ",") != "1001" || rec.FromVersion != "0.1.2" || rec.InstallerRan || rec.Tries != 1 {
			t.Fatalf("crash %d: record %+v found=%v", i, rec, found)
		}
		if len(eng.startedUIDs()) != 0 {
			t.Fatal("started before the first check")
		}
		e.app.stopBase() // crash: no shutdown
	}
	eng := &fakeRunner{}
	e := newUpdEnv(t, dir, "0.1.2", eng, nil)
	e.manifest = &selfupdate.Release{Version: "0.1.2", URL: "https://example.test/s.exe", SHA256: "ab"}
	e.app.startup(context.Background())
	waitUntil(t, "restart", func() bool { return len(eng.startedUIDs()) > 0 })
	if got := strings.Join(eng.startedUIDs(), ","); got != "1001" {
		t.Fatalf("restarted %q", got)
	}
	if _, found, _ := e.store.LoadResume(); found {
		t.Fatal("record kept after the accounts started")
	}
	e.app.stopBase() // crash after the start
	eng2 := &fakeRunner{}
	again := newUpdEnv(t, dir, "0.1.2", eng2, nil)
	again.manifest = e.manifest
	again.app.startup(context.Background())
	time.Sleep(50 * time.Millisecond)
	if len(eng2.startedUIDs()) != 0 {
		t.Fatalf("started twice: %v", eng2.startedUIDs())
	}
}

// Disconnect + Connect while the first update check is still running: the
// saved (possibly rolled back) manifest does not decide; the first check
// does. Here it finds the rollback: no update, the saved accounts start once.
func TestConnectBeforeFirstCheckWaitsForIt(t *testing.T) {
	dir := seedDir(t, acc("1001"))
	pre, err := vault.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := pre.SaveResume(vault.Resume{UIDs: []string{"1001"}, FromVersion: "0.1.0", ToVersion: "0.1.1", SavedAt: time.Now(), InstallerRan: true}); err != nil {
		t.Fatal(err)
	}
	pre.Close()
	eng := &fakeRunner{}
	e := newUpdEnv(t, dir, "0.1.1", eng, mandatoryManifest())
	release := make(chan struct{})
	e.app.d.FetchManifest = func(ctx context.Context) (*selfupdate.Release, error) {
		select {
		case <-release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return &selfupdate.Release{Version: "0.1.1", URL: "https://example.test/s.exe", SHA256: "ab"}, nil
	}
	e.app.startup(context.Background())
	e.app.Disconnect()
	if _, err := e.app.Connect("l4l_test_token_0123456789"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if len(eng.startedUIDs()) != 0 || eng.enteredCount() != 0 || e.installCount() != 0 {
		t.Fatal("decided before the first check answered")
	}
	close(release)
	waitUntil(t, "restart", func() bool { return len(eng.startedUIDs()) > 0 })
	time.Sleep(30 * time.Millisecond)
	if got := strings.Join(eng.startedUIDs(), ","); got != "1001" || eng.enteredCount() != 0 || e.installCount() != 0 {
		t.Fatalf("started %q entered %d installs %d", got, eng.enteredCount(), e.installCount())
	}
}

// "Update now" fails while the tool was disconnected meanwhile: the saved
// accounts of the last update it took along are kept (memory and disk).
func TestUpdateNowFailedWhileDisconnectedKeepsCarry(t *testing.T) {
	dir := seedDir(t, acc("1001"), acc("1002"))
	eng := &fakeRunner{}
	eng.setSnap(engine.AccountStatus{UID: "1001", State: engine.Running})
	e := newUpdEnv(t, dir, "0.1.1", eng, nil)
	e.manifest = &selfupdate.Release{Version: "0.1.2", URL: "https://example.test/s.exe", SHA256: "ab"}
	e.installErr = errors.New("blocked")
	e.dlBlock = make(chan struct{})
	e.app.flowMu.Lock()
	e.app.carry, e.app.carryTo = []string{"1002"}, "0.1.1"
	e.app.flowMu.Unlock()
	if _, err := e.app.checkUpdate(e.app.base); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- e.app.InstallUpdate() }()
	waitUntil(t, "downloading", func() bool { return len(phases(e.ui)) > 0 })
	e.app.Disconnect()
	close(e.dlBlock)
	if err := <-done; err == nil {
		t.Fatal("installer error lost")
	}
	e.app.flowMu.Lock()
	kept := strings.Join(e.app.carry, ",")
	e.app.flowMu.Unlock()
	if kept != "1002" {
		t.Fatalf("carry %q", kept)
	}
	if rec, found, _ := e.store.LoadResume(); !found || strings.Join(rec.UIDs, ",") != "1002" || rec.InstallerRan {
		t.Fatalf("record %+v found=%v", rec, found)
	}
}

// openWith saves a resume record (and optionally drops the token) before
// the app opens the data folder.
func openWith(t *testing.T, dir string, rec vault.Resume, connected bool) {
	t.Helper()
	pre, err := vault.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer pre.Close()
	if err := pre.SaveResume(rec); err != nil {
		t.Fatal(err)
	}
	if !connected {
		set, _ := pre.LoadSettings()
		set.APIToken = ""
		if err := pre.SaveSettings(set); err != nil {
			t.Fatal(err)
		}
	}
}

// A record with no accounts (Update now with nothing running) whose install
// did not apply is deleted at load: the failed install is counted for this
// run only, not on every later launch.
func TestEmptyResumeRecordClearedAtLoad(t *testing.T) {
	dir := seedDir(t, acc("1001"))
	openWith(t, dir, vault.Resume{UIDs: []string{}, FromVersion: "0.1.2", ToVersion: "0.1.3", SavedAt: time.Now(), InstallerRan: true}, true)
	e := newUpdEnv(t, dir, "0.1.2", &fakeRunner{}, nil)
	e.app.loadResume(true)
	if _, found, _ := e.store.LoadResume(); found {
		t.Fatal("empty record kept")
	}
	e.app.flowMu.Lock()
	tries, carry := e.app.carryTries, len(e.app.carry)
	e.app.flowMu.Unlock()
	if tries != 1 || carry != 0 {
		t.Fatalf("tries %d carry %d", tries, carry)
	}
	again := newUpdEnv(t, dir, "0.1.2", &fakeRunner{}, nil)
	again.app.loadResume(true)
	again.app.flowMu.Lock()
	tries = again.app.carryTries
	again.app.flowMu.Unlock()
	if tries != 0 {
		t.Fatalf("next launch tries %d", tries)
	}
}

// Stop / Stop all while the saved accounts wait (offline) forgets them,
// on disk too.
func TestStopForgetsSavedAccounts(t *testing.T) {
	dir := seedDir(t, acc("1001"), acc("1002"))
	openWith(t, dir, vault.Resume{UIDs: []string{"1001", "1002"}, FromVersion: "0.1.1", ToVersion: "0.1.2", SavedAt: time.Now()}, false)
	eng := &fakeRunner{}
	e := newUpdEnv(t, dir, "0.1.2", eng, nil)
	e.app.startup(context.Background())
	e.app.StopAccounts([]string{"1001"})
	if rec, found, _ := e.store.LoadResume(); !found || strings.Join(rec.UIDs, ",") != "1002" {
		t.Fatalf("after Stop: %+v found=%v", rec, found)
	}
	e.app.StopAll()
	if _, found, _ := e.store.LoadResume(); found {
		t.Fatal("record kept after Stop all")
	}
	e.manifest = &selfupdate.Release{Version: "0.1.2", URL: "https://example.test/s.exe", SHA256: "ab"}
	if _, err := e.app.Connect("l4l_test_token_0123456789"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(60 * time.Millisecond)
	if got := eng.startedUIDs(); len(got) != 0 {
		t.Fatalf("stopped accounts started: %v", got)
	}
}

// Closing the tool: saved accounts no longer start (a late first check),
// they are written back for the next start.
func TestClosingDoesNotStartSavedAccounts(t *testing.T) {
	dir := seedDir(t, acc("1001"))
	openWith(t, dir, vault.Resume{UIDs: []string{"1001"}, FromVersion: "0.1.1", ToVersion: "0.1.2", SavedAt: time.Now()}, true)
	eng := &fakeRunner{}
	e := newUpdEnv(t, dir, "0.1.2", eng, nil)
	e.app.loadResume(true)
	e.app.shutdown(context.Background())
	e.app.resumeAccounts() // the first check answering during the exit
	if len(eng.startedUIDs()) != 0 {
		t.Fatal("started while closing")
	}
	if rec, found, _ := e.store.LoadResume(); !found || strings.Join(rec.UIDs, ",") != "1001" {
		t.Fatalf("record %+v found=%v", rec, found)
	}
}

// Update now fails (connected): accounts are started again without the ones
// stopped during the update and without the ones needing a fix; a failed
// install counted earlier is kept in the record.
func TestUpdateNowFailureRestartFiltersAndKeepsTries(t *testing.T) {
	dir := seedDir(t, acc("1001"), acc("1002"), vault.Account{UID: "1003", Login: fb.LoginToken, Secret: tok(3), Enabled: true, State: engine.TokenExpired})
	eng := &fakeRunner{waitCh: make(chan struct{})}
	eng.setSnap(engine.AccountStatus{UID: "1001", State: engine.Running})
	e := newUpdEnv(t, dir, "0.1.1", eng, nil)
	e.manifest = &selfupdate.Release{Version: "0.1.2", URL: "https://example.test/s.exe", SHA256: "ab"}
	e.installErr = errors.New("blocked")
	e.app.flowMu.Lock()
	e.app.carry, e.app.carryTries, e.app.carryTo = []string{"1002", "1003"}, 2, "0.1.2"
	e.app.flowMu.Unlock()
	if _, err := e.app.checkUpdate(e.app.base); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- e.app.InstallUpdate() }()
	waitUntil(t, "finishing", func() bool {
		for _, p := range phases(e.ui) {
			if p == phaseFinishing {
				return true
			}
		}
		return false
	})
	e.app.StopAccounts([]string{"1002"})
	close(eng.waitCh)
	if err := <-done; err == nil {
		t.Fatal("installer error lost")
	}
	if rec := e.savedAtInstall(); rec == nil || rec.Tries != 2 || strings.Join(rec.UIDs, ",") != "1001,1003" {
		t.Fatalf("record at install %+v", rec)
	}
	if got := strings.Join(eng.startedUIDs(), ","); got != "1001" {
		t.Fatalf("restarted %q", got)
	}
}

// updStates lists the updateState payloads sent (nulls left out).
func updStates(u *fakeUI) []UpdateState {
	var out []UpdateState
	for _, ev := range u.named(eventUpdateState) {
		if s, ok := ev.(UpdateState); ok {
			out = append(out, s)
		}
	}
	return out
}

// The updateState payload names the accounts that start again after the
// update: at startup the saved list (no account ran in this process), then
// sent again without an account the farmer stops. The download sends its
// bytes with the percent.
func TestUpdateStateRestartAndBytes(t *testing.T) {
	dir := seedDir(t, acc("1001"), acc("1002"), acc("1003"))
	pre, err := vault.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := pre.SaveResume(vault.Resume{UIDs: []string{"1001", "1003"}, FromVersion: "0.1.0", ToVersion: "0.1.1", SavedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	pre.Close()
	eng := &fakeRunner{holdIdle: true}
	e := newUpdEnv(t, dir, "0.1.1", eng, mandatoryManifest())
	fake := e.app.d.DownloadUpdate
	e.app.d.DownloadUpdate = func(ctx context.Context, rel *selfupdate.Release, progress func(int64, int64)) (string, error) {
		progress(0, 100) // the size is known before any byte: sent at once (the bar shows 0%)
		progress(0, 100)
		return fake(ctx, rel, progress)
	}
	e.app.startup(context.Background())
	waitUntil(t, "finishing", func() bool { return len(phases(e.ui)) > 0 })
	if st := lastState(t, e.ui); st.Phase != phaseFinishing || strings.Join(st.Restart, ",") != "1001,1003" {
		t.Fatalf("finishing state %+v", st)
	}
	if st := e.app.State().UpdateState; st == nil || strings.Join(st.Restart, ",") != "1001,1003" {
		t.Fatalf("State().UpdateState %+v", st)
	}
	n := len(e.ui.named(eventUpdateState))
	e.app.StopAccounts([]string{"1003"})
	if got := len(e.ui.named(eventUpdateState)); got != n+1 {
		t.Fatalf("Stop sent %d updateState events, want 1", got-n)
	}
	if st := lastState(t, e.ui); st.Phase != phaseFinishing || strings.Join(st.Restart, ",") != "1001" {
		t.Fatalf("after Stop %+v", st)
	}
	e.app.StopAccounts([]string{"1003"}) // no change: nothing sent
	if got := len(e.ui.named(eventUpdateState)); got != n+1 {
		t.Fatalf("unchanged Stop sent an event (%d)", got-n)
	}
	e.eng.closeIdle()
	waitUntil(t, "installer", func() bool { return e.installCount() == 1 })
	var bytes []string
	for _, s := range updStates(e.ui) {
		if s.Restart == nil {
			t.Fatalf("restart is null in %+v", s)
		}
		if s.Phase == phaseDownloading {
			bytes = append(bytes, fmt.Sprintf("%d/%d=%d%%", s.DoneBytes, s.TotalBytes, s.Percent))
		}
		if s.Phase != phaseFinishing && strings.Join(s.Restart, ",") != "1001" {
			t.Errorf("%s restart %v", s.Phase, s.Restart)
		}
	}
	if got := strings.Join(bytes, " "); got != "0/0=0% 0/100=0% 50/100=50% 100/100=100%" {
		t.Errorf("download bytes %s", got)
	}
}

// "Update now": while it downloads the accounts are not held (restart
// empty, not null); once they stop it lists the running ones.
func TestUpdateNowRestartList(t *testing.T) {
	dir := seedDir(t, acc("1001"), acc("1002"))
	eng := &fakeRunner{}
	eng.setSnap(engine.AccountStatus{UID: "1001", State: engine.Running, CurrentKind: "like"})
	e := newUpdEnv(t, dir, "0.1.1", eng, nil)
	e.manifest = &selfupdate.Release{Version: "0.1.2", URL: "https://example.test/s.exe", SHA256: "ab"}
	if _, err := e.app.CheckUpdate(); err != nil {
		t.Fatal(err)
	}
	if err := e.app.InstallUpdate(); err != nil {
		t.Fatal(err)
	}
	seen := map[string]string{}
	for _, s := range updStates(e.ui) {
		if s.Restart == nil {
			t.Fatalf("restart is null in %+v", s)
		}
		seen[s.Phase] = strings.Join(s.Restart, ",")
	}
	if seen[phaseDownloading] != "" || seen[phaseFinishing] != "1001" || seen[phaseInstalling] != "1001" {
		t.Fatalf("restart by phase %v", seen)
	}
}

// ---- final review fixes ----

// rollbackManifest lists this 0.1.1 tool again: nothing newer, nothing required.
func rollbackManifest() *selfupdate.Release {
	return &selfupdate.Release{Version: "0.1.1", URL: "https://example.test/s.exe", SHA256: "ab"}
}

// mandatory013 requires 0.1.3 (newer than the normal 0.1.2 release).
func mandatory013() *selfupdate.Release {
	return &selfupdate.Release{Version: "0.1.3", URL: "https://example.test/s3.exe", SHA256: "cd", MinVersion: "0.1.3",
		Generations: []selfupdate.Generation{{Name: "like4likes_3", From: "0.1.3"}}}
}

// lastIsNull: the last updateState event is null (no update under way).
func lastIsNull(u *fakeUI) bool {
	ev := u.named(eventUpdateState)
	if len(ev) == 0 {
		return false
	}
	_, ok := ev[len(ev)-1].(UpdateState)
	return !ok
}

// The owner withdraws the mandatory release while the automatic update
// waits to try the download again: the next check ends the update without
// an app restart (update mode off, strip gone, Run unlocked) and the
// accounts it held run again, without the one the farmer stopped.
func TestMandatoryWithdrawnDuringRetryRunsAgain(t *testing.T) {
	dir := seedDir(t, acc("1001"), acc("1002"), acc("1003"))
	eng := &fakeRunner{}
	eng.setSnap(
		engine.AccountStatus{UID: "1001", State: engine.Running},
		engine.AccountStatus{UID: "1002", State: engine.Waiting},
		engine.AccountStatus{UID: "1003", State: engine.Running},
	)
	e := newUpdEnv(t, dir, "0.1.1", eng, nil)
	e.manifest = mandatoryManifest()
	e.dlErrs = []error{errors.New("offline")}
	e.app.startup(context.Background())
	e.clk.waitFor(t, 2) // drain bound, then the 1-minute retry wait
	if st := lastState(t, e.ui); st.Phase != phaseRetrying {
		t.Fatalf("state %+v", st)
	}
	e.app.StopAccounts([]string{"1003"})
	e.mu.Lock()
	e.manifest = rollbackManifest()
	e.mu.Unlock()
	if _, err := e.app.CheckUpdate(); err != nil { // the 30-minute check, or a manual one
		t.Fatal(err)
	}
	waitUntil(t, "accounts run again", func() bool { return len(eng.startedUIDs()) > 0 })
	if got := strings.Join(eng.startedUIDs(), ","); got != "1001,1002" {
		t.Fatalf("started %q", got)
	}
	if eng.exitedCount() != 1 || eng.Updating() {
		t.Fatalf("update mode exits %d, updating %v", eng.exitedCount(), eng.Updating())
	}
	if !lastIsNull(e.ui) || e.app.State().UpdateState != nil {
		t.Fatal("update strip still shown")
	}
	if err := e.app.RunAll(); err != nil {
		t.Fatalf("RunAll after the withdrawal: %v", err)
	}
	if _, found, _ := e.store.LoadResume(); found {
		t.Error("resume record kept")
	}
	time.Sleep(30 * time.Millisecond)
	if e.installCount() != 0 || e.downloadCount() != 1 {
		t.Fatalf("installs %d downloads %d", e.installCount(), e.downloadCount())
	}
	// A new mandatory release later starts a new automatic update.
	e.mu.Lock()
	e.manifest = mandatoryManifest()
	e.mu.Unlock()
	if _, err := e.app.CheckUpdate(); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "installer", func() bool { return e.installCount() == 1 })
}

// A saved manifest says this tool is outdated, but there is no token: no
// update starts before Connect and its first check (the release may have
// been withdrawn), nothing runs meanwhile; the check finds the rollback, so
// the saved accounts start.
func TestSavedMandatoryWithoutTokenWaitsForConnect(t *testing.T) {
	dir := seedDir(t, acc("1001"), acc("1002"))
	openWith(t, dir, vault.Resume{UIDs: []string{"1001"}, FromVersion: "0.1.0", ToVersion: "0.1.1", SavedAt: time.Now(), InstallerRan: true}, false)
	eng := &fakeRunner{}
	e := newUpdEnv(t, dir, "0.1.1", eng, mandatoryManifest())
	e.manifest = rollbackManifest()
	e.app.startup(context.Background())
	time.Sleep(50 * time.Millisecond)
	if len(e.ui.named(eventUpdateState)) != 0 || eng.enteredCount() != 0 || e.downloadCount() != 0 {
		t.Fatalf("updating before Connect: phases %v entered %d", phases(e.ui), eng.enteredCount())
	}
	if err := e.app.RunAll(); !errors.Is(err, errUpdating) {
		t.Fatalf("RunAll before the first check: %v", err)
	}
	if _, err := e.app.Connect("l4l_test_token_0123456789"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "restart", func() bool { return len(eng.startedUIDs()) > 0 })
	if got := strings.Join(eng.startedUIDs(), ","); got != "1001" {
		t.Fatalf("started %q", got)
	}
	if eng.enteredCount() != 0 || len(e.ui.named(eventUpdateState)) != 0 || e.installCount() != 0 {
		t.Fatal("updated after a rollback")
	}
}

// "Update now" downloads 0.1.2; meanwhile like4likes refuses the tool
// (UPDATE_REQUIRED, 0.1.3 required) and the loops end. The automatic update
// takes over: it installs 0.1.3 and the accounts that were running start
// again after it, without one the farmer stopped meanwhile.
func TestUpdateNowHandsOverWhenUpdateModeStartsDuringDownload(t *testing.T) {
	dir := seedDir(t, acc("1001"), acc("1002"))
	eng := &fakeRunner{}
	eng.setSnap(
		engine.AccountStatus{UID: "1001", State: engine.Running},
		engine.AccountStatus{UID: "1002", State: engine.Waiting},
	)
	e := newUpdEnv(t, dir, "0.1.1", eng, nil)
	e.manifest = &selfupdate.Release{Version: "0.1.2", URL: "https://example.test/s.exe", SHA256: "ab"}
	e.dlBlock = make(chan struct{})
	if _, err := e.app.CheckUpdate(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- e.app.InstallUpdate() }()
	waitUntil(t, "downloading", func() bool { return len(phases(e.ui)) > 0 })
	e.app.setManifest(mandatory013()) // the engine's re-check
	eng.EnterUpdateMode()             // UPDATE_REQUIRED: both loops were alive
	eng.setSnap(                      // their loops ended
		engine.AccountStatus{UID: "1001", State: engine.Ready},
		engine.AccountStatus{UID: "1002", State: engine.Ready},
	)
	e.app.onEngineChange()
	e.app.StopAccounts([]string{"1002"}) // stopped by the farmer: not started again after the update
	close(e.dlBlock)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "installer", func() bool { return e.installCount() == 1 })
	e.mu.Lock()
	inst := e.installs[0]
	e.mu.Unlock()
	if !strings.HasPrefix(inst, "setup-0.1.3.exe") {
		t.Fatalf("installed %s", inst)
	}
	if rec := e.savedAtInstall(); rec == nil || strings.Join(rec.UIDs, ",") != "1001" || rec.ToVersion != "0.1.3" {
		t.Fatalf("record %+v", rec)
	}
}

// Same while "Update now" waits for the jobs in hand: the loops are already
// stopping, so update mode lists none; the automatic update takes the
// accounts "Update now" holds, without the one the farmer stopped.
func TestUpdateNowHandsOverWhenUpdateModeStartsWhileFinishing(t *testing.T) {
	dir := seedDir(t, acc("1001"), acc("1002"))
	eng := &fakeRunner{waitCh: make(chan struct{})}
	eng.setSnap(
		engine.AccountStatus{UID: "1001", State: engine.Running, CurrentKind: "like"},
		engine.AccountStatus{UID: "1002", State: engine.Waiting},
	)
	e := newUpdEnv(t, dir, "0.1.1", eng, nil)
	e.manifest = &selfupdate.Release{Version: "0.1.2", URL: "https://example.test/s.exe", SHA256: "ab"}
	if _, err := e.app.CheckUpdate(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- e.app.InstallUpdate() }()
	e.clk.waitFor(t, 1) // finishing: the drain wait began
	e.app.StopAccounts([]string{"1002"})
	eng.setSnap(engine.AccountStatus{UID: "1001", State: engine.Running, CurrentKind: "like"}) // stopping: not listed
	e.app.setManifest(mandatory013())
	eng.mu.Lock()
	eng.snap = nil // every loop is stopping: update mode lists none
	eng.mu.Unlock()
	eng.EnterUpdateMode()
	e.app.onEngineChange()
	close(eng.waitCh)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "installer", func() bool { return e.installCount() == 1 })
	e.mu.Lock()
	inst := e.installs[0]
	e.mu.Unlock()
	if !strings.HasPrefix(inst, "setup-0.1.3.exe") {
		t.Fatalf("installed %s", inst)
	}
	if rec := e.savedAtInstall(); rec == nil || strings.Join(rec.UIDs, ",") != "1001" || rec.ToVersion != "0.1.3" {
		t.Fatalf("record %+v", rec)
	}
}

// The farmer closes the tool while "Update now" waits for the jobs in hand:
// no installer (it would open the tool again), nothing starts during the
// exit, and the accounts it held start at the next start.
func TestClosingDuringUpdateNowFinishingDoesNotInstall(t *testing.T) {
	dir := seedDir(t, acc("1001"), acc("1002"))
	eng := &fakeRunner{waitCh: make(chan struct{})}
	eng.setSnap(engine.AccountStatus{UID: "1001", State: engine.Running, CurrentKind: "like"})
	e := newUpdEnv(t, dir, "0.1.1", eng, nil)
	e.manifest = &selfupdate.Release{Version: "0.1.2", URL: "https://example.test/s.exe", SHA256: "ab"}
	if _, err := e.app.CheckUpdate(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- e.app.InstallUpdate() }()
	e.clk.waitFor(t, 1)
	closed := make(chan struct{})
	go func() {
		e.app.shutdown(context.Background())
		close(closed)
	}()
	time.Sleep(20 * time.Millisecond)
	close(eng.waitCh) // the job in hand is reported, the loops end
	<-done
	<-closed
	time.Sleep(20 * time.Millisecond)
	if e.installCount() != 0 || e.ui.quitCount() != 0 {
		t.Fatalf("installs %d quits %d after the farmer closed the tool", e.installCount(), e.ui.quitCount())
	}
	if got := eng.startedUIDs(); len(got) != 0 {
		t.Fatalf("started during the exit: %v", got)
	}
	rec, found, _ := e.store.LoadResume()
	if !found || strings.Join(rec.UIDs, ",") != "1001" || rec.FromVersion != "0.1.1" || rec.InstallerRan {
		t.Fatalf("record %+v found=%v", rec, found)
	}
	// Next start: the check finds 0.1.2 (normal, not installed by itself);
	// the held account runs again.
	eng2 := &fakeRunner{}
	nw := newUpdEnv(t, dir, "0.1.1", eng2, nil)
	nw.manifest = &selfupdate.Release{Version: "0.1.2", URL: "https://example.test/s.exe", SHA256: "ab"}
	nw.app.startup(context.Background())
	waitUntil(t, "restart", func() bool { return len(eng2.startedUIDs()) > 0 })
	if got := strings.Join(eng2.startedUIDs(), ","); got != "1001" {
		t.Fatalf("restarted %q", got)
	}
}

// A record written by the previous version (the update applied) does not
// bring its failed tries along: a later automatic update downloads at once
// instead of showing "Couldn't download" first.
func TestTriesResetAfterUpdateApplied(t *testing.T) {
	dir := seedDir(t, acc("1001"))
	openWith(t, dir, vault.Resume{UIDs: []string{"1001"}, FromVersion: "0.1.1", ToVersion: "0.1.2", SavedAt: time.Now(), Tries: 2, InstallerRan: true}, true)
	e := newUpdEnv(t, dir, "0.1.2", &fakeRunner{}, nil)
	e.app.loadResume(true)
	e.app.flowMu.Lock()
	tries := e.app.carryTries
	e.app.flowMu.Unlock()
	if tries != 0 {
		t.Fatalf("tries %d", tries)
	}
	if rec, found, _ := e.store.LoadResume(); !found || rec.Tries != 0 {
		t.Fatalf("record %+v found=%v", rec, found)
	}
	e.manifest = mandatory013()
	if _, err := e.app.CheckUpdate(); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "installer", func() bool { return e.installCount() == 1 })
	for _, p := range phases(e.ui) {
		if p == phaseRetrying {
			t.Fatalf("phases %v", phases(e.ui))
		}
	}
	if rec := e.savedAtInstall(); rec == nil || rec.Tries != 0 || strings.Join(rec.UIDs, ",") != "1001" {
		t.Fatalf("record at install %+v", rec)
	}
}

// While "Update now" holds the accounts, an account edit (daily limit) and
// a re-check that fixes an account start nothing: no new jobs; the edited
// running account stays in the list that starts again after the update.
func TestEditsWhileUpdatingStartNothing(t *testing.T) {
	dir := seedDir(t, acc("1001"), vault.Account{UID: "1003", Login: fb.LoginToken, Secret: tok(3), Enabled: true, State: engine.TokenExpired})
	eng := &fakeRunner{waitCh: make(chan struct{})}
	eng.setSnap(engine.AccountStatus{UID: "1001", State: engine.Running, CurrentKind: "like"})
	e := newUpdEnv(t, dir, "0.1.1", eng, nil)
	w := &whoami{ids: map[string]fb.Identity{tok(3): {UID: "1003"}}}
	e.app.d.WhoAmI = w.fn
	e.manifest = &selfupdate.Release{Version: "0.1.2", URL: "https://example.test/s.exe", SHA256: "ab"}
	if _, err := e.app.CheckUpdate(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- e.app.InstallUpdate() }()
	e.clk.waitFor(t, 1)
	five := 5
	if err := e.app.SetAccountDailyCap([]string{"1001"}, &five); err != nil {
		t.Fatal(err)
	}
	e.app.recheck([]string{"1003"}, true)
	if got := eng.startedUIDs(); len(got) != 0 {
		t.Fatalf("started while updating: %v", got)
	}
	close(eng.waitCh)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if rec := e.savedAtInstall(); rec == nil || strings.Join(rec.UIDs, ",") != "1001" {
		t.Fatalf("record %+v", rec)
	}
}

// Startup deletes the installers of earlier updates; a recent one (another
// copy of the tool may be about to run it) and folders are left.
func TestStartupDeletesOldInstallers(t *testing.T) {
	dir := seedDir(t, acc("1001"))
	upd := t.TempDir()
	old := filepath.Join(upd, "Like4LikesTool-0.1.1-setup.exe")
	part := filepath.Join(upd, "Like4LikesTool-0.1.2-setup.exe.part")
	recent := filepath.Join(upd, "Like4LikesTool-0.1.3-setup.exe")
	sub := filepath.Join(upd, "keep")
	for _, p := range []string{old, part, recent} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-2 * time.Hour)
	for _, p := range []string{old, part, sub} {
		if err := os.Chtimes(p, past, past); err != nil {
			t.Fatal(err)
		}
	}
	e := newUpdEnv(t, dir, "0.1.1", &fakeRunner{}, nil)
	e.app.d.UpdateDir = upd
	e.app.startup(context.Background())
	for _, p := range []string{old, part} {
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s kept: %v", filepath.Base(p), err)
		}
	}
	for _, p := range []string{recent, sub} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s deleted: %v", filepath.Base(p), err)
		}
	}
}
