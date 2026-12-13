package engine

import (
	"context"
	"math/rand"
	"sync"
	"testing"
	"time"

	"like4likes-tool/internal/fb"
	"like4likes-tool/internal/feed"
	"like4likes-tool/internal/l4l"
	"like4likes-tool/internal/vault"
)

// allKinds is every kind like4likes hands out, in settings order.
var allKinds = []string{"follow", "like_page", "like", "love", "care", "haha", "wow", "sad", "angry",
	"commentfb", "share", "join_group", "review_page"}

var reactionList = []string{"like", "love", "care", "haha", "wow", "sad", "angry"}

// fakeClock is a virtual wall clock plus a virtual monotonic clock.
type fakeClock struct {
	mu   sync.Mutex
	wall time.Time
	mono time.Duration
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.wall
}

func (c *fakeClock) Mono() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.mono
}

// Advance moves both clocks forward, like real time passing.
func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.wall = c.wall.Add(d)
	c.mono += d
	c.mu.Unlock()
}

// AdvanceMono moves only the monotonic clock (wall clock frozen or set back).
func (c *fakeClock) AdvanceMono(d time.Duration) {
	c.mu.Lock()
	c.mono += d
	c.mu.Unlock()
}

type sleepRec struct {
	uid   string
	start time.Time
	d     time.Duration
}

// fakeSleeper records every sleep and advances the clock instead of waiting.
type fakeSleeper struct {
	clock *fakeClock
	mu    sync.Mutex
	recs  []sleepRec
	hook  func(ctx context.Context, uid string, d time.Duration) // may block
}

func (s *fakeSleeper) Sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	uid := accountUID(ctx)
	s.mu.Lock()
	s.recs = append(s.recs, sleepRec{uid, s.clock.Now(), d})
	hook := s.hook
	s.mu.Unlock()
	if hook != nil {
		hook(ctx, uid, d)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.clock.Advance(d)
	time.Sleep(50 * time.Microsecond) // keep looping accounts from spinning hot
	return nil
}

func (s *fakeSleeper) forUID(uid string) []sleepRec {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []sleepRec
	for _, r := range s.recs {
		if r.uid == uid {
			out = append(out, r)
		}
	}
	return out
}

type fetchCall struct {
	uid   string
	kinds []string
	at    time.Time
}

type reportCall struct {
	job           string
	success, dead bool
}

// step is one scripted FetchTasks answer; a nil step blocks until cancelled.
type step func(kinds []string) ([]l4l.Task, error)

type fakeAPI struct {
	clock   *fakeClock
	mu      sync.Mutex
	scripts map[string][]step
	// fallback answers calls past the end of a script; nil blocks.
	fallback func(uid string, n int) ([]l4l.Task, error)
	fetches  []fetchCall
	reports  []reportCall
	adds     [][]string
	addRes   l4l.AddResult
	// reportErr is returned by every ReportTask; reportBudget collects the
	// time each report call was given.
	reportErr    error
	reportBudget []time.Duration
	// addErrs are returned by successive AddAccounts calls (nil = success).
	addErrs []error
}

func (a *fakeAPI) FetchTasks(ctx context.Context, account string, kinds []string, limit int) ([]l4l.Task, error) {
	if limit != 1 {
		panic("engine must fetch one task at a time")
	}
	a.mu.Lock()
	n := 0
	for _, f := range a.fetches {
		if f.uid == account {
			n++
		}
	}
	a.fetches = append(a.fetches, fetchCall{account, append([]string(nil), kinds...), a.clock.Now()})
	var st step
	if sc := a.scripts[account]; n < len(sc) {
		st = sc[n]
	}
	fallback := a.fallback
	a.mu.Unlock()
	if st == nil && fallback != nil {
		st = func([]string) ([]l4l.Task, error) { return fallback(account, n) }
	}
	if st != nil {
		if tasks, err := st(kinds); tasks != nil || err != nil {
			return tasks, err
		}
	}
	<-ctx.Done()
	return nil, ctx.Err()
}

func (a *fakeAPI) ReportTask(ctx context.Context, jobID string, success, dead bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.reports = append(a.reports, reportCall{jobID, success, dead})
	if dl, ok := ctx.Deadline(); ok {
		a.reportBudget = append(a.reportBudget, time.Until(dl))
	}
	return a.reportErr
}

func (a *fakeAPI) AddAccounts(ctx context.Context, uids []string) (l4l.AddResult, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.adds = append(a.adds, append([]string(nil), uids...))
	if len(a.addErrs) > 0 {
		err := a.addErrs[0]
		a.addErrs = a.addErrs[1:]
		if err != nil {
			return l4l.AddResult{}, err
		}
	}
	return a.addRes, nil
}

func (a *fakeAPI) fetchesFor(uid string) []fetchCall {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []fetchCall
	for _, f := range a.fetches {
		if f.uid == uid {
			out = append(out, f)
		}
	}
	return out
}

func (a *fakeAPI) reportList() []reportCall {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]reportCall(nil), a.reports...)
}

