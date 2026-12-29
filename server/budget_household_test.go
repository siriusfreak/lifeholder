package server

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// LLM_DAILY_BUDGET_USD is per household: as main wires it (the jobs' scope middleware, then the
// budget middleware over the accountant), household A's LLM jobs snooze once A spent its budget,
// while household B's still run.
func TestLLMBudgetSnoozesOnlyTheSpentHousehold(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	acct := llm.NewAccountant(nil, nil, 1.0, func() time.Time { return now })
	a := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	b := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	acct.Record(scope.With(context.Background(), a), "anthropic", "claude-sonnet-5-5", llm.Usage{InputTokens: 500_000}) // $1.00

	scoped := &jobs.ScopeMiddleware{}
	budget := &jobs.BudgetMiddleware{Checker: budgetGate{budget: acct, now: func() time.Time { return now }}, Queues: jobs.LLMQueues}
	work := func(s scope.Scope) (ran bool, err error) {
		job := &rivertype.JobRow{ID: 1, Kind: "documents.extract", Queue: jobs.QueueLLMLive,
			EncodedArgs: fmt.Appendf(nil, `{"user_id":%q,"household_id":%q}`, s.UserID, s.HouseholdID)}
		err = scoped.Work(context.Background(), job, func(ctx context.Context) error {
			return budget.Work(ctx, job, func(context.Context) error { ran = true; return nil })
		})
		return ran, err
	}
	var snooze *river.JobSnoozeError
	if ran, err := work(a); ran || !errors.As(err, &snooze) {
		t.Fatalf("household A over its budget: ran %v, %v", ran, err)
	}
	if ran, err := work(b); !ran || err != nil {
		t.Fatalf("household B: ran %v, %v", ran, err)
	}
}
