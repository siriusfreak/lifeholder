package receivables

import (
	"context"

	"github.com/siriusfreak/lifeholder/sdk/jobctl"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Triggers implements module.TriggerProvider (run_job, §9.67): the person's own run now.
func (m *Module) Triggers() []jobctl.Trigger {
	return []jobctl.Trigger{{Name: "receivables.check", Covers: []string{"receivables.check"}, Summary: "check what others owe the person",
		Run: func(ctx context.Context, sc scope.Scope, _ jobctl.Args) (jobctl.Result, error) {
			return jobctl.Result{Queued: true}, m.svc.RequestCheck(ctx, sc)
		}}}
}
