package engine

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"like4likes-tool/internal/fb"
	"like4likes-tool/internal/feed"
	"like4likes-tool/internal/l4l"
	"like4likes-tool/internal/vault"
)

func netErr() error {
	return &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}
}

func durations(recs []sleepRec) []time.Duration {
	out := make([]time.Duration, len(recs))
	for i, r := range recs {
		out[i] = r.d
	}
	return out
}

func TestEmptyWaits20s(t *testing.T) {
	e := newEnv(t, acct("1001", fb.LoginToken))
	during := e.captureStatus()
	e.script("1001", apiErr(l4l.CodeEmpty, "avatar_missing", "name_not_english"))
	e.r.Start("1001")

	waitFor(t, "second fetch", func() bool { return len(e.api.fetchesFor("1001")) == 2 })
	recs := e.sleeper.forUID("1001")
	if len(recs) != 1 || recs[0].d != 20*time.Second {
		t.Fatalf("sleeps = %v, want [20s]", durations(recs))
	}
	st := during()[0]
	if st.State != Waiting || st.Note != "Add a profile picture; Use an English name" {
		t.Fatalf("status while waiting = %q / %q", st.State, st.Note)
	}
	if !st.WaitUntil.Equal(recs[0].start.Add(20 * time.Second)) {
		t.Fatalf("WaitUntil = %v, want %v", st.WaitUntil, recs[0].start.Add(20*time.Second))
	}
	// Once the wait is over the countdown is gone.
	if st, _ := e.status("1001"); st.State != Running || !st.WaitUntil.IsZero() {
		t.Fatalf("status after the wait = %q until %v", st.State, st.WaitUntil)
	}
}

func TestEmptyNotes(t *testing.T) {
	cases := []struct {
		reasons []string
		want    string
	}{
		{nil, "No jobs right now"},
		{[]string{"mystery"}, "No jobs right now"},
		{[]string{"following_list_hidden", "mystery"}, "Make your following list public"},
		{[]string{"account_under_review"}, "Under review"},
		{[]string{"account_die"}, "Facebook account is not usable"},
		{[]string{"no_suitable_jobs", "no_suitable_jobs"}, "No suitable jobs right now"},
	}
	for _, c := range cases {
		if got := emptyNote(c.reasons); got != c.want {
			t.Errorf("emptyNote(%v) = %q, want %q", c.reasons, got, c.want)
		}
	}
}

func TestWaitUsesRetryAfter(t *testing.T) {
	e := newEnv(t, acct("1001", fb.LoginToken))
	during := e.captureStatus()
	e.script("1001",
		func([]string) ([]l4l.Task, error) {
			return nil, &l4l.APIError{Code: l4l.CodeWait, HTTP: 429, RetryAfter: 45 * time.Second}
		},
		apiErr(l4l.CodeWait),
	)
	e.r.Start("1001")
	waitFor(t, "third fetch", func() bool { return len(e.api.fetchesFor("1001")) == 3 })
	got := durations(e.sleeper.forUID("1001"))
	if len(got) != 2 || got[0] != 45*time.Second || got[1] != 30*time.Second {
		t.Fatalf("sleeps = %v, want [45s 30s]", got)
	}
	for _, st := range during() {
		if st.State != Waiting {
			t.Fatalf("state while waiting = %q, want Waiting", st.State)
		}
	}
}

func TestUnderReviewSetsPending(t *testing.T) {
	e := newEnv(t, acct("1001", fb.LoginToken))
	during := e.captureStatus()
	e.script("1001", apiErr(l4l.CodeWait, l4l.ReasonUnderReview))
	e.r.Start("1001")
	waitFor(t, "second fetch", func() bool { return len(e.api.fetchesFor("1001")) == 2 })
	if st := during()[0]; st.State != PendingReview || st.Note != "Under review" {
		t.Fatalf("status = %q / %q, want %q", st.State, st.Note, PendingReview)
	}
	if got := durations(e.sleeper.forUID("1001")); len(got) != 1 || got[0] != 30*time.Second {
		t.Fatalf("sleeps = %v, want [30s]", got)
	}
}

func TestBusyPausesEveryone60s(t *testing.T) {
	e := newEnv(t, acct("A", fb.LoginToken), acct("B", fb.LoginToken))
	e.script("A", apiErr(l4l.CodeBusy))
	e.script("B", apiErr(l4l.CodeEmpty))
	held := make(chan struct{})
	var once sync.Once
	e.sleeper.hook = func(ctx context.Context, uid string, d time.Duration) {
		if uid == "A" && d == 60*time.Second {
			once.Do(func() { close(held) })
			<-ctx.Done() // keep A asleep (and the clock still) until the test ends
		}
	}
	e.r.Start("A")
	select {
	case <-held:
	case <-time.After(3 * time.Second):
		t.Fatal("A never paused for BUSY")
	}
	busyAt := e.api.fetchesFor("A")[0].at
	code, until := e.r.GlobalBlock()
	if code != l4l.CodeBusy || !until.Equal(busyAt.Add(60*time.Second)) {
		t.Fatalf("GlobalBlock = %q %v, want BUSY %v", code, until, busyAt.Add(60*time.Second))
	}

	e.r.Start("B")
	waitFor(t, "B fetch", func() bool { return len(e.api.fetchesFor("B")) >= 1 })
	b := e.sleeper.forUID("B")
	if len(b) == 0 || b[0].d != 60*time.Second {
		t.Fatalf("B sleeps = %v, want first 60s", durations(b))
	}
	if at := e.api.fetchesFor("B")[0].at; at.Before(until) {
		t.Fatalf("B fetched at %v, before the pause ended at %v", at, until)
	}
}

func TestDeniedStopsAll(t *testing.T) {
	for _, code := range []string{l4l.CodeDenied, l4l.CodeAccountLocked} {
		t.Run(code, func(t *testing.T) {
			e := newEnv(t, acct("A", fb.LoginToken), acct("B", fb.LoginToken))
			e.script("A", apiErr(code, l4l.ReasonUnderReview))
			// B's first fetch blocks until it is cancelled.
			e.r.Start("B")
			waitFor(t, "B fetching", func() bool { return len(e.api.fetchesFor("B")) == 1 })
			e.r.Start("A")
			waitFor(t, "global block", func() bool { c, _ := e.r.GlobalBlock(); return c == code })
			e.waitIdle() // every loop exits on its own
			if n := len(e.api.fetchesFor("B")); n != 1 {
				t.Fatalf("B fetched %d times, want 1", n)
			}
			for _, s := range e.r.Snapshot() {
				if s.State == Running {
					t.Fatalf("%s still Running", s.UID)
				}
			}
			if c, until := e.r.GlobalBlock(); c != code || !until.IsZero() {
				t.Fatalf("GlobalBlock = %q %v", c, until)
			}
			// RunAll clears the block.
			e.script("A")
			e.script("B")
			e.r.RunAll()
			if c, _ := e.r.GlobalBlock(); c != "" {
				t.Fatalf("block not cleared by RunAll: %q", c)
			}
		})
	}
}

func TestInvalidAutoAddsOnceThenStops(t *testing.T) {
	e := newEnv(t, acct("1001", fb.LoginToken))
	e.script("1001", apiErr(l4l.CodeAccountInvalid), apiErr(l4l.CodeAccountInvalid), apiErr(l4l.CodeAccountInvalid))
	var seen []string
	var mu sync.Mutex
	e.sleeper.hook = func(ctx context.Context, uid string, d time.Duration) {
		st, _ := e.status(uid)
		mu.Lock()
		seen = append(seen, st.State)
		mu.Unlock()
	}
	e.r.Start("1001")
	e.waitIdle()
	if adds := e.api.addList(); len(adds) != 1 || len(adds[0]) != 1 || adds[0][0] != "1001" {
		t.Fatalf("AddAccounts calls = %v, want one [1001]", adds)
	}
	mu.Lock()
	if len(seen) == 0 || seen[0] != PendingReview {
		t.Fatalf("states while waiting = %v, want PendingReview first", seen)
	}
	mu.Unlock()
	st, _ := e.status("1001")
	if st.State != NotAccepted {
		t.Fatalf("state = %q, want %q", st.State, NotAccepted)
	}
	if n := len(e.api.fetchesFor("1001")); n != 2 {
		t.Fatalf("fetches = %d, want 2", n)
	}

	// A manual restart must not auto-add again.
	e.r.Start("1001")
	e.waitIdle()
	if adds := e.api.addList(); len(adds) != 1 {
		t.Fatalf("AddAccounts called again: %v", adds)
	}
	if st, _ := e.status("1001"); st.State != NotAccepted {
		t.Fatalf("state after restart = %q", st.State)
	}
}