func (a *fakeAPI) addList() [][]string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([][]string(nil), a.adds...)
}

type performCall struct {
	uid, kind, obj string
}

// fakeWorker routes to the test env so each test decides the outcomes.
type fakeWorker struct {
	acc vault.Account
	env *testEnv
}

func (w *fakeWorker) WhoAmI(ctx context.Context) (fb.Identity, error) {
	w.env.mu.Lock()
	f := w.env.whoami
	w.env.mu.Unlock()
	if f != nil {
		return f(w.acc.UID)
	}
	return fb.Identity{UID: w.acc.UID, Name: w.acc.Name}, nil
}

func (w *fakeWorker) Perform(ctx context.Context, kind, objectID, text string) fb.Result {
	w.env.mu.Lock()
	w.env.performs = append(w.env.performs, performCall{w.acc.UID, kind, objectID})
	f := w.env.perform
	w.env.mu.Unlock()
	if f != nil {
		return f(ctx, w.acc.UID, kind, objectID)
	}
	return fb.Result{Outcome: fb.Done}
}

type testEnv struct {
	t       *testing.T
	store   *vault.Store
	clock   *fakeClock
	sleeper *fakeSleeper
	api     *fakeAPI
	ring    *feed.Ring
	r       *Runner

	mu       sync.Mutex
	settings vault.Settings
	whoami   func(uid string) (fb.Identity, error)
	perform  func(ctx context.Context, uid, kind, obj string) fb.Result
	performs []performCall
}

var testStart = time.Date(2026, 12, 13, 10, 0, 0, 0, time.Local)

func newEnv(t *testing.T, accs ...vault.Account) *testEnv {
	t.Helper()
	store, err := vault.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	if err := store.SaveAccounts(accs); err != nil {
		t.Fatal(err)
	}
	clock := &fakeClock{wall: testStart}
	e := &testEnv{
		t:       t,
		store:   store,
		clock:   clock,
		sleeper: &fakeSleeper{clock: clock},
		api:     &fakeAPI{clock: clock, scripts: map[string][]step{}},
		ring:    feed.NewRing(),
	}
	s := vault.DefaultSettings()
	s.Kinds = append([]string(nil), allKinds...)
	s.DelayMinSec, s.DelayMaxSec = 1, 2
	s.DailyCap = 0
	e.settings = s
	e.r = NewRunner(Deps{
		API:       e.api,
		NewWorker: func(a vault.Account) Worker { return &fakeWorker{acc: a, env: e} },
		Settings: func() vault.Settings {
			e.mu.Lock()
			defer e.mu.Unlock()
			return e.settings
		},
		Store: store,
		Sink:  e.ring,
		Now:   clock.Now,
		Sleep: e.sleeper.Sleep,
		Rand:  rand.New(rand.NewSource(1)),
	})
	e.r.mono = clock.Mono
	t.Cleanup(func() {
		e.r.StopAll()
		e.waitIdle()
	})
	return e
}

// captureStatus records the account's status at the start of every sleep
// (i.e. while it waits) and returns a reader for the list.
func (e *testEnv) captureStatus() func() []AccountStatus {
	var mu sync.Mutex
	var out []AccountStatus
	e.sleeper.hook = func(ctx context.Context, uid string, d time.Duration) {
		st, _ := e.status(uid)
		mu.Lock()
		out = append(out, st)
		mu.Unlock()
	}
	return func() []AccountStatus {
		mu.Lock()
		defer mu.Unlock()
		return append([]AccountStatus(nil), out...)
	}
}

func (e *testEnv) setSettings(f func(*vault.Settings)) {
	e.mu.Lock()
	f(&e.settings)
	e.mu.Unlock()
}

func (e *testEnv) script(uid string, steps ...step) {
	e.api.mu.Lock()
	e.api.scripts[uid] = steps
	e.api.mu.Unlock()
}

func (e *testEnv) performList() []performCall {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]performCall(nil), e.performs...)
}

// waitIdle waits (bounded) for every account loop to exit.
func (e *testEnv) waitIdle() {
	e.t.Helper()
	done := make(chan struct{})
	go func() { e.r.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		e.t.Fatal("account loops did not exit")
	}
}

func (e *testEnv) status(uid string) (AccountStatus, bool) {
	for _, s := range e.r.Snapshot() {
		if s.UID == uid {
			return s, true
		}
	}
	return AccountStatus{}, false
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

func acct(uid string, login fb.LoginKind) vault.Account {
	return vault.Account{UID: uid, Name: "Name " + uid, Login: login, Secret: "secret-" + uid, Enabled: true}
}

func task(job, kind, obj string, reward float64) step {
	return func([]string) ([]l4l.Task, error) {
		return []l4l.Task{{JobID: job, Kind: kind, Network: "facebook", Target: "https://fb.com/" + obj,
			ObjectID: obj, Reward: reward}}, nil
	}
}

func apiErr(code string, reasons ...string) step {
	return func([]string) ([]l4l.Task, error) {
		return nil, &l4l.APIError{Code: code, Reasons: reasons}
	}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
