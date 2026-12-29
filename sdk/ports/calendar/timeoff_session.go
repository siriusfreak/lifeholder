package calendar

import (
	"context"
	"log/slog"
	"net/http"
	"time"
)

// TimeOffSession is a time-off session adapter.
type TimeOffSession interface {
	// Parse reads the pasted text into a session; an error wrapping ErrInvalid when it is not a
	// usable one. No network. The reader holds the session's secrets and must print as a
	// placeholder.
	Parse(text string) (SessionReader, error)
}

// SessionReader reads the time off of one parsed session. Failures are a *HiBobError with a fixed
// code, never anything from the request or the response.
type SessionReader interface {
	Read(ctx context.Context, now time.Time) (TimeOffSync, error)
}

// TimeOffSync is what one session read: approved leave as the export's rows.
type TimeOffSync struct {
	Leaves []Leave
	// Alias holds, per Leaves ref, the same row keyed the other way an export may have written it
	// (by the policy's name instead of its display name): the sync upserts onto whichever is stored.
	Alias map[string]Leave
	// Gone are refs of cancelled or declined requests (an earlier import's row goes), never one an
	// approved request also has.
	Gone []string
	// Pages read; Requests counts distinct requests, Skipped those neither imported nor removing
	// anything (pending, zero days, unreadable, public holiday).
	Pages, Requests, Skipped int
	// Policies are the policy types read.
	Policies []string
}

// SessionEnv is what an adapter is built from.
type SessionEnv struct {
	// Getenv reads the adapter's own settings.
	Getenv func(string) string
	// HTTP is a traced client that dials public addresses only.
	HTTP   *http.Client
	Logger *slog.Logger
}

// Session sync error codes (content-free; the web shows them in ru/en, the API as hibob_<code>).
const (
	HiBobSessionExpired = "session_expired"
	HiBobUnreachable    = "unreachable"
	HiBobTimeout        = "timeout"
	HiBobBlocked        = "blocked_address"
	HiBobBadResponse    = "bad_response"
	HiBobTooLarge       = "too_large"
	HiBobThrottled      = "throttled"
	HiBobNoPolicies     = "no_policies"
)

// HiBobError is a failed session sync: a fixed code, never anything from the request or the response.
type HiBobError struct{ Code string }

func (e *HiBobError) Error() string {
	if e.Code == HiBobSessionExpired {
		return "calendar: time-off session expired — copy a fresh request"
	}
	return "calendar: time-off session: " + e.Code
}
