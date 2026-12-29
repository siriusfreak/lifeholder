package documents

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/jobctl"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// RequestDuplexScan queues the duplex detector over the caller's recent scans now (the daily
// backfill's per-member run, §9.69). It only proposes pairs; nothing is merged.
func (s *Service) RequestDuplexScan(ctx context.Context, sc scope.Scope) (jobctl.Result, error) {
	var res jobctl.Result
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		r, err := s.jobs.InsertTx(ctx, tx, DuplexBackfillArgs{ScopedArgs: jobs.Scoped(sc)}, jobctl.OnDemand())
		res = jobctl.FromInsert(r)
		return err
	})
	return res, err
}

// Triggers implements module.TriggerProvider (run_job, §9.67): look for duplex-scan pairs now.
func (m *Module) Triggers() []jobctl.Trigger {
	return []jobctl.Trigger{{Name: "documents.find_duplex",
		Summary: "look for two-pass duplex scans (fronts PDF, then backs PDF) among the person's recent scans; proposals only",
		Covers:  []string{DuplexBackfillArgs{}.Kind(), DuplexArgs{}.Kind()},
		Run: func(ctx context.Context, sc scope.Scope, _ jobctl.Args) (jobctl.Result, error) {
			return m.svc.RequestDuplexScan(ctx, sc)
		}}}
}
