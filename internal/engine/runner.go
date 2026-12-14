// Package engine runs the Facebook accounts: one loop per account fetches a
// like4likes task, performs it on Facebook, reports it and waits, following
// the like4likes wait rules. At most Settings().Parallel accounts work at once;
// the others queue in round-robin order.
package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand"
	"sync"
	"sync/atomic"
	"time"

	"like4likes-tool/internal/fb"
	"like4likes-tool/internal/feed"
	"like4likes-tool/internal/l4l"
	"like4likes-tool/internal/netx"
	"like4likes-tool/internal/vault"
)

// TaskAPI is the part of the like4likes client the engine uses.
type TaskAPI interface {
	FetchTasks(ctx context.Context, account string, kinds []string, limit int) ([]l4l.Task, error)
	ReportTask(ctx context.Context, jobID string, success, dead bool) error
	AddAccounts(ctx context.Context, uids []string) (l4l.AddResult, error)
}

// Worker does the Facebook side for one account. One Worker is built per
// account run and reused for the whole run (it keeps per-login state).
type Worker interface {
	WhoAmI(ctx context.Context) (fb.Identity, error)
	Perform(ctx context.Context, kind, objectID, text string) fb.Result
}

// Deps are the engine's collaborators. Nil Now / Sleep / Rand / NewWorker /
// Sink get working defaults.
type Deps struct {
	API       TaskAPI
	NewWorker func(vault.Account) Worker
	Settings  func() vault.Settings
	Store     *vault.Store
	Sink      feed.Sink
	Now       func() time.Time
	Sleep     func(ctx context.Context, d time.Duration) error
	Rand      *rand.Rand
	// Recheck is asked after like4likes answered UPDATE_REQUIRED; sent is the
	// generation the refused request carried ("" when unknown). It re-reads
	// the release manifest and reports whether the generation the tool sends
	// has changed, so one retry can succeed (changed=true). changed=false with
	// no error means the tool really is outdated: update mode starts. A
	// non-nil error means "could not tell": fetching backs off 60 s and tries
	// again, no update mode. Nil Recheck: UPDATE_REQUIRED means update mode.
	Recheck func(ctx context.Context, sent string) (changed bool, err error)
}

// Timing rules (spec §4–§6).
const (
	loginEvery     = 30 * time.Minute
	reportDeadline = 10 * time.Minute
	performGrace   = 20 * time.Second
	reportTimeout  = 20 * time.Second
	kindBlockFor   = 6 * time.Hour
	failPauseFor   = 30 * time.Minute
	noKindsWait    = 60 * time.Second
	retryWait      = 30 * time.Second
	recheckWait    = 60 * time.Second
	maxRechecks    = 3 // "changed" answers in a row before a 60 s back-off
	invalidWait    = 30 * time.Second
	maxNetFails    = 3
	maxFailStreak  = 10
	maxBadRequests = 5
	maxParallel    = 50
	claimKeep      = 30 * time.Minute
	claimPruneAt   = 4096
)

// Runner owns every account loop.
type Runner struct {
	d     Deps
	pool  *slotPool
	mono  func() time.Duration // monotonic elapsed time (report deadline)
	grace time.Duration        // how long a Perform may run on after Stop

	mu         sync.Mutex
	accts      map[string]*acctRun
	order      []string
	draining   map[string]chan struct{}        // removed accounts whose loop is still finishing
	blockCode  string                          // DENIED / ACCOUNT_LOCKED: everything stopped
	pauseUntil time.Time                       // BUSY: nobody fetches before this
	claimed    map[string]time.Duration        // job id -> mono time it was taken
	autoAdded  map[string]bool                 // uids accounts/add accepted after ACCOUNT_INVALID
	blocks     map[string]map[string]time.Time // uid -> kind -> blocked until (wall clock)
	pauses     map[string]vault.Pause          // uid -> no fetch before Until (wall clock)
	listeners  []func()

	holdMu sync.Mutex // serialises holds.json writes (snapshot + write)

	// Update mode (UPDATE_REQUIRED). recheckMu serialises Recheck calls;
	// uMu guards the fields below it (taken after mu, never before).
	recheckMu  sync.Mutex
	uMu        sync.Mutex
	updating   bool
	inflight   int           // cycles that began before update mode (or none yet)
	idle       chan struct{} // closed once updating and inflight == 0
	idleClosed bool
	atUpdate   []string  // accounts running when update mode began
	epoch      int       // counts Recheck answers "generation changed"
	rechecks   int       // such answers since the last normal fetch answer
	recheckEnd time.Time // no fetch before this (Recheck could not tell)

	wg      sync.WaitGroup
	randMu  sync.Mutex
	pending atomic.Bool
	cbMu    sync.Mutex
}

