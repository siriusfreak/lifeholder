package tax

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
)

// dupInserter answers the first insert as a duplicate of a job in the given state.
type dupInserter struct {
	recordingInserter
	state       rivertype.JobState
	scheduledAt time.Time
}

func (d *dupInserter) InsertTx(ctx context.Context, tx pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error) {
	first := len(d.args) == 0
	if _, err := d.recordingInserter.InsertTx(ctx, tx, args, opts); err != nil {
		return nil, err
	}
	if !first {
		return &rivertype.JobInsertResult{Job: &rivertype.JobRow{State: rivertype.JobStateAvailable}}, nil
	}
	return &rivertype.JobInsertResult{UniqueSkippedAsDuplicate: true,
		Job: &rivertype.JobRow{State: d.state, ScheduledAt: d.scheduledAt}}, nil
}

// TestQueueDebouncedRerun: a change committed while the unfinished job of the same args may already
// have been fetched (running, or available and possibly picked before this transaction commits)
// queues a follow-up run; a job still waiting for a later time reads the change itself.
func TestQueueDebouncedRerun(t *testing.T) {
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name  string
		state rivertype.JobState
		at    time.Time
		rerun bool
	}{
		{"running", rivertype.JobStateRunning, now.Add(-time.Minute), true},
		{"available", rivertype.JobStateAvailable, now.Add(-time.Second), true},
		{"scheduled and due", rivertype.JobStateScheduled, now, true},
		{"scheduled later", rivertype.JobStateScheduled, now.Add(time.Minute), false},
		{"retryable later", rivertype.JobStateRetryable, now.Add(time.Minute), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ins := &dupInserter{state: tc.state, scheduledAt: tc.at}
			if err := queueDebounced(context.Background(), ins, nil, PurchasesRefreshArgs{Year: 2025}, 0, now); err != nil {
				t.Fatal(err)
			}
			got := len(ins.args) == 2
			if got != tc.rerun {
				t.Fatalf("rerun queued %v, want %v (%d inserts)", got, tc.rerun, len(ins.args))
			}
			if got {
				if a, ok := ins.args[1].(PurchasesRefreshArgs); !ok || !a.Rerun {
					t.Errorf("follow-up %#v", ins.args[1])
				}
			}
		})
	}
}
