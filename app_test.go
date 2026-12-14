package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"like4likes-tool/internal/engine"
	"like4likes-tool/internal/fb"
	"like4likes-tool/internal/feed"
	"like4likes-tool/internal/l4l"
	"like4likes-tool/internal/netx"
	"like4likes-tool/internal/selfupdate"
	"like4likes-tool/internal/vault"
)

// ---- fakes ----

type fakeRunner struct {
	mu       sync.Mutex
	snap     []engine.AccountStatus
	started  [][]string
	stopped  [][]string
	removed  [][]string
	stopAll  int
	listener func()
	block    string
	cleared  int
	// Update mode: holdIdle keeps UpdateIdle open (a job in hand) until
	// closeIdle; otherwise it closes as soon as update mode begins.
	updating bool
	holdIdle bool
	idle     chan struct{}
	idleDone bool
	atUpdate []string
	entered  int
	exited   int
	// waitCh, when set, keeps Wait blocked (a job in hand) until closed.
	waitCh    chan struct{}
	snapCalls int
}

func (r *fakeRunner) idleLocked() chan struct{} {
	if r.idle == nil {
		r.idle = make(chan struct{})
	}
	return r.idle
}

func (r *fakeRunner) EnterUpdateMode() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.entered++
	if r.updating {
		return
	}
	r.updating = true
	r.atUpdate = nil
	for _, s := range r.snap {
		if active(s) {
			r.atUpdate = append(r.atUpdate, s.UID)
		}
	}
	if !r.holdIdle && !r.idleDone {
		r.idleDone = true
		close(r.idleLocked())
	}
}

func (r *fakeRunner) ExitUpdateMode() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.updating {
		return
	}
	r.exited++
	r.updating = false
	r.atUpdate = nil
	r.idle = nil
	r.idleDone = false
}

func (r *fakeRunner) exitedCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.exited
}

// closeIdle ends the job in hand of a holdIdle runner.
func (r *fakeRunner) closeIdle() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.idleDone {
		r.idleDone = true
		close(r.idleLocked())
	}
}

func (r *fakeRunner) Updating() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.updating
}

func (r *fakeRunner) UpdateIdle() <-chan struct{} {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.idleLocked()
}

func (r *fakeRunner) RunningAtUpdate() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.atUpdate...)
}

func (r *fakeRunner) Start(uids ...string) {
	r.mu.Lock()
	r.started = append(r.started, append([]string(nil), uids...))
	r.mu.Unlock()
}

func (r *fakeRunner) Stop(uids ...string) {
	r.mu.Lock()
	r.stopped = append(r.stopped, append([]string(nil), uids...))
	r.mu.Unlock()
}

func (r *fakeRunner) StopAll() {
	r.mu.Lock()
	r.stopAll++
	r.mu.Unlock()
}

func (r *fakeRunner) Remove(uids ...string) {
	r.mu.Lock()
	r.removed = append(r.removed, uids)
	r.mu.Unlock()
}

func (r *fakeRunner) Snapshot() []engine.AccountStatus {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.snapCalls++
	return append([]engine.AccountStatus(nil), r.snap...)
}

func (r *fakeRunner) setSnap(s ...engine.AccountStatus) {
	r.mu.Lock()
	r.snap = s
	r.mu.Unlock()
}

func (r *fakeRunner) OnChange(f func()) { r.listener = f }

func (r *fakeRunner) GlobalBlock() (string, time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.block, time.Time{}
}

func (r *fakeRunner) Wait() {
	r.mu.Lock()
	ch := r.waitCh
	r.mu.Unlock()
	if ch != nil {
		<-ch
	}
}

func (r *fakeRunner) ClearBlock() {
	r.mu.Lock()
	r.block = ""
	r.cleared++
	r.mu.Unlock()
}

func (r *fakeRunner) startedUIDs() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, s := range r.started {
		out = append(out, s...)
	}
	return out
}

type fakeAPI struct {
	mu      sync.Mutex
	added   [][]string
	res     l4l.AddResult
	err     error
	me      l4l.Profile
	meErr   error
	meCalls int
}

func (f *fakeAPI) Me(context.Context) (l4l.Profile, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.meCalls++
	if f.meErr != nil {
		return l4l.Profile{}, f.meErr
	}
	return f.me, nil
}

func (f *fakeAPI) setMe(p l4l.Profile, err error) {
	f.mu.Lock()
	f.me, f.meErr = p, err
	f.mu.Unlock()
}

func (f *fakeAPI) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.meCalls
}

func (f *fakeAPI) FetchTasks(context.Context, string, []string, int) ([]l4l.Task, error) {
	return nil, &l4l.APIError{Code: l4l.CodeEmpty}
}

func (f *fakeAPI) ReportTask(context.Context, string, bool, bool) error { return nil }