// acctRun is the runner's record of one account. Fields are guarded by Runner.mu.
type acctRun struct {
	acc      vault.Account
	status   AccountStatus
	run      *runHandle // nil when no loop is alive
	lastEmit string     // state+note of the last wait/state feed event
}

// runHandle is one loop of an account.
type runHandle struct {
	uid      string
	cancel   context.CancelFunc
	done     chan struct{}
	stopping bool
}

type ctxKey struct{}

// accountUID returns the account a context belongs to ("" outside a loop).
// Deps.Sleep and TaskAPI fakes use it to tell accounts apart.
func accountUID(ctx context.Context) string {
	s, _ := ctx.Value(ctxKey{}).(string)
	return s
}

// NewRunner builds a runner; nothing runs until RunAll or Start.
func NewRunner(d Deps) *Runner {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Sleep == nil {
		d.Sleep = sleepCtx
	}
	if d.Rand == nil {
		d.Rand = rand.New(rand.NewSource(time.Now().UnixNano()))
	}
	if d.NewWorker == nil {
		d.NewWorker = NewWorker
	}
	if d.Settings == nil {
		d.Settings = vault.DefaultSettings
	}
	start := time.Now()
	r := &Runner{
		d:         d,
		mono:      func() time.Duration { return time.Since(start) },
		grace:     performGrace,
		accts:     map[string]*acctRun{},
		draining:  map[string]chan struct{}{},
		claimed:   map[string]time.Duration{},
		autoAdded: map[string]bool{},
		blocks:    map[string]map[string]time.Time{},
		pauses:    map[string]vault.Pause{},
		idle:      make(chan struct{}),
	}
	r.pool = &slotPool{limit: r.parallel}
	r.loadHolds()
	return r
}

// loadHolds restores the kind blocks and pauses saved by an earlier run,
// dropping the ones that have ended.
func (r *Runner) loadHolds() {
	if r.d.Store == nil {
		return
	}
	h, err := r.d.Store.LoadHolds()
	if err != nil {
		r.log().Warn("engine: load holds", "err", err)
	}
	now := r.d.Now()
	for uid, kinds := range h.Blocks {
		for k, until := range kinds {
			if now.Before(until) {
				if r.blocks[uid] == nil {
					r.blocks[uid] = map[string]time.Time{}
				}
				r.blocks[uid][k] = capUntil(until, now, kindBlockFor)
			}
		}
	}
	for uid, p := range h.Pauses {
		if now.Before(p.Until) {
			p.Until = capUntil(p.Until, now, failPauseFor)
			r.pauses[uid] = p
		}
	}
}

// capUntil keeps a hold end at most max after now. No hold is ever set
// longer than that, so a later end only comes from a clock set back or a
// damaged holds.json; the account must not stay held for days.
func capUntil(until, now time.Time, max time.Duration) time.Time {
	if limit := now.Add(max); until.After(limit) {
		return limit
	}
	return until
}