func TestReportsOnceSuccessAndDead(t *testing.T) {
	e := newEnv(t, acct("1001", fb.LoginToken))
	e.script("1001",
		task("j1", "like", "111_222", 2.5),
		task("j2", "follow", "333", 1),
		task("j1", "like", "111_222", 2.5), // handed out again: never redone or re-reported
	)
	e.perform = func(ctx context.Context, uid, kind, obj string) fb.Result {
		if obj == "333" {
			return fb.Result{Outcome: fb.TargetGone, Note: "gone"}
		}
		return fb.Result{Outcome: fb.Done}
	}
	e.r.Start("1001")
	waitFor(t, "fourth fetch", func() bool { return len(e.api.fetchesFor("1001")) == 4 })
	e.r.StopAll()
	e.waitIdle()

	want := []reportCall{{"j1", true, false}, {"j2", false, true}}
	got := e.api.reportList()
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("reports = %v, want %v", got, want)
	}
	if n := len(e.performList()); n != 2 {
		t.Fatalf("performs = %d, want 2", n)
	}
	day := testStart.Format("2006-01-02")
	ds, err := e.store.DayStats(day)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(ds.ByUID["1001"]-0.0025) > 1e-9 || ds.JobsByUID["1001"] != 1 || ds.Failed != 1 {
		t.Fatalf("stats = %+v", ds)
	}
	st, _ := e.status("1001")
	if math.Abs(st.EarnedToday-0.0025) > 1e-9 || st.JobsToday != 1 {
		t.Fatalf("status today = %v / %d", st.EarnedToday, st.JobsToday)
	}
	var done int
	for _, ev := range e.ring.ForUID("1001", 50) {
		if ev.Type == feed.TypeDone {
			done++
			if math.Abs(ev.Amount-0.0025) > 1e-9 || ev.Kind != "like" {
				t.Fatalf("done event = %+v", ev)
			}
		}
	}
	if done != 1 {
		t.Fatalf("done events = %d, want 1", done)
	}
}

func TestBlockedKindExcludedFor6h(t *testing.T) {
	e := newEnv(t, acct("1001", fb.LoginToken))
	e.perform = func(ctx context.Context, uid, kind, obj string) fb.Result {
		return fb.Result{Outcome: fb.Blocked, Note: "temporarily restricted"}
	}
	e.script("1001",
		task("j1", "love", "111_222", 1),
		func([]string) ([]l4l.Task, error) {
			e.clock.Advance(6*time.Hour + time.Second)
			return nil, &l4l.APIError{Code: l4l.CodeEmpty}
		},
	)
	e.r.Start("1001")
	waitFor(t, "third fetch", func() bool { return len(e.api.fetchesFor("1001")) == 3 })
	f := e.api.fetchesFor("1001")
	for _, k := range reactionList {
		if contains(f[1].kinds, k) {
			t.Fatalf("blocked reaction %q still requested: %v", k, f[1].kinds)
		}
	}
	if !contains(f[1].kinds, "follow") || !contains(f[1].kinds, "share") {
		t.Fatalf("non-reaction kinds dropped: %v", f[1].kinds)
	}
	if !contains(f[2].kinds, "like") || !contains(f[2].kinds, "love") {
		t.Fatalf("reactions not back after 6h: %v", f[2].kinds)
	}
	if r := e.api.reportList(); len(r) != 1 || r[0] != (reportCall{"j1", false, false}) {
		t.Fatalf("reports = %v", r)
	}
}

func TestProxyFailedAfterThreeNetFails(t *testing.T) {
	t.Run("perform", func(t *testing.T) {
		e := newEnv(t, acct("1001", fb.LoginToken))
		e.perform = func(ctx context.Context, uid, kind, obj string) fb.Result {
			return fb.Result{Outcome: fb.NetFail, Note: "proxy"}
		}
		e.script("1001", task("j1", "follow", "1", 1), task("j2", "follow", "2", 1),
			task("j3", "follow", "3", 1), task("j4", "follow", "4", 1))
		e.r.Start("1001")
		e.waitIdle()
		if st, _ := e.status("1001"); st.State != ProxyFailed {
			t.Fatalf("state = %q, want %q", st.State, ProxyFailed)
		}
		if n := len(e.api.fetchesFor("1001")); n != 3 {
			t.Fatalf("fetches = %d, want 3", n)
		}
		if r := e.api.reportList(); len(r) != 3 {
			t.Fatalf("reports = %v, want 3 failures", r)
		}
	})
	t.Run("login check", func(t *testing.T) {
		e := newEnv(t, acct("1001", fb.LoginToken))
		e.whoami = func(uid string) (fb.Identity, error) { return fb.Identity{}, netErr() }
		e.r.Start("1001")
		e.waitIdle()
		if st, _ := e.status("1001"); st.State != ProxyFailed {
			t.Fatalf("state = %q, want %q", st.State, ProxyFailed)
		}
		if n := len(e.api.fetchesFor("1001")); n != 0 {
			t.Fatalf("fetched %d times with a dead proxy", n)
		}
	})
	t.Run("streak resets", func(t *testing.T) {
		e := newEnv(t, acct("1001", fb.LoginToken))
		e.perform = func(ctx context.Context, uid, kind, obj string) fb.Result {
			if obj == "ok" {
				return fb.Result{Outcome: fb.Done}
			}
			return fb.Result{Outcome: fb.NetFail}
		}
		e.script("1001", task("j1", "follow", "x", 1), task("j2", "follow", "x", 1),
			task("j3", "follow", "ok", 1), task("j4", "follow", "x", 1), task("j5", "follow", "x", 1))
		e.r.Start("1001")
		waitFor(t, "sixth fetch", func() bool { return len(e.api.fetchesFor("1001")) == 6 })
		if st, _ := e.status("1001"); st.State == ProxyFailed {
			t.Fatal("non-consecutive NetFails stopped the account")
		}
	})
}

func TestLoginDeadStates(t *testing.T) {
	cases := []struct {
		name  string
		login fb.LoginKind
		err   error
		want  string
	}{
		{"token", fb.LoginToken, fmt.Errorf("%w (190)", fb.ErrLoginDead), TokenExpired},
		{"cookie", fb.LoginCookie, fb.ErrLoginDead, CookieExpired},
		{"checkpoint", fb.LoginCookie, fmt.Errorf("%w (Checkpoint required)", fb.ErrLoginDead), Checkpoint},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, acct("1001", c.login))
			e.whoami = func(string) (fb.Identity, error) { return fb.Identity{}, c.err }
			e.r.Start("1001")
			e.waitIdle()
			if st, _ := e.status("1001"); st.State != c.want {
				t.Fatalf("state = %q, want %q", st.State, c.want)
			}
		})
	}
	t.Run("perform", func(t *testing.T) {
		e := newEnv(t, acct("1001", fb.LoginToken))
		e.perform = func(context.Context, string, string, string) fb.Result {
			return fb.Result{Outcome: fb.LoginDead, Note: "checkpoint"}
		}
		e.script("1001", task("j1", "follow", "1", 1))
		e.r.Start("1001")
		e.waitIdle()
		if st, _ := e.status("1001"); st.State != Checkpoint {
			t.Fatalf("state = %q", st.State)
		}
		if r := e.api.reportList(); len(r) != 1 || r[0].success {
			t.Fatalf("reports = %v", r)
		}
		// RunAll skips accounts whose login is dead.
		e.r.RunAll()
		e.waitIdle()
		if n := len(e.api.fetchesFor("1001")); n != 1 {
			t.Fatalf("RunAll restarted a dead login (%d fetches)", n)
		}
	})
}

func TestFailedTenTimesPauses30Min(t *testing.T) {
	e := newEnv(t, acct("1001", fb.LoginToken))
	during := e.captureStatus()
	e.perform = func(context.Context, string, string, string) fb.Result { return fb.Result{Outcome: fb.Outcome(99)} }
	e.api.fallback = func(uid string, n int) ([]l4l.Task, error) {
		if n >= 10 {
			return nil, nil // block
		}
		return []l4l.Task{{JobID: fmt.Sprintf("j%d", n), Kind: "follow", ObjectID: "1"}}, nil
	}
	e.r.Start("1001")
	waitFor(t, "11th fetch", func() bool { return len(e.api.fetchesFor("1001")) == 11 })
	recs := e.sleeper.forUID("1001")
	if last := recs[len(recs)-1]; last.d != 30*time.Minute {
		t.Fatalf("last sleep = %v, want 30m", last.d)
	}
	if st := during(); st[len(st)-1].State != Paused {
		t.Fatalf("state while paused = %q, want %q", st[len(st)-1].State, Paused)
	}
}