func (f *fakeAPI) AddAccounts(_ context.Context, uids []string) (l4l.AddResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.added = append(f.added, append([]string(nil), uids...))
	return f.res, f.err
}

func (f *fakeAPI) sent() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, a := range f.added {
		out = append(out, a...)
	}
	return out
}

type emitted struct {
	name string
	data any
}

type fakeUI struct {
	mu     sync.Mutex
	events []emitted
	quits  int
	// OpenFile answer.
	pickPath string
	pickErr  error
	pickArgs []string
}

func (u *fakeUI) Emit(name string, data any) {
	u.mu.Lock()
	u.events = append(u.events, emitted{name, data})
	u.mu.Unlock()
}
func (u *fakeUI) Minimise()       {}
func (u *fakeUI) ToggleMaximise() {}
func (u *fakeUI) Quit() {
	u.mu.Lock()
	u.quits++
	u.mu.Unlock()
}

func (u *fakeUI) OpenFile(title, filterName, pattern string) (string, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.pickArgs = []string{title, filterName, pattern}
	return u.pickPath, u.pickErr
}

func (u *fakeUI) named(name string) []any {
	u.mu.Lock()
	defer u.mu.Unlock()
	var out []any
	for _, e := range u.events {
		if e.name == name {
			out = append(out, e.data)
		}
	}
	return out
}

// whoami answers by secret: an Identity, or an error.
type whoami struct {
	mu    sync.Mutex
	ids   map[string]fb.Identity
	errs  map[string]error
	calls []string // secret@proxy
	// cookies: secret -> the session cookie sent with its last check.
	cookies map[string]string
}

func (w *whoami) fn(_ context.Context, _ fb.LoginKind, secret, cookie, _ string, p netx.ProxySpec) (fb.Identity, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.calls = append(w.calls, secret+"@"+p.String())
	if w.cookies == nil {
		w.cookies = map[string]string{}
	}
	w.cookies[secret] = cookie
	if err, ok := w.errs[secret]; ok {
		return fb.Identity{}, err
	}
	if id, ok := w.ids[secret]; ok {
		return id, nil
	}
	return fb.Identity{}, errors.New("unknown")
}

type harness struct {
	app   *App
	store *vault.Store
	eng   *fakeRunner
	api   *fakeAPI
	ui    *fakeUI
	who   *whoami
	now   time.Time
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	dir := t.TempDir()
	store, err := vault.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close) // runs before TempDir removal (the log file is open)
	h := &harness{
		store: store,
		eng:   &fakeRunner{},
		api:   &fakeAPI{me: l4l.Profile{Username: "demo", Balance: 12.48, Currency: "USDCoin"}},
		ui:    &fakeUI{},
		who:   &whoami{ids: map[string]fb.Identity{}, errs: map[string]error{}},
		now:   time.Date(2026, 12, 13, 10, 0, 0, 0, time.Local),
	}
	set := vault.DefaultSettings()
	set.APIToken = "l4l_test_token_0123456789"
	if err := store.SaveSettings(set); err != nil {
		t.Fatal(err)
	}
	h.app = newApp(appDeps{
		Store:     store,
		NewAPI:    func(string) likeAPI { return h.api },
		NewRunner: func(engine.Deps) runner { return h.eng },
		WhoAmI:    h.who.fn,
		Now:       func() time.Time { return h.now },
		UI:        h.ui,
		// Never the real update server (Connect starts the update check).
		CheckUpdate: func(context.Context) (*selfupdate.Release, error) { return nil, nil },
		InstallDir:  func() (string, error) { return "C:\\app", nil },
	})
	t.Cleanup(func() {
		h.app.statusTh.stop()
		h.app.persistTh.stop()
		h.app.stopBase()
	})
	return h
}

func (h *harness) accounts(t *testing.T) map[string]vault.Account {
	t.Helper()
	accs, err := h.store.LoadAccounts()
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]vault.Account{}
	for _, a := range accs {
		out[a.UID] = a
	}
	return out
}

func (h *harness) save(t *testing.T, accs ...vault.Account) {
	t.Helper()
	h.app.acctMu.Lock()
	defer h.app.acctMu.Unlock()
	if err := h.app.saveLocked(accs); err != nil {
		t.Fatal(err)
	}
}

func tok(n int) string { return fmt.Sprintf("EAAAAUaZA8jQ4BO7xxxxxxxxxxxxxxxx%04dZDZD", n) }

// ---- tests ----

