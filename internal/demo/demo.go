// Package demo is a stand-in like4likes site and Facebook for trying the UI:
// a data folder seeded with 24 made-up accounts in every state, a task API
// that hands out jobs and a worker that "performs" them after a short pause.
//
// Nothing here talks to the network and no secret is real. The app only
// builds it when the L4L_DEMO environment variable is exactly "1".
package demo

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"like4likes-tool/internal/fb"
	"like4likes-tool/internal/l4l"
	"like4likes-tool/internal/netx"
	"like4likes-tool/internal/vault"
)

// EnvVar switches the demo on when set to "1".
const EnvVar = "L4L_DEMO"

// Enabled reports whether the app should run on demo data.
func Enabled() bool { return os.Getenv(EnvVar) == "1" }

// EnvEarned (with L4L_DEMO=1) replaces today's seeded earnings, e.g.
// L4L_DEMO_EARNED=12345.6789: the Earned today total and the first account's
// amount both show it, to check how large numbers fit.
const EnvEarned = "L4L_DEMO_EARNED"

// earnedOverride is EnvEarned as a number, or 0 when unset or not a
// positive amount below one billion.
func earnedOverride() float64 {
	v, err := strconv.ParseFloat(strings.TrimSpace(os.Getenv(EnvEarned)), 64)
	if err != nil || !(v > 0 && v < 1e9) {
		return 0
	}
	return v
}

// Account states as the app saves them (engine labels).
const (
	stReady         = ""
	stPending       = "Pending review"
	stNotAccepted   = "Not accepted"
	stTokenExpired  = "Token expired"
	stCookieExpired = "Cookie expired"
	stCheckpoint    = "Checkpoint"
	stProxyFailed   = "Proxy failed"
)

// How the fake back end treats an account.
const (
	modeWork  = iota // gets jobs most of the time
	modeEmpty        // like4likes has no job for it (stays Waiting)
	modeFlaky        // every job fails (ends Paused after 10)
)

type seed struct {
	uid, name string
	login     fb.LoginKind
	proxy     string
	state     string
	note      string
	earned    float64
	jobs      int
	mode      int
	page      bool
}

