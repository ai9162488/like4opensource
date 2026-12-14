package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"like4likes-tool/internal/engine"
	"like4likes-tool/internal/fb"
	"like4likes-tool/internal/feed"
	"like4likes-tool/internal/intake"
	"like4likes-tool/internal/l4l"
	"like4likes-tool/internal/netx"
	"like4likes-tool/internal/vault"
)

// Proxy choices of the Add accounts dialog and of Settings.ProxyFallback.
const (
	proxyModeLine = "line" // each line's own proxy
	proxyModeList = "list" // one list shared round-robin by lines without a proxy
	proxyModeNone = "none" // no proxy at all

	proxyFallbackDirect = "direct" // lines without a proxy use this computer's internet
	proxyFallbackList   = "list"   // lines without a proxy take the next one from the list
)

// Preview results.
const (
	resultReady   = "Ready"
	resultAlready = "Already added"
	resultAdded   = "Added"
)

const errEmptyList = "The proxy list is empty."

const errProxyText = "The proxy is not valid. Use host:port, host:port:user:pass or http://host:port."

// placeholderPrefix marks an account whose Facebook id could not be read
// when it was added. Such accounts never run and are never sent to
// like4likes until a fix or re-check reads the real id.
const placeholderPrefix = "unverified-"

func isPlaceholder(uid string) bool { return strings.HasPrefix(uid, placeholderPrefix) }

// placeholderUID derives a stable local id from the secret (a hash, never
// the secret itself).
func placeholderUID(secret string) string {
	h := sha256.Sum256([]byte(secret))
	return placeholderPrefix + hex.EncodeToString(h[:6])
}

// PreviewLine is one row of the Add accounts preview. A line is skipped
// when Result is "" (Err says why) or "Already added". Otherwise it is
// added: Result is Ready or the problem state it gets, Note explains the
// problem, and Err is set when its id is unknown (added, not sent).
type PreviewLine struct {
	No         int    `json:"no"`
	UID        string `json:"uid"`
	Name       string `json:"name"`
	Login      string `json:"login"`
	ProxyLabel string `json:"proxyLabel"`
	Result     string `json:"result"`
	Err        string `json:"err"`
	Note       string `json:"note"`
}

// AddSummary is the outcome of AddImported.
type AddSummary struct {
	Added   int `json:"added"`   // accounts saved
	Already int `json:"already"` // lines skipped: account already in the tool
	Skipped int `json:"skipped"` // lines skipped: errors
	Sent    int `json:"sent"`    // ids sent to like4likes for review
	// Answers of like4likes accounts/add.
	Accepted      int      `json:"accepted"`
	AlreadyOnSite int      `json:"alreadyOnSite"`
	Invalid       []string `json:"invalid"`
	Frozen        bool     `json:"frozen"`
	// SendErr is set when the ids could not be sent (the accounts are
	// saved anyway and are sent again when they run).
	SendErr string        `json:"sendErr"`
	Lines   []PreviewLine `json:"lines"`
}

// importItem is one parsed line on its way into the vault.
type importItem struct {
	line     intake.Line
	proxy    string // canonical; "" = direct
	proxyErr string
	checked  bool // a WhoAmI was run
	id       fb.Identity
	idErr    error
	already  bool
	dupOf    int // line number of an earlier line with the same account
}

// uid is the account id known for the line ("" when none): the id Facebook
// answered, else the cookie's c_user. A digit field of the line is only a
// guess and is never used as the id.
func (it *importItem) uid() string {
	if it.checked && it.idErr == nil && it.id.UID != "" {
		return it.id.UID
	}
	if it.line.UIDSure {
		return it.line.UIDHint
	}
	return ""
}

// proxyEntry is one line of a pasted proxy list.
type proxyEntry struct {
	spec string
	err  string
}

// parseProxyList reads one proxy per line; blank and # lines are skipped.
func parseProxyList(list string) []proxyEntry {
	var out []proxyEntry
	n := 0
	for _, raw := range strings.Split(list, "\n") {
		n++
		s := strings.TrimSpace(raw)
		if s == "" || strings.HasPrefix(s, "#") {
			continue
		}
		p, err := netx.ParseProxy(s)
		if err != nil {
			out = append(out, proxyEntry{err: fmt.Sprintf("Proxy list line %d is not valid. Use host:port, host:port:user:pass or http://host:port.", n)})
			continue
		}
		out = append(out, proxyEntry{spec: p.String()})
	}
	return out
}