func TestMaskSecret(t *testing.T) {
	h := newHarness(t)
	token := tok(1)
	cookie := "c_user=100072318855102; xs=41%3Av9KcSecretPart; fr=0bXsecret"
	h.save(t,
		vault.Account{UID: "100089441207733", Name: "Jess", Login: fb.LoginToken, Secret: token, Proxy: "http://u1:p1secret@45.86.201.14:8000", Enabled: true},
		vault.Account{UID: "100072318855102", Name: "Dan", Login: fb.LoginCookie, Secret: cookie, Enabled: true},
	)
	h.eng.setSnap(engine.AccountStatus{UID: "100089441207733", State: engine.Running})

	st := h.app.State()
	if len(st.Accounts) != 2 {
		t.Fatalf("accounts = %d", len(st.Accounts))
	}
	if got := st.Accounts[0].Secret; got != vault.Mask(token) || got != "EAAAAU…" {
		t.Errorf("token shown as %q", got)
	}
	if got := st.Accounts[1].Secret; got != vault.Mask(cookie) {
		t.Errorf("cookie shown as %q", got)
	}
	if st.Accounts[0].ProxyLabel != "45.86.201.14" || !st.Accounts[0].HasProxy {
		t.Errorf("proxy label %q", st.Accounts[0].ProxyLabel)
	}

	h.app.emitStatus()
	statusEv := h.ui.named(eventStatus)
	for _, payload := range []any{st, statusEv} {
		b, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		s := string(b)
		for _, secret := range []string{token, cookie, "v9KcSecretPart", "p1secret", "l4l_test_token_0123456789"} {
			if strings.Contains(s, secret) {
				t.Errorf("payload leaks %q", secret)
			}
		}
	}
	if !strings.HasPrefix(st.Settings.APIToken, "l4l_te") || !strings.HasSuffix(st.Settings.APIToken, "6789") {
		t.Errorf("api token shown as %q", st.Settings.APIToken)
	}
}

func TestAddImportedRoundRobinProxies(t *testing.T) {
	h := newHarness(t)
	for i := 1; i <= 4; i++ {
		h.who.ids[tok(i)] = fb.Identity{UID: fmt.Sprintf("10009000000000%d", i), Name: fmt.Sprintf("User %d", i)}
	}
	text := strings.Join([]string{
		tok(1),
		tok(2) + "|23.94.55.120:6012",
		tok(3),
		tok(4),
	}, "\n")
	list := "1.1.1.1:8000\n\n2.2.2.2:8000:u:p\n"
	sum, err := h.app.AddImported(text, "auto", nil, proxyModeList, list)
	if err != nil {
		t.Fatal(err)
	}
	if sum.Added != 4 || sum.Sent != 4 {
		t.Fatalf("summary %+v", sum)
	}
	accs := h.accounts(t)
	want := map[string]string{
		"100090000000001": "http://1.1.1.1:8000",
		"100090000000002": "http://23.94.55.120:6012", // own proxy kept
		"100090000000003": "http://u:p@2.2.2.2:8000",
		"100090000000004": "http://1.1.1.1:8000",
	}
	for uid, p := range want {
		acc, ok := accs[uid]
		if !ok {
			t.Fatalf("account %s missing", uid)
		}
		if acc.Proxy != p {
			t.Errorf("%s proxy = %q, want %q", uid, acc.Proxy, p)
		}
		if acc.UA == "" || !acc.Enabled || acc.State != engine.PendingReview {
			t.Errorf("%s = %+v", uid, acc)
		}
	}
	// WhoAmI went through the proxy each account will use.
	for _, c := range h.who.calls {
		if strings.HasPrefix(c, tok(3)+"@") && c != tok(3)+"@http://u:p@2.2.2.2:8000" {
			t.Errorf("lookup used %q", c)
		}
	}
	if got := h.api.sent(); len(got) != 4 {
		t.Errorf("sent %v", got)
	}
}

func TestAddImportedProxyModes(t *testing.T) {
	cases := []struct {
		mode, fallback string
		want           []string // proxies of lines 1 (own proxy), 2, 3
	}{
		{proxyModeNone, proxyFallbackDirect, []string{"", "", ""}},
		{proxyModeLine, proxyFallbackDirect, []string{"http://9.9.9.9:9000", "", ""}},
		{proxyModeLine, proxyFallbackList, []string{"http://9.9.9.9:9000", "http://1.1.1.1:8000", "http://1.1.1.1:8000"}},
	}
	for _, c := range cases {
		t.Run(c.mode+"-"+c.fallback, func(t *testing.T) {
			h := newHarness(t)
			set := h.app.currentSettings()
			set.ProxyFallback = c.fallback
			if err := h.app.SaveSettings(set); err != nil {
				t.Fatal(err)
			}
			for i := 1; i <= 3; i++ {
				h.who.ids[tok(i)] = fb.Identity{UID: fmt.Sprintf("10009000000000%d", i)}
			}
			text := tok(1) + "|9.9.9.9:9000\n" + tok(2) + "\n" + tok(3)
			if _, err := h.app.AddImported(text, "auto", nil, c.mode, "1.1.1.1:8000"); err != nil {
				t.Fatal(err)
			}
			accs := h.accounts(t)
			for i, p := range c.want {
				uid := fmt.Sprintf("10009000000000%d", i+1)
				if accs[uid].Proxy != p {
					t.Errorf("line %d proxy = %q, want %q", i+1, accs[uid].Proxy, p)
				}
			}
		})
	}
}

