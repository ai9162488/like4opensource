package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"like4likes-tool/internal/fb"
	"like4likes-tool/internal/feed"
	"like4likes-tool/internal/l4l"
	"like4likes-tool/internal/netx"
	"like4likes-tool/internal/vault"
)

// reactionKinds share one Facebook limit: blocking one blocks them all.
var reactionKinds = []string{"like", "love", "care", "haha", "wow", "sad", "angry"}

// loop is the state one account run keeps between cycles. It is owned by
// the run's goroutine.
type loop struct {
	acc        vault.Account
	name       string
	w          Worker
	isPage     bool
	checkedAt  time.Time     // last good login check (zero: due now)
	netFails   int           // consecutive network failures
	failStreak int           // consecutive Failed outcomes
	badReqs    int           // consecutive BAD_REQUEST answers to a fetch
	badBase    time.Duration // job delay drawn at the first of them (doubled after)
	day        string
	earned     float64
	jobs       int
}

// next says what the loop does after a cycle.
type next struct {
	stop  bool          // the run ends (any final state is already set)
	delay time.Duration // pacing pause, slot kept
	wait  time.Duration // longer wait, slot released
	state string        // status during wait
	note  string
}

func (r *Runner) runAccount(ctx context.Context, a *acctRun, h *runHandle, acc vault.Account, prev chan struct{}) {
	defer r.finish(a, h)
	if prev != nil {
		<-prev // the account's previous loop is still finishing its last job
	}
	if ctx.Err() != nil {
		return
	}
	lp := &loop{acc: acc, name: acc.Name, w: r.d.NewWorker(acc), isPage: acc.IsPage}
	for ctx.Err() == nil {
		if !r.pool.tryAcquire() {
			r.update(a, h, func(s *AccountStatus) {
				if s.State == Running || s.State == Ready {
					s.State, s.Note, s.Progress = Ready, "Queued", 0
				}
			})
			if r.pool.acquire(ctx) != nil {
				return
			}
		}
		r.update(a, h, func(s *AccountStatus) {
			if s.State == Ready {
				s.State, s.Note = Running, ""
			}
		})
		n := r.runCycle(ctx, a, h, lp)
		if n.delay > 0 && !n.stop && ctx.Err() == nil {
			_ = r.d.Sleep(ctx, n.delay)
		}
		r.pool.release()
		if n.stop || ctx.Err() != nil {
			return
		}
		if n.wait > 0 {
			until := r.d.Now().Add(n.wait)
			r.update(a, h, func(s *AccountStatus) {
				s.State, s.Note, s.WaitUntil = n.state, n.note, until
				s.CurrentKind, s.CurrentTarget, s.Progress = "", "", 0
			})
			if r.d.Sleep(ctx, n.wait) != nil {
				return
			}
			// The wait is over: drop the expired countdown so the account
			// shows Queued / Running again instead of a stale wait.
			r.update(a, h, func(s *AccountStatus) {
				if !sticky(s.State) {
					s.State, s.Note, s.WaitUntil = Ready, "", time.Time{}
				}
			})
		}
	}
}

// finish runs when a loop exits. Problem states stay; others go back to Ready.
func (r *Runner) finish(a *acctRun, h *runHandle) {
	r.mu.Lock()
	if a.run == h {
		a.run = nil
		s := &a.status
		if !sticky(s.State) {
			s.State, s.Note = Ready, ""
		}
		s.CurrentKind, s.CurrentTarget, s.Progress, s.WaitUntil = "", "", 0, time.Time{}
	}
	if r.draining[h.uid] == h.done {
		delete(r.draining, h.uid)
	}
	r.mu.Unlock()
	h.cancel()
	close(h.done)
	r.wg.Done()
	r.changed()
}

// sticky states survive the end of a run: the user must act on them (Off is
// set by RunAll for disabled accounts and must not turn back into Ready).
func sticky(state string) bool {
	return loginDead(state) || state == ProxyFailed || state == NotAccepted || state == WrongAccount || state == Off
}

// WrongAccountNote explains a WrongAccount state; uid is the account the
// login really belongs to.
func WrongAccountNote(uid string) string {
	return fmt.Sprintf("This login belongs to another Facebook account (UID %s)", uid)
}