// planImport parses the text, picks each line's proxy, marks lines already
// in the vault and reads each new account's name and id from Facebook.
func (a *App) planImport(text, format string, custom []string, mode, list string) ([]*importItem, error) {
	switch mode {
	case "":
		mode = proxyModeLine
	case proxyModeLine, proxyModeList, proxyModeNone:
	default:
		return nil, errors.New("Unknown proxy choice: " + mode)
	}
	f := intake.Format(format)
	if format == "" {
		f = intake.FormatAuto
	}
	lines := intake.Parse(text, f, custom)
	listed := parseProxyList(list)
	useList := mode == proxyModeList || (mode == proxyModeLine && a.currentSettings().ProxyFallback == proxyFallbackList)

	a.acctMu.Lock()
	saved, err := a.loadLocked()
	a.acctMu.Unlock()
	if err != nil {
		return nil, err
	}
	uids, secrets := existing(saved)

	items := make([]*importItem, 0, len(lines))
	next := 0
	for _, l := range lines {
		it := &importItem{line: l}
		items = append(items, it)
		if l.Err != "" {
			continue
		}
		if secrets[l.Secret] || (l.UIDSure && uids[l.UIDHint]) {
			it.already = true
			continue
		}
		switch {
		case mode == proxyModeNone:
		case l.Proxy != "":
			it.proxy = l.Proxy
		case useList && len(listed) == 0:
			// Never fall back to this computer's internet silently: that
			// would show the user's own IP to Facebook.
			it.proxyErr = errEmptyList
		case useList:
			e := listed[next%len(listed)]
			next++
			it.proxy, it.proxyErr = e.spec, e.err
		}
	}

	var wg sync.WaitGroup
	for _, it := range items {
		if it.line.Err != "" || it.already || it.proxyErr != "" {
			continue
		}
		wg.Add(1)
		go func(it *importItem) {
			defer wg.Done()
			a.lookSem <- struct{}{}
			defer func() { <-a.lookSem }()
			it.id, it.idErr = a.lookupLine(it.line, it.proxy)
			it.checked = true
		}(it)
	}
	wg.Wait()

	seen := map[string]int{}
	for _, it := range items {
		if it.line.Err != "" || it.already || it.proxyErr != "" {
			continue
		}
		uid := it.uid()
		if uid == "" {
			continue
		}
		if uids[uid] {
			it.already = true
		} else if n, ok := seen[uid]; ok {
			it.dupOf = n
		} else {
			seen[uid] = it.line.No
		}
	}
	return items, nil
}

func existing(accs []vault.Account) (uids, secrets map[string]bool) {
	uids, secrets = map[string]bool{}, map[string]bool{}
	for _, acc := range accs {
		uids[acc.UID] = true
		secrets[acc.Secret] = true
	}
	return uids, secrets
}

// lineCookie is the session cookie stored with a line's token ("" for
// cookie logins, which hold their cookie in Secret).
func lineCookie(l intake.Line) string {
	if l.Login == fb.LoginToken {
		return l.Cookie
	}
	return ""
}

// lookupLine reads the account behind a line, cached per (login, cookie,
// proxy).
func (a *App) lookupLine(l intake.Line, proxy string) (fb.Identity, error) {
	key := string(l.Login) + "\x00" + l.Secret + "\x00" + lineCookie(l) + "\x00" + proxy
	return a.lookups.get(key, func() (fb.Identity, error) {
		p, err := netx.ParseProxy(proxy)
		if err != nil {
			return fb.Identity{}, errBadProxy
		}
		ctx, cancel := context.WithTimeout(a.base, lookupTimeout)
		defer cancel()
		return a.d.WhoAmI(ctx, l.Login, l.Secret, lineCookie(l), netx.PickBrowserUA(nil), p)
	})
}

// facebookWhoAmI is the real login check.
func facebookWhoAmI(ctx context.Context, kind fb.LoginKind, secret, cookie, ua string, p netx.ProxySpec) (fb.Identity, error) {
	return fb.NewSession(kind, secret, ua, netx.NewClient(p, lookupTimeout)).WithCookie(cookie).WhoAmI(ctx)
}

