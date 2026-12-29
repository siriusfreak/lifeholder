package actions_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
)

// The buckets live in Postgres: two limiters (two replicas) share them, a new limiter (a restart)
// finds them spent, a used-up bucket spends nothing of the others, time refills them, and one
// member's buckets are not the other's.
func TestRateLimiterInPostgres(t *testing.T) {
	e := polSetup(t)
	ctx := context.Background()
	a, b := actions.NewRateLimiter(e.d), actions.NewRateLimiter(e.d)
	tok := uuid.New()
	calls := agenttools.Limit{Key: agenttools.LimitKey("token", tok, "calls"), Burst: 2, Per: time.Minute, What: "two a minute"}
	member := agenttools.Limit{Key: agenttools.LimitKey("member", e.h.A.UserID, "calls"), Burst: 10, Per: time.Minute, What: "ten"}
	both := []agenttools.Limit{member, calls}
	if err := a.Take(ctx, e.h.A, both); err != nil {
		t.Fatal(err)
	}
	if err := b.Take(ctx, e.h.A, both); err != nil {
		t.Fatal(err)
	}
	err := actions.NewRateLimiter(e.d).Take(ctx, e.h.A, both)
	te, ok := err.(*agenttools.ToolError)
	if !ok || te.Code != agenttools.CodeRateLimited || te.RetryAfter < 29 || te.RetryAfter > 30 || !te.Retryable {
		t.Fatalf("third call = %v", err)
	}
	// The refused call spent nothing: the member still has 8.
	for i := range 8 {
		if err := a.Take(ctx, e.h.A, []agenttools.Limit{member}); err != nil {
			t.Fatalf("member call %d: %v", i, err)
		}
	}
	if err := a.Take(ctx, e.h.A, []agenttools.Limit{member}); err == nil {
		t.Fatal("member's 11th call passed")
	}
	// Boris's buckets are his own.
	bm := agenttools.Limit{Key: agenttools.LimitKey("member", e.h.B.UserID, "calls"), Burst: 1, Per: time.Minute}
	if err := a.Take(ctx, e.h.B, []agenttools.Limit{bm}); err != nil {
		t.Fatal(err)
	}
	// Time passes on the database's clock, the one the buckets refill by.
	e.d.MustExec(t, e.h.A, `UPDATE agent_rate_buckets SET updated_at = updated_at - interval '31 seconds' WHERE key = $1`, calls.Key)
	if err := a.Take(ctx, e.h.A, []agenttools.Limit{calls}); err != nil {
		t.Fatalf("after the refill: %v", err)
	}
}