// saveHolds writes the current blocks and pauses (ended ones left out).
// Writes are serialised so an older snapshot never overwrites a newer one.
func (r *Runner) saveHolds() {
	if r.d.Store == nil {
		return
	}
	r.holdMu.Lock()
	defer r.holdMu.Unlock()
	now := r.d.Now()
	h := vault.Holds{Blocks: map[string]map[string]time.Time{}, Pauses: map[string]vault.Pause{}}
	r.mu.Lock()
	for uid, kinds := range r.blocks {
		for k, until := range kinds {
			if now.Before(until) {
				if h.Blocks[uid] == nil {
					h.Blocks[uid] = map[string]time.Time{}
				}
				h.Blocks[uid][k] = until
			}
		}
	}
	for uid, p := range r.pauses {
		if now.Before(p.Until) {
			h.Pauses[uid] = p
		}
	}
	r.mu.Unlock()
	if err := r.d.Store.SaveHolds(h); err != nil {
		r.log().Warn("engine: save holds", "err", err)
	}
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// errBadProxy marks an account whose proxy string cannot be used.
var errBadProxy = errors.New("engine: invalid proxy")

// NewWorker builds the real Facebook worker for an account: its own proxy
// (direct when empty), its fixed user agent and, for a token login, the
// session cookie the token came from.
func NewWorker(acc vault.Account) Worker {
	p, err := netx.ParseProxy(acc.Proxy)
	if err != nil {
		return badProxyWorker{}
	}
	return fb.NewSession(acc.Login, acc.Secret, acc.UA, netx.NewClient(p, 30*time.Second)).WithCookie(acc.Cookie)
}

// SameLogin reports whether two saved copies of an account log in the same
// way (same login kind, secret and session cookie).
func SameLogin(a, b vault.Account) bool {
	return a.Login == b.Login && a.Secret == b.Secret && a.Cookie == b.Cookie
}

// badProxyWorker stands in for a session whose proxy failed to parse.
type badProxyWorker struct{}

func (badProxyWorker) WhoAmI(context.Context) (fb.Identity, error) { return fb.Identity{}, errBadProxy }

func (badProxyWorker) Perform(context.Context, string, string, string) fb.Result {
	return fb.Result{Outcome: fb.NetFail, Note: "invalid proxy"}
}

func (r *Runner) log() *slog.Logger {
	if r.d.Store != nil {
		if l := r.d.Store.Logger(); l != nil {
			return l
		}
	}
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func (r *Runner) parallel() int {
	n := r.d.Settings().Parallel
	if n < 1 {
		return 1
	}
	if n > maxParallel {
		return maxParallel
	}
	return n
}

func (r *Runner) loadAccounts() []vault.Account {
	if r.d.Store == nil {
		return nil
	}
	accs, err := r.d.Store.LoadAccounts()
	if err != nil {
		r.log().Warn("engine: load accounts", "err", err)
	}
	return accs
}

// today returns the current day's stats (zero values when unavailable).
func (r *Runner) today() vault.DayStats {
	if r.d.Store == nil {
		return vault.DayStats{}
	}
	ds, err := r.d.Store.DayStats(dayKey(r.d.Now()))
	if err != nil {
		r.log().Warn("engine: read day stats", "err", err)
	}
	return ds
}

func dayKey(t time.Time) string { return t.Format("2006-01-02") }

// RunAll clears a global block and starts every enabled account whose login
// is not known to be dead. Accounts beyond Settings().Parallel queue.
func (r *Runner) RunAll() {
	accs := r.loadAccounts()
	ds := r.today()
	r.mu.Lock()
	r.blockCode = ""
	for _, acc := range accs {
		a := r.ensureLocked(acc, ds)
		running := a.run != nil && !a.run.stopping
		switch {
		case running:
		case !acc.Enabled || acc.State == Off:
			a.acc = acc
			a.status.State, a.status.Note = Off, ""
		case loginDead(acc.State) || acc.State == WrongAccount:
			a.acc = acc
			a.status.State, a.status.Note = acc.State, acc.StateNote
		case (loginDead(a.status.State) || a.status.State == WrongAccount) && SameLogin(a.acc, acc):
			// Dead (or someone else's) in this session and not updated since: leave it.
		default:
			r.startLocked(a, acc)
		}
	}
	r.mu.Unlock()
	r.changed()
}

// Start runs the given accounts (whether or not RunAll is on). Unknown uids
// are ignored; accounts already running are left alone.
func (r *Runner) Start(uids ...string) {
	byUID := map[string]vault.Account{}
	for _, acc := range r.loadAccounts() {
		byUID[acc.UID] = acc
	}
	ds := r.today()
	r.mu.Lock()
	r.blockCode = ""
	for _, uid := range uids {
		acc, ok := byUID[uid]
		if !ok {
			continue
		}
		r.startLocked(r.ensureLocked(acc, ds), acc)
	}
	r.mu.Unlock()
	r.changed()
}

// Stop ends the given accounts' loops: waits and fetches stop at once, a job
// being performed finishes (at most 20 s) and is reported first.
func (r *Runner) Stop(uids ...string) {
	r.mu.Lock()
	for _, uid := range uids {
		if a, ok := r.accts[uid]; ok {
			stopLocked(a)
		}
	}
	r.mu.Unlock()
	r.changed()
}

// StopAll stops every account loop.
func (r *Runner) StopAll() {
	r.mu.Lock()
	for _, a := range r.accts {
		stopLocked(a)
	}
	r.mu.Unlock()
	r.changed()
}

// Remove stops the accounts and forgets them.
func (r *Runner) Remove(uids ...string) {
	r.mu.Lock()
	for _, uid := range uids {
		a, ok := r.accts[uid]
		if !ok {
			continue
		}
		if a.run != nil {
			stopLocked(a)
			r.draining[uid] = a.run.done
		}
		delete(r.accts, uid)
		for i, u := range r.order {
			if u == uid {
				r.order = append(r.order[:i:i], r.order[i+1:]...)
				break
			}
		}
	}
	r.mu.Unlock()
	r.changed()
}

// Wait blocks until every account loop has exited. Call it after StopAll
// (e.g. on app exit); never from an OnChange callback.
func (r *Runner) Wait() { r.wg.Wait() }

// Snapshot returns the status of every known account, in the order they
// were first seen. Safe to call at any time.
func (r *Runner) Snapshot() []AccountStatus {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]AccountStatus, 0, len(r.order))
	for _, uid := range r.order {
		out = append(out, r.accts[uid].status)
	}
	return out
}