// The first seven are the rows of the approved mockup, in its order.
var seeds = []seed{
	{uid: "100089441207733", name: "Jessica Morgan", login: fb.LoginToken, proxy: "45.86.201.14:8000:u1:p1", earned: 0.1420, jobs: 31},
	{uid: "100072318855102", name: "Daniel Kowalski", login: fb.LoginCookie, proxy: "185.22.10.7:3128", earned: 0.1180, jobs: 27},
	{uid: "61553208874419", name: "Aisha Siddiqui", login: fb.LoginToken, earned: 0.0960, jobs: 20, mode: modeEmpty},
	{uid: "100094770123981", name: "Lucas Tremblay", login: fb.LoginCookie, proxy: "23.94.55.120:6012", state: stPending, note: "Sent to like4likes for review"},
	{uid: "100081902334561", name: "Priya Nair", login: fb.LoginToken, proxy: "103.149.88.2:8080", state: stTokenExpired, note: "Update the login to continue", earned: 0.0340, jobs: 7},
	{uid: "100066540098817", name: "Marco Oliveira", login: fb.LoginCookie, proxy: badProxy, state: stProxyFailed, note: "Proxy did not answer 3 times"},
	{uid: "100090015566241", name: "Hannah Becker", login: fb.LoginToken, proxy: "91.107.4.33:9000", earned: 0.0870, jobs: 18},
	{uid: "100078812390456", name: "Ethan Brooks", login: fb.LoginToken, proxy: "45.86.201.15:8000:u2:p2", earned: 0.0910, jobs: 19},
	{uid: "100085567112093", name: "Sofia Rossi", login: fb.LoginCookie, proxy: "socks5://91.107.4.40:9000", earned: 0.0780, jobs: 16},
	{uid: "100093340218874", name: "Noah Fischer", login: fb.LoginToken, proxy: "91.107.4.41:9000", earned: 0.0650, jobs: 14},
	{uid: "61551870043326", name: "Chloe Dubois", login: fb.LoginToken, proxy: "51.158.68.26:8811", earned: 0.0720, jobs: 15},
	{uid: "100070123987650", name: "Mateo Garcia", login: fb.LoginCookie, proxy: "185.22.10.9:3128", state: stPending, note: "Sent to like4likes for review"},
	{uid: "100088204417738", name: "Olivia Bennett", login: fb.LoginToken, proxy: "23.94.55.121:6012", earned: 0.0590, jobs: 12},
	{uid: "100091776540012", name: "Liam O'Connor", login: fb.LoginToken, earned: 0.0480, jobs: 10},
	{uid: "100064409912347", name: "Yuki Tanaka", login: fb.LoginCookie, proxy: "45.86.201.16:8000:u3:p3", state: stCookieExpired, note: "Update the login to continue", earned: 0.0120, jobs: 3},
	{uid: "100097123004581", name: "Amara Okafor", login: fb.LoginToken, proxy: "103.149.88.3:8080", earned: 0.0530, jobs: 11, mode: modeFlaky},
	{uid: "100082265590314", name: "Greenleaf Cafe", login: fb.LoginToken, proxy: "45.86.201.17:8000", earned: 0.0440, jobs: 9, page: true},
	{uid: "100069981234470", name: "Lena Novak", login: fb.LoginCookie, proxy: "185.22.10.11:3128", state: stCheckpoint, note: "Facebook asks to confirm this account"},
	{uid: "100095512087763", name: "Carlos Mendes", login: fb.LoginToken, proxy: "177.54.30.40:8080", earned: 0.0390, jobs: 8},
	{uid: "100076634410928", name: "Emily Clarke", login: fb.LoginToken, proxy: "51.158.68.27:8811", state: stPending, note: "Sent to like4likes for review"},
	{uid: "100087745219906", name: "Arjun Mehta", login: fb.LoginCookie, proxy: "103.149.88.4:8080", state: stNotAccepted, note: "like4likes rejected this account"},
	{uid: "100092218876540", name: "Isabella Romano", login: fb.LoginToken, proxy: "91.107.4.42:9000", earned: 0.0360, jobs: 7},
	{uid: "100073390451267", name: "Jonas Berg", login: fb.LoginCookie, earned: 0.0310, jobs: 6},
	{uid: "100084458823319", name: "Maya Levi", login: fb.LoginToken, proxy: "23.94.55.122:6012", earned: 0.0300, jobs: 6},
}

// badProxy never answers until the user gives the account another proxy.
const badProxy = "177.54.30.21:8080"

// seedUA is the browser id of every seeded account. A login check made
// with it is a seeded account being fixed (UpdateSecret / Re-check).
const seedUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) demo"

// pastedNames are the made-up people behind logins pasted during a demo.
var pastedNames = []string{
	"Ethan Brooks", "Olivia Bennett", "Noah Fischer", "Sofia Marchetti", "Liam O'Connor", "Chloe Dubois",
	"Mateo Alvarez", "Emma Lindqvist", "Lucas Tremblay", "Isabella Rossi", "Oliver Novak", "Mia Schneider",
	"Jacob Walsh", "Ava Kowalczyk", "Samuel Price", "Grace Nakamura", "Leo Martins", "Zoe Andersen",
	"Henry Clarke", "Nora Haddad",
}

// pastedIdentity is the fake Facebook answer for a login pasted into
// Add accounts: the same login always gives the same account. A cookie
// keeps its c_user id; other logins get a 15-digit id starting 1000.
func pastedIdentity(secret string) fb.Identity {
	h := sha256.Sum256([]byte(secret))
	n := binary.BigEndian.Uint64(h[:8])
	uid := cookieUID(secret)
	if uid == "" {
		uid = fmt.Sprintf("1000%011d", n%100000000000)
	}
	return fb.Identity{UID: uid, Name: pastedNames[n%uint64(len(pastedNames))]}
}

// cookieUID returns the digits of c_user in a cookie ("" when none).
func cookieUID(secret string) string {
	for _, p := range strings.Split(secret, ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(p), "=")
		if ok && k == "c_user" && v != "" && strings.Trim(v, "0123456789") == "" {
			return v
		}
	}
	return ""
}

