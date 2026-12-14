package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"like4likes-tool/internal/engine"
	"like4likes-tool/internal/fb"
	"like4likes-tool/internal/feed"
	"like4likes-tool/internal/l4l"
	"like4likes-tool/internal/netx"
	"like4likes-tool/internal/selfupdate"
	"like4likes-tool/internal/vault"
)

// version is the app version. Release builds set it with -ldflags "-X main.version=<x.y.z>"; local builds report "dev".
var version = "dev"

// Event names sent to the frontend.
const (
	eventFeed        = "feed"
	eventStatus      = "status"
	eventGlobal      = "global"
	eventConfirmQuit = "confirm-quit"
	// eventUpdate carries the newer release (null when there is none).
	eventUpdate = "update"
)

// Timing of the app layer.
const (
	statusEvery  = 250 * time.Millisecond // at most 4 status events a second
	persistEvery = 2 * time.Second        // at most one state write every 2 s
	profileEvery = 60 * time.Second
	apiTimeout   = 20 * time.Second
	// shutdownWait covers a job in hand: up to 20 s to finish on Facebook,
	// then up to 20 s to report it, plus a margin.
	shutdownWait    = 45 * time.Second
	lookupTimeout   = 10 * time.Second
	lookupParallel  = 8
	installTimeout  = 10 * time.Minute
	checkUpdateTime = 30 * time.Second
	updateEvery     = 30 * time.Minute
)

// likeAPI is the part of the like4likes client the app and engine use.
type likeAPI interface {
	engine.TaskAPI
	Me(ctx context.Context) (l4l.Profile, error)
}

// runner is the part of engine.Runner the app uses.
type runner interface {
	Start(uids ...string)
	Stop(uids ...string)
	StopAll()
	Remove(uids ...string)
	Snapshot() []engine.AccountStatus
	OnChange(func())
	GlobalBlock() (string, time.Time)
	// ClearBlock forgets a DENIED / ACCOUNT_LOCKED stop (a new token).
	ClearBlock()
	Wait()
	// Update mode: no account fetches again; jobs in hand finish and are
	// reported, then UpdateIdle closes. RunningAtUpdate lists the accounts
	// whose loops were alive when it began.
	EnterUpdateMode()
	// ExitUpdateMode ends update mode without an update (the release was
	// withdrawn): accounts fetch again once started.
	ExitUpdateMode()
	Updating() bool
	UpdateIdle() <-chan struct{}
	RunningAtUpdate() []string
}

// ui is the window and event side of the Wails runtime, behind an interface
// so tests run without a Wails app.
type ui interface {
	Emit(name string, data any)
	Minimise()
	ToggleMaximise()
	Quit()
	// OpenFile shows the system file picker; "" when the user cancels.
	OpenFile(title, filterName, pattern string) (string, error)
}

// wailsUI forwards to the Wails runtime of a started app.
type wailsUI struct{ ctx context.Context }

func (w wailsUI) Emit(name string, data any) { runtime.EventsEmit(w.ctx, name, data) }
func (w wailsUI) Minimise()                  { runtime.WindowMinimise(w.ctx) }
func (w wailsUI) ToggleMaximise()            { runtime.WindowToggleMaximise(w.ctx) }
func (w wailsUI) Quit()                      { runtime.Quit(w.ctx) }
func (w wailsUI) OpenFile(title, filterName, pattern string) (string, error) {
	return runtime.OpenFileDialog(w.ctx, runtime.OpenDialogOptions{
		Title:   title,
		Filters: []runtime.FileFilter{{DisplayName: filterName, Pattern: pattern}},
	})
}

// whoAmIFunc checks one login through one proxy. cookie is the session
// cookie sent along with a token ("" for none; unused for cookie logins).
type whoAmIFunc func(ctx context.Context, kind fb.LoginKind, secret, cookie, ua string, proxy netx.ProxySpec) (fb.Identity, error)

// appDeps are the app's collaborators; nil fields get the real ones.
type appDeps struct {
	Store     *vault.Store
	NewAPI    func(token string) likeAPI
	NewRunner func(engine.Deps) runner
	WhoAmI    whoAmIFunc
	Probe     func(ctx context.Context, p netx.ProxySpec) (netx.ProbeResult, error)
	// CheckUpdate, when set, replaces the whole update check (it returns the
	// newer release or nil); tests use it. Otherwise FetchManifest is read,
	// kept in the vault, and the newer release (if any) is taken from it.
	CheckUpdate   func(ctx context.Context) (*selfupdate.Release, error)
	FetchManifest func(ctx context.Context) (*selfupdate.Release, error)
	// Version is the running tool version ("" = the build version).
	Version string
	// DownloadUpdate downloads and verifies the installer, calling progress
	// with the bytes received and the size (-1 when unknown).
	DownloadUpdate func(ctx context.Context, rel *selfupdate.Release, progress func(done, total int64)) (string, error)
	// RunInstaller starts the downloaded installer silently into dir.
	RunInstaller func(path, dir string) error
	// InstallDir is the folder of the running app (where updates go).
	InstallDir func() (string, error)
	// UpdateDir is the folder installers are downloaded to; startup deletes
	// the old ones there. "" (tests) = nothing deleted.
	UpdateDir string
	Now       func() time.Time
	// After is the clock of the update waits (time.After by default).
	After func(time.Duration) <-chan time.Time
	// UI is used as is when set; otherwise the Wails runtime once started.
	UI ui
}

// UIState is everything the main screen needs in one call.
type UIState struct {
	Version     string         `json:"version"`
	Connected   bool           `json:"connected"`
	Profile     l4l.Profile    `json:"profile"`
	Settings    vault.Settings `json:"settings"`
	Accounts    []AccountView  `json:"accounts"`
	Today       vault.DayStats `json:"today"`
	Running     bool           `json:"running"`
	GlobalBlock string         `json:"globalBlock"`
	BlockUntil  time.Time      `json:"blockUntil"`
	Feed        []feed.Event   `json:"feed"`
	// Refused: like4likes refused the saved token (the connect screen says so).
	Refused bool `json:"refused"`
	// Update is the newer release found by the update check (nil when none).
	Update *selfupdate.Release `json:"update"`
	// UpdateState is the update under way (nil when none); also sent as the
	// "updateState" event.
	UpdateState *UpdateState `json:"updateState"`
}