func TestAddImportedUnknownUIDNotSent(t *testing.T) {
	h := newHarness(t)
	h.who.ids[tok(1)] = fb.Identity{UID: "100090000000001", Name: "Known"}
	h.who.errs[tok(2)] = &net.OpError{Op: "dial", Err: errors.New("refused")}
	h.who.errs[tok(3)] = fmt.Errorf("%w (190)", fb.ErrLoginDead)
	h.api.res = l4l.AddResult{Invalid: []string{"100090000000001"}}
	// line 3 starts with digits, but a digit field is only a guess: with a
	// dead login the id stays unknown and nothing is sent for it.
	text := tok(1) + "\n" + tok(2) + "\n100090000000003|" + tok(3)
	sum, err := h.app.AddImported(text, "auto", nil, proxyModeLine, "")
	if err != nil {
		t.Fatal(err)
	}
	if sum.Added != 3 {
		t.Fatalf("added %d: %+v", sum.Added, sum.Lines)
	}
	sent := h.api.sent()
	if strings.Join(sent, ",") != "100090000000001" {
		t.Errorf("sent %v", sent)
	}
	accs := h.accounts(t)
	if accs["100090000000001"].State != engine.NotAccepted {
		t.Errorf("invalid uid state %q", accs["100090000000001"].State)
	}
	if _, ok := accs["100090000000003"]; ok {
		t.Errorf("guessed id saved as the account id")
	}
	if ph3 := accs[placeholderUID(tok(3))]; ph3.State != engine.TokenExpired {
		t.Errorf("dead login state %q", ph3.State)
	}
	ph := placeholderUID(tok(2))
	acc, ok := accs[ph]
	if !ok || acc.State != engine.ProxyFailed {
		t.Fatalf("placeholder account %+v (%v)", acc, ok)
	}
	if !strings.Contains(sum.Lines[1].Err, "not sent") || sum.Lines[1].Result != resultAdded || sum.Lines[1].Note == "" {
		t.Errorf("line 2 = %+v", sum.Lines[1])
	}
	if sum.Lines[0].Err != "" || !strings.Contains(sum.Lines[2].Err, "not sent") || sum.Skipped != 0 {
		t.Errorf("summary %+v", sum)
	}
	// The placeholder never runs, neither by Run all nor by Start.
	h.app.StartAccounts([]string{ph, "100090000000003", "100090000000001"})
	h.app.RunAll()
	for _, uid := range h.eng.startedUIDs() {
		if uid == ph || uid == "100090000000003" || uid == "100090000000001" {
			t.Errorf("RunAll started %s", uid)
		}
	}
	// Fixing the proxy reads the real id, sends it and starts the account.
	h.who.mu.Lock()
	delete(h.who.errs, tok(2))
	h.who.ids[tok(2)] = fb.Identity{UID: "100090000000002", Name: "Found"}
	h.who.mu.Unlock()
	h.api.res = l4l.AddResult{Added: 1}
	if err := h.app.SetProxy([]string{ph}, "same", "5.5.5.5:5555"); err != nil {
		t.Fatal(err)
	}
	accs = h.accounts(t)
	got, ok := accs["100090000000002"]
	if !ok || got.Name != "Found" || got.Proxy != "http://5.5.5.5:5555" || got.State != engine.PendingReview {
		t.Fatalf("resolved account %+v (%v)", got, ok)
	}
	if _, still := accs[ph]; still {
		t.Error("placeholder kept")
	}
	if s := h.eng.startedUIDs(); len(s) == 0 || s[len(s)-1] != "100090000000002" {
		t.Errorf("started %v", s)
	}
}