// Countries of the demo proxy hosts (two-letter codes, like the real probe).
var countries = map[string]string{
	"45.86.201.14": "US", "45.86.201.15": "US", "45.86.201.16": "US", "45.86.201.17": "US",
	"185.22.10.7": "PL", "185.22.10.9": "PL", "185.22.10.11": "PL",
	"23.94.55.120": "CA", "23.94.55.121": "CA", "23.94.55.122": "CA",
	"103.149.88.2": "IN", "103.149.88.3": "IN", "103.149.88.4": "IN",
	"177.54.30.21": "BR", "177.54.30.40": "BR",
	"91.107.4.33": "DE", "91.107.4.40": "DE", "91.107.4.41": "DE", "91.107.4.42": "DE",
	"51.158.68.26": "FR", "51.158.68.27": "FR",
}

// The earnings chart of the mockup: the last nine hours, oldest first.
var hourShape = []float64{20, 34, 28, 52, 46, 70, 61, 82, 94}

const (
	seedTotal   = 1.2840
	seedDone    = 214
	seedFailed  = 6
	seedSkipped = 3
)

// Demo holds the fake back ends. Safe for concurrent use.
type Demo struct {
	mu       sync.Mutex
	rng      *rand.Rand
	balance  float64
	bySecret map[string]seed
	byUID    map[string]seed
	pending  map[string]time.Time // uid -> when like4likes approves it
	rewards  map[string]float64   // job id -> reward
	seq      int
	reviewIn time.Duration
	upd      *updateDemo // fake update (EnvUpdate), nil when off
}

// New builds the demo back ends.
func New() *Demo {
	d := &Demo{
		rng:      rand.New(rand.NewSource(time.Now().UnixNano())),
		balance:  12.48,
		bySecret: map[string]seed{},
		byUID:    map[string]seed{},
		pending:  map[string]time.Time{},
		rewards:  map[string]float64{},
		reviewIn: 10 * time.Minute,
	}
	now := time.Now()
	for i, s := range seeds {
		d.bySecret[secretOf(i, s)] = s
		d.byUID[s.uid] = s
		if s.state == stPending {
			d.pending[s.uid] = now.Add(d.reviewIn)
		}
	}
	return d
}

// secretOf is the made-up login saved for seed i. Expired logins carry a
// marker so the fake Facebook refuses them until the user pastes a new one.
func secretOf(i int, s seed) string {
	tag := "ok"
	switch s.state {
	case stTokenExpired, stCookieExpired:
		tag = "expired"
	case stCheckpoint:
		tag = "checkpoint"
	}
	return fmt.Sprintf("demo-%s-%s-%02d", s.login, tag, i+1)
}

const dirPrefix = "Like4LikesTool-demo-"

// Dir makes a fresh temporary data folder for one demo session. Demo
// folders older than a day are deleted first (best effort), so they do not
// pile up; a demo running right now is never touched.
func Dir() (string, error) {
	old, _ := filepath.Glob(filepath.Join(os.TempDir(), dirPrefix+"*"))
	for _, d := range old {
		if idle(d) > 24*time.Hour {
			_ = os.RemoveAll(d)
		}
	}
	return os.MkdirTemp("", dirPrefix)
}

// idle is how long nothing in folder d was written (its log is appended
// while a demo runs); 0 when d is not a folder.
func idle(d string) time.Duration {
	fi, err := os.Stat(d)
	if err != nil || !fi.IsDir() {
		return 0
	}
	last := fi.ModTime()
	_ = filepath.WalkDir(d, func(_ string, e os.DirEntry, err error) error {
		if err == nil {
			if info, ierr := e.Info(); ierr == nil && info.ModTime().After(last) {
				last = info.ModTime()
			}
		}
		return nil
	})
	return time.Since(last)
}