func TestStaleTaskNotReported(t *testing.T) {
	cases := []struct {
		name string
		jump func(c *fakeClock)
	}{
		{"elapsed", func(c *fakeClock) { c.AdvanceMono(11 * time.Minute) }},
		// Wall clock set back while 11 real minutes pass: still too late.
		{"clock set back", func(c *fakeClock) {
			c.mu.Lock()
			c.wall = c.wall.Add(-time.Hour)
			c.mono += 11 * time.Minute
			c.mu.Unlock()
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, acct("1001", fb.LoginToken))
			e.perform = func(context.Context, string, string, string) fb.Result {
				c.jump(e.clock)
				return fb.Result{Outcome: fb.Done}
			}
			e.script("1001", task("j1", "follow", "1", 3))
			e.r.Start("1001")
			waitFor(t, "second fetch", func() bool { return len(e.api.fetchesFor("1001")) == 2 })
			if r := e.api.reportList(); len(r) != 0 {
				t.Fatalf("stale task reported: %v", r)
			}
			var skipped bool
			for _, ev := range e.ring.ForUID("1001", 10) {
				skipped = skipped || ev.Type == feed.TypeSkipped
			}
			if !skipped {
				t.Fatal("no skipped event")
			}
			ds, _ := e.store.DayStats(testStart.Format("2006-01-02"))
			if ds.Skipped != 1 || ds.Total != 0 {
				t.Fatalf("stats = %+v", ds)
			}
		})
	}
	t.Run("wall jump forward only", func(t *testing.T) {
		e := newEnv(t, acct("1001", fb.LoginToken))
		e.perform = func(context.Context, string, string, string) fb.Result {
			e.clock.mu.Lock()
			e.clock.wall = e.clock.wall.Add(time.Hour) // clock correction, not elapsed time
			e.clock.mu.Unlock()
			return fb.Result{Outcome: fb.Done}
		}
		e.script("1001", task("j1", "follow", "1", 3))
		e.r.Start("1001")
		waitFor(t, "report", func() bool { return len(e.api.reportList()) == 1 })
	})
}

func TestStopFinishesInFlightThenReports(t *testing.T) {
	e := newEnv(t, acct("1001", fb.LoginToken))
	started := make(chan struct{})
	release := make(chan struct{})
	var ctxErr atomic.Value
	e.perform = func(ctx context.Context, uid, kind, obj string) fb.Result {
		close(started)
		<-release
		ctxErr.Store(fmt.Sprint(ctx.Err()))
		return fb.Result{Outcome: fb.Done}
	}
	e.script("1001", task("j1", "follow", "1", 1), task("j2", "follow", "2", 1))
	e.r.Start("1001")
	<-started
	e.r.Stop("1001")
	time.Sleep(20 * time.Millisecond)
	if r := e.api.reportList(); len(r) != 0 {
		t.Fatalf("reported before the job finished: %v", r)
	}
	close(release)
	e.waitIdle()
	if got := ctxErr.Load(); got != "<nil>" {
		t.Fatalf("perform context was cancelled by Stop: %v", got)
	}
	if r := e.api.reportList(); len(r) != 1 || r[0] != (reportCall{"j1", true, false}) {
		t.Fatalf("reports = %v", r)
	}
	if n := len(e.api.fetchesFor("1001")); n != 1 {
		t.Fatalf("fetched %d times after Stop", n)
	}
	if st, _ := e.status("1001"); st.State != Ready {
		t.Fatalf("state = %q, want Ready", st.State)
	}
}

func TestStopGraceCancelsSlowPerform(t *testing.T) {
	e := newEnv(t, acct("1001", fb.LoginToken))
	e.r.grace = 30 * time.Millisecond
	started := make(chan struct{})
	e.perform = func(ctx context.Context, uid, kind, obj string) fb.Result {
		close(started)
		<-ctx.Done()
		return fb.Result{Outcome: fb.NetFail, Note: "cancelled"}
	}
	e.script("1001", task("j1", "follow", "1", 1))
	e.r.Start("1001")
	<-started
	e.r.Stop("1001")
	e.waitIdle()
	if r := e.api.reportList(); len(r) != 1 || r[0] != (reportCall{"j1", false, false}) {
		t.Fatalf("reports = %v", r)
	}
}

func TestRemoveWhileRunningNoPanic(t *testing.T) {
	uids := []string{"1", "2", "3", "4", "5"}
	var accs []vault.Account
	for _, u := range uids {
		accs = append(accs, acct(u, fb.LoginToken))
	}
	e := newEnv(t, accs...)
	var seq atomic.Int64
	e.api.fallback = func(uid string, n int) ([]l4l.Task, error) {
		// Every third task reuses an id another account may also get.
		id := fmt.Sprintf("j%d", seq.Add(1))
		if n%3 == 0 {
			id = "shared"
		}
		return []l4l.Task{{JobID: id, Kind: "follow", ObjectID: "1", Reward: 1}}, nil
	}
	e.perform = func(ctx context.Context, uid, kind, obj string) fb.Result {
		time.Sleep(200 * time.Microsecond)
		return fb.Result{Outcome: fb.Done}
	}
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				_ = e.r.Snapshot()
				_, _ = e.r.GlobalBlock()
			}
		}
	}()
	e.r.OnChange(func() { _ = e.r.Snapshot() })
	e.r.RunAll()
	waitFor(t, "work", func() bool { return len(e.api.reportList()) > 20 })
	e.r.Remove("1", "2")
	e.r.Stop("3")
	e.r.Start("3")
	e.r.Remove("3")
	e.r.Start("1")
	e.r.Remove("1", "1", "missing")
	time.Sleep(10 * time.Millisecond)
	e.r.StopAll()
	e.waitIdle()
	close(stop)
	wg.Wait()

	seen := map[string]int{}
	for _, r := range e.api.reportList() {
		seen[r.job]++
		if seen[r.job] > 1 {
			t.Fatalf("job %s reported twice", r.job)
		}
	}
	for _, s := range e.r.Snapshot() {
		if s.UID == "1" || s.UID == "2" || s.UID == "3" {
			t.Fatalf("removed account %s still listed", s.UID)
		}
	}
}