func TestPreviewMarksAlreadyAdded(t *testing.T) {
	h := newHarness(t)
	h.save(t,
		vault.Account{UID: "100090015566241", Name: "Hannah", Login: fb.LoginToken, Secret: tok(9), Enabled: true},
		vault.Account{UID: "100090015566242", Name: "Other", Login: fb.LoginToken, Secret: tok(8), Enabled: true},
	)
	h.who.ids[tok(1)] = fb.Identity{UID: "100090015566241", Name: "Hannah again"} // same account, new token
	h.who.ids[tok(2)] = fb.Identity{UID: "100091223344556", Name: "Ethan Brooks"}
	text := strings.Join([]string{
		tok(1),
		tok(2) + "," + "23.94.55.120:6012",
		tok(8), // same secret as a saved account
		"c_user=61550; xs=",
	}, "\n")
	lines := h.app.PreviewImport(text, "auto", nil, proxyModeLine, "")
	if len(lines) != 4 {
		t.Fatalf("lines %+v", lines)
	}
	if lines[0].Result != resultAlready || lines[0].UID != "100090015566241" {
		t.Errorf("line 1 = %+v", lines[0])
	}
	if lines[1].Result != resultReady || lines[1].Name != "Ethan Brooks" || lines[1].ProxyLabel != "23.94.55.120" || lines[1].Login != "token" {
		t.Errorf("line 2 = %+v", lines[1])
	}
	if lines[2].Result != resultAlready {
		t.Errorf("line 3 = %+v", lines[2])
	}
	if lines[3].Err == "" || lines[3].Result != "" {
		t.Errorf("line 4 = %+v", lines[3])
	}
	// An id that cannot be read: added with a problem state, marked as not sent.
	h.who.errs[tok(5)] = &net.OpError{Op: "dial", Err: errors.New("refused")}
	pl := h.app.PreviewImport(tok(5), "auto", nil, proxyModeLine, "")
	if len(pl) != 1 || pl[0].Result != engine.ProxyFailed || pl[0].Err == "" || pl[0].Note == "" || pl[0].UID != "" {
		t.Errorf("unknown id line = %+v", pl)
	}
	// The secret match needs no Facebook call; a second preview is cached.
	n := len(h.who.calls)
	h.app.PreviewImport(text, "auto", nil, proxyModeLine, "")
	if len(h.who.calls) != n || n != 3 {
		t.Errorf("lookups %d then %d", n, len(h.who.calls))
	}
}

func TestStickyStatesPersistAndBlockRunAll(t *testing.T) {
	h := newHarness(t)
	h.save(t,
		vault.Account{UID: "1001", Name: "A", Login: fb.LoginToken, Secret: tok(1), Enabled: true},
		vault.Account{UID: "1002", Name: "B", Login: fb.LoginToken, Secret: tok(2), Enabled: true},
		vault.Account{UID: "1003", Name: "C", Login: fb.LoginToken, Secret: tok(3), Enabled: true, State: engine.PendingReview},
	)
	h.eng.setSnap(
		engine.AccountStatus{UID: "1001", State: engine.ProxyFailed, Note: "Proxy or network failed 3 times in a row"},
		engine.AccountStatus{UID: "1002", State: engine.TokenExpired, Note: "Update the login to continue"},
		engine.AccountStatus{UID: "1003", State: engine.Running, CurrentKind: "follow"},
	)
	h.app.onEngineChange()
	// Before the write the rows already show the problem.
	views, _, _ := h.app.views()
	if views[0].State != engine.ProxyFailed || views[1].State != engine.TokenExpired {
		t.Errorf("views %+v", views)
	}
	h.app.flushStates()
	accs := h.accounts(t)
	if a := accs["1001"]; a.State != engine.ProxyFailed || a.StateNote == "" || !a.CheckedAt.Equal(h.now) {
		t.Errorf("1001 saved %+v", a)
	}
	if a := accs["1002"]; a.State != engine.TokenExpired {
		t.Errorf("1002 saved %+v", a)
	}
	if a := accs["1003"]; a.State != "" {
		t.Errorf("1003 should be cleared after getting a job: %+v", a)
	}

	// A restart (new app over the same store) still shows the states.
	h2 := newApp(appDeps{Store: h.store, NewAPI: func(string) likeAPI { return h.api },
		NewRunner: func(engine.Deps) runner { return &fakeRunner{} }, WhoAmI: h.who.fn, UI: &fakeUI{}})
	defer h2.stopBase()
	st := h2.State()
	if st.Accounts[0].State != engine.ProxyFailed || st.Accounts[1].State != engine.TokenExpired || st.Accounts[2].State != engine.Ready {
		t.Errorf("after restart %+v", st.Accounts)
	}

	// The loops ended (status back to the stopped view): RunAll skips them.
	h.eng.setSnap(
		engine.AccountStatus{UID: "1001", State: engine.ProxyFailed, Note: "Proxy or network failed 3 times in a row"},
		engine.AccountStatus{UID: "1002", State: engine.TokenExpired, Note: "Update the login to continue"},
	)
	h.app.RunAll()
	if got := strings.Join(h.eng.startedUIDs(), ","); got != "1003" {
		t.Errorf("RunAll started %q", got)
	}

	// Fixing the proxy clears the state and starts the account.
	if err := h.app.SetProxy([]string{"1001"}, "same", "7.7.7.7:7777"); err != nil {
		t.Fatal(err)
	}
	if a := h.accounts(t)["1001"]; a.State != "" || a.Proxy != "http://7.7.7.7:7777" {
		t.Errorf("after SetProxy %+v", a)
	}
	if s := h.eng.startedUIDs(); s[len(s)-1] != "1001" {
		t.Errorf("started %v", s)
	}
	// The stale engine status (loop not yet restarted in this fake) must
	// not write the old state back.
	h.app.onEngineChange()
	h.app.flushStates()
	if a := h.accounts(t)["1001"]; a.State != "" {
		t.Errorf("stale status written back: %+v", a)
	}

	// Updating the token clears the expired state and starts the account.
	h.who.ids[tok(7)] = fb.Identity{UID: "1002", Name: "B2"}
	if err := h.app.UpdateSecret("1002", " "+tok(7)+"\r\n"); err != nil {
		t.Fatal(err)
	}
	a := h.accounts(t)["1002"]
	if a.State != "" || a.Secret != tok(7) || a.Name != "B2" {
		t.Errorf("after UpdateSecret %+v", a)
	}
	if s := h.eng.startedUIDs(); s[len(s)-1] != "1002" {
		t.Errorf("started %v", s)
	}
	// A login of another account is refused.
	h.who.ids[tok(6)] = fb.Identity{UID: "9999"}
	if err := h.app.UpdateSecret("1002", tok(6)); err == nil {
		t.Error("UpdateSecret accepted another account's token")
	}
}

