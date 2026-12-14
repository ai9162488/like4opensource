package l4l

import (
	"fmt"
	"strings"
	"time"
)

// Error codes returned by the like4likes API.
const (
	CodeEmpty          = "EMPTY"
	CodeWait           = "WAIT"
	CodeBusy           = "BUSY"
	CodeAccountInvalid = "ACCOUNT_INVALID"
	CodeAccountLocked  = "ACCOUNT_LOCKED"
	CodeDenied         = "DENIED"
	CodeBadRequest     = "BAD_REQUEST"
	CodeExpired        = "EXPIRED"
	// CodeUpdateRequired: the tool generation sent is outdated; only fetching
	// is refused, reporting a finished task still works.
	CodeUpdateRequired = "UPDATE_REQUIRED"
)

// ReasonUnderReview is the reason attached to ACCOUNT_LOCKED when the
// like4likes account is being reviewed.
const ReasonUnderReview = "account_under_review"

// APIError is every failure of a like4likes call, including transport errors
// and unparseable bodies (those become CodeBusy).
type APIError struct {
	Code       string
	HTTP       int
	Reasons    []string
	RetryAfter time.Duration
	// Generation is the X-Tool-Version the refused request carried.
	Generation string

	cause error // underlying transport/decode error, if any
}

// Unwrap exposes the underlying error so errors.Is(err, context.Canceled) works.
func (e *APIError) Unwrap() error { return e.cause }

func (e *APIError) Error() string {
	s := fmt.Sprintf("like4likes: %s (HTTP %d)", e.Code, e.HTTP)
	if len(e.Reasons) > 0 {
		s += ": " + strings.Join(e.Reasons, ", ")
	}
	return s
}

// Wait is how long the caller should back off before the next request.
func (e *APIError) Wait() time.Duration {
	switch e.Code {
	case CodeWait:
		if e.RetryAfter > 0 {
			return e.RetryAfter
		}
		return 30 * time.Second
	case CodeEmpty:
		return 20 * time.Second
	case CodeBusy:
		return 60 * time.Second
	}
	return 0
}
