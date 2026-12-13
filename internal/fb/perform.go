package fb

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"like4likes-tool/internal/netx"
)

// Retry budgets shared by every action.
const (
	// maxAttemptsReduce caps the attempts while Facebook keeps answering
	// "Please reduce the amount of data".
	maxAttemptsReduce = 10
	// maxAttemptsNet caps the attempts while the transport keeps failing.
	maxAttemptsNet = 3
)

// reduceDataText is Graph's "query too heavy, try again" answer.
const reduceDataText = "Please reduce the amount of data"

const noteUnsupported = "unsupported"

// Action kinds as named by like4likes tasks.
const (
	kindFollow     = "follow"
	kindLikePage   = "like_page"
	kindComment    = "commentfb"
	kindShare      = "share"
	kindJoinGroup  = "join_group"
	kindReviewPage = "review_page"
)

// reactionKinds are the reaction task kinds, in display order.
var reactionKinds = []string{"like", "love", "care", "haha", "wow", "sad", "angry"}

// Supports lists the task kinds an account can perform. Page tokens cannot
// comment; cookie logins cannot comment or share but can review pages.
// The slice is fresh on every call.
func Supports(kind LoginKind, isPage bool) []string {
	out := []string{kindFollow, kindLikePage}
	out = append(out, reactionKinds...)
	if kind == LoginCookie {
		return append(out, kindJoinGroup, kindReviewPage)
	}
	if !isPage {
		out = append(out, kindComment)
	}
	return append(out, kindShare, kindJoinGroup)
}

func isReactionKind(kind string) bool {
	for _, k := range reactionKinds {
		if k == kind {
			return true
		}
	}
	return false
}

// isProfileID reports whether an all-digit object id has the shape of a
// profile id rather than a post id: 15 digits starting "1000", 14 digits
// starting "615", 10 digits not starting with 0 or 3, or fewer than 10
// digits. Longer numeric ids (16+ digits, or 11-13 without those prefixes)
// are post ids.
func isProfileID(id string) bool {
	if !reDigitsOnly.MatchString(id) {
		return false
	}
	switch n := len(id); {
	case n == 15 && strings.HasPrefix(id, "1000"):
		return true
	case n == 14 && strings.HasPrefix(id, "615"):
		return true
	case n == 10:
		return id[0] != '0' && id[0] != '3'
	default:
		return n < 10
	}
}

// Perform runs one task kind against objectID. text is the comment or
// review text where the kind needs one.
//
// Cross-action rules live here; per-request retries live in runAction.
func (s *Session) Perform(ctx context.Context, kind, objectID, text string) Result {
	switch {
	case kind == kindFollow || kind == kindLikePage:
		return s.Subscribe(ctx, objectID)
	case isReactionKind(kind):
		if s.Kind == LoginToken && isBarePostID(objectID) && kind != "care" {
			return s.reactBareToken(ctx, objectID, kind)
		}
		// Cookie reactions build the feedback id from the bare post id
		// anyway, so a resolved "owner_post" id would send the same request;
		// "care" never uses the Graph id either.
		return s.React(ctx, objectID, kind)
	case kind == kindComment || kind == kindShare:
		if s.Kind != LoginToken {
			return Result{Failed, noteUnsupported}
		}
		if isProfileID(objectID) {
			return Result{TargetGone, "post id is uid"}
		}
		if kind == kindComment {
			return s.PostComment(ctx, objectID, text)
		}
		return s.ShareToTimeline(ctx, objectID)
	case kind == kindJoinGroup:
		return s.RequestGroupJoin(ctx, objectID)
	case kind == kindReviewPage:
		return s.RecommendPage(ctx, objectID, text)
	}
	return Result{Failed, noteUnsupported}
}

// reactBareToken reacts with a token on a bare post id. Graph often refuses
// a bare id ("does not exist"); then, or when the reply is not recognised
// at all, the "owner_post" id is resolved and the reaction tried once more
// on it. When no composite id is found and Graph said "does not exist",
// tokens whose Graph replies are not final still try GraphQL on the bare id.
func (s *Session) reactBareToken(ctx context.Context, id, kind string) Result {
	var last string
	res := s.runAction(ctx, repeatable, func(ctx context.Context) attempt {
		a := s.reactToken(ctx, id, kind)
		last = ""
		if !a.done && a.final == nil && a.err == nil {
			last = a.body
		}
		return a
	})
	if last == "" || !(res.Outcome == TargetGone || (res.Outcome == Failed && !judged(last, s.Kind))) {
		return res
	}
	full, err := s.resolveStoryID(ctx, id)
	switch {
	case err == nil && !isBarePostID(full):
		return s.React(ctx, full, kind)
	case ctx.Err() != nil:
		return Result{Failed, "cancelled"}
	case err != nil && netx.IsNetFailure(err):
		return Result{NetFail, "network error"}
	case graphSaysGone(last) && !s.trustsGraphReply():
		return s.runAction(ctx, repeatable, func(ctx context.Context) attempt { return s.reactTokenGraphQL(ctx, id, kind) })
	}
	return res
}