func TestParallelLimit(t *testing.T) {
	var accs []vault.Account
	for i := 1; i <= 5; i++ {
		accs = append(accs, acct(fmt.Sprint(i), fb.LoginToken))
	}
	e := newEnv(t, accs...)
	e.setSettings(func(s *vault.Settings) { s.Parallel = 2 })
	var seq atomic.Int64
	e.api.fallback = func(uid string, n int) ([]l4l.Task, error) {
		return []l4l.Task{{JobID: fmt.Sprintf("j%d", seq.Add(1)), Kind: "follow", ObjectID: "1"}}, nil
	}
	var cur, peak atomic.Int32
	perUID := sync.Map{}
	e.perform = func(ctx context.Context, uid, kind, obj string) fb.Result {
		n := cur.Add(1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		time.Sleep(time.Millisecond)
		cur.Add(-1)
		v, _ := perUID.LoadOrStore(uid, new(atomic.Int32))
		v.(*atomic.Int32).Add(1)
		return fb.Result{Outcome: fb.Done}
	}
	e.r.RunAll()
	waitFor(t, "every account works", func() bool {
		for i := 1; i <= 5; i++ {
			v, ok := perUID.Load(fmt.Sprint(i))
			if !ok || v.(*atomic.Int32).Load() < 3 {
				return false
			}
		}
		return true
	})
	e.r.StopAll()
	e.waitIdle()
	if p := peak.Load(); p > 2 {
		t.Fatalf("peak concurrent performs = %d, want <= 2", p)
	}
	var running int
	for _, s := range e.r.Snapshot() {
		if s.State == Running {
			running++
		}
	}
	if running != 0 {
		t.Fatalf("%d accounts still Running after StopAll", running)
	}
}

func TestDailyCapWaitsUntilMidnight(t *testing.T) {
	late := time.Date(2026, 12, 13, 23, 0, 0, 0, time.Local)
	midnight := time.Date(2026, 12, 14, 0, 0, 0, 0, time.Local)
	t.Run("cap", func(t *testing.T) {
		e := newEnv(t, acct("1001", fb.LoginToken))
		e.clock.wall = late
		e.setSettings(func(s *vault.Settings) { s.DailyCap = 1 })
		e.script("1001", task("j1", "follow", "1", 1), task("j2", "follow", "2", 1))
		e.r.Start("1001")
		waitFor(t, "third fetch", func() bool { return len(e.api.fetchesFor("1001")) == 3 })
		f := e.api.fetchesFor("1001")
		if !f[0].at.Before(midnight) || f[1].at.Before(midnight) {
			t.Fatalf("fetch times %v, %v; want the second at/after midnight", f[0].at, f[1].at)
		}
		var hit bool
		for _, r := range e.sleeper.forUID("1001") {
			hit = hit || r.start.Add(r.d).Equal(midnight)
		}
		if !hit {
			t.Fatalf("no sleep ending at midnight: %v", e.sleeper.forUID("1001"))
		}
		if r := e.api.reportList(); len(r) != 2 {
			t.Fatalf("reports = %v", r)
		}
		for _, day := range []string{"2026-12-13", "2026-12-14"} { // j2 counted on the new day
			if ds, _ := e.store.DayStats(day); ds.JobsByUID["1001"] != 1 {
				t.Fatalf("%s jobs = %d, want 1", day, ds.JobsByUID["1001"])
			}
		}
	})
	t.Run("account override unlimited", func(t *testing.T) {
		a := acct("1001", fb.LoginToken)
		zero := 0
		a.DailyCap = &zero
		e := newEnv(t, a)
		e.clock.wall = late
		e.setSettings(func(s *vault.Settings) { s.DailyCap = 1 })
		e.script("1001", task("j1", "follow", "1", 1), task("j2", "follow", "2", 1))
		e.r.Start("1001")
		waitFor(t, "third fetch", func() bool { return len(e.api.fetchesFor("1001")) == 3 })
		if f := e.api.fetchesFor("1001"); !f[2].at.Before(midnight) {
			t.Fatalf("waited although the account has no cap: %v", f[2].at)
		}
	})
}

func TestKindsIntersectSupports(t *testing.T) {
	t.Run("cookie", func(t *testing.T) {
		e := newEnv(t, acct("1001", fb.LoginCookie))
		e.r.Start("1001")
		waitFor(t, "fetch", func() bool { return len(e.api.fetchesFor("1001")) == 1 })
		k := e.api.fetchesFor("1001")[0].kinds
		if contains(k, "commentfb") || contains(k, "share") || !contains(k, "review_page") || !contains(k, "join_group") {
			t.Fatalf("cookie kinds = %v", k)
		}
	})
	t.Run("token page", func(t *testing.T) {
		e := newEnv(t, acct("1001", fb.LoginToken))
		e.whoami = func(uid string) (fb.Identity, error) { return fb.Identity{UID: uid, IsPage: true}, nil }
		e.r.Start("1001")
		waitFor(t, "fetch", func() bool { return len(e.api.fetchesFor("1001")) == 1 })
		k := e.api.fetchesFor("1001")[0].kinds
		if contains(k, "commentfb") || contains(k, "review_page") || !contains(k, "share") {
			t.Fatalf("page kinds = %v", k)
		}
	})
	t.Run("account override", func(t *testing.T) {
		a := acct("1001", fb.LoginCookie)
		a.Kinds = []string{"commentfb", "like"}
		e := newEnv(t, a)
		e.setSettings(func(s *vault.Settings) { s.Kinds = []string{"like", "follow", "commentfb"} })
		e.r.Start("1001")
		waitFor(t, "fetch", func() bool { return len(e.api.fetchesFor("1001")) == 1 })
		if k := e.api.fetchesFor("1001")[0].kinds; fmt.Sprint(k) != "[like]" {
			t.Fatalf("kinds = %v, want [like]", k)
		}
	})
	t.Run("account override replaces settings", func(t *testing.T) {
		a := acct("1001", fb.LoginToken)
		a.Kinds = []string{"commentfb"}
		e := newEnv(t, a)
		e.setSettings(func(s *vault.Settings) { s.Kinds = []string{"like", "follow"} })
		e.r.Start("1001")
		waitFor(t, "fetch", func() bool { return len(e.api.fetchesFor("1001")) == 1 })
		if k := e.api.fetchesFor("1001")[0].kinds; fmt.Sprint(k) != "[commentfb]" {
			t.Fatalf("kinds = %v, want [commentfb]", k)
		}
	})
	t.Run("nothing left", func(t *testing.T) {
		a := acct("1001", fb.LoginCookie)
		a.Kinds = []string{"commentfb"}
		e := newEnv(t, a)
		e.setSettings(func(s *vault.Settings) { s.Kinds = []string{"like", "follow"} })
		during := e.captureStatus()
		e.r.Start("1001")
		waitFor(t, "two waits", func() bool { return len(e.sleeper.forUID("1001")) >= 2 })
		if n := len(e.api.fetchesFor("1001")); n != 0 {
			t.Fatalf("fetched %d times with no kinds", n)
		}
		if d := e.sleeper.forUID("1001")[0].d; d != 60*time.Second {
			t.Fatalf("sleep = %v, want 60s", d)
		}
		st := during()[0]
		if st.State != Waiting || st.Note != "No job types available for this account" {
			t.Fatalf("status = %q / %q", st.State, st.Note)
		}
	})
	t.Run("unsupported task not performed", func(t *testing.T) {
		e := newEnv(t, acct("1001", fb.LoginCookie))
		e.script("1001", task("j1", "share", "111_222", 1))
		e.r.Start("1001")
		waitFor(t, "second fetch", func() bool { return len(e.api.fetchesFor("1001")) == 2 })
		if n := len(e.performList()); n != 0 {
			t.Fatalf("performed an unsupported kind")
		}
		if r := e.api.reportList(); len(r) != 1 || r[0] != (reportCall{"j1", false, false}) {
			t.Fatalf("reports = %v", r)
		}
	})
}

func TestOnChangeFires(t *testing.T) {
	e := newEnv(t, acct("1001", fb.LoginToken))
	var n atomic.Int32
	e.r.OnChange(func() { n.Add(1) })
	e.script("1001", apiErr(l4l.CodeEmpty))
	e.r.Start("1001")
	waitFor(t, "change callbacks", func() bool { return n.Load() > 0 })
}

func TestBadRequestContinues(t *testing.T) {
	e := newEnv(t, acct("1001", fb.LoginToken))
	e.script("1001", apiErr(l4l.CodeBadRequest), func([]string) ([]l4l.Task, error) { return nil, errors.New("odd") })
	e.r.Start("1001")
	waitFor(t, "third fetch", func() bool { return len(e.api.fetchesFor("1001")) == 3 })
	for _, r := range e.sleeper.forUID("1001") {
		if r.d <= 0 {
			t.Fatalf("zero wait after an error: %v", durations(e.sleeper.forUID("1001")))
		}
	}
}

func TestReportBoundedByDeadline(t *testing.T) {
	e := newEnv(t, acct("1001", fb.LoginToken))
	e.perform = func(context.Context, string, string, string) fb.Result {
		e.clock.AdvanceMono(10*time.Minute - 5*time.Second)
		return fb.Result{Outcome: fb.Done}
	}
	e.script("1001", task("j1", "follow", "1", 1))
	e.r.Start("1001")
	waitFor(t, "report", func() bool { return len(e.api.reportList()) == 1 })
	e.api.mu.Lock()
	budget := e.api.reportBudget
	e.api.mu.Unlock()
	if len(budget) != 1 || budget[0] > 5*time.Second || budget[0] <= 0 {
		t.Fatalf("report budget = %v, want <= 5s", budget)
	}
}

func TestReportErrorsApplyGlobally(t *testing.T) {
	t.Run("denied", func(t *testing.T) {
		e := newEnv(t, acct("A", fb.LoginToken), acct("B", fb.LoginToken))
		e.api.reportErr = &l4l.APIError{Code: l4l.CodeDenied, HTTP: 401}
		e.r.Start("B")
		waitFor(t, "B fetching", func() bool { return len(e.api.fetchesFor("B")) == 1 })
		e.script("A", task("j1", "follow", "1", 1))
		e.r.Start("A")
		e.waitIdle()
		if c, _ := e.r.GlobalBlock(); c != l4l.CodeDenied {
			t.Fatalf("GlobalBlock = %q, want DENIED", c)
		}
		ds, _ := e.store.DayStats(testStart.Format("2006-01-02"))
		if ds.Done != 0 || ds.Skipped != 1 {
			t.Fatalf("unreported job counted as earned: %+v", ds)
		}
	})
	t.Run("busy", func(t *testing.T) {
		e := newEnv(t, acct("A", fb.LoginToken))
		e.api.reportErr = &l4l.APIError{Code: l4l.CodeBusy, HTTP: 503}
		held := make(chan struct{})
		var once sync.Once
		e.sleeper.hook = func(ctx context.Context, uid string, d time.Duration) {
			if d > 30*time.Second { // the rest of the 60 s pause after the job delay
				once.Do(func() { close(held) })
				<-ctx.Done()
			}
		}
		e.script("A", task("j1", "follow", "1", 1))
		e.r.Start("A")
		select {
		case <-held:
		case <-time.After(3 * time.Second):
			t.Fatal("no 60s pause after a BUSY report")
		}
		if c, _ := e.r.GlobalBlock(); c != l4l.CodeBusy {
			t.Fatalf("GlobalBlock = %q, want BUSY", c)
		}
	})
}

func TestRepeatedWaitEmitsOneEvent(t *testing.T) {
	e := newEnv(t, acct("1001", fb.LoginToken))
	e.script("1001", apiErr(l4l.CodeEmpty, "avatar_missing"), apiErr(l4l.CodeEmpty, "avatar_missing"),
		apiErr(l4l.CodeEmpty, "avatar_missing"))
	e.r.Start("1001")
	waitFor(t, "fourth fetch", func() bool { return len(e.api.fetchesFor("1001")) == 4 })
	var waits int
	for _, ev := range e.ring.ForUID("1001", 50) {
		if ev.Type == feed.TypeWait {
			waits++
		}
	}
	if waits != 1 {
		t.Fatalf("wait events = %d, want 1", waits)
	}
}

func TestWaitEventAgainAfterJob(t *testing.T) {
	e := newEnv(t, acct("1001", fb.LoginToken))
	e.script("1001", apiErr(l4l.CodeEmpty), task("j1", "follow", "1", 1), apiErr(l4l.CodeEmpty))
	e.r.Start("1001")
	waitFor(t, "fourth fetch", func() bool { return len(e.api.fetchesFor("1001")) == 4 })
	var waits int
	for _, ev := range e.ring.ForUID("1001", 50) {
		if ev.Type == feed.TypeWait {
			waits++
		}
	}
	if waits != 2 {
		t.Fatalf("wait events = %d, want 2 (a job in between)", waits)
	}
}

func TestBlockSurvivesRestart(t *testing.T) {
	e := newEnv(t, acct("1001", fb.LoginToken))
	e.perform = func(context.Context, string, string, string) fb.Result {
		return fb.Result{Outcome: fb.Blocked}
	}
	e.script("1001", task("j1", "love", "111_222", 1))
	e.r.Start("1001")
	waitFor(t, "second fetch", func() bool { return len(e.api.fetchesFor("1001")) == 2 })
	noReactions := func(k []string) {
		t.Helper()
		for _, r := range reactionList {
			if contains(k, r) {
				t.Fatalf("blocked reaction %q requested again: %v", r, k)
			}
		}
	}
	e.r.Stop("1001")
	e.waitIdle()
	e.r.Start("1001")
	waitFor(t, "fetch after restart", func() bool { return len(e.api.fetchesFor("1001")) == 3 })
	noReactions(e.api.fetchesFor("1001")[2].kinds)

	e.r.Remove("1001")
	e.waitIdle()
	e.r.Start("1001") // still in the vault: added back
	waitFor(t, "fetch after re-add", func() bool { return len(e.api.fetchesFor("1001")) == 4 })
	noReactions(e.api.fetchesFor("1001")[3].kinds)
}

func TestNonReactionBlockOnlyItself(t *testing.T) {
	e := newEnv(t, acct("1001", fb.LoginToken))
	e.perform = func(context.Context, string, string, string) fb.Result {
		return fb.Result{Outcome: fb.Blocked}
	}
	e.script("1001", task("j1", "follow", "1", 1))
	e.r.Start("1001")
	waitFor(t, "second fetch", func() bool { return len(e.api.fetchesFor("1001")) == 2 })
	k := e.api.fetchesFor("1001")[1].kinds
	if contains(k, "follow") || !contains(k, "like_page") || !contains(k, "like") || !contains(k, "join_group") {
		t.Fatalf("kinds after a follow block = %v", k)
	}
}

func TestWaitReleasesSlot(t *testing.T) {
	e := newEnv(t, acct("A", fb.LoginToken), acct("B", fb.LoginToken))
	e.setSettings(func(s *vault.Settings) { s.Parallel = 1 })
	e.script("A", apiErr(l4l.CodeEmpty))
	held := make(chan struct{})
	var once sync.Once
	e.sleeper.hook = func(ctx context.Context, uid string, d time.Duration) {
		if uid == "A" {
			once.Do(func() { close(held) })
			<-ctx.Done() // A stays in its EMPTY wait
		}
	}
	e.r.Start("A")
	select {
	case <-held:
	case <-time.After(3 * time.Second):
		t.Fatal("A never waited")
	}
	e.r.Start("B")
	waitFor(t, "B fetch while A waits", func() bool { return len(e.api.fetchesFor("B")) == 1 })
}

func TestTaskFetchedAtStopIsReported(t *testing.T) {
	e := newEnv(t, acct("1001", fb.LoginToken))
	e.script("1001", func([]string) ([]l4l.Task, error) {
		e.r.Stop("1001") // Stop lands while the answer is on its way
		return []l4l.Task{{JobID: "j1", Kind: "follow", ObjectID: "1", Reward: 1}}, nil
	})
	e.r.Start("1001")
	e.waitIdle()
	if n := len(e.performList()); n != 0 {
		t.Fatalf("performed %d jobs after Stop", n)
	}
	if r := e.api.reportList(); len(r) != 1 || r[0] != (reportCall{"j1", false, false}) {
		t.Fatalf("reports = %v, want j1 failed", r)
	}
}

func TestAutoAddRetriedAfterError(t *testing.T) {
	e := newEnv(t, acct("1001", fb.LoginToken))
	e.api.addErrs = []error{&l4l.APIError{Code: l4l.CodeBadRequest, HTTP: 422}}
	e.script("1001", apiErr(l4l.CodeAccountInvalid), apiErr(l4l.CodeAccountInvalid), apiErr(l4l.CodeAccountInvalid))
	e.r.Start("1001")
	e.waitIdle()
	if adds := e.api.addList(); len(adds) != 2 {
		t.Fatalf("AddAccounts calls = %v, want 2 (the first failed)", adds)
	}
	if st, _ := e.status("1001"); st.State != NotAccepted {
		t.Fatalf("state = %q", st.State)
	}
}

func TestWrongAccountStopsBeforeFetch(t *testing.T) {
	e := newEnv(t, acct("1001", fb.LoginToken))
	e.whoami = func(string) (fb.Identity, error) { return fb.Identity{UID: "1009", Name: "Someone else"}, nil }
	e.r.Start("1001")
	e.waitIdle()
	st, _ := e.status("1001")
	if st.State != WrongAccount || !strings.Contains(st.Note, "UID 1009") {
		t.Fatalf("status = %+v", st)
	}
	if n := len(e.api.fetchesFor("1001")); n != 0 {
		t.Fatalf("%d fetches for a login of another account", n)
	}
	if n := len(e.api.fetchesFor("1009")); n != 0 {
		t.Fatalf("%d fetches under the login's own id", n)
	}
	// RunAll leaves it until the login is changed.
	e.r.RunAll()
	e.waitIdle()
	if st, _ := e.status("1001"); st.State != WrongAccount || len(e.api.fetchesFor("1001")) != 0 {
		t.Fatalf("after RunAll: %+v", st)
	}
	// An identity without an id (nothing to compare) is not a mismatch.
	e.whoami = func(string) (fb.Identity, error) { return fb.Identity{Name: "No id"}, nil }
	e.r.Start("1001")
	waitFor(t, "fetch", func() bool { return len(e.api.fetchesFor("1001")) == 1 })
}

// restartRunner stops e.r and builds a new runner on the same store and
// clocks, like the app starting again.
func (e *testEnv) restartRunner() *Runner {
	e.t.Helper()
	e.r.StopAll()
	e.waitIdle()
	r2 := NewRunner(e.r.d)
	r2.mono = e.clock.Mono
	e.t.Cleanup(func() {
		r2.StopAll()
		done := make(chan struct{})
		go func() { r2.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			e.t.Error("second runner did not stop")
		}
	})
	return r2
}

func TestKindBlockSurvivesAppRestart(t *testing.T) {
	e := newEnv(t, acct("1001", fb.LoginToken))
	e.perform = func(context.Context, string, string, string) fb.Result { return fb.Result{Outcome: fb.Blocked} }
	e.script("1001", task("j1", "love", "111_222", 1))
	e.r.Start("1001")
	waitFor(t, "second fetch", func() bool { return len(e.api.fetchesFor("1001")) == 2 })

	r2 := e.restartRunner()
	r2.Start("1001")
	waitFor(t, "fetch after restart", func() bool { return len(e.api.fetchesFor("1001")) == 3 })
	for _, k := range reactionList {
		if contains(e.api.fetchesFor("1001")[2].kinds, k) {
			t.Fatalf("blocked reaction %q requested after restart", k)
		}
	}
	r2.StopAll()
	e.waitIdle()

	// Once the 6 hours are over, a restart drops the block (and the file entry).
	e.clock.Advance(6*time.Hour + time.Second)
	r3 := e.restartRunner()
	r3.Start("1001")
	waitFor(t, "fetch after the block ended", func() bool { return len(e.api.fetchesFor("1001")) == 4 })
	if f := e.api.fetchesFor("1001")[3].kinds; !contains(f, "love") {
		t.Fatalf("reactions still blocked after 6h: %v", f)
	}
	r3.saveHolds()
	if h, _ := e.store.LoadHolds(); len(h.Blocks) != 0 {
		t.Fatalf("ended block still saved: %+v", h.Blocks)
	}
}

func TestPauseSurvivesAppRestart(t *testing.T) {
	e := newEnv(t, acct("1001", fb.LoginToken))
	e.perform = func(context.Context, string, string, string) fb.Result { return fb.Result{Outcome: fb.Failed} }
	e.api.fallback = func(uid string, n int) ([]l4l.Task, error) {
		if n >= 10 {
			return nil, nil // block
		}
		return []l4l.Task{{JobID: fmt.Sprintf("j%d", n), Kind: "follow", ObjectID: "1"}}, nil
	}
	// Hold the account inside its 30-minute pause, then "close the app".
	e.sleeper.hook = func(ctx context.Context, uid string, d time.Duration) {
		if d == 30*time.Minute {
			<-ctx.Done()
		}
	}
	e.r.Start("1001")
	waitFor(t, "the pause", func() bool { st, _ := e.status("1001"); return st.State == Paused })
	h, _ := e.store.LoadHolds()
	until := h.Pauses["1001"].Until
	if until.IsZero() {
		t.Fatalf("pause not saved: %+v", h)
	}
	e.r.StopAll()
	e.waitIdle()
	e.sleeper.hook = nil

	e.clock.Advance(10 * time.Minute) // the app was closed for 10 minutes
	r2 := e.restartRunner()
	var mu sync.Mutex
	var during []AccountStatus
	e.sleeper.hook = func(_ context.Context, uid string, _ time.Duration) {
		for _, s := range r2.Snapshot() {
			if s.UID == uid {
				mu.Lock()
				during = append(during, s)
				mu.Unlock()
			}
		}
	}
	before := len(e.api.fetchesFor("1001"))
	slept := len(e.sleeper.forUID("1001"))
	r2.Start("1001")
	waitFor(t, "fetch after the pause", func() bool { return len(e.api.fetchesFor("1001")) > before })
	first := e.sleeper.forUID("1001")[slept]
	if !first.start.Add(first.d).Equal(until) {
		t.Fatalf("after restart slept %v from %v, want the pause to end at %v", first.d, first.start, until)
	}
	mu.Lock()
	st := append([]AccountStatus(nil), during...)
	mu.Unlock()
	if len(st) == 0 || st[0].State != Paused || st[0].Note != noteFailPause || !st[0].WaitUntil.Equal(until) {
		t.Fatalf("status while paused after restart = %+v", st)
	}
}

func TestBadRequestBacksOffThenPauses(t *testing.T) {
	cases := []struct {
		name  string
		delay int
		want  []time.Duration
	}{
		{"doubles", 1, []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 30 * time.Minute}},
		{"capped", 600, []time.Duration{10 * time.Minute, 20 * time.Minute, 30 * time.Minute, 30 * time.Minute, 30 * time.Minute}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, acct("1001", fb.LoginToken))
			e.setSettings(func(s *vault.Settings) { s.DelayMinSec, s.DelayMaxSec = c.delay, c.delay })
			during := e.captureStatus()
			e.api.fallback = func(uid string, n int) ([]l4l.Task, error) {
				if n >= 6 {
					return nil, nil // block
				}
				return nil, &l4l.APIError{Code: l4l.CodeBadRequest}
			}
			e.r.Start("1001")
			waitFor(t, "6 fetches", func() bool { return len(e.api.fetchesFor("1001")) >= 6 })
			if got := durations(e.sleeper.forUID("1001"))[:5]; !reflect.DeepEqual(got, c.want) {
				t.Fatalf("waits = %v, want %v", got, c.want)
			}
			st := during()[4]
			if st.State != Paused || st.Note != noteBadReqPause {
				t.Fatalf("status after 5 BAD_REQUEST = %+v", st)
			}
			if h, _ := e.store.LoadHolds(); h.Pauses["1001"].Note != noteBadReqPause {
				t.Fatalf("pause not saved: %+v", h)
			}
		})
	}
}