// Notes of the saved pauses.
const (
	noteFailPause      = "Paused after 10 failed jobs in a row"
	noteBadReqPause    = "like4likes rejected the request — will retry in 30 min"
	noteCheckingUpdate = "Checking for a tool update"
)

// halt ends the run in a problem state.
func (r *Runner) halt(a *acctRun, h *runHandle, state, note string) next {
	r.log().Info("engine: account stopped", "uid", h.uid, "state", state, "note", note)
	r.update(a, h, func(s *AccountStatus) {
		s.State, s.Note, s.WaitUntil = state, note, time.Time{}
		s.CurrentKind, s.CurrentTarget, s.Progress = "", "", 0
	})
	return next{stop: true}
}

// deadLoginState maps a dead login to the state the user sees.
func deadLoginState(login fb.LoginKind, note string) string {
	switch {
	case strings.Contains(strings.ToLower(note), "checkpoint"):
		return Checkpoint
	case login == fb.LoginCookie:
		return CookieExpired
	}
	return TokenExpired
}

// runCycle is cycle counted as in flight for update mode; in update mode it
// does nothing and ends the loop.
func (r *Runner) runCycle(ctx context.Context, a *acctRun, h *runHandle, lp *loop) next {
	if !r.beginCycle() {
		return next{stop: true}
	}
	defer r.endCycle()
	return r.cycle(ctx, a, h, lp)
}

// cycle does one turn while holding a work slot: login check when due, daily
// cap, one fetch, and the task if there is one.
func (r *Runner) cycle(ctx context.Context, a *acctRun, h *runHandle, lp *loop) next {
	now := r.d.Now()
	// A pause (also one saved before the app restarted) holds the account:
	// no login check, no fetch.
	if p := r.pausedNow(lp.acc.UID, now); !p.Until.IsZero() {
		return next{wait: p.Until.Sub(now), state: Paused, note: p.Note}
	}
	if lp.checkedAt.IsZero() || now.Sub(lp.checkedAt) >= loginEvery {
		if n, ok := r.checkLogin(ctx, a, h, lp, now); !ok {
			return n
		}
	}

	set := r.d.Settings()
	r.rollDay(a, h, lp, now)
	limit := set.DailyCap
	if lp.acc.DailyCap != nil {
		limit = *lp.acc.DailyCap
	}
	if limit > 0 && lp.jobs >= limit {
		midnight := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, now.Location())
		return next{wait: midnight.Sub(now), state: Waiting, note: "Daily limit reached"}
	}

	kinds := r.kindsFor(lp, set, now)
	if len(kinds) == 0 {
		return next{wait: noKindsWait, state: Waiting, note: "No job types available for this account"}
	}
	if until := r.pausedUntil(); until.After(now) {
		return next{wait: until.Sub(now), state: Waiting, note: "like4likes is busy"}
	}

	if d := r.recheckPause(now); d > 0 {
		return next{wait: d, state: Waiting, note: noteCheckingUpdate}
	}
	if r.Updating() { // update mode began during the login check
		return next{stop: true}
	}
	epoch := r.fetchEpoch()
	tasks, err := r.d.API.FetchTasks(ctx, lp.acc.UID, kinds, 1)
	var ae *l4l.APIError
	if err == nil || (errors.As(err, &ae) && ae.Code != l4l.CodeBadRequest) {
		lp.badReqs = 0 // like4likes understood the request
	}
	if err == nil || (errors.As(err, &ae) && ae.Code != l4l.CodeUpdateRequired) {
		r.fetchAnswered(epoch)
	}
	if err == nil && len(tasks) > 0 {
		// Even if Stop landed meanwhile: the task is ours now and is reported.
		return r.handleTask(ctx, a, h, lp, tasks[0], kinds)
	}
	if ctx.Err() != nil {
		return next{stop: true}
	}
	if err != nil {
		return r.fetchFailed(ctx, a, h, lp, err, epoch)
	}
	return next{wait: 20 * time.Second, state: Waiting, note: noteNoJobs}
}