var errBadProxy = errors.New("invalid proxy")

// failState maps a failed login check to the state an account gets
// ("" when the failure says nothing certain about the account).
func failState(login fb.LoginKind, err error, direct bool) (state, note string) {
	switch {
	case errors.Is(err, fb.ErrLoginDead):
		switch {
		case strings.Contains(strings.ToLower(err.Error()), "checkpoint"):
			return engine.Checkpoint, "Update the login to continue"
		case login == fb.LoginCookie:
			return engine.CookieExpired, "Update the login to continue"
		}
		return engine.TokenExpired, "Update the login to continue"
	case errors.Is(err, errBadProxy):
		return engine.ProxyFailed, "Invalid proxy"
	case netx.IsNetFailure(err) || errors.Is(err, context.DeadlineExceeded):
		if direct {
			return engine.ProxyFailed, "Could not reach Facebook"
		}
		return engine.ProxyFailed, "Could not reach Facebook through the proxy"
	}
	return "", "Could not check the login"
}

const noteNoID = "The account ID is unknown, so it is not sent to like4likes until the login or proxy is fixed."

// outcome is how an importable line is added: its state and a note.
func (it *importItem) outcome() (state, note string) {
	if it.idErr == nil {
		return "", ""
	}
	state, note = failState(it.line.Login, it.idErr, it.proxy == "")
	if it.uid() == "" && state == "" {
		state = engine.ProxyFailed
	}
	return state, note
}

// skipped reports lines that are not added because of an error.
func (it *importItem) skipped() bool {
	return it.line.Err != "" || it.proxyErr != "" || it.dupOf > 0
}

func (it *importItem) preview() PreviewLine {
	pl := PreviewLine{No: it.line.No, Login: string(it.line.Login)}
	switch {
	case it.line.Err != "":
		pl.Err = it.line.Err
		return pl
	case it.already:
		pl.UID, pl.Result = it.uid(), resultAlready
		return pl
	case it.proxyErr != "":
		pl.Err = it.proxyErr
		return pl
	case it.dupOf > 0:
		pl.Err = fmt.Sprintf("Duplicate of line %d", it.dupOf)
		return pl
	}
	pl.UID, pl.Name = it.uid(), it.id.Name
	pl.ProxyLabel, _ = proxyLabel(it.proxy)
	state, note := it.outcome()
	pl.Result, pl.Note = resultReady, note
	if state != "" {
		pl.Result = state
	}
	if pl.UID == "" {
		pl.Err = noteNoID // added, but not sent to like4likes
	}
	return pl
}

// PreviewImport parses pasted account lines and shows what Add would do.
// proxyMode is line, list or none; proxyList holds one proxy per line.
func (a *App) PreviewImport(text, format string, custom []string, proxyMode string, proxyList string) []PreviewLine {
	items, err := a.planImport(text, format, custom, proxyMode, proxyList)
	if err != nil {
		return []PreviewLine{{Err: err.Error()}}
	}
	out := make([]PreviewLine, 0, len(items))
	for _, it := range items {
		out = append(out, it.preview())
	}
	return out
}