// OnChange registers a callback run after state changes. Calls are
// coalesced, serialised and made from a separate goroutine.
func (r *Runner) OnChange(f func()) {
	if f == nil {
		return
	}
	r.mu.Lock()
	r.listeners = append(r.listeners, f)
	r.mu.Unlock()
}

// Updating reports whether update mode is on: like4likes refused this tool
// version and the generation did not change after a re-check. No account
// fetches any more; jobs in hand finish and are reported.
func (r *Runner) Updating() bool {
	r.uMu.Lock()
	defer r.uMu.Unlock()
	return r.updating
}

// UpdateIdle returns a channel that closes once update mode is on and no
// account is in the middle of a cycle (fetch, job, report). It never closes
// when update mode is never entered.
func (r *Runner) UpdateIdle() <-chan struct{} {
	r.uMu.Lock()
	defer r.uMu.Unlock()
	return r.idle
}

// RunningAtUpdate lists the accounts whose loops were alive when update mode
// began (in the order they were first seen), so the app can start them again
// after the update. Nil before update mode.
func (r *Runner) RunningAtUpdate() []string {
	r.uMu.Lock()
	defer r.uMu.Unlock()
	return append([]string(nil), r.atUpdate...)
}

// EnterUpdateMode is update mode started by the app (it found a mandatory
// update itself, at startup or in its periodic check). Same effect as an
// UPDATE_REQUIRED answer: no account fetches again, jobs in hand finish and
// are reported, then UpdateIdle closes. Calling it again does nothing.
func (r *Runner) EnterUpdateMode() { r.enterUpdateMode() }

