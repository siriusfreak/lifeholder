package mail

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

type scriptedScan struct {
	more  bool
	calls int
}

func (f *scriptedScan) Scan(context.Context, scope.Scope) (int, bool, error) {
	f.calls++
	return 1, f.more, nil
}

// A full batch continues in the same job (a snooze). A follow-up insert of the same args would
// collapse into the running job (unique by args with «running» in ByState) and the pass would stop
// after the first batch.
func TestWorkdayScanWorkerContinuesBySnoozing(t *testing.T) {
	s := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	ctx := scope.With(context.Background(), s)
	job := &river.Job[WorkdayScanArgs]{JobRow: &rivertype.JobRow{}, Args: WorkdayScanArgs{ScopedArgs: jobs.Scoped(s)}}

	f := &scriptedScan{more: true}
	err := (&WorkdayScanWorker{scanner: f}).Work(ctx, job)
	var snooze *rivertype.JobSnoozeError
	if !errors.As(err, &snooze) || snooze.Duration != workdayContinue {
		t.Fatalf("full batch: err = %v, want a snooze of %v", err, workdayContinue)
	}

	f = &scriptedScan{}
	if err := (&WorkdayScanWorker{scanner: f}).Work(ctx, job); err != nil || f.calls != 1 {
		t.Fatalf("last batch: err = %v, calls = %d", err, f.calls)
	}
}