// AddImported saves the new accounts from the pasted lines and sends their
// ids to like4likes for review. Refused while the tool updates.
func (a *App) AddImported(text, format string, custom []string, proxyMode, proxyList string) (AddSummary, error) {
	if err := a.runLocked(); err != nil {
		return AddSummary{}, err
	}
	items, err := a.planImport(text, format, custom, proxyMode, proxyList)
	if err != nil {
		return AddSummary{}, err
	}
	for _, it := range items {
		if it.proxyErr == errEmptyList {
			return AddSummary{}, errors.New(errEmptyList)
		}
	}
	sum := AddSummary{Invalid: []string{}, Lines: make([]PreviewLine, 0, len(items))}
	now := a.d.Now()
	var send, added []string

	a.acctMu.Lock()
	accs, err := a.loadLocked()
	if err != nil {
		a.acctMu.Unlock()
		return AddSummary{}, err
	}
	uids, secrets := existing(accs)
	for _, it := range items {
		pl := it.preview()
		if it.skipped() {
			sum.Skipped++
			sum.Lines = append(sum.Lines, pl)
			continue
		}
		uid := it.uid()
		if pl.Result == resultAlready || secrets[it.line.Secret] || (uid != "" && uids[uid]) {
			pl.Result, pl.Note, pl.Err = resultAlready, "", ""
			sum.Already++
			sum.Lines = append(sum.Lines, pl)
			continue
		}
		state, note := it.outcome()
		acc := vault.Account{
			UID: uid, Name: it.id.Name, Login: it.line.Login, Secret: it.line.Secret, Cookie: lineCookie(it.line),
			Proxy: it.proxy, UA: netx.PickBrowserUA(nil), IsPage: it.id.IsPage, Enabled: true,
			State: state, StateNote: note, AddedAt: now,
		}
		if it.checked {
			acc.CheckedAt = now
		}
		if uid == "" {
			acc.UID = placeholderUID(it.line.Secret)
		} else {
			send = append(send, uid)
		}
		pl.UID, pl.Result = acc.UID, resultAdded
		added = append(added, acc.UID)
		accs = append(accs, acc)
		uids[acc.UID], secrets[acc.Secret] = true, true
		sum.Added++
		sum.Lines = append(sum.Lines, pl)
	}
	if sum.Added > 0 {
		if err := a.saveLocked(accs); err != nil {
			a.acctMu.Unlock()
			return AddSummary{}, err
		}
	}
	a.acctMu.Unlock()

	if len(send) > 0 {
		res, err := a.register(send)
		if err != nil {
			sum.SendErr = apiMessage(err).Error()
		} else {
			sum.Sent = len(send)
			sum.Accepted, sum.AlreadyOnSite, sum.Frozen = res.Added, res.Already, res.Frozen
			if res.Invalid != nil {
				sum.Invalid = res.Invalid
			}
		}
	}
	// While accounts are running, new ones join (pending ones start
	// earning as soon as like4likes approves them).
	if len(added) > 0 && a.isConnected() && a.running() && a.runLocked() == nil {
		a.acctMu.Lock()
		a.eng.Start(a.runnableLocked(added)...)
		a.acctMu.Unlock()
	}
	a.statusTh.kick()
	return sum, nil
}

// register sends account ids to like4likes and records the answer:
// rejected ids become Not accepted, the others Pending review.
func (a *App) register(uids []string) (l4l.AddResult, error) {
	c := a.api.get()
	if c == nil || !a.isConnected() {
		return l4l.AddResult{}, errNotConnected
	}
	ctx, cancel := context.WithTimeout(a.base, 2*apiTimeout)
	defer cancel()
	res, err := c.AddAccounts(ctx, uids)
	if err != nil {
		return l4l.AddResult{}, err
	}
	invalid := map[string]bool{}
	for _, u := range res.Invalid {
		invalid[u] = true
	}
	sent := map[string]bool{}
	for _, u := range uids {
		sent[u] = true
	}
	live := map[string]bool{}
	for _, s := range a.eng.Snapshot() {
		live[s.UID] = active(s)
	}
	now := a.d.Now()
	a.acctMu.Lock()
	defer a.acctMu.Unlock()
	accs, err := a.loadLocked()
	if err != nil {
		return res, err
	}
	changed := false
	for i := range accs {
		acc := &accs[i]
		if !sent[acc.UID] {
			continue
		}
		switch {
		case invalid[acc.UID]:
			acc.State, acc.StateNote = engine.NotAccepted, "like4likes did not accept this account"
		case live[acc.UID]:
			continue // its run loop shows the real state
		case acc.State == "" || acc.State == engine.Ready || acc.State == engine.NotAccepted:
			acc.State, acc.StateNote = engine.PendingReview, "Sent to like4likes for review"
		default:
			continue
		}
		acc.CheckedAt = now
		delete(a.pend, acc.UID)
		changed = true
	}
	if changed {
		if err := a.saveLocked(accs); err != nil {
			return res, err
		}
	}
	return res, nil
}

// ---- account edits ----