// GlobalView is the payload of the "global" event.
type GlobalView struct {
	Connected   bool           `json:"connected"`
	Profile     l4l.Profile    `json:"profile"`
	GlobalBlock string         `json:"globalBlock"`
	BlockUntil  time.Time      `json:"blockUntil"`
	Running     bool           `json:"running"`
	Today       vault.DayStats `json:"today"`
	Refused     bool           `json:"refused"`
}

// AccountView is one account row: the saved account (secret masked, proxy
// credentials left out) plus its live status.
type AccountView struct {
	UID        string    `json:"uid"`
	Name       string    `json:"name"`
	Login      string    `json:"login"`
	Secret     string    `json:"secret"` // masked, never the full token or cookie
	ProxyLabel string    `json:"proxyLabel"`
	HasProxy   bool      `json:"hasProxy"`
	IsPage     bool      `json:"isPage"`
	Enabled    bool      `json:"enabled"`
	Kinds      []string  `json:"kinds"`
	DailyCap   *int      `json:"dailyCap"`
	AddedAt    time.Time `json:"addedAt"`
	CheckedAt  time.Time `json:"checkedAt"`
	// Unverified: the account id could not be read yet; the uid is a
	// local placeholder until the login is fixed or re-checked.
	Unverified bool `json:"unverified"`

	State         string    `json:"state"`
	Note          string    `json:"note"`
	CurrentKind   string    `json:"currentKind"`
	CurrentTarget string    `json:"currentTarget"`
	Progress      float64   `json:"progress"`
	EarnedToday   float64   `json:"earnedToday"`
	JobsToday     int       `json:"jobsToday"`
	WaitUntil     time.Time `json:"waitUntil"`
	// Active: the account has a run loop (running, waiting or queued).
	Active bool `json:"active"`
}

// App is the object bound to the frontend.
type App struct {
	d     appDeps
	store *vault.Store
	eng   runner
	api   *apiSwitch
	ring  *feed.Ring

	base     context.Context // cancelled on shutdown
	stopBase context.CancelFunc

	uiMu   sync.RWMutex
	uiImpl ui

	setMu    sync.RWMutex
	settings vault.Settings

	// acctMu guards every load-modify-save of accounts.json and the maps
	// below, so a state write never overwrites a user edit.
	acctMu sync.Mutex
	known  map[string]string    // uid -> saved state key
	last   map[string]string    // uid -> last engine status key seen
	pend   map[string]stateMark // uid -> state waiting to be saved
	accs   []vault.Account      // saved accounts (nil: not read yet)

	profMu    sync.Mutex
	profile   l4l.Profile
	connected bool
	refused   bool // disconnected because like4likes refused the token
	gen       int  // bumped on Connect / Disconnect
	meCancel  context.CancelFunc
	// profileEvery is the balance refresh period (a field so tests can
	// shorten it).
	profileEvery time.Duration

	lookups *lookupCache
	lookSem chan struct{} // at most 8 Facebook login checks at once, app-wide

	statusTh  *throttle
	persistTh *throttle

	globalMu   sync.Mutex
	lastGlobal *GlobalView

	quitting atomic.Bool

	updMu   sync.Mutex
	release *selfupdate.Release
	// manifest is the last release manifest seen (also kept in the vault);
	// it decides the generation sent to like4likes.
	manifest *selfupdate.Release
	// updateEvery is the period of the background update check (a field so
	// tests can shorten it); updStarted keeps that check to one loop.
	updateEvery time.Duration
	updStarted  atomic.Bool
	// firstChecked: the first update check of the loop has answered (or
	// failed); before that the saved manifest must not decide on Connect.
	firstChecked atomic.Bool

	// Update under way (app_update.go). flowMu guards the fields below.
	flowMu   sync.Mutex
	flow     *updateFlow
	updState *UpdateState
	retryAt  time.Time
	// carry: accounts saved by the last update, not started yet;
	// carryTries: installs of it that did not apply.
	carry      []string
	carryTries int
	carryTo    string
	// checkHold: started with a saved mandatory release while connected;
	// Run / Start / Add wait for the first update check to confirm it (the
	// owner may have rolled the release back meanwhile).
	checkHold bool
	// closing: shutdown began; saved accounts are no longer started (they
	// are written back for the next start instead).
	closing bool
	// retryNow is Try again during a retry wait.
	retryNow chan struct{}
	// drainWait bounds the wait for jobs in hand (a field so tests can
	// shorten it).
	drainWait time.Duration
}

// NewApp opens the data directory and builds the app with real collaborators.
func NewApp() (*App, error) {
	store, err := vault.Open("")
	if err != nil {
		return nil, err
	}
	return newApp(appDeps{Store: store, UpdateDir: updateDir()}), nil
}