// checkLogin runs WhoAmI. ok=false means the cycle ends with n.
func (r *Runner) checkLogin(ctx context.Context, a *acctRun, h *runHandle, lp *loop, now time.Time) (n next, ok bool) {
	id, err := lp.w.WhoAmI(ctx)
	switch {
	case ctx.Err() != nil:
		return next{stop: true}, false
	case err == nil && id.UID != "" && id.UID != lp.acc.UID:
		// Never fetch tasks (or earn) under an id the login does not own.
		return r.halt(a, h, WrongAccount, WrongAccountNote(id.UID)), false
	case err == nil:
		lp.checkedAt, lp.netFails, lp.isPage = now, 0, id.IsPage
		if id.Name != "" {
			lp.name = id.Name
		}
		return next{}, true
	case errors.Is(err, errBadProxy):
		return r.halt(a, h, ProxyFailed, "Invalid proxy"), false
	case errors.Is(err, fb.ErrLoginDead):
		return r.halt(a, h, deadLoginState(lp.acc.Login, err.Error()), "Update the login to continue"), false
	case netx.IsNetFailure(err):
		lp.netFails++
		if lp.netFails >= maxNetFails {
			return r.halt(a, h, ProxyFailed, "Proxy or network failed 3 times in a row"), false
		}
		return next{wait: r.jobDelay(), state: Waiting, note: "Network error, retrying"}, false
	}
	r.log().Warn("engine: login check failed", "uid", lp.acc.UID, "err", err)
	if n, paused := r.countFailure(lp); paused {
		return n, false
	}
	return next{wait: retryWait, state: Waiting, note: "Login check failed, retrying"}, false
}

// countFailure adds one Failed outcome; ten in a row pause the account
// for 30 minutes (saved, so a restart keeps the pause).
func (r *Runner) countFailure(lp *loop) (next, bool) {
	lp.netFails = 0
	lp.failStreak++
	if lp.failStreak < maxFailStreak {
		return next{}, false
	}
	lp.failStreak = 0
	r.pauseAccount(lp.acc.UID, r.d.Now().Add(failPauseFor), noteFailPause)
	return next{wait: failPauseFor, state: Paused, note: noteFailPause}, true
}

// badRequest backs off after a BAD_REQUEST answer: the wait doubles with
// each one in a row (starting at the job delay, at most 30 minutes); the
// fifth in a row pauses the account for 30 minutes.
func (r *Runner) badRequest(lp *loop) next {
	lp.badReqs++
	if lp.badReqs >= maxBadRequests {
		lp.badReqs = 0
		r.pauseAccount(lp.acc.UID, r.d.Now().Add(failPauseFor), noteBadReqPause)
		return next{wait: failPauseFor, state: Paused, note: noteBadReqPause}
	}
	if lp.badReqs == 1 {
		lp.badBase = r.jobDelay()
	}
	wait := lp.badBase << (lp.badReqs - 1)
	if wait > failPauseFor || wait <= 0 {
		wait = failPauseFor
	}
	return next{wait: wait, state: Waiting, note: "Request rejected by like4likes"}
}

// rollDay reloads today's counters when the local day changes.
func (r *Runner) rollDay(a *acctRun, h *runHandle, lp *loop, now time.Time) {
	day := dayKey(now)
	if day == lp.day {
		return
	}
	lp.day, lp.earned, lp.jobs = day, 0, 0
	if r.d.Store != nil {
		if ds, err := r.d.Store.DayStats(day); err == nil {
			lp.earned, lp.jobs = ds.ByUID[lp.acc.UID], ds.JobsByUID[lp.acc.UID]
		}
	}
	earned, jobs := lp.earned, lp.jobs
	r.update(a, h, func(s *AccountStatus) { s.EarnedToday, s.JobsToday = earned, jobs })
}

// kindsFor = the account's own list when set (it replaces the settings list,
// ruling R13), otherwise the settings list; ∩ what the login can do, minus
// kinds blocked by Facebook. Order follows the chosen list.
func (r *Runner) kindsFor(lp *loop, set vault.Settings, now time.Time) []string {
	wanted := set.Kinds
	if len(lp.acc.Kinds) > 0 {
		wanted = lp.acc.Kinds
	}
	supported := fb.Supports(lp.acc.Login, lp.isPage)
	blocked := r.blockedNow(lp.acc.UID, now)
	out := make([]string, 0, len(wanted))
	for _, k := range wanted {
		if !has(supported, k) || has(out, k) || blocked[k] {
			continue
		}
		out = append(out, k)
	}
	return out
}