func TestEditsRestartRunningAccounts(t *testing.T) {
	h := newHarness(t)
	h.save(t,
		vault.Account{UID: "1001", Login: fb.LoginToken, Secret: tok(1), Enabled: true},
		vault.Account{UID: "1002", Login: fb.LoginToken, Secret: tok(2), Enabled: true},
	)
	h.eng.setSnap(engine.AccountStatus{UID: "1001", State: engine.Waiting})
	if err := h.app.SetAccountKinds([]string{"1001", "1002"}, []string{"follow", "like", "follow"}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(h.eng.startedUIDs(), ","); got != "1001" {
		t.Errorf("restarted %q", got)
	}
	if len(h.eng.stopped) != 1 || h.eng.stopped[0][0] != "1001" {
		t.Errorf("stopped %v", h.eng.stopped)
	}
	if k := h.accounts(t)["1002"].Kinds; strings.Join(k, ",") != "follow,like" {
		t.Errorf("kinds %v", k)
	}
	if err := h.app.SetAccountKinds([]string{"1001"}, []string{"bogus"}); err == nil {
		t.Error("unknown kind accepted")
	}
}

func TestQuitAsksWhileRunning(t *testing.T) {
	h := newHarness(t)
	if h.app.beforeClose(context.Background()) {
		t.Error("closing prevented while idle")
	}
	h.eng.setSnap(engine.AccountStatus{UID: "1", State: engine.Ready, Note: queuedNote})
	if !h.app.beforeClose(context.Background()) {
		t.Error("closing allowed while running")
	}
	if len(h.ui.named(eventConfirmQuit)) != 1 {
		t.Error("no confirm-quit event")
	}
	h.app.QuitNow()
	if h.app.beforeClose(context.Background()) {
		t.Error("QuitNow still prevented")
	}
	if h.ui.quits != 1 {
		t.Errorf("quits %d", h.ui.quits)
	}
}

func TestEventsAndConnect(t *testing.T) {
	h := newHarness(t)
	appSink{h.app}.Emit(feed.Event{UID: "1", Type: feed.TypeDone, Amount: 0.0128})
	ev := h.ui.named(eventFeed)
	if len(ev) != 1 || ev[0].(feed.Event).At.IsZero() {
		t.Fatalf("feed events %v", ev)
	}
	if st := h.app.State(); len(st.Feed) != 1 || !st.Connected {
		t.Errorf("state %+v", st)
	}
	// Status events are throttled and trailing: many kicks, few events, the
	// last one sent.
	for i := 0; i < 50; i++ {
		h.app.statusTh.kick()
	}
	// emitStatus sends status first, then global: wait for both.
	deadline := time.Now().Add(2 * time.Second)
	for (len(h.ui.named(eventStatus)) == 0 || len(h.ui.named(eventGlobal)) == 0) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if n := len(h.ui.named(eventStatus)); n < 1 || n > 2 {
		t.Errorf("status events %d", n)
	}
	if len(h.ui.named(eventGlobal)) == 0 {
		t.Error("no global event")
	}

	h.app.Disconnect()
	if st := h.app.State(); st.Connected || st.Settings.APIToken != "" {
		t.Errorf("after Disconnect %+v", st)
	}
	h.app.RunAll()
	if len(h.eng.startedUIDs()) != 0 {
		t.Error("RunAll ran while disconnected")
	}
	p, err := h.app.Connect("  l4l_new_token_abcdef  ")
	if err != nil || p.Username != "demo" {
		t.Fatalf("Connect = %+v, %v", p, err)
	}
	if s, _ := h.store.LoadSettings(); s.APIToken != "l4l_new_token_abcdef" {
		t.Errorf("token saved %q", s.APIToken)
	}
	// SaveSettings keeps the token and clamps values.
	if err := h.app.SaveSettings(vault.Settings{Parallel: 99, DelayMinSec: 9, DelayMaxSec: 3, Kinds: []string{"follow"}}); err != nil {
		t.Fatal(err)
	}
	s := h.app.currentSettings()
	if s.APIToken != "l4l_new_token_abcdef" || s.Parallel != 50 || s.DelayMaxSec != 9 || s.ProxyFallback != proxyFallbackDirect {
		t.Errorf("settings %+v", s)
	}
}

func TestLookupCacheSharesAndExpires(t *testing.T) {
	var now atomic.Int64
	now.Store(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).UnixNano())
	c := newLookupCache(func() time.Time { return time.Unix(0, now.Load()) })
	var calls atomic.Int32
	fn := func() (fb.Identity, error) {
		calls.Add(1)
		time.Sleep(20 * time.Millisecond)
		return fb.Identity{UID: "1"}, nil
	}
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if id, _ := c.get("k", fn); id.UID != "1" {
				t.Error("wrong id")
			}
		}()
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Errorf("calls %d", calls.Load())
	}
	now.Add(int64(lookupKeep + time.Second))
	c.get("k", fn)
	if calls.Load() != 2 {
		t.Errorf("expired entry reused: calls %d", calls.Load())
	}
}