// newApp builds the app; nil deps get the real implementations.
func newApp(d appDeps) *App {
	if d.Now == nil {
		d.Now = time.Now
	}
	var a *App
	if d.NewAPI == nil {
		d.NewAPI = func(token string) likeAPI {
			c := l4l.New(l4l.DefaultBaseURL, token)
			c.Generation = a.generation
			return c
		}
	}
	if d.NewRunner == nil {
		d.NewRunner = func(ed engine.Deps) runner { return engine.NewRunner(ed) }
	}
	if d.WhoAmI == nil {
		d.WhoAmI = facebookWhoAmI
	}
	if d.Probe == nil {
		d.Probe = netx.Probe
	}
	if d.FetchManifest == nil {
		d.FetchManifest = func(ctx context.Context) (*selfupdate.Release, error) {
			return selfupdate.Fetch(ctx, selfupdate.ManifestURL)
		}
	}
	if d.Version == "" {
		d.Version = version
	}
	if d.DownloadUpdate == nil {
		d.DownloadUpdate = downloadUpdate
	}
	if d.RunInstaller == nil {
		d.RunInstaller = selfupdate.RunInstaller
	}
	if d.InstallDir == nil {
		d.InstallDir = exeDir
	}
	if d.After == nil {
		d.After = time.After
	}
	a = &App{
		d:     d,
		store: d.Store,
		api:   &apiSwitch{},
		ring:  feed.NewRing(),
		known: map[string]string{},
		last:  map[string]string{},
		pend:  map[string]stateMark{},

		profileEvery: profileEvery,
		updateEvery:  updateEvery,
		retryNow:     make(chan struct{}, 1),
		drainWait:    updateDrainWait,
	}
	a.base, a.stopBase = context.WithCancel(context.Background())
	a.loadManifest()
	a.lookups = newLookupCache(d.Now)
	a.lookSem = make(chan struct{}, lookupParallel)
	a.uiImpl = d.UI
	set, err := a.store.LoadSettings()
	if err != nil {
		a.store.Logger().Warn("app: load settings", "err", err)
	}
	a.settings = set
	if accs, err := a.loadLocked(); err == nil {
		a.rememberLocked(accs)
	}
	a.statusTh = newThrottle(statusEvery, a.emitStatus)
	a.persistTh = newThrottle(persistEvery, a.flushStates)
	a.eng = d.NewRunner(engine.Deps{
		API:      a.api,
		Settings: a.currentSettings,
		Store:    a.store,
		Sink:     appSink{a},
		Now:      d.Now,
		Recheck:  a.recheckUpdate,
	})
	a.eng.OnChange(a.onEngineChange)
	if set.APIToken != "" {
		a.api.set(d.NewAPI(set.APIToken))
		a.connected = true
	}
	return a
}

// startup is called when the app starts. The context is saved so runtime
// methods can be called later.
func (a *App) startup(ctx context.Context) {
	a.uiMu.Lock()
	if a.uiImpl == nil {
		a.uiImpl = wailsUI{ctx}
	}
	a.uiMu.Unlock()
	a.profMu.Lock()
	connected := a.connected
	a.profMu.Unlock()
	a.cleanUpdateDir()
	a.loadResume(connected)
	// The saved manifest already requires a newer tool: start nothing. The
	// first update check confirms it (afterCheck, falling back to the saved
	// manifest when the check fails); without a token that check runs after
	// Connect, so a release withdrawn since the last run never updates.
	if a.mandatory() {
		a.flowMu.Lock()
		a.checkHold = true
		a.flowMu.Unlock()
	}
	if connected {
		a.startProfileRefresh(true)
		a.startUpdateChecks()
	}
}

// shutdown stops every account (a job in hand is finished and reported,
// waiting at most 45 s), saves the last states and closes the data store.
func (a *App) shutdown(context.Context) {
	a.flowMu.Lock()
	a.closing = true
	a.keepUpdateNowLocked() // an "Update now" finishing ends without installing
	a.flowMu.Unlock()
	a.drain()
	a.statusTh.stop()
	a.persistTh.stop()
	a.noteStates()
	a.flushStates()
	a.stopBase()
	a.keepCarry()
	a.store.Close()
}

// drain stops every account and waits (at most 45 s) for the loops to end.
func (a *App) drain() {
	a.eng.StopAll()
	done := make(chan struct{})
	go func() {
		a.eng.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(shutdownWait):
		a.store.Logger().Warn("app: accounts still finishing")
	}
}

// beforeClose asks the frontend to confirm when accounts are running.
func (a *App) beforeClose(context.Context) bool {
	if a.quitting.Load() || !a.running() {
		return false
	}
	a.emit(eventConfirmQuit, nil)
	return true
}

func (a *App) currentUI() ui {
	a.uiMu.RLock()
	defer a.uiMu.RUnlock()
	return a.uiImpl
}

// emit sends an event; it does nothing before the Wails runtime is up.
func (a *App) emit(name string, data any) {
	if u := a.currentUI(); u != nil {
		u.Emit(name, data)
	}
}

func (a *App) currentSettings() vault.Settings {
	a.setMu.RLock()
	defer a.setMu.RUnlock()
	return a.settings
}

func (a *App) isConnected() bool {
	a.profMu.Lock()
	defer a.profMu.Unlock()
	return a.connected
}

// appSink stamps engine and app events, keeps them in the ring and sends
// each one to the frontend.
type appSink struct{ a *App }

func (s appSink) Emit(e feed.Event) {
	if e.At.IsZero() {
		e.At = s.a.d.Now()
	}
	s.a.ring.Emit(e)
	s.a.emit(eventFeed, e)
	if e.Type == feed.TypeDone {
		s.a.statusTh.kick() // today's totals changed
	}
}

// ---- like4likes connection ----

var errNotConnected = errors.New("Not connected to like4likes. Paste your API token first.")

// apiSwitch lets the engine keep one TaskAPI while Connect swaps the client.
type apiSwitch struct {
	mu sync.RWMutex
	c  likeAPI
}

func (s *apiSwitch) get() likeAPI {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.c
}

func (s *apiSwitch) set(c likeAPI) {
	s.mu.Lock()
	s.c = c
	s.mu.Unlock()
}

func (s *apiSwitch) FetchTasks(ctx context.Context, account string, kinds []string, limit int) ([]l4l.Task, error) {
	c := s.get()
	if c == nil {
		return nil, &l4l.APIError{Code: l4l.CodeDenied}
	}
	t, err := c.FetchTasks(ctx, account, kinds, limit)
	return t, s.stale(c, err)
}

func (s *apiSwitch) ReportTask(ctx context.Context, jobID string, success, dead bool) error {
	c := s.get()
	if c == nil {
		return &l4l.APIError{Code: l4l.CodeDenied}
	}
	return s.stale(c, c.ReportTask(ctx, jobID, success, dead))
}

func (s *apiSwitch) AddAccounts(ctx context.Context, uids []string) (l4l.AddResult, error) {
	c := s.get()
	if c == nil {
		return l4l.AddResult{}, &l4l.APIError{Code: l4l.CodeDenied}
	}
	res, err := c.AddAccounts(ctx, uids)
	return res, s.stale(c, err)
}

