package agenttools

import (
	"context"
	"fmt"
	"math"
	"sync"
	"time"

	"github.com/google/uuid"
	"golang.org/x/time/rate"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// A used-up limit answers one of the MCP codes of AGENT-FIRST §3.1 (ARCH-V2 §2.6), the ones MCP
// clients matched on before the limits moved to Postgres: rate_limited for a per-minute call
// limit, budget_exceeded for an hourly write budget. retry_after_seconds (added) says when the next
// call can pass.

// IsLimited reports whether code is a used-up limit's code.
func IsLimited(code string) bool { return code == CodeRateLimited || code == CodeBudgetExceeded }

// Limit is one token bucket a call spends a token from: at most Burst calls at once, refilled
// evenly to Burst over Per. Key names it (LimitKey); What is the sentence the agent reads.
type Limit struct {
	Key   string
	Burst int
	Per   time.Duration
	What  string
}

// rate is the refill in tokens per second.
func (l Limit) rate() float64 { return float64(l.Burst) / l.Per.Seconds() }

// LimitKey is the bucket key of a subject ("token" or "member"), its id and what is counted
// ("calls", "writes"): the agent_rate_buckets key.
func LimitKey(subject string, id uuid.UUID, what string) string {
	return subject + ":" + id.String() + ":" + what
}

// Limiter spends one token of every limit, all or none: a call passes only when every bucket has a
// token. Exhausted, it returns a *ToolError (Exhausted: CodeRateLimited or CodeBudgetExceeded) with
// RetryAfter, and spends
// nothing. actions.RateLimiter keeps the buckets in Postgres (shared by every replica, kept over a
// restart); MemoryLimiter is the one-process stand-in for tests and a server without a database.
type Limiter interface {
	Take(ctx context.Context, s scope.Scope, limits []Limit) error
}

// RateLimits are the budgets of agent calls (AGENT-FIRST §3.5): per MCP token (calls per minute
// with a burst, writes per hour) and per member over every surface (MCP and the assistant).
type RateLimits struct {
	TokenPerMinute      int
	TokenBurst          int
	TokenWritesPerHour  int
	MemberPerMinute     int
	MemberBurst         int
	MemberWritesPerHour int
}

// Defaults of the member's limits: room for two clients at their token defaults.
const (
	DefaultMemberPerMinute     = 120
	DefaultMemberBurst         = 40
	DefaultMemberWritesPerHour = 120
)

// WithDefaults fills the member's limits left at zero.
func (r RateLimits) WithDefaults() RateLimits {
	if r.MemberPerMinute <= 0 {
		r.MemberPerMinute = DefaultMemberPerMinute
	}
	if r.MemberBurst <= 0 {
		r.MemberBurst = DefaultMemberBurst
	}
	if r.MemberWritesPerHour <= 0 {
		r.MemberWritesPerHour = DefaultMemberWritesPerHour
	}
	return r
}

// For are the buckets one call spends from: the member's calls, and with a token its calls; a
// write (a plan, a proposal's record, a changing operator tool) also the writes of both.
func (r RateLimits) For(member, token uuid.UUID, write bool) []Limit {
	r = r.WithDefaults()
	var out []Limit
	if token != uuid.Nil && r.TokenPerMinute > 0 {
		out = append(out, Limit{Key: LimitKey("token", token, "calls"), Burst: max(1, r.TokenBurst), Per: perBurst(r.TokenPerMinute, max(1, r.TokenBurst), time.Minute),
			What: fmt.Sprintf("at most %d calls per minute for this token", r.TokenPerMinute)})
	}
	out = append(out, Limit{Key: LimitKey("member", member, "calls"), Burst: r.MemberBurst, Per: perBurst(r.MemberPerMinute, r.MemberBurst, time.Minute),
		What: fmt.Sprintf("at most %d agent calls per minute for this person", r.MemberPerMinute)})
	if !write {
		return out
	}
	if token != uuid.Nil && r.TokenWritesPerHour > 0 {
		out = append(out, Limit{Key: LimitKey("token", token, "writes"), Burst: r.TokenWritesPerHour, Per: time.Hour,
			What: fmt.Sprintf("write budget exhausted: at most %d plan and changing calls per hour for this token", r.TokenWritesPerHour)})
	}
	out = append(out, Limit{Key: LimitKey("member", member, "writes"), Burst: r.MemberWritesPerHour, Per: time.Hour,
		What: fmt.Sprintf("write budget exhausted: at most %d plan and changing calls per hour for this person", r.MemberWritesPerHour)})
	return out
}

// perBurst is the time a bucket of burst takes to refill at perWindow calls per window.
func perBurst(perWindow, burst int, window time.Duration) time.Duration {
	return time.Duration(float64(window) * float64(burst) / float64(max(1, perWindow)))
}

// Exhausted is the error of a limit used up: retry after wait. An hourly write budget answers
// budget_exceeded, a per-minute call limit rate_limited.
func Exhausted(l Limit, wait time.Duration) *ToolError {
	secs := max(1, int(math.Ceil(wait.Seconds())))
	hint := fmt.Sprintf("retry after %d s", secs)
	code, msg := CodeRateLimited, "rate limit: "+l.What
	if l.Per >= time.Hour {
		hint += "; apply or discard the open plans before planning more"
		code, msg = CodeBudgetExceeded, l.What
	}
	return &ToolError{Code: code, Message: msg, Retryable: true, Hint: hint, RetryAfter: secs}
}

// MemoryLimiter keeps the buckets in this process (tests; a server without a database).
type MemoryLimiter struct {
	mu      sync.Mutex
	buckets map[string]*rate.Limiter
	now     func() time.Time
}

// NewMemoryLimiter builds an empty one; now defaults to time.Now.
func NewMemoryLimiter(now func() time.Time) *MemoryLimiter {
	if now == nil {
		now = time.Now
	}
	return &MemoryLimiter{buckets: map[string]*rate.Limiter{}, now: now}
}

// Take implements Limiter.
func (m *MemoryLimiter) Take(_ context.Context, s scope.Scope, limits []Limit) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	bs := make([]*rate.Limiter, len(limits))
	for i, l := range limits {
		k := s.UserID.String() + "/" + l.Key
		b, ok := m.buckets[k]
		if !ok {
			b = rate.NewLimiter(rate.Limit(l.rate()), l.Burst)
			m.buckets[k] = b
		}
		if t := b.TokensAt(now); t < 1 {
			return Exhausted(l, time.Duration((1-t)/l.rate()*float64(time.Second)))
		}
		bs[i] = b
	}
	for _, b := range bs {
		b.AllowN(now, 1)
	}
	return nil
}
