package dunning

import (
	"context"

	"github.com/siriusfreak/lifeholder/sdk/jobctl"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Triggers implements module.TriggerProvider (run_job, §9.67): the person's own run now.
func (m *Module) Triggers() []jobctl.Trigger {
	return []jobctl.Trigger{{Name: "dunning.check", Covers: []string{"dunning.check"}, Summary: "check dunning letters and their deadlines",
		Run: func(ctx context.Context, sc scope.Scope, _ jobctl.Args) (jobctl.Result, error) {
			return jobctl.Result{Queued: true}, m.svc.RequestCheck(ctx, sc)
		}}}
}