// errOldToken replaces a token refusal that came back for a token which has
// been replaced meanwhile (e.g. a job in hand reported with the old token
// after the user connected a new one).
var errOldToken = errors.New("like4likes refused the previous API token")

// stale keeps an answer about an old token from stopping everything: DENIED
// or ACCOUNT_LOCKED for client c is passed on only while c is still in use.
func (s *apiSwitch) stale(c likeAPI, err error) error {
	var ae *l4l.APIError
	if err == nil || !errors.As(err, &ae) || (ae.Code != l4l.CodeDenied && ae.Code != l4l.CodeAccountLocked) {
		return err
	}
	if s.get() != c {
		return errOldToken
	}
	return err
}

// apiMessage turns a like4likes error into a sentence for the user.
func apiMessage(err error) error {
	var ae *l4l.APIError
	if !errors.As(err, &ae) {
		return err
	}
	switch ae.Code {
	case l4l.CodeDenied:
		return errors.New("like4likes did not accept this API token.")
	case l4l.CodeAccountLocked:
		for _, r := range ae.Reasons {
			if r == l4l.ReasonUnderReview {
				return errors.New("Your like4likes account is under review.")
			}
		}
		return errors.New("Your like4likes account is locked.")
	case l4l.CodeBusy:
		return errors.New("Could not reach like4likes. Check your internet connection and try again.")
	}
	return err
}

// Connect checks the token with like4likes and saves it on success.
func (a *App) Connect(token string) (l4l.Profile, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return l4l.Profile{}, errors.New("Paste your API token.")
	}
	c := a.d.NewAPI(token)
	ctx, cancel := context.WithTimeout(a.base, apiTimeout)
	defer cancel()
	p, err := c.Me(ctx)
	if err != nil {
		return l4l.Profile{}, apiMessage(err)
	}
	a.setMu.Lock()
	set := a.settings
	set.APIToken = token
	if err := a.store.SaveSettings(set); err != nil {
		a.setMu.Unlock()
		return l4l.Profile{}, err
	}
	a.settings = set
	a.setMu.Unlock()
	a.api.set(c)
	a.eng.ClearBlock() // a refused or locked token no longer applies
	a.profMu.Lock()
	a.profile, a.connected, a.refused = p, true, false
	a.gen++
	a.profMu.Unlock()
	a.startProfileRefresh(false)
	if !a.startUpdateChecks() && a.firstChecked.Load() {
		// Checks already run and the first one has answered: start the
		// saved accounts of the last update now, unless an update is due.
		// (Before that answer the first check does it.)
		go a.afterCheck()
	}
	a.statusTh.kick()
	return p, nil
}

// Disconnect stops every account and forgets the token. Jobs in hand are
// still reported with the old token.
func (a *App) Disconnect() {
	a.eng.StopAll()
	a.noteStopped(nil)
	a.profMu.Lock()
	a.connected, a.refused, a.profile = false, false, l4l.Profile{}
	a.gen++
	if a.meCancel != nil {
		a.meCancel()
		a.meCancel = nil
	}
	a.profMu.Unlock()
	a.setMu.Lock()
	set := a.settings
	set.APIToken = ""
	if err := a.store.SaveSettings(set); err != nil {
		a.store.Logger().Warn("app: save settings", "err", err)
	}
	a.settings = set
	a.setMu.Unlock()
	a.statusTh.kick()
}

// Profile asks like4likes for the current balance.
func (a *App) Profile() (l4l.Profile, error) {
	a.profMu.Lock()
	connected, gen := a.connected, a.gen
	a.profMu.Unlock()
	c := a.api.get()
	if !connected || c == nil {
		return l4l.Profile{}, errNotConnected
	}
	ctx, cancel := context.WithTimeout(a.base, apiTimeout)
	defer cancel()
	p, err := c.Me(ctx)
	if err != nil {
		return l4l.Profile{}, apiMessage(err)
	}
	a.setProfile(gen, p)
	return p, nil
}

func (a *App) setProfile(gen int, p l4l.Profile) {
	a.profMu.Lock()
	if a.gen == gen && a.connected {
		a.profile = p
	}
	a.profMu.Unlock()
	a.statusTh.kick()
}

// startProfileRefresh refreshes the balance every 60 s (now too when asked)
// until the next Connect / Disconnect or exit.
func (a *App) startProfileRefresh(now bool) {
	a.profMu.Lock()
	if a.meCancel != nil {
		a.meCancel()
	}
	ctx, cancel := context.WithCancel(a.base)
	a.meCancel = cancel
	gen := a.gen
	a.profMu.Unlock()
	go func() {
		t := time.NewTicker(a.profileEvery)
		defer t.Stop()
		if now {
			a.refreshProfile(ctx, gen)
		}
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				a.refreshProfile(ctx, gen)
			}
		}
	}()
}

func (a *App) refreshProfile(ctx context.Context, gen int) {
	c := a.api.get()
	if c == nil {
		return
	}
	cctx, cancel := context.WithTimeout(ctx, apiTimeout)
	p, err := c.Me(cctx)
	cancel()
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		var ae *l4l.APIError
		if errors.As(err, &ae) && ae.Code == l4l.CodeDenied {
			// The saved token was revoked: back to the connect screen.
			a.profMu.Lock()
			if a.gen == gen && a.connected {
				a.connected, a.refused, a.profile = false, true, l4l.Profile{}
			}
			a.profMu.Unlock()
			a.statusTh.kick()
		}
		a.store.Logger().Info("app: profile refresh failed", "err", err)
		return
	}
	a.setProfile(gen, p)
}

// ---- state and events ----

// refusedByEngine disconnects the app when the engine was stopped because
// like4likes refused the token (DENIED), so the UI goes back to the connect
// screen and asks for a new token. Accounts are already stopped.
func (a *App) refusedByEngine(code string) {
	if code != l4l.CodeDenied {
		return
	}
	a.profMu.Lock()
	defer a.profMu.Unlock()
	if !a.connected {
		return
	}
	a.connected, a.refused, a.profile = false, true, l4l.Profile{}
	a.gen++
	if a.meCancel != nil {
		a.meCancel()
		a.meCancel = nil
	}
}