// restartLocked applies an edit: accounts with a live loop are restarted,
// fixed ones are started. Caller holds acctMu. held (runLocked, read by the
// caller before acctMu: flowMu is never taken under acctMu): an update holds
// the accounts, nothing is stopped or started; a live loop stays live, so it
// stays in the list that starts again after the update, and the edit
// applies then.
func (a *App) restartLocked(live map[string]bool, fixed []string, edited []string, held bool) {
	if held {
		return
	}
	var stop, start []string
	for _, uid := range edited {
		if live[uid] {
			stop = append(stop, uid)
			start = append(start, uid)
		}
	}
	if a.isConnected() {
		for _, uid := range fixed {
			if !live[uid] && !isPlaceholder(uid) {
				start = append(start, uid)
			}
		}
	} else {
		start = start[:0]
	}
	if len(stop) > 0 {
		a.eng.Stop(stop...)
	}
	if len(start) > 0 {
		a.eng.Start(start...)
	}
}

func (a *App) liveSet() map[string]bool {
	live := map[string]bool{}
	for _, s := range a.eng.Snapshot() {
		if active(s) {
			live[s.UID] = true
		}
	}
	return live
}

// SetProxy changes the proxy of the given accounts. mode: rotate (the list
// is shared in turn), same (every account gets the first proxy) or remove
// (direct). A failed proxy state is cleared and the account restarted.
func (a *App) SetProxy(uids []string, mode, list string) error {
	var specs []string
	if mode != "remove" {
		if mode != "rotate" && mode != "same" {
			return errors.New("Unknown proxy action: " + mode)
		}
		for _, e := range parseProxyList(list) {
			if e.err != "" {
				return errors.New(e.err)
			}
			specs = append(specs, e.spec)
		}
		if len(specs) == 0 {
			return errors.New("Paste at least one proxy.")
		}
	}
	want := map[string]string{}
	for i, uid := range uids {
		switch mode {
		case "remove":
			want[uid] = ""
		case "same":
			want[uid] = specs[0]
		default:
			want[uid] = specs[i%len(specs)]
		}
	}

	held := a.runLocked() != nil
	a.acctMu.Lock()
	a.noteStatesLocked()
	live := a.liveSet()
	accs, err := a.loadLocked()
	if err != nil {
		a.acctMu.Unlock()
		return err
	}
	var edited, fixed, unverified []string
	for i := range accs {
		acc := &accs[i]
		p, ok := want[acc.UID]
		if !ok {
			continue
		}
		acc.Proxy = p
		edited = append(edited, acc.UID)
		if state, _ := a.savedStateLocked(*acc); state == engine.ProxyFailed {
			acc.State, acc.StateNote = "", ""
			delete(a.pend, acc.UID)
			fixed = append(fixed, acc.UID)
		}
		if isPlaceholder(acc.UID) {
			unverified = append(unverified, acc.UID)
		}
	}
	if err := a.saveLocked(accs); err != nil {
		a.acctMu.Unlock()
		return err
	}
	a.restartLocked(live, fixed, edited, held)
	a.acctMu.Unlock()
	if len(unverified) > 0 {
		a.recheck(unverified, true)
	}
	a.statusTh.kick()
	return nil
}