func TestBadRequestStreakResetsOnGoodFetch(t *testing.T) {
	e := newEnv(t, acct("1001", fb.LoginToken))
	e.setSettings(func(s *vault.Settings) { s.DelayMinSec, s.DelayMaxSec = 1, 1 })
	e.script("1001",
		apiErr(l4l.CodeBadRequest), apiErr(l4l.CodeBadRequest), apiErr(l4l.CodeBadRequest),
		apiErr(l4l.CodeEmpty),
		apiErr(l4l.CodeBadRequest),
	)
	e.r.Start("1001")
	waitFor(t, "6 fetches", func() bool { return len(e.api.fetchesFor("1001")) >= 6 })
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 20 * time.Second, time.Second}
	if got := durations(e.sleeper.forUID("1001"))[:5]; !reflect.DeepEqual(got, want) {
		t.Fatalf("waits = %v, want %v", got, want)
	}
}

// With a random job delay the waits still double one base value.
func TestBadRequestDoublesOneBase(t *testing.T) {
	e := newEnv(t, acct("1001", fb.LoginToken))
	e.setSettings(func(s *vault.Settings) { s.DelayMinSec, s.DelayMaxSec = 8, 15 })
	e.api.fallback = func(uid string, n int) ([]l4l.Task, error) {
		return nil, &l4l.APIError{Code: l4l.CodeBadRequest}
	}
	e.r.Start("1001")
	waitFor(t, "5 fetches", func() bool { return len(e.api.fetchesFor("1001")) >= 5 })
	d := durations(e.sleeper.forUID("1001"))[:4]
	if d[0] < 8*time.Second || d[0] > 15*time.Second || d[1] != 2*d[0] || d[2] != 4*d[0] || d[3] != 8*d[0] {
		t.Fatalf("waits %v do not double one base", d)
	}
}