// State returns everything the main screen shows.
func (a *App) State() UIState {
	views, today, running := a.views()
	code, until := a.eng.GlobalBlock()
	a.refusedByEngine(code)
	a.profMu.Lock()
	p, connected, refused := a.profile, a.connected, a.refused
	a.profMu.Unlock()
	set := a.currentSettings()
	set.APIToken = maskToken(set.APIToken)
	if set.Kinds == nil {
		set.Kinds = []string{}
	}
	ev := a.ring.Recent(feed.RingCap)
	if ev == nil {
		ev = []feed.Event{}
	}
	a.updMu.Lock()
	rel := a.release
	a.updMu.Unlock()
	return UIState{
		Version: version, Connected: connected, Profile: p, Settings: set,
		Accounts: views, Today: today, Running: running,
		GlobalBlock: code, BlockUntil: until, Feed: ev,
		Refused: refused, Update: rel, UpdateState: a.currentUpdState(),
	}
}

// maskToken shows the start and end of the like4likes token only.
func maskToken(t string) string {
	r := []rune(t)
	if len(r) <= 12 {
		return vault.Mask(t)
	}
	return string(r[:6]) + "…" + string(r[len(r)-4:])
}

// onEngineChange runs (coalesced) after engine state changes.
func (a *App) onEngineChange() {
	a.noteStates()
	a.statusTh.kick()
	// like4likes refused this tool (UPDATE_REQUIRED): update by itself.
	if a.eng.Updating() {
		a.startMandatory()
	}
	a.refreshFinishing()
}

// emitStatus sends the full account list and, when it changed, the global view.
func (a *App) emitStatus() {
	views, today, running := a.views()
	a.emit(eventStatus, views)
	code, until := a.eng.GlobalBlock()
	a.refusedByEngine(code)
	a.profMu.Lock()
	g := GlobalView{Connected: a.connected, Profile: a.profile, GlobalBlock: code, BlockUntil: until, Running: running, Today: today, Refused: a.refused}
	a.profMu.Unlock()
	a.globalMu.Lock()
	same := a.lastGlobal != nil && reflect.DeepEqual(*a.lastGlobal, g)
	a.lastGlobal = &g
	a.globalMu.Unlock()
	if !same {
		a.emit(eventGlobal, g)
	}
}

// queuedNote is the engine note of an account waiting for a free slot.
const queuedNote = "Queued"

// active reports whether a status belongs to a live run loop.
func active(s engine.AccountStatus) bool {
	switch s.State {
	case engine.Running, engine.Waiting, engine.PendingReview, engine.Paused:
		return true
	case engine.Ready:
		return s.Note == queuedNote
	}
	return false
}

func (a *App) running() bool {
	for _, s := range a.eng.Snapshot() {
		if active(s) {
			return true
		}
	}
	return false
}

func (a *App) today() vault.DayStats {
	ds, err := a.store.DayStats(a.d.Now().Format("2006-01-02"))
	if err != nil {
		a.store.Logger().Warn("app: read day stats", "err", err)
	}
	return ds
}

// views builds one row per saved account, with live status laid over.
func (a *App) views() ([]AccountView, vault.DayStats, bool) {
	ds := a.today()
	snap := map[string]engine.AccountStatus{}
	running := false
	for _, s := range a.eng.Snapshot() {
		snap[s.UID] = s
		running = running || active(s)
	}
	a.acctMu.Lock()
	accs, _ := a.loadLocked()
	out := make([]AccountView, 0, len(accs))
	for _, acc := range accs {
		st, ok := snap[acc.UID]
		out = append(out, a.viewLocked(acc, st, ok, ds))
	}
	a.acctMu.Unlock()
	return out, ds, running
}

func (a *App) viewLocked(acc vault.Account, st engine.AccountStatus, hasStatus bool, ds vault.DayStats) AccountView {
	v := AccountView{
		UID: acc.UID, Name: acc.Name, Login: string(acc.Login), Secret: vault.Mask(acc.Secret),
		IsPage: acc.IsPage, Enabled: acc.Enabled, Kinds: []string{}, DailyCap: acc.DailyCap,
		AddedAt: acc.AddedAt, CheckedAt: acc.CheckedAt, Unverified: isPlaceholder(acc.UID),
		EarnedToday: ds.ByUID[acc.UID], JobsToday: ds.JobsByUID[acc.UID],
	}
	if acc.Kinds != nil {
		v.Kinds = acc.Kinds
	}
	v.ProxyLabel, v.HasProxy = proxyLabel(acc.Proxy)
	if hasStatus && active(st) {
		v.State, v.Note = st.State, st.Note
		v.CurrentKind, v.CurrentTarget, v.Progress = st.CurrentKind, st.CurrentTarget, st.Progress
		v.EarnedToday, v.JobsToday, v.WaitUntil = st.EarnedToday, st.JobsToday, st.WaitUntil
		v.Active = true
		return v
	}
	state, note := a.savedStateLocked(acc)
	switch {
	case !acc.Enabled:
		v.State = engine.Off
	case state == "" || state == engine.Ready:
		v.State = engine.Ready
	default:
		v.State, v.Note = state, note
	}
	return v
}

// proxyLabel is a short proxy name without credentials.
func proxyLabel(proxy string) (string, bool) {
	if strings.TrimSpace(proxy) == "" {
		return "Direct", false
	}
	p, err := netx.ParseProxy(proxy)
	if err != nil {
		return "Invalid proxy", true
	}
	if p.IsDirect() {
		return "Direct", false
	}
	if p.Scheme == "socks5" {
		return "SOCKS5 · " + p.Host, true
	}
	return p.Host, true
}

// ---- saved account states ----

// stateMark is a state waiting to be saved for one account.
type stateMark struct{ state, note string }

func (m stateMark) key() string { return m.state + "\x00" + m.note }

func savedKey(acc vault.Account) string {
	if acc.State == engine.Ready {
		return "\x00"
	}
	return acc.State + "\x00" + acc.StateNote
}

// keptState: states saved so a restart shows them. All but PendingReview
// are sticky: RunAll leaves those accounts until the user fixes them.
func keptState(s string) bool {
	return stickyState(s) || s == engine.PendingReview
}

