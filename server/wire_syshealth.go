package server

import (
	"context"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/internal/shipments"
	"github.com/siriusfreak/lifeholder/internal/syshealth"
	"github.com/siriusfreak/lifeholder/sdk/jobctl"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// wireSyshealth builds source health «Состояние» (§9.58): River's job table read in the caller's
// scope, finance's feed health (bank accounts' last sync), the LLM accountant and its daily store
// (the household's spend against LLM_DAILY_BUDGET_USD), and the tasks port for the «source failing»
// to-dos.
//
// system_status (§9.67) hides mail's job kinds from MCP tokens without allow_mail (mailKind:
// module.MailScope.Job of the modules' mail scope, late-bound like triggers) and
// names the run_job trigger that re-runs a failed kind (triggers, late-bound: collected from the
// modules after module.NewSet).
//
// Integrations are shipments' carrier adapters (shipments.<service>_api: every adapter, the ones
// not set up as not_configured, backoff or switch-off with its reason, today's quota).
func wireSyshealth(d wireDeps, feed finport.FeedHealth, tasks syshealth.Tasks, triggers func() *jobctl.Set,
	mailKind func(string) bool, ship *shipments.Module) (*syshealth.Module, error) {
	deps := syshealth.Deps{DB: d.Pools.ForModule(), Publisher: d.Publisher, Jobs: d.Jobs, Tasks: tasks, Feed: feed,
		MailKind: mailKind, Triggers: triggers, Build: version,
		Clock: clockFunc(d.Now), Location: d.Loc, Logger: d.Logger}
	if ship != nil {
		deps.Integrations = func() []syshealth.Integration { return carrierIntegrations(ship.CarrierStates()) }
	}
	// Without an LLM provider the page says «No LLM configured» instead of a spend of zero.
	if d.Accountant != nil && d.Provider.Configured() {
		deps.LLM = llmUsage{acct: d.Accountant, store: llm.NewPGSpend(d.Pools.ForModule()),
			limit: d.Cfg.LLMDailyBudgetUSD.InexactFloat64()}
	}
	return syshealth.New(deps)
}

// carrierIntegrations turns shipments' carrier API states into system_status integrations.
func carrierIntegrations(states []shipments.GateState) []syshealth.Integration {
	out := make([]syshealth.Integration, 0, len(states))
	for _, st := range states {
		in := syshealth.Integration{Key: "shipments." + st.Service + "_api", State: st.State, Until: st.Until, Reason: st.Reason,
			QuotaUsed: st.QuotaUsed, QuotaLimit: st.QuotaLimit, LastOKAt: st.LastOK, LastErrorAt: st.LastError}
		if st.QuotaLimit > 0 {
			left := max(0, st.QuotaLimit-st.QuotaUsed)
			in.QuotaRemaining = &left
		}
		out = append(out, in)
	}
	return out
}

// llmUsage is syshealth.LLMUsage over the accountant (today, including what this process has not
// stored yet) and llm_usage (earlier days), both of the caller's household: the limit
// (LLM_DAILY_BUDGET_USD) is per household and day.
type llmUsage struct {
	acct  *llm.Accountant
	store *llm.PGSpend
	limit float64
}

func (u llmUsage) SpentToday(ctx context.Context) float64 { return u.acct.SpentToday(ctx) }

func (u llmUsage) LimitUSD() float64 { return u.limit }

func (u llmUsage) SpentOn(ctx context.Context, day string) (float64, error) {
	s, err := scope.Require(ctx)
	if err != nil {
		return 0, err
	}
	return u.store.Spent(ctx, s.HouseholdID, day)
}

var _ syshealth.LLMUsage = llmUsage{}