func TestAddImportedJoinsWhileRunning(t *testing.T) {
	h := newHarness(t)
	h.save(t, vault.Account{UID: "1001", Login: fb.LoginToken, Secret: tok(9), Enabled: true})
	h.eng.setSnap(engine.AccountStatus{UID: "1001", State: engine.Running})
	h.who.ids[tok(1)] = fb.Identity{UID: "100090000000001"}
	h.who.errs[tok(2)] = fmt.Errorf("%w (190)", fb.ErrLoginDead)
	text := tok(1) + "\n100090000000002|" + tok(2)
	if _, err := h.app.AddImported(text, "auto", nil, proxyModeLine, ""); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(h.eng.startedUIDs(), ","); got != "100090000000001" {
		t.Errorf("started %q", got)
	}
}

func TestInstallUpdateStopsAccountsBeforeInstaller(t *testing.T) {
	h := newHarness(t)
	var order []string
	h.app.d.CheckUpdate = func(context.Context) (*selfupdate.Release, error) {
		return &selfupdate.Release{Version: "0.2.0"}, nil
	}
	h.app.d.DownloadUpdate = func(context.Context, *selfupdate.Release, func(int64, int64)) (string, error) {
		order = append(order, fmt.Sprintf("download(stopAll=%d)", h.eng.stopAll))
		return "setup.exe", nil
	}
	h.app.d.InstallDir = func() (string, error) { return `C:\Users\Jo Doe\Like4LikesTool`, nil }
	h.app.d.RunInstaller = func(path, dir string) error {
		order = append(order, fmt.Sprintf("install(stopAll=%d,%s)", h.eng.stopAll, dir))
		return nil
	}
	if err := h.app.InstallUpdate(); err == nil {
		t.Error("install without a checked release")
	}
	if rel, err := h.app.CheckUpdate(); err != nil || rel.Version != "0.2.0" {
		t.Fatal(rel, err)
	}
	if err := h.app.InstallUpdate(); err != nil {
		t.Fatal(err)
	}
	if strings.Join(order, " ") != `download(stopAll=0) install(stopAll=1,C:\Users\Jo Doe\Like4LikesTool)` || h.ui.quits != 1 || !h.app.quitting.Load() {
		t.Errorf("order %v quits %d", order, h.ui.quits)
	}
}

func TestEmptyProxyListNeverFallsBackToDirect(t *testing.T) {
	h := newHarness(t)
	h.who.ids[tok(1)] = fb.Identity{UID: "100090000000001"}
	h.who.ids[tok(2)] = fb.Identity{UID: "100090000000002"}
	text := tok(1) + "\n" + tok(2) + "|9.9.9.9:9000"
	lines := h.app.PreviewImport(text, "auto", nil, proxyModeList, "# none yet\n\n")
	if lines[0].Err != errEmptyList || lines[0].Result != "" {
		t.Errorf("line 1 = %+v", lines[0])
	}
	if lines[1].Err != "" || lines[1].Result != resultReady {
		t.Errorf("line 2 (own proxy) = %+v", lines[1])
	}
	if _, err := h.app.AddImported(text, "auto", nil, proxyModeList, ""); err == nil || err.Error() != errEmptyList {
		t.Errorf("AddImported err = %v", err)
	}
	// Same with "line" mode and the list fallback.
	set := h.app.currentSettings()
	set.ProxyFallback = proxyFallbackList
	if err := h.app.SaveSettings(set); err != nil {
		t.Fatal(err)
	}
	if _, err := h.app.AddImported(text, "auto", nil, proxyModeLine, ""); err == nil {
		t.Error("line mode with list fallback added accounts without a proxy")
	}
	if n := len(h.accounts(t)); n != 0 {
		t.Errorf("%d accounts saved", n)
	}
}