// ExitUpdateMode ends update mode without an update: the owner withdrew the
// release while the app waited to install it. Accounts fetch again once
// started; a later EnterUpdateMode works as the first one (fresh
// UpdateIdle). Doing nothing when update mode is off.
func (r *Runner) ExitUpdateMode() {
	r.mu.Lock()
	r.uMu.Lock()
	if !r.updating {
		r.uMu.Unlock()
		r.mu.Unlock()
		return
	}
	r.updating = false
	r.atUpdate = nil
	r.idle = make(chan struct{})
	r.idleClosed = false
	r.rechecks = 0
	r.recheckEnd = time.Time{}
	r.uMu.Unlock()
	r.mu.Unlock()
	r.log().Info("engine: update mode ended, no update to install")
	r.changed()
}

// enterUpdateMode stops all fetching (until ExitUpdateMode or the app restarts).
// Loops still working finish their cycle, then end.
func (r *Runner) enterUpdateMode() {
	r.mu.Lock()
	var running []string
	for _, uid := range r.order {
		if a := r.accts[uid]; a.run != nil && !a.run.stopping {
			running = append(running, uid)
		}
	}
	r.uMu.Lock()
	if r.updating {
		r.uMu.Unlock()
		r.mu.Unlock()
		return
	}
	r.updating = true
	r.atUpdate = running
	r.closeIdleLocked()
	r.uMu.Unlock()
	r.mu.Unlock()
	r.log().Warn("engine: like4likes requires a newer tool, no more fetching", "accounts", len(running))
	r.changed()
}

// closeIdleLocked closes the idle channel when update mode is on and nothing
// is in flight. uMu must be held.
func (r *Runner) closeIdleLocked() {
	if r.updating && r.inflight == 0 && !r.idleClosed {
		r.idleClosed = true
		close(r.idle)
	}
}

// beginCycle registers a cycle as in flight; false in update mode (the loop
// must end instead of fetching).
func (r *Runner) beginCycle() bool {
	r.uMu.Lock()
	defer r.uMu.Unlock()
	if r.updating {
		return false
	}
	r.inflight++
	return true
}

func (r *Runner) endCycle() {
	r.uMu.Lock()
	r.inflight--
	r.closeIdleLocked()
	r.uMu.Unlock()
}

// fetchEpoch is read before a fetch; fetchAnswered / updateRequired use it to
// tell a request sent with the old generation from one sent with the new.
func (r *Runner) fetchEpoch() int {
	r.uMu.Lock()
	defer r.uMu.Unlock()
	return r.epoch
}

// fetchAnswered re-arms the re-check once a fetch got a normal answer.
func (r *Runner) fetchAnswered(epoch int) {
	r.uMu.Lock()
	if epoch == r.epoch {
		r.rechecks = 0
	}
	r.uMu.Unlock()
}

// recheckPause is how long fetching waits because Recheck could not tell
// (zero when not).
func (r *Runner) recheckPause(now time.Time) time.Duration {
	r.uMu.Lock()
	defer r.uMu.Unlock()
	if r.recheckEnd.After(now) {
		return r.recheckEnd.Sub(now)
	}
	return 0
}