// Holds never last longer than they can be set: a damaged holds.json or a
// clock set back cannot keep an account held for days.
func TestHoldsCappedOnLoadAndClockBack(t *testing.T) {
	e := newEnv(t, acct("1001", fb.LoginToken))
	now := e.clock.Now()
	far := now.Add(48 * time.Hour)
	if err := e.store.SaveHolds(vault.Holds{
		Blocks: map[string]map[string]time.Time{"1001": {"love": far}},
		Pauses: map[string]vault.Pause{"1001": {Until: far, Note: noteFailPause}},
	}); err != nil {
		t.Fatal(err)
	}
	r := e.restartRunner()
	r.mu.Lock()
	b, p := r.blocks["1001"]["love"], r.pauses["1001"].Until
	r.mu.Unlock()
	if b.After(now.Add(kindBlockFor)) || p.After(now.Add(failPauseFor)) {
		t.Fatalf("after load: block ends %v, pause ends %v (now %v)", b, p, now)
	}

	// Holds made now, then the clock goes back 3 days.
	r.blockKinds("1001", []string{"follow"}, now.Add(kindBlockFor))
	r.pauseAccount("1001", now.Add(failPauseFor), noteFailPause)
	back := now.Add(-72 * time.Hour)
	if got := r.pausedNow("1001", back); got.Until.After(back.Add(failPauseFor)) {
		t.Fatalf("pause after clock back ends %v, want at most %v", got.Until, back.Add(failPauseFor))
	}
	if !r.blockedNow("1001", back)["follow"] {
		t.Fatal("block lost after clock back")
	}
	r.mu.Lock()
	fu := r.blocks["1001"]["follow"]
	r.mu.Unlock()
	if fu.After(back.Add(kindBlockFor)) {
		t.Fatalf("block after clock back ends %v, want at most %v", fu, back.Add(kindBlockFor))
	}
}

// The real worker of a token account carries the account's session cookie
// (session-bound tokens need it); a cookie account keeps its own cookie.
func TestNewWorkerCarriesCookie(t *testing.T) {
	const cookie = "c_user=100012345; xs=38%3Ak"
	w := NewWorker(vault.Account{UID: "100012345", Login: fb.LoginToken, Secret: "EAAGtok", Cookie: cookie, UA: "ua"})
	s, ok := w.(*fb.Session)
	if !ok || s.Token != "EAAGtok" || s.Cookie != cookie || s.UserAgent != "ua" {
		t.Fatalf("token worker %#v", w)
	}
	w = NewWorker(vault.Account{UID: "100012345", Login: fb.LoginToken, Secret: "EAAGtok"})
	if s := w.(*fb.Session); s.Cookie != "" {
		t.Fatalf("token worker without a cookie got %q", s.Cookie)
	}
	w = NewWorker(vault.Account{UID: "100012345", Login: fb.LoginCookie, Secret: cookie})
	if s := w.(*fb.Session); s.Cookie != cookie || s.Token != "" {
		t.Fatalf("cookie worker %#v", s)
	}
	if _, ok := NewWorker(vault.Account{Login: fb.LoginToken, Secret: "EAAGtok", Cookie: cookie, Proxy: "bad proxy"}).(badProxyWorker); !ok {
		t.Fatal("bad proxy not refused")
	}
}

