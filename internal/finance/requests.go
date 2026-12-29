package finance

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"github.com/siriusfreak/lifeholder/sdk/jobctl"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// On-demand runs of the caller's own finance jobs (run_job, §9.67). Each is unique by args among
// unfinished jobs only, so it collapses with a run still waiting but never with the hourly or daily
// one (ByPeriod).

// RequestUpkeep queues the caller's upkeep now: consent checks, feed health, pairing and stories.
func (s *Service) RequestUpkeep(ctx context.Context, sc scope.Scope) (jobctl.Result, error) {
	return s.request(ctx, sc, UpkeepUserArgs{ScopedArgs: jobs.Scoped(sc)})
}

// RequestReceiptMatch queues matching the caller's receipts and invoices to bookings now.
func (s *Service) RequestReceiptMatch(ctx context.Context, sc scope.Scope) (jobctl.Result, error) {
	return s.request(ctx, sc, MatchReceiptsArgs{ScopedArgs: jobs.Scoped(sc)})
}

// RequestPairTransfers queues the caller's transfer pairing now.
func (s *Service) RequestPairTransfers(ctx context.Context, sc scope.Scope) (jobctl.Result, error) {
	return s.request(ctx, sc, PairArgs{ScopedArgs: jobs.Scoped(sc)})
}

func (s *Service) request(ctx context.Context, sc scope.Scope, args river.JobArgs) (jobctl.Result, error) {
	var res jobctl.Result
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		r, err := s.jobs.InsertTx(ctx, tx, args, jobctl.OnDemand())
		res = jobctl.FromInsert(r)
		return err
	})
	return res, err
}

// Triggers implements module.TriggerProvider.
func (m *Module) Triggers() []jobctl.Trigger {
	run := func(fn func(context.Context, scope.Scope) (jobctl.Result, error)) func(context.Context, scope.Scope, jobctl.Args) (jobctl.Result, error) {
		return func(ctx context.Context, sc scope.Scope, _ jobctl.Args) (jobctl.Result, error) { return fn(ctx, sc) }
	}
	return []jobctl.Trigger{
		{Name: "finance.upkeep", Summary: "consent checks, feed health, transfer pairing and stories of the person's accounts",
			Covers: []string{"finance.upkeep_user", "finance.feed_health", "finance.stories", "finance.categorize"}, Run: run(m.svc.RequestUpkeep)},
		{Name: "finance.match_receipts", Summary: "match receipts and invoices to bookings",
			Covers: []string{"finance.match_receipts"}, Run: run(m.svc.RequestReceiptMatch)},
		{Name: "finance.pair_transfers", Summary: "pair transfers between the household's accounts",
			Covers: []string{"finance.pair_transfers"}, Run: run(m.svc.RequestPairTransfers)},
	}
}