// updateRequired handles an UPDATE_REQUIRED answer to a fetch that began in
// the given epoch and carried generation sent. Recheck decides every time:
// generation changed => retry at once; unchanged => update mode; could not
// tell => back off 60 s (GlobalBlock shows UPDATE_REQUIRED meanwhile). After
// maxRechecks "changed" answers without a normal fetch answer in between the
// retries are paced at 60 s, so a manifest that keeps changing cannot make a
// tight loop.
func (r *Runner) updateRequired(ctx context.Context, epoch int, sent string) next {
	r.recheckMu.Lock()
	defer r.recheckMu.Unlock()
	if r.Updating() {
		return next{stop: true}
	}
	r.uMu.Lock()
	cur := r.epoch
	r.uMu.Unlock()
	if epoch < cur { // sent before another account's re-check changed the generation
		return next{}
	}
	if r.d.Recheck == nil {
		r.enterUpdateMode()
		return next{stop: true}
	}
	if d := r.recheckPause(r.d.Now()); d > 0 {
		return next{wait: d, state: Waiting, note: noteCheckingUpdate}
	}
	changed, err := r.d.Recheck(ctx, sent)
	switch {
	case ctx.Err() != nil:
		return next{stop: true}
	case err != nil:
		r.log().Warn("engine: update re-check failed", "err", err)
		return r.backOffRecheck()
	case !changed:
		r.enterUpdateMode()
		return next{stop: true}
	}
	r.uMu.Lock()
	r.epoch++
	r.rechecks++
	slow := r.rechecks >= maxRechecks
	r.uMu.Unlock()
	if slow {
		return r.backOffRecheck()
	}
	return next{}
}

func (r *Runner) backOffRecheck() next {
	r.uMu.Lock()
	r.recheckEnd = r.d.Now().Add(recheckWait)
	r.uMu.Unlock()
	r.changed()
	return next{wait: recheckWait, state: Waiting, note: noteCheckingUpdate}
}

// GlobalBlock reports a condition affecting every account: DENIED or
// ACCOUNT_LOCKED (until is zero: stopped until the user acts), or BUSY with
// the time the pause ends. ("", zero) when none.
func (r *Runner) GlobalBlock() (code string, until time.Time) {
	now := r.d.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.blockCode != "" {
		return r.blockCode, time.Time{}
	}
	if r.pauseUntil.After(now) {
		return l4l.CodeBusy, r.pauseUntil
	}
	r.uMu.Lock()
	end := r.recheckEnd
	r.uMu.Unlock()
	if end.After(now) {
		return l4l.CodeUpdateRequired, end
	}
	return "", time.Time{}
}

// ClearBlock forgets a DENIED / ACCOUNT_LOCKED stop (e.g. after a new token
// was connected). Accounts stay stopped until started again.
func (r *Runner) ClearBlock() {
	r.mu.Lock()
	r.blockCode = ""
	r.mu.Unlock()
	r.changed()
}

func (r *Runner) changed() {
	if !r.pending.CompareAndSwap(false, true) {
		return
	}
	go func() {
		r.cbMu.Lock()
		defer r.cbMu.Unlock()
		r.pending.Store(false)
		r.mu.Lock()
		ls := append([]func(){}, r.listeners...)
		r.mu.Unlock()
		for _, f := range ls {
			f()
		}
	}()
}

func (r *Runner) ensureLocked(acc vault.Account, ds vault.DayStats) *acctRun {
	if a, ok := r.accts[acc.UID]; ok {
		return a
	}
	a := &acctRun{acc: acc, status: AccountStatus{
		UID: acc.UID, State: Ready,
		EarnedToday: ds.ByUID[acc.UID], JobsToday: ds.JobsByUID[acc.UID],
	}}
	r.accts[acc.UID] = a
	r.order = append(r.order, acc.UID)
	return a
}