// UpdateSecret replaces an account's token or cookie (checked with Facebook
// first), clears an expired-login state and starts the account. A pasted
// token keeps the cookie pasted with it; a bare token keeps the account's
// old cookie only when that cookie is the account's own (c_user).
func (a *App) UpdateSecret(uid, secret string) error {
	var line intake.Line
	for _, l := range intake.Parse(secret, intake.FormatAuto, nil) {
		if l.Err != "" {
			return errors.New(l.Err)
		}
		if line.Secret != "" {
			return errors.New("Paste one token or cookie.")
		}
		line = l
	}
	if line.Secret == "" {
		return errors.New("Paste a token or a cookie.")
	}
	placeholder := isPlaceholder(uid)
	if !placeholder && line.UIDSure && line.UIDHint != uid {
		return fmt.Errorf("This cookie belongs to another account (%s).", line.UIDHint)
	}

	a.acctMu.Lock()
	saved, lerr := a.loadLocked()
	a.acctMu.Unlock()
	if lerr != nil {
		return lerr
	}
	acc, ok := findAccount(saved, uid)
	if !ok {
		return errors.New("Account not found.")
	}
	cookie := lineCookie(line)
	if line.Login == fb.LoginToken && cookie == "" {
		cookie = keptCookie(acc)
	}
	p, perr := netx.ParseProxy(acc.Proxy)
	var id fb.Identity
	err := errBadProxy
	if perr == nil {
		ctx, cancel := context.WithTimeout(a.base, lookupTimeout)
		id, err = a.d.WhoAmI(ctx, line.Login, line.Secret, cookie, acc.UA, p)
		cancel()
	}
	switch {
	case errors.Is(err, fb.ErrLoginDead):
		return errors.New("Facebook did not accept this login. Copy a fresh one and try again.")
	case err == nil && !placeholder && id.UID != "" && id.UID != uid:
		return fmt.Errorf("This login belongs to another account (%s).", id.UID)
	}

	held := a.runLocked() != nil
	a.acctMu.Lock()
	a.noteStatesLocked()
	live := a.liveSet()
	accs, lerr := a.loadLocked()
	if lerr != nil {
		a.acctMu.Unlock()
		return lerr
	}
	i := indexOf(accs, uid)
	if i < 0 {
		a.acctMu.Unlock()
		return errors.New("Account not found.")
	}
	for j := range accs {
		if j != i && accs[j].Secret == line.Secret {
			a.acctMu.Unlock()
			return errors.New("This login is already used by another account in the list.")
		}
	}
	cur := &accs[i]
	cur.Login, cur.Secret, cur.Cookie = line.Login, line.Secret, cookie
	state, _ := a.savedStateLocked(*cur)
	var fixed []string
	if loginDeadState(state) || (err == nil && (state == engine.ProxyFailed || state == engine.WrongAccount)) {
		cur.State, cur.StateNote = "", ""
		delete(a.pend, uid)
		fixed = append(fixed, uid)
	}
	if err == nil {
		cur.CheckedAt = a.d.Now()
		if id.Name != "" {
			cur.Name = id.Name
		}
		cur.IsPage = id.IsPage
	}
	if err := a.saveLocked(accs); err != nil {
		a.acctMu.Unlock()
		return err
	}
	a.restartLocked(live, fixed, []string{uid}, held)
	a.acctMu.Unlock()
	if placeholder {
		a.recheck([]string{uid}, true)
	}
	a.statusTh.kick()
	return nil
}

// keptCookie is the cookie of a saved account that a new bare token may
// keep: its session cookie (or, for a cookie login, its cookie) when that
// cookie's c_user is the account itself; "" otherwise.
func keptCookie(acc vault.Account) string {
	c := acc.Cookie
	if acc.Login == fb.LoginCookie {
		c = acc.Secret
	}
	if c != "" && fb.CookieUID(c) == acc.UID {
		return c
	}
	return ""
}

// SetAccountKinds sets the job types of the given accounts (empty = use the
// run settings) and restarts running ones.
func (a *App) SetAccountKinds(uids []string, kinds []string) error {
	clean, err := cleanKinds(kinds)
	if err != nil {
		return err
	}
	if len(clean) == 0 {
		clean = nil
	}
	want := map[string]bool{}
	for _, u := range uids {
		want[u] = true
	}
	held := a.runLocked() != nil
	a.acctMu.Lock()
	defer a.acctMu.Unlock()
	live := a.liveSet()
	accs, err := a.loadLocked()
	if err != nil {
		return err
	}
	var edited []string
	for i := range accs {
		if want[accs[i].UID] {
			accs[i].Kinds = append([]string(nil), clean...)
			edited = append(edited, accs[i].UID)
		}
	}
	if err := a.saveLocked(accs); err != nil {
		return err
	}
	a.restartLocked(live, nil, edited, held)
	a.statusTh.kick()
	return nil
}

// maxDailyCap is the highest per-account daily limit accepted.
const maxDailyCap = 100000