func has(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// fetchFailed applies the like4likes wait rules to a failed fetch.
func (r *Runner) fetchFailed(ctx context.Context, a *acctRun, h *runHandle, lp *loop, err error, epoch int) next {
	uid := lp.acc.UID
	var ae *l4l.APIError
	if !errors.As(err, &ae) {
		r.log().Warn("engine: fetch failed", "uid", uid, "err", err)
		return next{wait: retryWait, state: Waiting, note: "like4likes did not answer"}
	}
	switch ae.Code {
	case l4l.CodeEmpty:
		return next{wait: ae.Wait(), state: Waiting, note: emptyNote(ae.Reasons)}
	case l4l.CodeWait:
		if has(ae.Reasons, l4l.ReasonUnderReview) {
			return next{wait: ae.Wait(), state: PendingReview, note: "Under review"}
		}
		return next{wait: ae.Wait(), state: Waiting, note: "like4likes asked to wait"}
	case l4l.CodeBusy:
		r.pauseAll(r.d.Now().Add(ae.Wait()))
		return next{wait: ae.Wait(), state: Waiting, note: "like4likes is busy"}
	case l4l.CodeAccountInvalid:
		if r.autoAddedBefore(uid) {
			return r.halt(a, h, NotAccepted, "like4likes did not accept this account")
		}
		res, aerr := r.d.API.AddAccounts(ctx, []string{uid})
		if ctx.Err() != nil {
			return next{stop: true}
		}
		if aerr != nil {
			// Not counted as the one auto add: it is tried again next time.
			r.log().Warn("engine: auto add failed", "uid", uid, "err", aerr)
			if r.applyGlobal(aerr) {
				return next{stop: true}
			}
		} else {
			r.setAutoAdded(uid)
			if has(res.Invalid, uid) {
				return r.halt(a, h, NotAccepted, "like4likes rejected this account")
			}
		}
		return next{wait: invalidWait, state: PendingReview, note: "Sent to like4likes for review"}
	case l4l.CodeAccountLocked, l4l.CodeDenied:
		r.blockAll(ae.Code)
		return next{stop: true}
	case l4l.CodeUpdateRequired:
		return r.updateRequired(ctx, epoch, ae.Generation)
	}
	// BAD_REQUEST, EXPIRED or unknown: log, drop the call, go on after a pause.
	r.log().Warn("engine: fetch rejected", "uid", uid, "err", ae)
	if ae.Code == l4l.CodeBadRequest {
		return r.badRequest(lp)
	}
	return next{wait: r.jobDelay(), state: Waiting, note: "Request rejected by like4likes"}
}

// handleTask performs one task and reports it at most once.
func (r *Runner) handleTask(ctx context.Context, a *acctRun, h *runHandle, lp *loop, t l4l.Task, kinds []string) next {
	if !r.claim(t.JobID) {
		r.log().Info("engine: job already handled", "uid", lp.acc.UID, "job", t.JobID)
		return next{delay: r.jobDelay()}
	}
	received := r.mono()
	r.update(a, h, func(s *AccountStatus) {
		s.State, s.Note, s.WaitUntil = Running, "", time.Time{}
		s.CurrentKind, s.CurrentTarget, s.Progress = t.Kind, t.Target, 0.25
	})

	var res fb.Result
	skipNote := ""
	switch {
	case ctx.Err() != nil: // stopped between fetch and start: report it undone
		skipNote = "Stopped before the job started"
	case !has(kinds, t.Kind): // R9: never perform what this login cannot do
		skipNote = "Job type not available for this account"
	case t.ObjectID == "":
		skipNote = "Target not recognised"
	default:
		r.update(a, h, func(s *AccountStatus) { s.Progress = 0.5 })
		res = r.perform(ctx, lp.w, t)
		switch res.Outcome {
		case fb.Done, fb.TargetGone, fb.Blocked, fb.LoginDead, fb.NetFail, fb.Failed:
		default:
			res.Outcome = fb.Failed
		}
	}

	ev := feed.Event{UID: lp.acc.UID, Name: lp.name, Kind: t.Kind, Target: t.Target}
	outcome := "failed"
	if left := reportDeadline - (r.mono() - received); left <= 0 {
		// Too old: like4likes may have handed it to someone else already.
		outcome, ev.Type, ev.Note = "skipped", feed.TypeSkipped, "Too late to report"
	} else {
		r.update(a, h, func(s *AccountStatus) { s.Progress = 0.9 })
		// The report call itself must also end inside the 10-minute window.
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), min(reportTimeout, left))
		err := r.d.API.ReportTask(rctx, t.JobID, res.Outcome == fb.Done, res.Outcome == fb.TargetGone)
		cancel()
		r.applyGlobal(err)
		switch {
		case skipNote != "":
			outcome, ev.Type, ev.Note = "skipped", feed.TypeSkipped, skipNote
		case err != nil:
			r.log().Warn("engine: report failed", "uid", lp.acc.UID, "job", t.JobID, "err", err)
			outcome, ev.Type, ev.Note = "skipped", feed.TypeSkipped, "Report not accepted"
			if res.Outcome != fb.Done {
				outcome, ev.Type, ev.Note = "failed", feed.TypeFailed, res.Note
			}
		case res.Outcome == fb.Done:
			outcome, ev.Type, ev.Amount = "done", feed.TypeDone, t.Reward/1000
		default:
			ev.Type, ev.Note = feed.TypeFailed, failNote(res)
		}
	}
	r.record(a, h, lp, outcome, ev)

	if skipNote != "" {
		return next{delay: r.jobDelay()}
	}
	switch res.Outcome {
	case fb.Done, fb.TargetGone:
		lp.netFails, lp.failStreak = 0, 0
	case fb.Blocked:
		lp.netFails = 0
		hit := []string{t.Kind}
		if has(reactionKinds, t.Kind) {
			hit = reactionKinds
		}
		r.blockKinds(lp.acc.UID, hit, r.d.Now().Add(kindBlockFor))
	case fb.LoginDead:
		return r.halt(a, h, deadLoginState(lp.acc.Login, res.Note), "Update the login to continue")
	case fb.NetFail:
		lp.netFails++
		if lp.netFails >= maxNetFails {
			return r.halt(a, h, ProxyFailed, "Proxy or network failed 3 times in a row")
		}
	case fb.Failed:
		if n, paused := r.countFailure(lp); paused {
			return n
		}
	}
	return next{delay: r.jobDelay()}
}

