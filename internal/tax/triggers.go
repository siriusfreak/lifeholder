package tax

import (
	"context"

	"github.com/siriusfreak/lifeholder/sdk/jobctl"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Triggers implements module.TriggerProvider (run_job, §9.67): the person's own tax runs. The
// refreshes and the evaluation run in the request and report counts only.
func (m *Module) Triggers() []jobctl.Trigger {
	s := m.svc
	return []jobctl.Trigger{
		{Name: "tax.evaluate", Needs: jobctl.NeedsYear, Covers: []string{"tax.evaluate"},
			Summary: "evaluate the tax rules over a year now (findings and suggestions); returns the counts",
			Run: func(ctx context.Context, sc scope.Scope, a jobctl.Args) (jobctl.Result, error) {
				r, err := s.Evaluate(ctx, sc, a.Year, "user")
				return jobctl.Result{Detail: r}, err
			}},
		// The backfill re-classifies a year's purchases: it re-does a failed refresh, classify or
		// nightly member run of that year (tax.insurances_refresh and tax.filed_guard have no
		// trigger; system_status offers their retry).
		{Name: "tax.purchases_backfill", Needs: jobctl.NeedsYear,
			Covers:  []string{"tax.purchases_backfill", "tax.purchases_refresh", "tax.purchases_classify", "tax.purchases_member"},
			Summary: "classify a year's purchases for the tax return (LLM; uses the daily budget)",
			Run: func(ctx context.Context, sc scope.Scope, a jobctl.Args) (jobctl.Result, error) {
				return jobctl.Result{Queued: true}, s.StartPurchaseBackfill(ctx, sc, a.Year, true)
			}},
		// The fx recheck (§9.72) queues a year's deterministic register refresh only where a purchase
		// waiting for an EUR amount now has an ECB fixing; no LLM.
		{Name: "tax.refresh_purchase_fx", Covers: []string{"tax.purchases_fx"},
			Summary: "convert purchases in another currency that wait for an EUR amount at the ECB rate (queues the refresh of the affected years); returns the years",
			Run: func(ctx context.Context, sc scope.Scope, _ jobctl.Args) (jobctl.Result, error) {
				years, err := s.RecheckPurchaseFX(ctx, sc)
				return jobctl.Result{Queued: len(years) > 0, Detail: map[string]any{"years": years}}, err
			}},
		{Name: "tax.refresh_notices", Covers: []string{"tax.notices_refresh"},
			Summary: "re-read tax notices (Bescheide) and their payments",
			Run: func(ctx context.Context, sc scope.Scope, _ jobctl.Args) (jobctl.Result, error) {
				r, err := s.RefreshNotices(ctx, sc)
				return jobctl.Result{Detail: map[string]any{"notices": r.Notices, "payments": r.Payments, "tasks": r.Tasks}}, err
			}},
		// The ELSTER notice watcher (§9.64) reads the owner's notice mails (subjects and days only)
		// and opens or closes «download the Bescheid» to-dos by dedupe key, so a re-run changes
		// nothing twice; it touches mail, so only tokens with allow_mail may run it.
		{Name: "tax.refresh_elster", Covers: []string{"tax.elster_refresh"}, Mail: true,
			Summary: "re-check ELSTER notice mails against downloaded Bescheide (opens or closes the download to-dos); returns the counts",
			Run: func(ctx context.Context, sc scope.Scope, _ jobctl.Args) (jobctl.Result, error) {
				r, err := s.RefreshElster(ctx, sc)
				return jobctl.Result{Detail: map[string]any{"notices": r.Notices, "created": r.Created, "closed": r.Closed}}, err
			}},
		{Name: "tax.refresh_nebenkosten",
			Summary: "re-read service-charge statements (Nebenkosten)",
			Run: func(ctx context.Context, sc scope.Scope, _ jobctl.Args) (jobctl.Result, error) {
				changed, err := s.RefreshNebenkosten(ctx, sc)
				return jobctl.Result{Detail: map[string]any{"changed": changed}}, err
			}},
		{Name: "tax.refresh_trips", Needs: jobctl.NeedsYear, Covers: []string{"tax.trips_refresh"},
			Summary: "re-read a year's business trips and their costs",
			Run: func(ctx context.Context, sc scope.Scope, a jobctl.Args) (jobctl.Result, error) {
				r, err := s.RefreshTrips(ctx, sc, a.Year)
				return jobctl.Result{Detail: r}, err
			}},
		{Name: "tax.refresh_unterhalt", Needs: jobctl.NeedsYear, Covers: []string{"tax.unterhalt_refresh"},
			Summary: "re-detect a year's support payments abroad and donations",
			Run: func(ctx context.Context, sc scope.Scope, a jobctl.Args) (jobctl.Result, error) {
				r, err := s.RefreshUnterhalt(ctx, sc, a.Year)
				return jobctl.Result{Detail: r}, err
			}},
	}
}
