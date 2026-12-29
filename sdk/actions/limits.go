package actions

import (
	"context"
	"errors"
	"math"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// RateLimiter keeps the agents' rate limits in Postgres (agent_rate_buckets, AGENT-FIRST §3.5):
// one token bucket per key, refilled by the time since it was last spent, so a limit holds across
// replicas and survives a restart. A take locks the member's buckets of the call (FOR UPDATE) in one
// transaction and spends one token of each only when every bucket has one. Refills follow the
// database's clock, which every replica shares. Buckets are private to their owner (the member, or
// the token's owner); the owner's rows untouched for a day go with the first take of their day (by
// the database's date; the day is noted only once that take committed).
type RateLimiter struct {
	db ScopedDB

	mu     sync.Mutex
	pruned map[string]string
}

// NewRateLimiter builds the limiter.
func NewRateLimiter(db ScopedDB) *RateLimiter {
	return &RateLimiter{db: db, pruned: map[string]string{}}
}

var _ agenttools.Limiter = (*RateLimiter)(nil)

// bucketIdle is how long an untouched bucket is kept (it is full again long before).
const bucketIdle = 24 * time.Hour

// errExhausted rolls the take back.
type errExhausted struct{ te *agenttools.ToolError }

func (e errExhausted) Error() string { return e.te.Error() }

// Take implements agenttools.Limiter.
func (r *RateLimiter) Take(ctx context.Context, s scope.Scope, limits []agenttools.Limit) error {
	if err := s.Validate(); err != nil {
		return err
	}
	if len(limits) == 0 {
		return nil
	}
	var day string
	err := r.db.InScope(ctx, s, func(tx pgx.Tx) error {
		var now time.Time
		if err := tx.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&now); err != nil {
			return err
		}
		day = now.UTC().Format(time.DateOnly)
		r.mu.Lock()
		prune := r.pruned[s.UserID.String()] != day
		r.mu.Unlock()
		if prune {
			if _, err := tx.Exec(ctx, `DELETE FROM agent_rate_buckets WHERE owner_id = lh_user_id() AND updated_at < $1`,
				now.Add(-bucketIdle)); err != nil {
				return err
			}
		}
		left := make([]float64, len(limits))
		for i, l := range limits {
			if _, err := tx.Exec(ctx, `INSERT INTO agent_rate_buckets (owner_id, household_id, key, tokens, updated_at)
				VALUES ($1, $2, $3, $4, $5) ON CONFLICT (owner_id, key) DO NOTHING`,
				s.UserID, s.HouseholdID, l.Key, float64(l.Burst), now); err != nil {
				return err
			}
			var tokens float64
			var at time.Time
			if err := tx.QueryRow(ctx, `SELECT tokens, updated_at FROM agent_rate_buckets
				WHERE owner_id = lh_user_id() AND key = $1 FOR UPDATE`, l.Key).Scan(&tokens, &at); err != nil {
				return err
			}
			perSec := float64(l.Burst) / l.Per.Seconds()
			cur := math.Min(float64(l.Burst), tokens+math.Max(0, now.Sub(at).Seconds())*perSec)
			if cur < 1 {
				return errExhausted{agenttools.Exhausted(l, time.Duration((1-cur)/perSec*float64(time.Second)))}
			}
			left[i] = cur - 1
		}
		for i, l := range limits {
			if _, err := tx.Exec(ctx, `UPDATE agent_rate_buckets SET tokens = $2, updated_at = $3
				WHERE owner_id = lh_user_id() AND key = $1`, l.Key, left[i], now); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		// Committed: the day's prune is done (a refused take rolled it back with the rest).
		r.mu.Lock()
		r.pruned[s.UserID.String()] = day
		r.mu.Unlock()
	}
	if ex, ok := errors.AsType[errExhausted](err); ok {
		return ex.te
	}
	return err
}