// A dead token stays stopped on RunAll until its login changes; adding the
// session cookie it needs counts as a change.
func TestRunAllRestartsDeadTokenOnceCookieAdded(t *testing.T) {
	acc := acct("1001", fb.LoginToken)
	e := newEnv(t, acc)
	e.whoami = func(string) (fb.Identity, error) { return fb.Identity{}, fmt.Errorf("%w (1)", fb.ErrLoginDead) }
	e.r.Start("1001")
	e.waitIdle()
	if st, _ := e.status("1001"); st.State != TokenExpired {
		t.Fatalf("state = %q", st.State)
	}
	e.r.RunAll()
	e.waitIdle()
	if st, _ := e.status("1001"); st.State != TokenExpired {
		t.Fatalf("RunAll restarted an unchanged dead login: %q", st.State)
	}
	e.whoami = func(string) (fb.Identity, error) { return fb.Identity{UID: "1001", Name: "Name 1001"}, nil }
	acc.Cookie = "c_user=1001; xs=1%3Aa"
	if err := e.store.SaveAccounts([]vault.Account{acc}); err != nil {
		t.Fatal(err)
	}
	e.r.RunAll()
	waitFor(t, "fetch", func() bool { return len(e.api.fetchesFor("1001")) >= 1 })
}

// recheckStub is a scripted Deps.Recheck.
type recheckStub struct {
	mu      sync.Mutex
	calls   int
	changed bool
	err     error
	// answers, when set, are returned one per call (the last repeats).
	answers []recheckAnswer
	sent    []string
}

type recheckAnswer struct {
	changed bool
	err     error
}

func (c *recheckStub) fn(ctx context.Context, sent string) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	c.sent = append(c.sent, sent)
	if len(c.answers) > 0 {
		i := min(c.calls-1, len(c.answers)-1)
		return c.answers[i].changed, c.answers[i].err
	}
	return c.changed, c.err
}

func (c *recheckStub) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

func closed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func TestUpdateRequiredStopsFetchesButFinishesJobInHand(t *testing.T) {
	e := newEnv(t, acct("A", fb.LoginToken), acct("B", fb.LoginToken))
	rc := &recheckStub{changed: false}
	e.r.d.Recheck = rc.fn
	e.script("A", task("job1", "like", "111", 1000))
	e.script("B", apiErr(l4l.CodeUpdateRequired, "tool_outdated"))
	inPerform := make(chan struct{})
	release := make(chan struct{})
	e.perform = func(ctx context.Context, uid, kind, obj string) fb.Result {
		close(inPerform)
		<-release
		return fb.Result{Outcome: fb.Done}
	}
	e.r.Start("A")
	<-inPerform
	e.r.Start("B")
	waitFor(t, "update mode", e.r.Updating)
	if closed(e.r.UpdateIdle()) {
		t.Fatal("UpdateIdle closed while a job is still being performed")
	}
	if got := e.r.RunningAtUpdate(); !reflect.DeepEqual(got, []string{"A", "B"}) {
		t.Fatalf("RunningAtUpdate = %v, want [A B]", got)
	}
	close(release)
	select {
	case <-e.r.UpdateIdle():
	case <-time.After(3 * time.Second):
		t.Fatal("UpdateIdle never closed")
	}
	if got := e.api.reportList(); len(got) != 1 || got[0].job != "job1" || !got[0].success {
		t.Fatalf("reports = %+v, want job1 reported done", got)
	}
	e.waitIdle()
	if n := len(e.api.fetchesFor("A")); n != 1 {
		t.Fatalf("A fetched %d times, want 1 (none after update mode)", n)
	}
	if n := len(e.api.fetchesFor("B")); n != 1 {
		t.Fatalf("B fetched %d times, want 1", n)
	}
	// Starting an account in update mode does not fetch either.
	e.r.Start("A")
	e.waitIdle()
	if n := len(e.api.fetchesFor("A")); n != 1 {
		t.Fatalf("A fetched after update mode: %d", n)
	}
}

func TestUpdateRequiredIdleClosesAtOnceWhenNothingInFlight(t *testing.T) {
	e := newEnv(t, acct("A", fb.LoginToken))
	e.script("A", apiErr(l4l.CodeUpdateRequired, "tool_outdated"))
	e.r.Start("A") // no Recheck dependency: straight to update mode
	select {
	case <-e.r.UpdateIdle():
	case <-time.After(3 * time.Second):
		t.Fatal("UpdateIdle never closed")
	}
	if !e.r.Updating() {
		t.Fatal("not in update mode")
	}
}

func TestUpdateRequiredRecheckChangedRetriesWithoutUpdateMode(t *testing.T) {
	e := newEnv(t, acct("A", fb.LoginToken))
	rc := &recheckStub{changed: true}
	e.r.d.Recheck = rc.fn
	e.script("A", apiErr(l4l.CodeUpdateRequired, "tool_outdated"), task("job1", "like", "111", 1000))
	e.r.Start("A")
	waitFor(t, "report", func() bool { return len(e.api.reportList()) == 1 })
	if rc.count() != 1 {
		t.Fatalf("recheck calls = %d, want 1", rc.count())
	}
	if e.r.Updating() || closed(e.r.UpdateIdle()) {
		t.Fatal("update mode entered although the generation changed")
	}
	if n := len(e.sleeper.forUID("A")); n > 1 {
		t.Fatalf("retry waited (%d sleeps), want an immediate retry", n)
	}
}

func TestUpdateRequiredStillRefusedAsksRecheckAgain(t *testing.T) {
	e := newEnv(t, acct("A", fb.LoginToken))
	rc := &recheckStub{answers: []recheckAnswer{{changed: true}, {changed: false}}}
	e.r.d.Recheck = rc.fn
	e.script("A", apiErr(l4l.CodeUpdateRequired), apiErr(l4l.CodeUpdateRequired), apiErr(l4l.CodeEmpty))
	e.r.Start("A")
	select {
	case <-e.r.UpdateIdle():
	case <-time.After(3 * time.Second):
		t.Fatal("no update mode")
	}
	e.waitIdle()
	if rc.count() != 2 || len(e.api.fetchesFor("A")) != 2 {
		t.Fatalf("recheck calls = %d, fetches = %d, want 2 and 2", rc.count(), len(e.api.fetchesFor("A")))
	}
}

// Manifest ahead of what the server wants, then a re-check that cannot find
// anything to install: no update mode, a 60 s back-off with the update code.
func TestUpdateRequiredChangedThenErrorBacksOff(t *testing.T) {
	e := newEnv(t, acct("A", fb.LoginToken))
	rc := &recheckStub{answers: []recheckAnswer{{changed: true}, {err: errors.New("no newer release")}}}
	e.r.d.Recheck = rc.fn
	e.script("A", apiErr(l4l.CodeUpdateRequired), apiErr(l4l.CodeUpdateRequired), apiErr(l4l.CodeEmpty))
	var code string
	e.sleeper.hook = func(ctx context.Context, uid string, d time.Duration) {
		if d == 60*time.Second && code == "" {
			code, _ = e.r.GlobalBlock()
		}
	}
	e.r.Start("A")
	waitFor(t, "third fetch", func() bool { return len(e.api.fetchesFor("A")) >= 3 })
	if e.r.Updating() {
		t.Fatal("update mode entered")
	}
	if got := durations(e.sleeper.forUID("A")); len(got) == 0 || got[0] != 60*time.Second {
		t.Fatalf("sleeps = %v, want a 60 s back-off first", got)
	}
	if code != l4l.CodeUpdateRequired {
		t.Fatalf("GlobalBlock during the back-off = %q, want %q", code, l4l.CodeUpdateRequired)
	}
}

// A manifest that keeps changing is paced: three retries, then 60 s.
func TestUpdateRequiredEndlessChangeIsPaced(t *testing.T) {
	e := newEnv(t, acct("A", fb.LoginToken))
	rc := &recheckStub{changed: true}
	e.r.d.Recheck = rc.fn
	e.script("A", apiErr(l4l.CodeUpdateRequired), apiErr(l4l.CodeUpdateRequired), apiErr(l4l.CodeUpdateRequired), apiErr(l4l.CodeEmpty))
	e.r.Start("A")
	waitFor(t, "fourth fetch", func() bool { return len(e.api.fetchesFor("A")) >= 4 })
	if got := durations(e.sleeper.forUID("A")); len(got) == 0 || got[0] != 60*time.Second {
		t.Fatalf("sleeps = %v, want 60 s after three changes", got)
	}
	if e.r.Updating() {
		t.Fatal("update mode entered")
	}
}