// SetAccountDailyCap sets the daily job limit of the given accounts: nil
// follows the run settings, 0 means no limit. Running accounts restart so
// the new limit applies at once.
func (a *App) SetAccountDailyCap(uids []string, limit *int) error {
	if limit != nil && (*limit < 0 || *limit > maxDailyCap) {
		return fmt.Errorf("The daily limit must be between 0 (no limit) and %d.", maxDailyCap)
	}
	want := map[string]bool{}
	for _, u := range uids {
		want[u] = true
	}
	held := a.runLocked() != nil
	a.acctMu.Lock()
	defer a.acctMu.Unlock()
	live := a.liveSet()
	accs, err := a.loadLocked()
	if err != nil {
		return err
	}
	var edited []string
	for i := range accs {
		if !want[accs[i].UID] {
			continue
		}
		accs[i].DailyCap = nil
		if limit != nil {
			v := *limit
			accs[i].DailyCap = &v
		}
		edited = append(edited, accs[i].UID)
	}
	if len(edited) == 0 {
		return errors.New("Account not found.")
	}
	if err := a.saveLocked(accs); err != nil {
		return err
	}
	a.restartLocked(live, nil, edited, held)
	a.statusTh.kick()
	return nil
}

// RecheckAccounts checks the login (through each account's proxy) of the
// given accounts and saves what it finds. Fixed accounts become Ready;
// unverified ones get their real id; accounts like4likes did not accept
// are sent again.
func (a *App) RecheckAccounts(uids []string) { a.recheck(uids, false) }

type checkResult struct {
	acc vault.Account // as it was checked
	id  fb.Identity
	err error
}

// recheck checks the accounts; with start, accounts it fixes are started.
func (a *App) recheck(uids []string, start bool) {
	want := map[string]bool{}
	for _, u := range uids {
		want[u] = true
	}
	a.acctMu.Lock()
	var targets []vault.Account
	saved, _ := a.loadLocked()
	for _, acc := range saved {
		if want[acc.UID] {
			targets = append(targets, acc)
		}
	}
	a.acctMu.Unlock()

	results := make([]checkResult, len(targets))
	var wg sync.WaitGroup
	for i, acc := range targets {
		wg.Add(1)
		go func(i int, acc vault.Account) {
			defer wg.Done()
			a.lookSem <- struct{}{}
			defer func() { <-a.lookSem }()
			r := checkResult{acc: acc}
			p, err := netx.ParseProxy(acc.Proxy)
			if err != nil {
				r.err = errBadProxy
			} else {
				ctx, cancel := context.WithTimeout(a.base, lookupTimeout)
				r.id, r.err = a.d.WhoAmI(ctx, acc.Login, acc.Secret, acc.Cookie, acc.UA, p)
				cancel()
			}
			results[i] = r
		}(i, acc)
	}
	wg.Wait()

	now := a.d.Now()
	var send, startUIDs, stopUIDs []string
	var events []feed.Event
	a.acctMu.Lock()
	a.noteStatesLocked()
	live := a.liveSet()
	accs, err := a.loadLocked()
	if err != nil {
		a.acctMu.Unlock()
		return
	}
	drop := map[int]bool{}
	for _, r := range results {
		i := indexOf(accs, r.acc.UID)
		if i < 0 {
			continue // removed meanwhile
		}
		acc := &accs[i]
		if !engine.SameLogin(*acc, r.acc) || acc.Proxy != r.acc.Proxy {
			continue // edited meanwhile; that edit wins
		}
		state, _ := a.savedStateLocked(*acc)
		delete(a.pend, acc.UID)
		acc.CheckedAt = now
		ev := feed.Event{At: now, UID: acc.UID, Name: acc.Name, Type: feed.TypeState}
		if r.err != nil {
			st, note := failState(acc.Login, r.err, acc.Proxy == "")
			if st != "" {
				acc.State, acc.StateNote = st, note
				if live[acc.UID] {
					stopUIDs = append(stopUIDs, acc.UID)
				}
				ev.Note = st + ": " + note
			} else {
				ev.Note = "Re-check: " + note
			}
			events = append(events, ev)
			continue
		}
		if !isPlaceholder(acc.UID) && r.id.UID != "" && r.id.UID != acc.UID {
			// The login works but is someone else's: never send or run it.
			acc.State, acc.StateNote = engine.WrongAccount, engine.WrongAccountNote(r.id.UID)
			if live[acc.UID] {
				stopUIDs = append(stopUIDs, acc.UID)
			}
			ev.Note = acc.State + ": " + acc.StateNote
			events = append(events, ev)
			continue
		}
		if r.id.Name != "" {
			acc.Name, ev.Name = r.id.Name, r.id.Name
		}
		acc.IsPage = r.id.IsPage
		if isPlaceholder(acc.UID) {
			if r.id.UID == "" {
				continue
			}
			if indexOf(accs, r.id.UID) >= 0 {
				drop[i] = true // the same account is already in the list
				ev.Note = "Removed: this login belongs to an account already in the list"
				events = append(events, ev)
				continue
			}
			acc.UID, ev.UID = r.id.UID, r.id.UID
			acc.State, acc.StateNote = "", ""
			send = append(send, acc.UID)
			startUIDs = append(startUIDs, acc.UID)
			ev.Note = "Login OK"
			events = append(events, ev)
			continue
		}
		switch {
		case state == engine.NotAccepted:
			send = append(send, acc.UID)
		case stickyState(state):
			acc.State, acc.StateNote = "", ""
			startUIDs = append(startUIDs, acc.UID)
		}
		ev.Note = "Login OK"
		events = append(events, ev)
	}
	if len(drop) > 0 {
		keep := accs[:0]
		for i, acc := range accs {
			if !drop[i] {
				keep = append(keep, acc)
			}
		}
		accs = keep
	}
	if err := a.saveLocked(accs); err != nil {
		a.store.Logger().Warn("app: save re-check", "err", err)
	}
	if len(stopUIDs) > 0 {
		a.eng.Stop(stopUIDs...)
	}
	a.acctMu.Unlock()

	for _, ev := range events {
		appSink{a}.Emit(ev)
	}
	if len(send) > 0 {
		if _, err := a.register(send); err != nil {
			a.store.Logger().Info("app: send accounts to like4likes", "err", err)
		}
	}
	if start && len(startUIDs) > 0 && a.isConnected() && a.runLocked() == nil {
		a.eng.Start(startUIDs...)
	}
	a.statusTh.kick()
}

