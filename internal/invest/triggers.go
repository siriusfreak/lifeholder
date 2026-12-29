package invest

import (
	"context"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/jobctl"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Triggers implements module.TriggerProvider (run_job, §9.67): the person's own IBKR syncs.
func (m *Module) Triggers() []jobctl.Trigger {
	run := func(backfill bool) func(context.Context, scope.Scope, jobctl.Args) (jobctl.Result, error) {
		return func(ctx context.Context, sc scope.Scope, a jobctl.Args) (jobctl.Result, error) {
			var imports []Import
			var err error
			switch {
			case a.ID != uuid.Nil && backfill:
				var imp Import
				imp, err = m.svc.BackfillIBKR(ctx, sc, a.ID)
				imports = []Import{imp}
			case a.ID != uuid.Nil:
				var imp Import
				imp, err = m.svc.SyncIBKR(ctx, sc, a.ID)
				imports = []Import{imp}
			case backfill:
				imports, err = m.svc.BackfillAllIBKR(ctx, sc)
			default:
				imports, err = m.svc.SyncAllIBKR(ctx, sc)
			}
			if err != nil {
				return jobctl.Result{}, err
			}
			detail := map[string]any{"imports": len(imports)}
			if len(imports) == 0 {
				// No connection of the person's: nothing was queued.
				detail["note"] = "no IBKR connection to sync: connect one in the app"
			}
			return jobctl.Result{Queued: len(imports) > 0, Detail: detail}, nil
		}
	}
	return []jobctl.Trigger{
		{Name: "invest.ibkr_sync", Needs: jobctl.NeedsOptionalID, Covers: []string{"invest.ibkr_sync", "invest.ibkr_daily"},
			Summary: "sync the person's IBKR connections now (id: one connection)", Run: run(false)},
		{Name: "invest.ibkr_backfill", Needs: jobctl.NeedsOptionalID,
			Summary: "re-read the whole history of the person's IBKR connections (idempotent; id: one connection)", Run: run(true)},
	}
}