// The generation the refused request sent reaches Recheck.
func TestUpdateRequiredPassesSentGeneration(t *testing.T) {
	e := newEnv(t, acct("A", fb.LoginToken))
	rc := &recheckStub{changed: true}
	e.r.d.Recheck = rc.fn
	e.script("A", func([]string) ([]l4l.Task, error) {
		return nil, &l4l.APIError{Code: l4l.CodeUpdateRequired, Generation: "like4likes_1"}
	}, apiErr(l4l.CodeEmpty))
	e.r.Start("A")
	waitFor(t, "recheck", func() bool { return rc.count() == 1 })
	rc.mu.Lock()
	defer rc.mu.Unlock()
	if rc.sent[0] != "like4likes_1" {
		t.Fatalf("sent = %q", rc.sent[0])
	}
}

// Update mode that begins while a cycle is still logging in: that cycle does
// not fetch.
func TestUpdateModeDuringLoginCheckSkipsFetch(t *testing.T) {
	e := newEnv(t, acct("A", fb.LoginToken))
	in := make(chan struct{})
	out := make(chan struct{})
	e.mu.Lock()
	e.whoami = func(uid string) (fb.Identity, error) {
		close(in)
		<-out
		return fb.Identity{UID: uid}, nil
	}
	e.mu.Unlock()
	e.r.Start("A")
	<-in
	e.r.enterUpdateMode()
	close(out)
	e.waitIdle()
	if n := len(e.api.fetchesFor("A")); n != 0 {
		t.Fatalf("fetched %d times after update mode began", n)
	}
	select {
	case <-e.r.UpdateIdle():
	case <-time.After(3 * time.Second):
		t.Fatal("UpdateIdle never closed")
	}
}

func TestUpdateRequiredSuccessfulFetchResetsLoopGuard(t *testing.T) {
	e := newEnv(t, acct("A", fb.LoginToken))
	rc := &recheckStub{changed: true}
	e.r.d.Recheck = rc.fn
	e.script("A", apiErr(l4l.CodeUpdateRequired), apiErr(l4l.CodeEmpty),
		apiErr(l4l.CodeUpdateRequired), apiErr(l4l.CodeEmpty))
	e.r.Start("A")
	waitFor(t, "four fetches", func() bool { return len(e.api.fetchesFor("A")) >= 4 })
	if rc.count() != 2 || e.r.Updating() {
		t.Fatalf("recheck calls = %d, updating = %v, want 2 and false", rc.count(), e.r.Updating())
	}
}

func TestUpdateRequiredRecheckErrorBacksOff(t *testing.T) {
	e := newEnv(t, acct("A", fb.LoginToken))
	rc := &recheckStub{err: errors.New("manifest unreachable")}
	e.r.d.Recheck = rc.fn
	e.script("A", apiErr(l4l.CodeUpdateRequired), apiErr(l4l.CodeEmpty))
	e.r.Start("A")
	waitFor(t, "second fetch", func() bool { return len(e.api.fetchesFor("A")) >= 2 })
	if got := durations(e.sleeper.forUID("A")); len(got) == 0 || got[0] != 60*time.Second {
		t.Fatalf("sleeps = %v, want a 60s back-off first", got)
	}
	if e.r.Updating() {
		t.Fatal("update mode after a failed recheck")
	}
}

func TestUpdateRequiredTwoAccountsOneRecheck(t *testing.T) {
	e := newEnv(t, acct("A", fb.LoginToken), acct("B", fb.LoginToken))
	e.setSettings(func(s *vault.Settings) { s.Parallel = 2 })
	rc := &recheckStub{changed: true}
	e.r.d.Recheck = rc.fn
	gate := make(chan struct{})
	var arrived atomic.Int32
	block := func([]string) ([]l4l.Task, error) {
		arrived.Add(1)
		<-gate
		return nil, &l4l.APIError{Code: l4l.CodeUpdateRequired}
	}
	e.script("A", block, apiErr(l4l.CodeEmpty))
	e.script("B", block, apiErr(l4l.CodeEmpty))
	e.r.Start("A", "B")
	waitFor(t, "both fetching", func() bool { return arrived.Load() == 2 })
	close(gate)
	waitFor(t, "both retried", func() bool {
		return len(e.api.fetchesFor("A")) >= 2 && len(e.api.fetchesFor("B")) >= 2
	})
	if rc.count() != 1 || e.r.Updating() {
		t.Fatalf("recheck calls = %d, updating = %v, want 1 and false", rc.count(), e.r.Updating())
	}
}

// The app found a mandatory update itself (startup or the 30-minute check):
// EnterUpdateMode works like an UPDATE_REQUIRED answer. No fetch after it,
// the job in hand is finished and reported, UpdateIdle closes after that.
func TestEnterUpdateModeFromApp(t *testing.T) {
	e := newEnv(t, acct("A", fb.LoginToken), acct("B", fb.LoginToken))
	e.script("A", task("job1", "like", "111", 1000))
	e.api.mu.Lock()
	e.api.fallback = func(uid string, n int) ([]l4l.Task, error) {
		return nil, &l4l.APIError{Code: l4l.CodeEmpty}
	}
	e.api.mu.Unlock()
	inPerform := make(chan struct{})
	release := make(chan struct{})
	e.perform = func(ctx context.Context, uid, kind, obj string) fb.Result {
		close(inPerform)
		<-release
		return fb.Result{Outcome: fb.Done}
	}
	e.r.Start("A", "B")
	<-inPerform
	waitFor(t, "B fetching", func() bool { return len(e.api.fetchesFor("B")) > 0 })
	e.r.EnterUpdateMode()
	e.r.EnterUpdateMode() // twice is harmless
	if !e.r.Updating() {
		t.Fatal("not in update mode")
	}
	if got := e.r.RunningAtUpdate(); !reflect.DeepEqual(got, []string{"A", "B"}) {
		t.Fatalf("RunningAtUpdate = %v", got)
	}
	if closed(e.r.UpdateIdle()) {
		t.Fatal("UpdateIdle closed while a job is in hand")
	}
	close(release)
	select {
	case <-e.r.UpdateIdle():
	case <-time.After(3 * time.Second):
		t.Fatal("UpdateIdle never closed")
	}
	if got := e.api.reportList(); len(got) != 1 || got[0].job != "job1" {
		t.Fatalf("reports %+v", got)
	}
	e.waitIdle()
	nB := len(e.api.fetchesFor("B"))
	if n := len(e.api.fetchesFor("A")); n != 1 {
		t.Fatalf("A fetched %d times", n)
	}
	e.r.Start("A", "B")
	e.waitIdle()
	if len(e.api.fetchesFor("A")) != 1 || len(e.api.fetchesFor("B")) != nB {
		t.Fatal("fetch after update mode")
	}
}

// The owner withdrew the release while the app waited to install it:
// ExitUpdateMode lets the accounts fetch again once started, and a later
// update mode works like the first one (a fresh UpdateIdle, a new list).
func TestExitUpdateModeFetchesAgain(t *testing.T) {
	e := newEnv(t, acct("A", fb.LoginToken))
	e.api.mu.Lock()
	e.api.fallback = func(uid string, n int) ([]l4l.Task, error) {
		return nil, &l4l.APIError{Code: l4l.CodeEmpty}
	}
	e.api.mu.Unlock()
	e.r.ExitUpdateMode() // off already: nothing
	e.r.EnterUpdateMode()
	old := e.r.UpdateIdle()
	if !closed(old) {
		t.Fatal("UpdateIdle open with nothing in flight")
	}
	e.r.ExitUpdateMode()
	if e.r.Updating() || closed(e.r.UpdateIdle()) || len(e.r.RunningAtUpdate()) != 0 {
		t.Fatal("still in update mode after ExitUpdateMode")
	}
	e.r.Start("A")
	waitFor(t, "A fetching", func() bool { return len(e.api.fetchesFor("A")) > 0 })
	e.r.EnterUpdateMode()
	if got := e.r.RunningAtUpdate(); !reflect.DeepEqual(got, []string{"A"}) {
		t.Fatalf("RunningAtUpdate = %v", got)
	}
	select {
	case <-e.r.UpdateIdle():
	case <-time.After(3 * time.Second):
		t.Fatal("UpdateIdle never closed")
	}
	e.r.StopAll()
	e.waitIdle()
}