// applyGlobal applies the account-wide codes a report or add call can return:
// DENIED / ACCOUNT_LOCKED stop everything (returns true), BUSY pauses everyone.
func (r *Runner) applyGlobal(err error) bool {
	var ae *l4l.APIError
	if err == nil || !errors.As(err, &ae) || errors.Is(err, context.Canceled) {
		return false
	}
	switch ae.Code {
	case l4l.CodeAccountLocked, l4l.CodeDenied:
		r.blockAll(ae.Code)
		return true
	case l4l.CodeBusy:
		r.pauseAll(r.d.Now().Add(ae.Wait()))
	}
	return false
}

func failNote(res fb.Result) string {
	if res.Note != "" {
		return res.Note
	}
	return res.Outcome.String()
}

// perform runs the task with a context that survives Stop for r.grace, so a
// job in flight can finish and be reported.
func (r *Runner) perform(ctx context.Context, w Worker, t l4l.Task) fb.Result {
	pctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	stop := context.AfterFunc(ctx, func() {
		timer := time.NewTimer(r.grace)
		defer timer.Stop()
		select {
		case <-timer.C:
			cancel()
		case <-pctx.Done():
		}
	})
	defer stop()
	return w.Perform(pctx, t.Kind, t.ObjectID, t.Detail)
}

// record stores the outcome in today's stats, emits the feed event and
// refreshes the account's counters.
func (r *Runner) record(a *acctRun, h *runHandle, lp *loop, outcome string, ev feed.Event) {
	now := r.d.Now()
	ev.At = now
	if outcome == "done" {
		if day := dayKey(now); day != lp.day { // finished just after midnight
			lp.day, lp.earned, lp.jobs = day, 0, 0
		}
		lp.earned += ev.Amount
		lp.jobs++
	}
	if r.d.Store != nil {
		if err := r.d.Store.AddEarning(dayKey(now), lp.acc.UID, ev.Amount, outcome); err != nil {
			r.log().Warn("engine: save stats", "uid", lp.acc.UID, "err", err)
		}
	}
	if r.d.Sink != nil {
		r.d.Sink.Emit(ev)
	}
	r.clearEmitted(a, h)
	earned, jobs := lp.earned, lp.jobs
	r.update(a, h, func(s *AccountStatus) {
		s.EarnedToday, s.JobsToday = earned, jobs
		s.CurrentKind, s.CurrentTarget, s.Progress = "", "", 0
	})
}
