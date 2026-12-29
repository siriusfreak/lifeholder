package jobs

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/riverqueue/river"
)

// RateLimitError is returned by adapters for HTTP 429 (Enable Banking, Gmail, DHL). Workers pass
// their error through SnoozeOnRateLimit so a rate limit waits instead of burning attempts.
type RateLimitError struct {
	RetryAfter time.Duration // 0 = unknown
	Service    string        // fixed service name, never a URL with ids
}

func (e *RateLimitError) Error() string {
	return fmt.Sprintf("%s rate limited (retry after %s)", e.Service, e.RetryAfter)
}

// RateLimitFromResponse returns a *RateLimitError for a 429 response and nil otherwise.
func RateLimitFromResponse(service string, resp *http.Response, now time.Time) error {
	if resp == nil || resp.StatusCode != http.StatusTooManyRequests {
		return nil
	}
	return &RateLimitError{Service: service, RetryAfter: ParseRetryAfter(resp.Header.Get("Retry-After"), now)}
}

// ParseRetryAfter understands both delta-seconds and HTTP-date forms; anything else is 0.
func ParseRetryAfter(v string, now time.Time) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if secs, err := strconv.Atoi(v); err == nil {
		if secs < 0 {
			return 0
		}
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil && t.After(now) {
		return t.Sub(now)
	}
	return 0
}

// SnoozeOnRateLimit turns a RateLimitError anywhere in err's chain into river.JobSnooze, using
// fallback when the server gave no Retry-After. Other errors are returned unchanged.
func SnoozeOnRateLimit(err error, fallback time.Duration) error {
	var rl *RateLimitError
	if !errors.As(err, &rl) {
		return err
	}
	d := rl.RetryAfter
	if d <= 0 {
		d = fallback
	}
	return river.JobSnooze(d)
}