func TestAccountViewKindsNeverNull(t *testing.T) {
	h := newHarness(t)
	h.save(t, vault.Account{UID: "1001", Login: fb.LoginToken, Secret: tok(1), Enabled: true})
	b, err := json.Marshal(h.app.State().Accounts)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"kinds":[]`) {
		t.Errorf("kinds not an empty list: %s", b)
	}
}

func TestInstallerFailureRestartsAccounts(t *testing.T) {
	h := newHarness(t)
	h.save(t, vault.Account{UID: "1001", Login: fb.LoginToken, Secret: tok(1), Enabled: true})
	h.eng.setSnap(engine.AccountStatus{UID: "1001", State: engine.Waiting})
	h.app.d.CheckUpdate = func(context.Context) (*selfupdate.Release, error) {
		return &selfupdate.Release{Version: "0.2.0"}, nil
	}
	h.app.d.DownloadUpdate = func(context.Context, *selfupdate.Release, func(int64, int64)) (string, error) {
		return "setup.exe", nil
	}
	h.app.d.RunInstaller = func(string, string) error { return errors.New("blocked") }
	if _, err := h.app.CheckUpdate(); err != nil {
		t.Fatal(err)
	}
	if err := h.app.InstallUpdate(); err == nil {
		t.Fatal("installer error lost")
	}
	if h.eng.stopAll != 1 || strings.Join(h.eng.startedUIDs(), ",") != "1001" {
		t.Errorf("stopAll %d started %v", h.eng.stopAll, h.eng.startedUIDs())
	}
	if h.ui.quits != 0 || h.app.quitting.Load() {
		t.Error("quit after a failed install")
	}
}

func TestConnectFailureKeepsOldToken(t *testing.T) {
	h := newHarness(t)
	h.api.setMe(l4l.Profile{}, &l4l.APIError{Code: l4l.CodeDenied, HTTP: 403})
	_, err := h.app.Connect("l4l_bad_token_000000")
	if err == nil || !strings.Contains(err.Error(), "did not accept") {
		t.Errorf("Connect err = %v", err)
	}
	if s, _ := h.store.LoadSettings(); s.APIToken != "l4l_test_token_0123456789" {
		t.Errorf("saved token %q", s.APIToken)
	}
	if st := h.app.State(); !st.Connected || h.app.currentSettings().APIToken != "l4l_test_token_0123456789" {
		t.Error("old connection lost")
	}
}

func TestDeniedShowsInGlobal(t *testing.T) {
	h := newHarness(t)
	h.app.emitStatus()
	h.eng.mu.Lock()
	h.eng.block = l4l.CodeDenied
	h.eng.mu.Unlock()
	h.app.emitStatus()
	g := h.ui.named(eventGlobal)
	if len(g) != 2 || g[0].(GlobalView).GlobalBlock != "" || g[1].(GlobalView).GlobalBlock != l4l.CodeDenied {
		t.Errorf("global events %+v", g)
	}
	if h.app.State().GlobalBlock != l4l.CodeDenied {
		t.Error("State misses the block")
	}
}

// waitCalls waits until Me was called more than n times.
func waitCalls(t *testing.T, api *fakeAPI, n int) int {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for api.calls() <= n {
		if time.Now().After(deadline) {
			t.Fatalf("Me not called again (calls %d)", api.calls())
		}
		time.Sleep(5 * time.Millisecond)
	}
	return api.calls()
}

// assertQuiet checks that Me is not called any more.
func assertQuiet(t *testing.T, api *fakeAPI) {
	t.Helper()
	time.Sleep(30 * time.Millisecond) // let a tick in flight finish
	n := api.calls()
	time.Sleep(100 * time.Millisecond)
	if api.calls() != n {
		t.Errorf("profile refresh still running: %d -> %d calls", n, api.calls())
	}
}

func TestProfileRefreshStopsOnDisconnect(t *testing.T) {
	h := newHarness(t)
	h.app.profileEvery = 5 * time.Millisecond
	if _, err := h.app.Connect("l4l_new_token_abcdef"); err != nil {
		t.Fatal(err)
	}
	waitCalls(t, h.api, waitCalls(t, h.api, 1))
	h.app.Disconnect()
	assertQuiet(t, h.api)
}

func TestProfileRefreshStopsOnShutdown(t *testing.T) {
	h := newHarness(t)
	h.app.profileEvery = 5 * time.Millisecond
	h.app.startup(context.Background()) // saved token: refresh starts
	waitCalls(t, h.api, waitCalls(t, h.api, 0))
	h.app.shutdown(context.Background())
	assertQuiet(t, h.api)
}
