package engine

import (
	"strings"
	"time"
)

// Account states shown in the UI. The values are the display labels.
const (
	Ready         = "Ready"
	Running       = "Running"
	Waiting       = "Waiting"
	PendingReview = "Pending review"
	NotAccepted   = "Not accepted"
	TokenExpired  = "Token expired"
	CookieExpired = "Cookie expired"
	Checkpoint    = "Checkpoint"
	ProxyFailed   = "Proxy failed"
	// WrongAccount: the login works but belongs to another Facebook account
	// than the one saved, so no task is fetched for it.
	WrongAccount = "Wrong account"
	Paused       = "Paused"
	Off          = "Off"
)

// AccountStatus is the live state of one account.
type AccountStatus struct {
	UID, State, Note, CurrentKind, CurrentTarget string
	// Progress of the current job, 0..1 (0 when no job is in hand).
	Progress    float64
	EarnedToday float64
	JobsToday   int
	// WaitUntil is when a Waiting / Pending review / Paused account tries
	// again (zero when not waiting).
	WaitUntil time.Time
}

// loginDead reports states that need the user to update the account's login.
func loginDead(state string) bool {
	return state == TokenExpired || state == CookieExpired || state == Checkpoint
}

// emptyReasonNotes turns like4likes EMPTY reasons into short English notes.
var emptyReasonNotes = map[string]string{
	"avatar_missing":        "Add a profile picture",
	"name_not_english":      "Use an English name",
	"following_list_hidden": "Make your following list public",
	"account_under_review":  "Under review",
	"account_die":           "Facebook account is not usable",
	"no_suitable_jobs":      "No suitable jobs right now",
}

const noteNoJobs = "No jobs right now"

// emptyNote joins the known reasons (deduplicated, in order); unknown or
// missing reasons give the generic note.
func emptyNote(reasons []string) string {
	var notes []string
	seen := map[string]bool{}
	for _, r := range reasons {
		n, ok := emptyReasonNotes[r]
		if !ok || seen[n] {
			continue
		}
		seen[n] = true
		notes = append(notes, n)
	}
	if len(notes) == 0 {
		return noteNoJobs
	}
	return strings.Join(notes, "; ")
}