// startLocked launches a loop unless one is already running. A loop that is
// still finishing (stopped or removed) is waited for first, so one account
// never has two loops working at once.
func (r *Runner) startLocked(a *acctRun, acc vault.Account) {
	if a.run != nil && !a.run.stopping {
		return
	}
	var prev chan struct{}
	if a.run != nil {
		prev = a.run.done
	} else if d, ok := r.draining[acc.UID]; ok {
		prev = d
	}
	ctx, cancel := context.WithCancel(context.WithValue(context.Background(), ctxKey{}, acc.UID))
	h := &runHandle{uid: acc.UID, cancel: cancel, done: make(chan struct{})}
	a.run = h
	a.acc = acc
	a.lastEmit = ""
	a.status = AccountStatus{UID: acc.UID, State: Ready, Note: "Queued",
		EarnedToday: a.status.EarnedToday, JobsToday: a.status.JobsToday}
	r.wg.Add(1)
	go r.runAccount(ctx, a, h, acc, prev)
}

func stopLocked(a *acctRun) {
	if a.run != nil && !a.run.stopping {
		a.run.stopping = true
		a.run.cancel()
	}
}

// claim marks a job id as taken; false when it was taken before (or empty).
// The account that claims a job is the only one that may report it.
func (r *Runner) claim(jobID string) bool {
	if jobID == "" {
		return false
	}
	now := r.mono()
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.claimed[jobID]; ok {
		return false
	}
	if len(r.claimed) >= claimPruneAt {
		for id, at := range r.claimed {
			if now-at > claimKeep {
				delete(r.claimed, id)
			}
		}
	}
	r.claimed[jobID] = now
	return true
}

// autoAddedBefore reports whether accounts/add already accepted this uid
// after an ACCOUNT_INVALID answer (for the life of the process).
func (r *Runner) autoAddedBefore(uid string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.autoAdded[uid]
}

func (r *Runner) setAutoAdded(uid string) {
	r.mu.Lock()
	r.autoAdded[uid] = true
	r.mu.Unlock()
}

// blockKinds keeps kinds out of an account's requests until the given time.
// Blocks are kept per uid and saved, so Stop/Start, Remove and re-add or an
// app restart do not forget them.
func (r *Runner) blockKinds(uid string, kinds []string, until time.Time) {
	r.mu.Lock()
	m := r.blocks[uid]
	if m == nil {
		m = map[string]time.Time{}
		r.blocks[uid] = m
	}
	for _, k := range kinds {
		m[k] = until
	}
	r.mu.Unlock()
	r.saveHolds()
}

// pauseAccount keeps uid from fetching until the given time (saved, like
// the kind blocks).
func (r *Runner) pauseAccount(uid string, until time.Time, note string) {
	r.mu.Lock()
	r.pauses[uid] = vault.Pause{Until: until, Note: note}
	r.mu.Unlock()
	r.saveHolds()
}

// pausedNow returns the pause of uid that is still running (zero when none),
// dropping an ended one.
func (r *Runner) pausedNow(uid string, now time.Time) vault.Pause {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.pauses[uid]
	if !ok {
		return vault.Pause{}
	}
	if now.Before(p.Until) {
		p.Until = capUntil(p.Until, now, failPauseFor)
		r.pauses[uid] = p
		return p
	}
	delete(r.pauses, uid)
	return vault.Pause{}
}

// blockedNow returns the kinds still blocked for uid, dropping expired ones.
func (r *Runner) blockedNow(uid string, now time.Time) map[string]bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[string]bool{}
	for k, until := range r.blocks[uid] {
		if now.Before(until) {
			out[k] = true
			r.blocks[uid][k] = capUntil(until, now, kindBlockFor)
		} else {
			delete(r.blocks[uid], k)
		}
	}
	if len(r.blocks[uid]) == 0 {
		delete(r.blocks, uid)
	}
	return out
}

// clearEmitted lets the next wait/state event through (a job happened).
func (r *Runner) clearEmitted(a *acctRun, h *runHandle) {
	r.mu.Lock()
	if a.run == h {
		a.lastEmit = ""
	}
	r.mu.Unlock()
}

func (r *Runner) pauseAll(until time.Time) {
	r.mu.Lock()
	if until.After(r.pauseUntil) {
		r.pauseUntil = until
	}
	r.mu.Unlock()
	r.changed()
}