// Seed writes the settings, the 24 accounts and today's earnings into the
// store's folder dir (a fresh demo folder).
func (d *Demo) Seed(store *vault.Store, dir string) error {
	set := vault.DefaultSettings()
	set.APIToken = "demo-api-token"
	if err := store.SaveSettings(set); err != nil {
		return err
	}
	now := time.Now()
	accs := make([]vault.Account, 0, len(seeds))
	for i, s := range seeds {
		acc := vault.Account{
			UID: s.uid, Name: s.name, Login: s.login, Secret: secretOf(i, s), Proxy: s.proxy,
			UA: seedUA, IsPage: s.page, Enabled: true,
			State: s.state, StateNote: s.note, Kinds: nil,
			AddedAt:   now.Add(-time.Duration(30+i*7) * time.Hour),
			CheckedAt: now.Add(-time.Duration(2+i) * time.Minute),
		}
		if s.state == stPending {
			acc.AddedAt = now.Add(-18 * time.Minute)
		}
		accs = append(accs, acc)
	}
	if err := store.SaveAccounts(accs); err != nil {
		return err
	}
	return writeDay(dir, now)
}

// writeDay seeds today's stats file with the mockup's numbers.
func writeDay(dir string, now time.Time) error {
	ds := vault.DayStats{
		Done: seedDone, Failed: seedFailed, Skipped: seedSkipped,
		ByUID: map[string]float64{}, JobsByUID: map[string]int{},
	}
	var shape float64
	for _, v := range hourShape {
		shape += v
	}
	total := seedTotal
	big := earnedOverride()
	if big > 0 {
		total = big
	}
	h0 := now.Hour() - len(hourShape) + 1
	for i, v := range hourShape {
		if h := h0 + i; h >= 0 {
			ds.ByHour[h] = total * v / shape
		}
	}
	for _, s := range seeds {
		if s.earned > 0 {
			ds.ByUID[s.uid] = s.earned
			ds.JobsByUID[s.uid] = s.jobs
		}
	}
	if big > 0 {
		ds.ByUID[seeds[0].uid] = big
	}
	for _, v := range ds.ByHour {
		ds.Total += v
	}
	b, err := json.Marshal(ds)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "stats", now.Format("2006-01-02")+".json"), b, 0o600)
}

// pause sleeps a random time in [lo, hi], or until ctx ends.
func (d *Demo) pause(ctx context.Context, lo, hi time.Duration) error {
	d.mu.Lock()
	w := lo + time.Duration(d.rng.Int63n(int64(hi-lo)+1))
	d.mu.Unlock()
	t := time.NewTimer(w)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (d *Demo) chance(p float64) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.rng.Float64() < p
}

// ---- like4likes ----

// API is the fake like4likes task API.
type API struct {
	d     *Demo
	token string
}

// API returns the fake like4likes client for a token that is accepted.
func (d *Demo) API() *API { return d.APIFor("demo-token") }

// APIFor returns the fake client for a token. Me refuses a token that is
// shorter than 8 characters or contains "bad" or "wrong" (any case), exactly
// like the real API refuses a wrong token (HTTP 401 DENIED).
func (d *Demo) APIFor(token string) *API { return &API{d: d, token: token} }

// Me returns the demo profile; the balance grows with reported jobs.
func (a *API) Me(ctx context.Context) (l4l.Profile, error) {
	if tokenRefused(a.token) {
		return l4l.Profile{}, &l4l.APIError{Code: l4l.CodeDenied, HTTP: 401}
	}
	a.d.mu.Lock()
	defer a.d.mu.Unlock()
	return l4l.Profile{Username: "mike_r", Balance: a.d.balance, Currency: "USDCoin"}, nil
}

// tokenRefused reports whether the demo treats a token as wrong.
func tokenRefused(token string) bool {
	t := strings.ToLower(token)
	return len(token) < 8 || strings.Contains(t, "bad") || strings.Contains(t, "wrong")
}

