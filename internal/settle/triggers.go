package settle

import (
	"context"

	"github.com/siriusfreak/lifeholder/sdk/jobctl"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Triggers implements module.TriggerProvider (run_job, §9.67): the person's own run now.
func (m *Module) Triggers() []jobctl.Trigger {
	return []jobctl.Trigger{{Name: "settle.run", Covers: []string{"settle.run"}, Summary: "recompute the settle-up between the spouses (the person's own contributions)",
		Run: func(ctx context.Context, sc scope.Scope, _ jobctl.Args) (jobctl.Result, error) {
			return jobctl.Result{Queued: true}, m.svc.RequestRun(ctx, sc)
		}}}
}
