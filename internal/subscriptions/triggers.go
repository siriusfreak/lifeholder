package subscriptions

import (
	"context"

	"github.com/siriusfreak/lifeholder/sdk/jobctl"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Triggers implements module.TriggerProvider (run_job, §9.67): the person's own run now.
func (m *Module) Triggers() []jobctl.Trigger {
	return []jobctl.Trigger{{Name: "subscriptions.detect", Covers: []string{"subscriptions.detect", "subscriptions.pool"}, Summary: "detect subscriptions from bookings, receipts and mail-derived records (then match the shared subscriptions' payments)",
		Run: func(ctx context.Context, sc scope.Scope, _ jobctl.Args) (jobctl.Result, error) {
			return jobctl.Result{Queued: true}, m.svc.RequestRefresh(ctx, sc)
		}}}
}
