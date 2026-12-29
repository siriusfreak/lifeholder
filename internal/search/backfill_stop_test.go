package search

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/puddle/v2"
)

// A backfill cut off by the process stopping (its pools closed, its context ended) is not an
// error of the backfill: the next start continues it. Anything else is.
func TestBackfillStopping(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	if stopping(ctx, errors.New("permission denied for table chunks")) {
		t.Error("a database error counted as the stop")
	}
	if !stopping(ctx, fmt.Errorf("begin: %w", puddle.ErrClosedPool)) {
		t.Error("a closed pool is the stop")
	}
	if !stopping(ctx, fmt.Errorf("query: %w", context.Canceled)) {
		t.Error("a canceled query is the stop")
	}
	cancel()
	if !stopping(ctx, errors.New("conn closed")) {
		t.Error("an error after the context ended is the stop")
	}
}