func findAccount(accs []vault.Account, uid string) (vault.Account, bool) {
	if i := indexOf(accs, uid); i >= 0 {
		return accs[i], true
	}
	return vault.Account{}, false
}

func indexOf(accs []vault.Account, uid string) int {
	for i := range accs {
		if accs[i].UID == uid {
			return i
		}
	}
	return -1
}

// ---- WhoAmI cache ----

// Lookup results are kept so typing in the Add dialog does not ask Facebook
// again; network failures are kept briefly so a fixed connection shows soon.
const (
	lookupKeep     = 5 * time.Minute
	lookupKeepFail = 30 * time.Second
	lookupPruneAt  = 512
)

type lookupCache struct {
	now func() time.Time
	mu  sync.Mutex
	m   map[string]*lookup
}

type lookup struct {
	done chan struct{}
	id   fb.Identity
	err  error
	at   time.Time
}

func newLookupCache(now func() time.Time) *lookupCache {
	return &lookupCache{now: now, m: map[string]*lookup{}}
}

func (l *lookup) fresh(now time.Time) bool {
	keep := lookupKeep
	if l.err != nil && !errors.Is(l.err, fb.ErrLoginDead) {
		keep = lookupKeepFail
	}
	return now.Sub(l.at) < keep
}

// get returns the cached result for key, or runs fn once (concurrent
// callers with the same key share that run).
func (c *lookupCache) get(key string, fn func() (fb.Identity, error)) (fb.Identity, error) {
	now := c.now()
	c.mu.Lock()
	if l, ok := c.m[key]; ok {
		select {
		case <-l.done:
			if l.fresh(now) {
				c.mu.Unlock()
				return l.id, l.err
			}
		default:
			c.mu.Unlock()
			<-l.done
			return l.id, l.err
		}
	}
	if len(c.m) >= lookupPruneAt {
		for k, l := range c.m {
			select {
			case <-l.done:
				if !l.fresh(now) {
					delete(c.m, k)
				}
			default:
			}
		}
	}
	l := &lookup{done: make(chan struct{})}
	c.m[key] = l
	c.mu.Unlock()

	id, err := fn()
	c.mu.Lock()
	l.id, l.err, l.at = id, err, c.now()
	close(l.done)
	c.mu.Unlock()
	return id, err
}