func stickyState(s string) bool {
	switch s {
	case engine.TokenExpired, engine.CookieExpired, engine.Checkpoint, engine.ProxyFailed, engine.NotAccepted, engine.WrongAccount:
		return true
	}
	return false
}

func loginDeadState(s string) bool {
	return s == engine.TokenExpired || s == engine.CookieExpired || s == engine.Checkpoint
}

// noteStates records engine status changes that should be saved.
func (a *App) noteStates() {
	a.acctMu.Lock()
	a.noteStatesLocked()
	a.acctMu.Unlock()
}

func (a *App) noteStatesLocked() {
	dirty := false
	for _, s := range a.eng.Snapshot() {
		k := s.State + "\x00" + s.Note
		if s.CurrentKind != "" {
			k += "\x00job"
		}
		if a.last[s.UID] == k {
			continue
		}
		a.last[s.UID] = k
		var m stateMark
		switch {
		case keptState(s.State):
			m = stateMark{s.State, s.Note}
		case s.CurrentKind != "":
			// like4likes handed this account a job: it is accepted and its
			// login works, so any saved problem or review state is over.
			m = stateMark{}
		default:
			continue
		}
		known, ok := a.known[s.UID]
		if !ok {
			continue // removed meanwhile
		}
		if m.key() == known {
			delete(a.pend, s.UID)
			continue
		}
		a.pend[s.UID] = m
		dirty = true
	}
	if dirty {
		a.persistTh.kick()
	}
}

// flushStates writes the pending states (at most once per 2 s).
func (a *App) flushStates() {
	a.acctMu.Lock()
	defer a.acctMu.Unlock()
	if len(a.pend) == 0 {
		return
	}
	accs, err := a.loadLocked()
	if err != nil {
		return // kept pending; tried again on the next change or at exit
	}
	now := a.d.Now()
	changed := false
	for i := range accs {
		m, ok := a.pend[accs[i].UID]
		if !ok || m.key() == savedKey(accs[i]) {
			continue
		}
		accs[i].State, accs[i].StateNote, accs[i].CheckedAt = m.state, m.note, now
		changed = true
	}
	a.pend = map[string]stateMark{}
	if changed {
		if err := a.saveLocked(accs); err != nil {
			a.store.Logger().Warn("app: save account states", "err", err)
		}
	}
}

// savedStateLocked is the state shown for a stopped account: a pending
// write when there is one, else the saved state.
func (a *App) savedStateLocked(acc vault.Account) (string, string) {
	if m, ok := a.pend[acc.UID]; ok {
		return m.state, m.note
	}
	return acc.State, acc.StateNote
}

// loadLocked returns a copy of the saved accounts. The app is the only
// writer of accounts.json, so the list is read from disk once and then kept
// in memory. A read error is returned (never an empty list) so no caller
// saves over accounts it could not read.
func (a *App) loadLocked() ([]vault.Account, error) {
	if a.accs == nil {
		accs, err := a.store.LoadAccounts()
		if err != nil {
			a.store.Logger().Warn("app: load accounts", "err", err)
			return nil, errors.New("Could not read the saved accounts. Try again.")
		}
		a.accs = accs
	}
	return append([]vault.Account(nil), a.accs...), nil
}

func (a *App) saveLocked(accs []vault.Account) error {
	if accs == nil {
		accs = []vault.Account{}
	}
	if err := a.store.SaveAccounts(accs); err != nil {
		a.accs = nil // re-read next time
		return err
	}
	a.accs = append([]vault.Account(nil), accs...)
	a.rememberLocked(accs)
	return nil
}

// rememberLocked keeps the saved state of every account in memory.
func (a *App) rememberLocked(accs []vault.Account) {
	known := make(map[string]string, len(accs))
	for _, acc := range accs {
		known[acc.UID] = savedKey(acc)
	}
	a.known = known
	for uid := range a.pend {
		if _, ok := known[uid]; !ok {
			delete(a.pend, uid)
		}
	}
	for uid := range a.last {
		if _, ok := known[uid]; !ok {
			delete(a.last, uid)
		}
	}
}

// ---- run control ----

// RunAll starts every enabled account that has no problem state. Accounts
// with an expired login, a failed proxy or not accepted by like4likes wait
// until the user fixes them. Refused while the tool updates.
func (a *App) RunAll() error {
	if err := a.runLocked(); err != nil {
		return err
	}
	if !a.isConnected() {
		return nil
	}
	a.acctMu.Lock()
	a.noteStatesLocked()
	a.eng.Start(a.runnableLocked(nil)...)
	a.acctMu.Unlock()
	return nil
}

// StopAll stops every account (during an update: none starts again after it).
func (a *App) StopAll() {
	a.eng.StopAll()
	a.noteStopped(nil)
	a.dropCarry(nil)
}

// StartAccounts starts the given accounts (also while Run all is off).
// Accounts with a problem state are left alone: they start from their fix
// (UpdateSecret / SetProxy). Refused while the tool updates.
func (a *App) StartAccounts(uids []string) error {
	if err := a.runLocked(); err != nil {
		return err
	}
	if !a.isConnected() {
		return nil
	}
	a.acctMu.Lock()
	a.noteStatesLocked()
	a.eng.Start(a.runnableLocked(uids)...)
	a.acctMu.Unlock()
	return nil
}

// runnableLocked keeps the accounts that may start: enabled, with a real id
// and no problem state (those need a fix first). nil uids means all.
func (a *App) runnableLocked(uids []string) []string {
	var want map[string]bool
	if uids != nil {
		want = map[string]bool{}
		for _, u := range uids {
			want[u] = true
		}
	}
	accs, _ := a.loadLocked()
	var out []string
	for _, acc := range accs {
		if want != nil && !want[acc.UID] {
			continue
		}
		state, _ := a.savedStateLocked(acc)
		if acc.Enabled && !isPlaceholder(acc.UID) && !stickyState(state) {
			out = append(out, acc.UID)
		}
	}
	return out
}