// Job targets per kind, shown in the feed and on the rows.
var targets = map[string][]string{
	"follow":    {"fb.com/greenleafcafe.atx", "fb.com/anna.kraus.photo", "fb.com/oakandember.bbq", "fb.com/sunset.yoga.studio"},
	"like_page": {"fb.com/berlinbikeshop", "fb.com/lonestarrealty", "fb.com/urbanthreads.co", "fb.com/bluewave.surf"},
	"reaction":  {"post by Urban Threads", "post by Lone Star Realty", "post by Oak & Ember BBQ", "post by Berlin Bike Shop"},
	"commentfb": {"post by Sunset Yoga", "post by Greenleaf Cafe"},
	"share":     {"post by Blue Wave Surf", "post by Anna Kraus"},
	"other":     {"fb.com/groups/plantlovers", "fb.com/citybakery.nyc"},
}

// Credits per kind (earning = credits / 1000).
var rewards = map[string]float64{"follow": 6, "like_page": 5, "reaction": 4, "commentfb": 8, "share": 7, "other": 5}

func group(kind string) string {
	switch kind {
	case "follow", "like_page", "commentfb", "share":
		return kind
	case "like", "love", "care", "haha", "wow", "sad", "angry":
		return "reaction"
	}
	return "other"
}

// FetchTasks hands out one job most of the time; accounts under review get
// WAIT, accounts with nothing to do get EMPTY.
func (a *API) FetchTasks(ctx context.Context, account string, kinds []string, limit int) ([]l4l.Task, error) {
	d := a.d
	if err := d.pause(ctx, 150*time.Millisecond, 500*time.Millisecond); err != nil {
		return nil, err
	}
	if err := d.fetchRefused(); err != nil {
		return nil, err
	}
	d.mu.Lock()
	until, pending := d.pending[account]
	s := d.byUID[account]
	d.mu.Unlock()
	if pending && time.Now().Before(until) {
		return nil, &l4l.APIError{Code: l4l.CodeWait, HTTP: 200, Reasons: []string{l4l.ReasonUnderReview}}
	}
	if s.mode == modeEmpty || len(kinds) == 0 || d.chance(0.12) {
		return nil, &l4l.APIError{Code: l4l.CodeEmpty, HTTP: 200, Reasons: []string{"no_suitable_jobs"}}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	kind := kinds[d.rng.Intn(len(kinds))]
	g := group(kind)
	list := targets[g]
	d.seq++
	id := "demo-task-" + strconv.Itoa(d.seq) // like4likes task_id
	d.rewards[id] = rewards[g]
	return []l4l.Task{{
		JobID: id, Kind: kind, Network: "facebook", Target: list[d.rng.Intn(len(list))],
		ObjectID: strconv.FormatInt(100000000000000+d.rng.Int63n(899999999999999), 10), Reward: rewards[g],
	}}, nil
}

// ReportTask adds the reward of a successful job to the balance.
func (a *API) ReportTask(ctx context.Context, jobID string, success, dead bool) error {
	if err := a.d.pause(ctx, 100*time.Millisecond, 300*time.Millisecond); err != nil {
		return err
	}
	a.d.mu.Lock()
	defer a.d.mu.Unlock()
	if r, ok := a.d.rewards[jobID]; ok {
		if success {
			a.d.balance += r / 1000
		}
		delete(a.d.rewards, jobID)
	}
	return nil
}

// AddAccounts accepts every account and puts it under review.
func (a *API) AddAccounts(ctx context.Context, uids []string) (l4l.AddResult, error) {
	a.d.mu.Lock()
	defer a.d.mu.Unlock()
	for _, u := range uids {
		a.d.pending[u] = time.Now().Add(a.d.reviewIn)
	}
	return l4l.AddResult{Added: len(uids)}, nil
}

// ---- Facebook ----

var errNoAnswer = fmt.Errorf("demo proxy did not answer: %w", context.DeadlineExceeded)

// identity answers a login check the way Facebook would.
func (d *Demo) identity(secret string, proxy netx.ProxySpec) (fb.Identity, error) {
	if !proxy.IsDirect() && proxy.User == "" && proxy.Host+":"+strconv.Itoa(proxy.Port) == badProxy {
		return fb.Identity{}, errNoAnswer
	}
	d.mu.Lock()
	s, ok := d.bySecret[secret]
	d.mu.Unlock()
	if !ok {
		// A login pasted during the demo: it works; its id is unknown.
		return fb.Identity{}, nil
	}
	switch s.state {
	case stTokenExpired, stCookieExpired:
		return fb.Identity{}, fmt.Errorf("%w (demo: session expired)", fb.ErrLoginDead)
	case stCheckpoint:
		return fb.Identity{}, fmt.Errorf("%w (demo: checkpoint)", fb.ErrLoginDead)
	}
	return fb.Identity{UID: s.uid, Name: s.name, IsPage: s.page}, nil
}

// WhoAmI is the app's login check (import, fix, re-check). A login the
// demo does not know reads as a made-up account (pastedIdentity), except
// when a seeded account is being fixed: then any pasted login works and
// keeps that account's id.
func (d *Demo) WhoAmI(ctx context.Context, kind fb.LoginKind, secret, cookie, ua string, proxy netx.ProxySpec) (fb.Identity, error) {
	if err := d.pause(ctx, 300*time.Millisecond, 900*time.Millisecond); err != nil {
		return fb.Identity{}, err
	}
	id, err := d.identity(secret, proxy)
	if err == nil && id.UID == "" && ua != seedUA {
		id = pastedIdentity(secret)
	}
	return id, err
}

// Probe is the fake proxy test.
func (d *Demo) Probe(ctx context.Context, p netx.ProxySpec) (netx.ProbeResult, error) {
	if err := d.pause(ctx, 200*time.Millisecond, 700*time.Millisecond); err != nil {
		return netx.ProbeResult{}, err
	}
	if !p.IsDirect() && p.User == "" && p.Host+":"+strconv.Itoa(p.Port) == badProxy {
		return netx.ProbeResult{}, errNoAnswer
	}
	ip, country := p.Host, countries[p.Host]
	if p.IsDirect() {
		ip = "203.0.113.24"
	}
	if country == "" {
		country = "US"
	}
	d.mu.Lock()
	ms := 120 + d.rng.Intn(200)
	d.mu.Unlock()
	return netx.ProbeResult{IP: ip, Country: country, Latency: time.Duration(ms) * time.Millisecond}, nil
}

// Worker is the fake Facebook session of one account.
type Worker struct {
	d   *Demo
	acc vault.Account
}

// NewWorker builds the fake session for an account (same shape as the
// engine's real worker).
func (d *Demo) NewWorker(acc vault.Account) *Worker { return &Worker{d: d, acc: acc} }

// WhoAmI checks the account's login through its proxy.
func (w *Worker) WhoAmI(ctx context.Context) (fb.Identity, error) {
	if err := w.d.pause(ctx, 300*time.Millisecond, 900*time.Millisecond); err != nil {
		return fb.Identity{}, err
	}
	p, err := netx.ParseProxy(w.acc.Proxy)
	if err != nil {
		return fb.Identity{}, err
	}
	id, err := w.d.identity(w.acc.Secret, p)
	if err == nil && id.UID == "" {
		id = fb.Identity{UID: w.acc.UID, Name: w.acc.Name, IsPage: w.acc.IsPage}
	}
	return id, err
}

// Perform takes a few seconds and mostly succeeds.
func (w *Worker) Perform(ctx context.Context, kind, objectID, text string) fb.Result {
	w.d.performStart(w.acc.UID)
	err := w.d.pause(ctx, 2*time.Second, 7*time.Second)
	if err == nil {
		err = w.d.performHold(ctx, w.acc.UID) // a job finished during the update demo
	}
	w.d.performDone(w.acc.UID)
	if err != nil {
		return fb.Result{Outcome: fb.Failed, Note: "cancelled"}
	}
	w.d.mu.Lock()
	s := w.d.byUID[w.acc.UID]
	roll := w.d.rng.Float64()
	w.d.mu.Unlock()
	switch {
	case s.mode == modeFlaky:
		return fb.Result{Outcome: fb.Failed, Note: "Facebook did not confirm the action"}
	case roll < 0.04:
		return fb.Result{Outcome: fb.TargetGone, Note: "Post was removed by the owner"}
	case roll < 0.08:
		return fb.Result{Outcome: fb.Failed, Note: "Page unavailable"}
	}
	return fb.Result{Outcome: fb.Done}
}