// Subscribe follows a profile or page.
func (s *Session) Subscribe(ctx context.Context, id string) Result {
	switch s.Kind {
	case LoginToken:
		return s.runAction(ctx, repeatable, func(ctx context.Context) attempt { return s.subscribeToken(ctx, id) })
	case LoginCookie:
		return s.runAction(ctx, repeatable, func(ctx context.Context) attempt { return s.subscribeCookie(ctx, id) })
	}
	return Result{Failed, noteUnsupported}
}

// React puts a reaction (like, love, care, haha, wow, sad, angry) on a post.
func (s *Session) React(ctx context.Context, id, reaction string) Result {
	reaction = strings.ToLower(reaction)
	if _, ok := reactionIDs[reaction]; !ok {
		return Result{Failed, noteUnsupported}
	}
	switch s.Kind {
	case LoginToken:
		return s.runAction(ctx, repeatable, func(ctx context.Context) attempt { return s.reactToken(ctx, id, reaction) })
	case LoginCookie:
		return s.runAction(ctx, repeatable, func(ctx context.Context) attempt { return s.reactCookie(ctx, id, reaction) })
	}
	return Result{Failed, noteUnsupported}
}

// PostComment comments on a post (token logins only).
func (s *Session) PostComment(ctx context.Context, id, text string) Result {
	if s.Kind != LoginToken {
		return Result{Failed, noteUnsupported}
	}
	return s.runAction(ctx, publishing, func(ctx context.Context) attempt { return s.commentToken(ctx, id, text) })
}

// ShareToTimeline shares a post to the account's own timeline (token
// logins only).
func (s *Session) ShareToTimeline(ctx context.Context, id string) Result {
	if s.Kind != LoginToken {
		return Result{Failed, noteUnsupported}
	}
	return s.runAction(ctx, publishing, func(ctx context.Context) attempt { return s.shareToken(ctx, id) })
}

// RequestGroupJoin asks to join a group.
func (s *Session) RequestGroupJoin(ctx context.Context, gid string) Result {
	switch s.Kind {
	case LoginToken:
		return s.runAction(ctx, repeatable, func(ctx context.Context) attempt { return s.joinGroupToken(ctx, gid) })
	case LoginCookie:
		return s.runAction(ctx, repeatable, func(ctx context.Context) attempt { return s.joinGroupCookie(ctx, gid) })
	}
	return Result{Failed, noteUnsupported}
}

// RecommendPage posts a positive page review (cookie logins only).
func (s *Session) RecommendPage(ctx context.Context, pageID, text string) Result {
	if s.Kind != LoginCookie {
		return Result{Failed, noteUnsupported}
	}
	return s.runAction(ctx, publishing, func(ctx context.Context) attempt { return s.recommendPageCookie(ctx, pageID, text) })
}

// attempt is what one try of an action produced.
type attempt struct {
	// done: the action's own success rule matched.
	done bool
	// body: the deciding Facebook reply (or a sentinel such as "fb_blocked")
	// when not done; it is classified by Judge.
	body string
	// final: a decided result that skips Judge (e.g. "already a member").
	final *Result
	// err: transport or form-token failure.
	err error
	// beforeWrite: err happened before the action's write request was
	// sent (e.g. while loading a page or the form token), so even a
	// publishing action may safely try again.
	beforeWrite bool
}

// retryMode says whether repeating an action can duplicate its effect.
type retryMode int

const (
	// repeatable: follow, react, join. Repeating them is harmless, so every
	// transport failure and "reduce the amount of data" reply is retried.
	repeatable retryMode = iota
	// publishing: comment, share, review. A timeout or dropped connection
	// may come after Facebook already published, so only failures that
	// prove nothing was sent are retried, and "reduce the amount of data"
	// is final.
	publishing
)

// preSendOps are net.OpError operations that fail before any byte of the
// request reaches Facebook: dialing it, dialing or handshaking with an HTTP
// proxy ("proxyconnect"), or with a SOCKS5 proxy ("socks connect").
var preSendOps = map[string]bool{"dial": true, "proxyconnect": true, "socks connect": true}

