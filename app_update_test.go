package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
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
