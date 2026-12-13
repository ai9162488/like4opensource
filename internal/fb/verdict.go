package fb

import "strings"

// Outcome classifies the result of one Facebook action.
// The zero value is deliberately not Done, so an unset Result never counts
// as a success.
type Outcome int

const (
	// Done: the action succeeded (decided per action, never by Judge).
	Done Outcome = iota + 1
	// TargetGone: the post/profile/page/group does not exist or is not reachable.
	TargetGone
	// Blocked: Facebook rate-limited or blocked this kind of action for the account.
	Blocked
	// LoginDead: the token/cookie is no longer valid.
	LoginDead
	// NetFail: proxy or network failure (decided from Go errors, never by Judge).
	NetFail
	// Failed: anything else.
	Failed
	// Retry: Facebook shows the "automated behaviour" notice; the caller
	// clears it once and repeats the action, or treats the login as dead.
	Retry
)

var outcomeNames = map[Outcome]string{
	Done:       "done",
	TargetGone: "target_gone",
	Blocked:    "blocked",
	LoginDead:  "login_dead",
	NetFail:    "net_fail",
	Failed:     "failed",
	Retry:      "retry",
}

func (o Outcome) String() string {
	if n, ok := outcomeNames[o]; ok {
		return n
	}
	return "unknown"
}

// Result is the outcome of one action plus a short human note.
type Result struct {
	Outcome Outcome
	Note    string
}

// matchMode says how a rule's needles are tested against a body.
type matchMode int

const (
	// anyOf: the body contains at least one needle (case-sensitive).
	anyOf matchMode = iota
	// allOf: the body contains every needle.
	allOf
	// whole: the body equals one needle exactly (internal sentinel replies).
	whole
)

// rule is one row of the verdict table. kinds limits the rule to some login
// kinds; nil means every kind.
type rule struct {
	out     Outcome
	mode    matchMode
	needles []string
	kinds   []LoginKind
}

func (r rule) appliesTo(k LoginKind) bool {
	if len(r.kinds) == 0 {
		return true
	}
	for _, x := range r.kinds {
		if x == k {
			return true
		}
	}
	return false
}

func (r rule) matches(body string) bool {
	switch r.mode {
	case allOf:
		for _, n := range r.needles {
			if !strings.Contains(body, n) {
				return false
			}
		}
		return true
	case whole:
		for _, n := range r.needles {
			if body == n {
				return true
			}
		}
		return false
	default:
		for _, n := range r.needles {
			if strings.Contains(body, n) {
				return true
			}
		}
		return false
	}
}

var (
	tokenOnly  = []LoginKind{LoginToken}
	cookieOnly = []LoginKind{LoginCookie}
)

// verdictRules is checked top to bottom; the first match wins. The order is
// part of the contract: gone target, then blocked, then the automation
// notice, then dead login, then known non-fatal failures.
var verdictRules = []rule{
	// Cookie sentinels: whole-body replies meaning the cookie is not logged in.
	// They are checked before everything else for cookie logins.
	{out: LoginDead, mode: whole, kinds: cookieOnly, needles: []string{
		"acc_noveri",
		"cookie_not_login",
	}},

	// The target object is gone or unreachable.
	{out: TargetGone, needles: []string{
		"Service temporarily unavailable",
		"User cannot subscribe to this profile",
		"does not exist",
		"The url you supplied is invalid",
		"Cannot access object_id",
		`"code":1446034,`,
		`"code":1357006,`,
		"Error finding the requested comment",
		"nonexisting field",
	}},

	// Facebook blocked or rate-limited the action.
	{out: Blocked, needles: []string{
		"temporarily restricted",
		"The action attempted has been deemed abusive or is otherwise disallowed",
		"We limit how often you can",
		// Addition beyond the original list: title/message of the Graph
		// "going too fast" block.
		"Temporarily Blocked",
		"temporarily blocked",
	}},
	// Rate limit by code (368 / subcode 1390008): the message text is
	// localised and \u-escaped, so the codes are the reliable signal.
	{out: Blocked, mode: allOf, needles: []string{"1390008", `"code":368`}},
	{out: Blocked, mode: allOf, needles: []string{"1390008", `"code": 368`}},
	{out: Blocked, mode: whole, needles: []string{"fb_blocked"}},

	// "Automated behaviour" notice: dismissable once.
	{out: Retry, needles: []string{
		"You cannot access the app till you log in to www.facebook.com and follow the instructions given",
		"601051028565049",
	}},

	// The access token is dead.
	{out: LoginDead, kinds: tokenOnly, needles: []string{
		"The user is enrolled in a blocking, logged-in checkpoint",
		"The session has been invalidated",
		"Sessions for the user are not allowed",
		"Malformed access token",
		"Error loading application",
		"This Page access token belongs to a Page that is not accessible",
		"Invalid OAuth access token - Cannot parse access token",
		// Addition beyond the original list: expired / invalid token
		// (Graph OAuthException 190).
		"Error validating access token",
	}},

	// Old endpoint refused for this token: not the account's fault.
	{out: Failed, kinds: tokenOnly, needles: []string{
		"singular statuses API is deprecated for versions v2.4 and higher",
	}},
}

// Judge classifies a Facebook reply body that was not recognised as a
// success by the action itself. It never returns Done or NetFail.
func Judge(body string, kind LoginKind) Outcome {
	out, _ := judgeRule(body, kind)
	return out
}

// judged reports whether a rule of the verdict table matched body (Judge's
// Failed is otherwise only the "nothing recognised" default).
func judged(body string, kind LoginKind) bool {
	_, ok := judgeRule(body, kind)
	return ok
}

func judgeRule(body string, kind LoginKind) (Outcome, bool) {
	for _, r := range verdictRules {
		if r.appliesTo(kind) && r.matches(body) {
			return r.out, true
		}
	}
	return Failed, false
}