// failedBeforeSend reports transport errors that prove the request never
// reached Facebook: proxy CONNECT refusal, DNS failure, or a pre-send
// OpError anywhere in the chain (proxy errors wrap the inner dial error, so
// the whole chain is walked, not just the first OpError).
func failedBeforeSend(err error) bool {
	var pe *netx.ProxyError
	if errors.As(err, &pe) {
		return true
	}
	var dns *net.DNSError
	if errors.As(err, &dns) {
		return true
	}
	for e := err; e != nil; e = errors.Unwrap(e) {
		if op, ok := e.(*net.OpError); ok && preSendOps[op.Op] {
			return true
		}
	}
	return false
}

func finalAttempt(out Outcome, note string) attempt {
	return attempt{final: &Result{out, note}}
}

// runAction runs one action under the shared retry policy:
//   - transport failures (netx.IsNetFailure) are retried, NetFail after
//     maxAttemptsNet attempts; for publishing actions only failures before
//     the write (see failedBeforeSend, attempt.beforeWrite) are retried,
//     any other one is NetFail at once;
//   - "Please reduce the amount of data" is retried for repeatable actions,
//     at most maxAttemptsReduce attempts in total, waiting 1 s, 2 s, ...;
//   - the automation notice (Judge → Retry) is dismissed once and the action
//     repeated. The login is treated as dead only when Facebook answers the
//     dismissal without success or the notice comes back; a cancelled
//     context or a network failure during dismissal is reported as such.
func (s *Session) runAction(ctx context.Context, mode retryMode, try func(context.Context) attempt) Result {
	netTries, reduceTries := 0, 0
	noticeCleared := false
	for {
		if ctx.Err() != nil {
			return Result{Failed, "cancelled"}
		}
		a := try(ctx)
		switch {
		case a.done:
			return Result{Done, ""}
		case a.final != nil:
			return *a.final
		case a.err != nil:
			if ctx.Err() != nil {
				return Result{Failed, "cancelled"}
			}
			if errors.Is(a.err, ErrLoginDead) {
				return Result{LoginDead, "login expired"}
			}
			if errors.Is(a.err, errNoFormToken) {
				return Result{Failed, "no form token"}
			}
			if !netx.IsNetFailure(a.err) {
				return Result{Failed, "request failed"}
			}
			if mode == publishing && !a.beforeWrite && !failedBeforeSend(a.err) {
				return Result{NetFail, "network error"}
			}
			netTries++
			if netTries >= maxAttemptsNet {
				return Result{NetFail, "network error"}
			}
			if s.wait(ctx, time.Duration(netTries)*time.Second) != nil {
				return Result{Failed, "cancelled"}
			}
			continue
		}
		if mode == repeatable && strings.Contains(a.body, reduceDataText) {
			reduceTries++
			if reduceTries < maxAttemptsReduce {
				if s.wait(ctx, time.Duration(reduceTries)*time.Second) != nil {
					return Result{Failed, "cancelled"}
				}
				continue
			}
		}
		out := Judge(a.body, s.Kind)
		if out == Retry {
			if noticeCleared {
				return Result{LoginDead, "automation checkpoint"}
			}
			noticeCleared = true
			ok, err := s.clearAutomationNotice(ctx)
			switch {
			case ok:
				continue
			case ctx.Err() != nil:
				return Result{Failed, "cancelled"}
			case err == nil, errors.Is(err, ErrLoginDead):
				return Result{LoginDead, "automation checkpoint"}
			case netx.IsNetFailure(err):
				return Result{NetFail, "network error"}
			default:
				return Result{Failed, "automation notice not dismissed"}
			}
		}
		return Result{out, noteFor(out, a.body)}
	}
}