func (r *Runner) pausedUntil() time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.pauseUntil
}

// blockAll records a DENIED / ACCOUNT_LOCKED answer and stops everything.
func (r *Runner) blockAll(code string) {
	r.log().Warn("engine: like4likes refused the token, stopping all accounts", "code", code)
	r.mu.Lock()
	r.blockCode = code
	r.mu.Unlock()
	r.StopAll()
}

// jobDelay is a random pause in [DelayMinSec, DelayMaxSec].
func (r *Runner) jobDelay() time.Duration {
	s := r.d.Settings()
	lo, hi := s.DelayMinSec, s.DelayMaxSec
	if lo < 0 {
		lo = 0
	}
	if hi < lo {
		hi = lo
	}
	span := int64(hi-lo) * 1000
	r.randMu.Lock()
	ms := int64(lo)*1000 + r.d.Rand.Int63n(span+1)
	r.randMu.Unlock()
	if ms <= 0 {
		ms = 1000
	}
	return time.Duration(ms) * time.Millisecond
}

// slotPool hands out at most limit() work slots in strict FIFO order, so
// accounts that release and re-acquire go to the back of the queue.
type slotPool struct {
	limit   func() int
	mu      sync.Mutex
	inUse   int
	waiters []chan struct{}
}

// tryAcquire takes a slot only if one is free and nobody is queued.
func (p *slotPool) tryAcquire() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.waiters) == 0 && p.inUse < p.limit() {
		p.inUse++
		return true
	}
	return false
}

func (p *slotPool) acquire(ctx context.Context) error {
	if p.tryAcquire() {
		return nil
	}
	w := make(chan struct{})
	p.mu.Lock()
	p.waiters = append(p.waiters, w)
	p.grantLocked() // the limit may have grown
	p.mu.Unlock()
	select {
	case <-w:
		return nil
	case <-ctx.Done():
		p.mu.Lock()
		select {
		case <-w: // granted while cancelling: hand it on
			p.inUse--
		default:
			for i, x := range p.waiters {
				if x == w {
					p.waiters = append(p.waiters[:i:i], p.waiters[i+1:]...)
					break
				}
			}
		}
		p.grantLocked()
		p.mu.Unlock()
		return ctx.Err()
	}
}

func (p *slotPool) release() {
	p.mu.Lock()
	p.inUse--
	p.grantLocked()
	p.mu.Unlock()
}

func (p *slotPool) grantLocked() {
	for len(p.waiters) > 0 && p.inUse < p.limit() {
		w := p.waiters[0]
		p.waiters = p.waiters[1:]
		p.inUse++
		close(w)
	}
}

// update changes an account's status, but only while h is still its loop.
// It emits a feed event when the account enters a wait or problem state.
func (r *Runner) update(a *acctRun, h *runHandle, f func(s *AccountStatus)) {
	r.mu.Lock()
	if a.run != h {
		r.mu.Unlock()
		return
	}
	f(&a.status)
	nw := a.status
	name := a.acc.Name
	// One event per distinct wait/problem state: a repeated EMPTY (wait ends,
	// Ready, Running, EMPTY again) must not flood the feed.
	emit := false
	if nw.State != Running && nw.State != Ready {
		if key := nw.State + "\x00" + nw.Note; key != a.lastEmit {
			a.lastEmit, emit = key, true
		}
	}
	r.mu.Unlock()
	r.changed()
	if !emit || r.d.Sink == nil {
		return
	}
	typ := feed.TypeState
	if nw.State == Waiting || nw.State == PendingReview || nw.State == Paused {
		typ = feed.TypeWait
	}
	note := nw.State
	if nw.Note != "" {
		note = fmt.Sprintf("%s: %s", nw.State, nw.Note)
	}
	r.d.Sink.Emit(feed.Event{At: r.d.Now(), UID: nw.UID, Name: name, Note: note, Type: typ})
}
