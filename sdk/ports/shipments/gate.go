package shipments

import (
	"context"
	"log/slog"
	"math/rand/v2"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"github.com/siriusfreak/lifeholder/sdk/jobs"
)

// Backoff of a carrier API after 429 or 5xx answers: exponential from backoffMin up to backoffMax
// with ±20 % jitter; a longer Retry-After wins.
const (
	backoffMin = 15 * time.Minute
	backoffMax = 6 * time.Hour
)

// forever is how long "until restart" is: a rejected key needs new configuration anyway.
const forever = 100 * 365 * 24 * time.Hour

// gate is one carrier API's call budget, shared by every worker of the process (one replica, §1):
// a minimum interval between calls, a daily quota counted per household day, a backoff after rate
// limits and server errors, and a switch-off after a rejected key or a challenge page. Adapters
// call take before every request and report the outcome; State feeds system_status.
type gate struct {
	service string // fixed adapter name, never a URL
	limiter *rate.Limiter
	quota   *dailyQuota
	now     func() time.Time
	logger  *slog.Logger

	mu       sync.Mutex
	until    time.Time // no calls before this (backoff or switch-off)
	reason   string
	disabled bool // switched off (vs. backing off)
	failures int
	lastOK   time.Time
	lastErr  time.Time
}

// gateConfig sizes a gate. Zero values: no daily limit, no interval.
type gateConfig struct {
	service     string
	dailyLimit  int
	minInterval time.Duration
	now         func() time.Time
	logger      *slog.Logger
}

func newGate(c gateConfig) *gate {
	if c.now == nil {
		c.now = time.Now
	}
	lim := rate.NewLimiter(rate.Inf, 1)
	if c.minInterval > 0 {
		lim = rate.NewLimiter(rate.Every(c.minInterval), 1)
	}
	g := &gate{service: c.service, limiter: lim, now: c.now, logger: c.logger}
	if c.dailyLimit > 0 {
		g.quota = &dailyQuota{service: c.service, limit: c.dailyLimit, now: c.now}
	}
	return g
}

// take reserves one call: UnavailableError while switched off or backing off, a RateLimitError
// once the day's quota is used up, else it waits out the interval. The off window is checked again
// after the wait (calls queued behind one that switched the adapter off must not go out), and the
// quota is counted only for a call that will be sent.
func (g *gate) take(ctx context.Context) error {
	if err := g.offErr(); err != nil {
		return err
	}
	if err := g.limiter.Wait(ctx); err != nil {
		return err
	}
	if err := g.offErr(); err != nil {
		return err
	}
	if g.quota != nil {
		return g.quota.take()
	}
	return nil
}

// offErr is UnavailableError while the adapter is switched off or backing off.
func (g *gate) offErr() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.now().Before(g.until) {
		return &UnavailableError{Service: g.service, Until: g.until, Reason: g.reason}
	}
	return nil
}

// ok records a successful call (a «number unknown» answer counts: the API works).
func (g *gate) ok() {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	g.failures, g.lastOK = 0, now
	if !g.disabled || !now.Before(g.until) {
		g.disabled, g.until, g.reason = false, time.Time{}, ""
	}
}

// backoff records a rate limit or server error and returns how long calls now wait.
func (g *gate) backoff(retryAfter time.Duration, reason string) time.Duration {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.failures++
	d := backoffMin << min(g.failures-1, 10)
	d = min(d, backoffMax)
	d = time.Duration(float64(d) * (0.8 + 0.4*rand.Float64()))
	d = max(d, retryAfter)
	now := g.now()
	g.lastErr = now
	if until := now.Add(d); until.After(g.until) {
		g.until, g.reason = until, reason
	}
	return d
}

// disable switches the adapter off for d (forever: until restart) and logs it once.
func (g *gate) disable(d time.Duration, reason string) {
	g.mu.Lock()
	now := g.now()
	g.lastErr = now
	g.disabled, g.until, g.reason = true, now.Add(d), reason
	g.mu.Unlock()
	if g.logger != nil {
		if d >= forever {
			g.logger.Error("shipments: carrier API switched off until restart", "service", g.service, "reason", reason)
		} else {
			g.logger.Warn("shipments: carrier API switched off", "service", g.service, "reason", reason, "for", d.String())
		}
	}
}

// GateState is a carrier API's health for system_status.
type GateState struct {
	Service string
	// State: enabled, backoff (rate limit or server errors), disabled (rejected key or a challenge).
	State      string
	Until      *time.Time
	Reason     string
	QuotaUsed  int
	QuotaLimit int // 0 = no daily limit
	LastOK     *time.Time
	LastError  *time.Time
}

// Gate states.
const (
	GateEnabled  = "enabled"
	GateBackoff  = "backoff"
	GateDisabled = "disabled"
	// GateNotConfigured: no key or not switched on (system_status' DHL flag).
	GateNotConfigured = "not_configured"
	// GateUnused: configured (a key is set) but nothing goes through it: every carrier it is set for
	// has a direct adapter (17TRACK with TRACK17_CARRIERS all covered).
	GateUnused = "unused"
)

func (g *gate) state() GateState {
	g.mu.Lock()
	defer g.mu.Unlock()
	st := GateState{Service: g.service, State: GateEnabled}
	now := g.now()
	if now.Before(g.until) {
		u := g.until
		st.Until, st.Reason = &u, g.reason
		st.State = GateBackoff
		if g.disabled {
			st.State = GateDisabled
		}
		if g.disabled && u.Sub(now) > forever/2 {
			st.Until = nil
		}
	}
	if !g.lastOK.IsZero() {
		t := g.lastOK
		st.LastOK = &t
	}
	if !g.lastErr.IsZero() {
		t := g.lastErr
		st.LastError = &t
	}
	if g.quota != nil {
		st.QuotaUsed, st.QuotaLimit = g.quota.usedToday(), g.quota.limit
	}
	return st
}

// dailyQuota counts calls per household day and refuses (as a rate limit, so jobs snooze until
// midnight) once the key's quota is used up. The count is per process: one replica (§1).
type dailyQuota struct {
	service string
	limit   int
	now     func() time.Time
	mu      sync.Mutex
	day     string
	used    int
}

func (q *dailyQuota) take() error {
	q.mu.Lock()
	defer q.mu.Unlock()
	now := q.now()
	if d := now.Format(time.DateOnly); d != q.day {
		q.day, q.used = d, 0
	}
	if q.used >= q.limit {
		y, m, dd := now.Date()
		midnight := time.Date(y, m, dd+1, 0, 0, 0, 0, now.Location())
		return &jobs.RateLimitError{Service: q.service, RetryAfter: midnight.Sub(now)}
	}
	q.used++
	return nil
}

func (q *dailyQuota) usedToday() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.now().Format(time.DateOnly) != q.day {
		return 0
	}
	return q.used
}