// StopAccounts stops the given accounts; a job in hand is finished first.
// During an update they are not started again after it.
func (a *App) StopAccounts(uids []string) {
	a.eng.Stop(uids...)
	a.noteStopped(uids)
	a.dropCarry(uids)
}

// RemoveAccounts stops the accounts and deletes them from this computer.
func (a *App) RemoveAccounts(uids []string) {
	drop := map[string]bool{}
	for _, u := range uids {
		drop[u] = true
	}
	a.noteStopped(uids)
	a.dropCarry(uids)
	a.acctMu.Lock()
	defer a.acctMu.Unlock()
	a.eng.Remove(uids...)
	accs, err := a.loadLocked()
	if err != nil {
		return
	}
	keep := accs[:0]
	for _, acc := range accs {
		if !drop[acc.UID] {
			keep = append(keep, acc)
		}
	}
	if err := a.saveLocked(keep); err != nil {
		a.store.Logger().Warn("app: remove accounts", "err", err)
	}
}

// ---- settings ----

// allKinds is every job type the tool can do, in settings order.
var allKinds = func() []string {
	var out []string
	seen := map[string]bool{}
	for _, k := range append(fb.Supports(fb.LoginToken, false), fb.Supports(fb.LoginCookie, false)...) {
		if !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	return out
}()

// cleanKinds keeps known kinds once each, in the given order.
func cleanKinds(kinds []string) ([]string, error) {
	ok := map[string]bool{}
	for _, k := range allKinds {
		ok[k] = true
	}
	out := []string{}
	seen := map[string]bool{}
	for _, k := range kinds {
		if !ok[k] {
			return nil, errors.New("Unknown job type: " + k)
		}
		if !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	return out, nil
}

// SaveSettings saves the run settings. The API token is kept as it is
// (only Connect and Disconnect change it).
func (a *App) SaveSettings(s vault.Settings) error {
	kinds, err := cleanKinds(s.Kinds)
	if err != nil {
		return err
	}
	s.Kinds = kinds
	s.Parallel = min(max(s.Parallel, 1), 50)
	s.DelayMinSec = max(s.DelayMinSec, 0)
	s.DelayMaxSec = max(s.DelayMaxSec, s.DelayMinSec)
	s.DailyCap = max(s.DailyCap, 0)
	if s.Theme != "light" {
		s.Theme = "dark"
	}
	if s.ProxyFallback != proxyFallbackList {
		s.ProxyFallback = proxyFallbackDirect
	}
	a.setMu.Lock()
	defer a.setMu.Unlock()
	s.APIToken = a.settings.APIToken
	if err := a.store.SaveSettings(s); err != nil {
		return err
	}
	a.settings = s
	return nil
}

// ---- proxy, updates and window ----

// CheckProxy tests a proxy and returns its exit IP, country and latency.
// Failures are one plain sentence (see probeMessage).
func (a *App) CheckProxy(proxy string) (netx.ProbeResult, error) {
	p, err := netx.ParseProxy(proxy)
	if err != nil {
		return netx.ProbeResult{}, errors.New(errProxyText)
	}
	ctx, cancel := context.WithTimeout(a.base, apiTimeout)
	defer cancel()
	res, err := a.d.Probe(ctx, p)
	if err != nil {
		a.store.Logger().Info("app: proxy test failed", "proxy", p.Label(), "err", err)
		return netx.ProbeResult{}, errors.New(probeMessage(p, err))
	}
	return res, nil
}

// Proxy test messages.
const (
	msgProxyNoAnswer   = "The proxy did not answer."
	msgProxyLogin      = "The proxy refused the login."
	msgProxyNoInternet = "Could not reach the internet through this proxy."
	msgDirectNoNet     = "Could not reach the internet from this computer."
)

// probeMessage turns a failed proxy test into a sentence for the user.
func probeMessage(p netx.ProxySpec, err error) string {
	if p.IsDirect() {
		return msgDirectNoNet
	}
	var pe *netx.ProxyError
	if errors.As(err, &pe) {
		if pe.Status == http.StatusProxyAuthRequired {
			return msgProxyLogin
		}
		return msgProxyNoInternet // the proxy answered but could not connect on
	}
	var op *net.OpError
	if errors.As(err, &op) {
		switch op.Op {
		case "proxyconnect": // HTTP proxy: dialing or talking to the proxy failed
			return msgProxyNoAnswer
		case "socks connect":
			var dial *net.OpError
			if errors.As(op.Err, &dial) || isTimeout(op.Err) {
				return msgProxyNoAnswer // the proxy itself could not be reached
			}
			if op.Err != nil && strings.Contains(strings.ToLower(op.Err.Error()), "authentication") {
				return msgProxyLogin // the SOCKS5 user name / password step failed
			}
			return msgProxyNoInternet
		}
	}
	if isTimeout(err) {
		return msgProxyNoAnswer
	}
	return msgProxyNoInternet
}

func isTimeout(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// CheckUpdate returns the newer release, or nil when this is the latest. A
// mandatory release found this way starts the automatic update.
func (a *App) CheckUpdate() (*selfupdate.Release, error) {
	rel, err := a.checkUpdate(a.base)
	if err == nil {
		a.afterCheck()
	}
	return rel, err
}

// checkUpdate is CheckUpdate that also ends when ctx does.
func (a *App) checkUpdate(parent context.Context) (*selfupdate.Release, error) {
	ctx, cancel := context.WithTimeout(parent, checkUpdateTime)
	defer cancel()
	var rel *selfupdate.Release
	if a.d.CheckUpdate != nil {
		var err error
		if rel, err = a.d.CheckUpdate(ctx); err != nil {
			return nil, err
		}
	} else {
		m, err := a.d.FetchManifest(ctx)
		if err != nil {
			return nil, err
		}
		if m == nil || !selfupdate.ValidVersion(m.Version) {
			a.store.Logger().Warn("app: manifest ignored, no valid version")
			return nil, errors.New("update manifest has no valid version")
		}
		a.setManifest(m)
		rel = selfupdate.Newer(m, a.d.Version)
	}
	a.setRelease(rel)
	return rel, nil
}

// errNoNewerRelease: like4likes refused this tool version, yet no newer
// release is known, so update mode would have nothing to install.
var errNoNewerRelease = errors.New("like4likes asked for an update but no newer release is listed")

// recheckUpdate is the engine's Recheck: after UPDATE_REQUIRED it fetches the
// manifest again and says whether the generation the client sends changed
// (a retry can then succeed) from the one the refused request sent ("" =
// the current one). changed=false with no error means this tool is
// outdated for good (update mode). An error means "cannot tell now", so the
// engine backs off and asks again: a failed fetch is an error unless the
// saved manifest already says this tool is below the minimum version, and an
// unchanged generation without a newer release is an error too (nothing to
// install, so update mode would never end).
func (a *App) recheckUpdate(ctx context.Context, sent string) (bool, error) {
	before := sent
	if before == "" {
		before = a.generation()
	}
	// The manifest may already have moved on (the startup check) since the
	// refused request was sent: no network needed.
	if a.generation() != before {
		return true, nil
	}
	if _, err := a.checkUpdate(ctx); err != nil {
		if a.mandatory() {
			return false, nil
		}
		return false, err
	}
	if a.generation() != before {
		return true, nil
	}
	if a.mandatory() {
		return false, nil
	}
	return false, errNoNewerRelease
}

// loadManifest reads the manifest saved by an earlier run.
func (a *App) loadManifest() {
	raw, err := a.store.LoadManifest()
	if err != nil {
		a.store.Logger().Warn("app: load manifest", "err", err)
		return
	}
	if len(raw) == 0 {
		return
	}
	var m selfupdate.Release
	if err := json.Unmarshal(raw, &m); err != nil {
		a.store.Logger().Warn("app: saved manifest unreadable", "err", err)
		return
	}
	a.manifest = &m
}

// setManifest keeps a fetched manifest and saves it when it changed.
func (a *App) setManifest(m *selfupdate.Release) {
	if m == nil {
		return
	}
	a.updMu.Lock()
	same := reflect.DeepEqual(a.manifest, m)
	a.manifest = m
	a.updMu.Unlock()
	if same {
		return
	}
	raw, err := json.Marshal(m)
	if err == nil {
		err = a.store.SaveManifest(raw)
	}
	if err != nil {
		a.store.Logger().Warn("app: save manifest", "err", err)
	}
}

// generation is the tool generation to send as X-Tool-Version: from the
// last manifest seen (this run or a saved one), "like4likes_1" without one.
func (a *App) generation() string {
	a.updMu.Lock()
	defer a.updMu.Unlock()
	return selfupdate.GenerationFor(a.manifest, a.d.Version)
}

// mandatory reports whether the last manifest requires a newer tool than
// this one.
func (a *App) mandatory() bool {
	a.updMu.Lock()
	defer a.updMu.Unlock()
	return selfupdate.Mandatory(a.manifest, a.d.Version)
}

// setRelease keeps the result of an update check and tells the frontend
// when it changed (the update banner).
func (a *App) setRelease(rel *selfupdate.Release) {
	a.updMu.Lock()
	prev := a.release
	a.release = rel
	a.updMu.Unlock()
	same := (prev == nil) == (rel == nil) && (rel == nil || reflect.DeepEqual(prev, rel))
	if !same {
		a.emit(eventUpdate, rel)
	}
}

// startUpdateChecks checks for a newer release now and every 30 minutes until
// exit. It runs once per app (later calls do nothing); failures are only
// logged. After each check a mandatory release starts the automatic update
// (afterCheck). False when the checks were already running.
func (a *App) startUpdateChecks() bool {
	if !a.updStarted.CompareAndSwap(false, true) {
		return false
	}
	go func() {
		t := time.NewTicker(a.updateEvery)
		defer t.Stop()
		for {
			if _, err := a.checkUpdate(a.base); err != nil && a.base.Err() == nil {
				a.store.Logger().Info("app: update check failed", "err", err)
			}
			a.firstChecked.Store(true)
			if a.base.Err() == nil {
				a.afterCheck()
			}
			select {
			case <-a.base.Done():
				return
			case <-t.C:
			}
		}
	}()
	return true
}

// Minimise minimises the window.
func (a *App) Minimise() {
	if u := a.currentUI(); u != nil {
		u.Minimise()
	}
}

// ToggleMaximise maximises or restores the window.
func (a *App) ToggleMaximise() {
	if u := a.currentUI(); u != nil {
		u.ToggleMaximise()
	}
}

// Quit closes the app. While accounts run, the frontend gets a
// "confirm-quit" event instead and calls QuitNow when the user agrees.
func (a *App) Quit() {
	if u := a.currentUI(); u != nil {
		u.Quit()
	}
}

// QuitNow closes the app without asking.
func (a *App) QuitNow() {
	a.quitting.Store(true)
	if u := a.currentUI(); u != nil {
		u.Quit()
	}
}

// ---- throttle ----

// throttle runs fn at most once per interval, always after the last kick
// (trailing edge), never twice at once.
type throttle struct {
	every time.Duration
	fn    func()

	mu      sync.Mutex
	last    time.Time
	timer   *time.Timer
	stopped bool
	runMu   sync.Mutex
}

func newThrottle(every time.Duration, fn func()) *throttle {
	return &throttle{every: every, fn: fn}
}

func (t *throttle) kick() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.stopped || t.timer != nil {
		return
	}
	wait := time.Until(t.last.Add(t.every))
	if wait < 0 {
		wait = 0
	}
	t.timer = time.AfterFunc(wait, t.fire)
}

func (t *throttle) fire() {
	t.runMu.Lock()
	defer t.runMu.Unlock()
	t.mu.Lock()
	t.timer = nil
	t.last = time.Now()
	stopped := t.stopped
	t.mu.Unlock()
	if !stopped {
		t.fn()
	}
}

// stop cancels a pending run and waits for a running one.
func (t *throttle) stop() {
	t.mu.Lock()
	t.stopped = true
	if t.timer != nil {
		t.timer.Stop()
		t.timer = nil
	}
	t.mu.Unlock()
	// Wait for a run in progress to end.
	t.runMu.Lock()
	defer t.runMu.Unlock()
}