// wait sleeps d between retries, returning early with ctx's error.
func (s *Session) wait(ctx context.Context, d time.Duration) error {
	if s.pause != nil {
		return s.pause(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

var outcomeNotes = map[Outcome]string{
	TargetGone: "target not available",
	Blocked:    "action blocked by Facebook",
	LoginDead:  "login expired",
	Failed:     "action failed",
}

// noteFor builds a short note; reply bodies are never copied because some
// echo the access token.
func noteFor(out Outcome, body string) string {
	note := outcomeNotes[out]
	if code := graphErrorCode(body); code != "no error code" {
		note += " (" + code + ")"
	}
	return note
}

// Story id resolution.

var (
	reGroupPostPath = regexp.MustCompile(`^/groups/(\d+)/posts/(\d+)`)
	errNoStoryID    = errors.New("fb: full story id not found")
)

// resolveStoryID turns a bare post id into "owner_post": first from the
// group-post address the post redirects to (fetched without the login),
// then from Graph id/from for tokens, and finally, when the session holds a
// cookie, from the address as seen by that cookie: for cookie logins always
// (they cannot use Graph), for token logins only when Graph answered
// "Insufficient permission". www requests never carry the OAuth header.
func (s *Session) resolveStoryID(ctx context.Context, id string) (string, error) {
	bare := &Session{HTTP: s.HTTP, UserAgent: s.UserAgent, Hosts: s.Hosts}
	full, err := bare.groupPostID(ctx, id)
	if full != "" || (err != nil && (netx.IsNetFailure(err) || ctx.Err() != nil)) {
		return full, err
	}
	denied := s.Kind == LoginCookie
	if s.Kind == LoginToken {
		q := url.Values{"fields": {"id,from{id}"}}
		rep, err := s.get(ctx, s.Hosts.Graph+"/"+url.PathEscape(id)+"?"+q.Encode())
		if err != nil {
			return "", err
		}
		var node struct {
			ID   string `json:"id"`
			From struct {
				ID string `json:"id"`
			} `json:"from"`
		}
		if json.Unmarshal([]byte(rep.Body), &node) == nil && node.ID != "" {
			if strings.Contains(node.ID, "_") {
				return node.ID, nil
			}
			if node.From.ID != "" {
				return node.From.ID + "_" + node.ID, nil
			}
		}
		denied = strings.Contains(rep.Body, "Insufficient permission")
	}
	if denied && s.Cookie != "" {
		withCookie := &Session{Kind: LoginCookie, Cookie: s.Cookie, HTTP: s.HTTP, UserAgent: s.UserAgent, Hosts: s.Hosts}
		if full, err := withCookie.groupPostID(ctx, id); full != "" || err != nil {
			return full, err
		}
	}
	return "", errNoStoryID
}

// groupPostID opens the post address and returns "group_post" when it
// lands on a group post (directly or as the login page's next= target).
func (s *Session) groupPostID(ctx context.Context, id string) (string, error) {
	rep, err := s.send(ctx, http.MethodGet, s.Hosts.WWW+"/"+url.PathEscape(id), nil, htmlAccept)
	if err != nil {
		return "", err
	}
	if rep.URL == nil {
		return "", nil
	}
	path := rep.URL.Path
	if landedOnLogin(rep) {
		next, err := url.Parse(rep.URL.Query().Get("next"))
		if err != nil {
			return "", nil
		}
		path = next.Path
	}
	if m := reGroupPostPath.FindStringSubmatch(path); m != nil {
		return m[1] + "_" + m[2], nil
	}
	return "", nil
}

// Automation notice.

const (
	noticeDocID    = "6339492849481770"
	noticeFriendly = "FBScrapingWarningMutation"
)

// clearAutomationNotice dismisses Facebook's "automated behaviour" notice.
// Cookie logins use the www GraphQL endpoint with the form token; token
// logins send the same mutation to the Graph GraphQL endpoint.
// It returns (true, nil) when dismissed, (false, nil) when Facebook answered
// without success, and (false, err) when no answer was obtained (transport
// failure, cancellation, missing or dead form token).
func (s *Session) clearAutomationNotice(ctx context.Context) (bool, error) {
	var (
		rep reply
		err error
	)
	switch s.Kind {
	case LoginCookie:
		keys, ferr := s.loadFormKeys(ctx)
		if ferr != nil {
			return false, ferr
		}
		rep, err = s.wwwGraphQL(ctx, keys, noticeFriendly, noticeDocID, map[string]any{}, nil)
	case LoginToken:
		rep, err = s.tokenGraphQL(ctx, noticeFriendly, noticeDocID, map[string]any{})
	default:
		return false, errors.New("fb: unknown login kind")
	}
	if err != nil {
		return false, err
	}
	return strings.Contains(rep.Body, `"success":true`), nil
}

// Shared helpers.

// htmlAccept asks for a normal HTML page, as a browser would.
var htmlAccept = http.Header{"Accept": {"text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,*/*;q=0.8"}}

// randomUUID returns a random version-4 UUID string.
func randomUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// mustJSON encodes GraphQL variables (built from plain maps, never fails).
func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(b)
}

// firstJSON decodes the first JSON value of body (www GraphQL can stream
// several values separated by newlines).
func firstJSON(body string, v any) bool {
	return json.NewDecoder(strings.NewReader(body)).Decode(v) == nil
}
