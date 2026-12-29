package tax

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/tax/v1/taxv1connect"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/taxsys"
)

// ModuleDB is what the module needs from db.DB: scoped transactions, plus the system path for the
// nightly fan-out.
type ModuleDB interface {
	DB
	SystemDB
}

// Deps are the ports the module is built from. Every source is optional (nil = not connected).
type Deps struct {
	DB        ModuleDB
	Publisher events.Publisher
	Jobs      JobClient
	Sources   Sources
	Clock     clock.Clock
	Logger    *slog.Logger
	// Purchase register: the LLM layer (nil Extractor = deterministic rules only), its settings,
	// today's spend for the backfill estimate, and the household's zone for the nightly run.
	Extractor Extractor
	Classify  ClassifyConfig
	Spend     SpendMeter
	Location  *time.Location
	// Refs resolves evidence titles and links (the refs registry, late-bound); Sharer lets the
	// owner share the receipt behind an item (mail). Both optional.
	Refs   RefResolver
	Sharer ExtractionShare
	// Planner records the plan_tax_findings, plan_tax_items, plan_tax_person, plan_job_applications
	// and tax_plan_extra plans (§9.67), and those of the registers' plan tools (registers_agent.go);
	// nil leaves them out (tax_plan_extra answers Unimplemented).
	Planner agenttools.Planner
	// Regions resolves each household's calendar and deadline rules (ADR 0005); nil = the
	// installation default (DE-BE while Germany is the only country), today's behaviour.
	Regions region.Resolver
}

// Module is the tax bounded context.
type Module struct {
	module.Base
	svc    *Service
	deps   Deps
	tools  []agenttools.Tool
	action *AttachEvidence
	logger *slog.Logger
	// off are the registers whose unit the composition did not build (UseRegisters).
	off map[string]bool
}

var _ module.Module = (*Module)(nil)

// NewModule wires the module.
func NewModule(d Deps) (*Module, error) {
	if d.Clock == nil {
		d.Clock = clock.System{}
	}
	if d.Location == nil {
		d.Location = time.UTC
	}
	svc := NewService(d.DB, d.Publisher, d.Sources, d.Clock, d.Logger).WithPurchases(PurchaseOptions{
		Jobs: d.Jobs, Extractor: d.Extractor, Classify: d.Classify, Spend: d.Spend}).WithRefs(d.Refs, d.Sharer).
		WithLocation(d.Location).WithRegions(d.Regions)
	// The core's own tools. Those of the trips, purchase and insurance registers and the
	// Arbeitszimmer are their units' (registers_agent.go).
	tools, err := NewTools(svc)
	if err != nil {
		return nil, err
	}
	sheet, err := newTaxSheet(svc)
	if err != nil {
		return nil, err
	}
	tools = append(tools, sheet)
	if d.Planner != nil {
		plan, err := newPlanFindings(svc, d.Planner)
		if err != nil {
			return nil, err
		}
		items, err := newPlanItems(svc, d.Planner) // §9.82
		if err != nil {
			return nil, err
		}
		person, err := newPlanPerson(svc, d.Planner) // §9.86
		if err != nil {
			return nil, err
		}
		apps, err := newPlanApplications(svc, d.Planner) // §9.87
		if err != nil {
			return nil, err
		}
		tools = append(tools, plan, items, person, apps)
	}
	return &Module{svc: svc, deps: d, tools: tools, action: NewAttachEvidence(d.Publisher), logger: d.Logger}, nil
}

// InsuranceAction is the insurance edit action of plan_insurance_update (§9.73).
func (m *Module) InsuranceAction() InsuranceSetAction {
	return InsuranceSetAction{ins: m.deps.Jobs, now: func() int { return m.deps.Clock.Now().Year() }, store: m.svc.insurance}
}

// Service returns the use cases.
func (m *Module) Service() *Service { return m.svc }

// Name implements module.Module.
func (m *Module) Name() string { return "tax" }

// Routes implements module.Module: the filing sheet's CSV and HTML downloads only (http.go); every
// other tax operation is an RPC, for the core and the registers alike.
func (m *Module) Routes(mux *http.ServeMux, mw httpx.Chain) {
	Mount(mux, mw, m.svc, m.logger)
}

// RPC implements module.Module: lifeholder.tax.v1.TaxService, the core's own service,
// DonationService (the donations register, ADR 0004 §6), and the
// TaxAgentService (tax_bescheid, tax_plan_extra) on the in-process Agent server only; the tools
// themselves are generated (gen/go/lhtools) and wired by the composition root. The tax modules
// register theirs with the handlers the core builds for them (NewPurchaseRPC, ...).
func (m *Module) RPC(s *rpc.Servers) {
	taxv1connect.RegisterTaxServiceHandler(s.Public, NewTaxRPC(m.svc))
	taxv1connect.RegisterDonationServiceHandler(s.Public, NewDonationRPC(m.svc))
	taxv1connect.RegisterTaxAgentServiceHandler(s.Agent, NewAgentServer(m.svc, m.deps.Planner))
}

// Jobs implements module.Module. The registers' workers are the core's, because its event handler
// and triggers insert their jobs, and they are gated (register_gate.go): for a household whose tax
// system does not list the register they end without doing anything, and so does every job of a
// register whose unit is not built (UseRegisters). The registers' periodic fan-outs are their units'
// (PurchaseRPC.PeriodicJobs, NoticeRPC.PeriodicJobs), so a disabled register schedules none.
func (m *Module) Jobs(r jobs.Registry) error {
	if err := jobs.AddWorker(r, NewEvaluateWorker(m.deps.DB, m.svc)); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, NewEvaluateAllWorker(m.deps.DB, m.deps.Jobs)); err != nil {
		return err
	}
	r.AddPeriodic(PeriodicEvaluate())
	if err := jobs.AddWorker(r, registerGated(m, taxsys.RegisterPurchases, NewPurchasesRefreshWorker(m.svc, m.logger))); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, registerGated(m, taxsys.RegisterInsurances, NewInsurancesRefreshWorker(m.svc, m.logger))); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, NewUnterhaltRefreshWorker(m.svc, m.logger)); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, registerGated(m, taxsys.RegisterTrips, NewTripsRefreshWorker(m.svc, m.logger))); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, registerGated(m, taxsys.RegisterPurchases, NewPurchasesClassifyWorker(m.svc, m.deps.Clock.Now, m.logger))); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, registerGated(m, taxsys.RegisterPurchases, NewPurchasesBackfillWorker(m.svc))); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, registerGated(m, taxsys.RegisterPurchases, NewPurchasesNightlyWorker(m.deps.DB, m.deps.Jobs))); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, registerGated(m, taxsys.RegisterPurchases, NewPurchasesMemberWorker(m.deps.DB, m.deps.Jobs, m.deps.Clock.Now))); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, registerGated(m, taxsys.RegisterPurchases, NewPurchasesFXWorker(m.svc))); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, registerGated(m, taxsys.RegisterPurchases, NewPurchasesFXAllWorker(m.deps.DB, m.deps.Jobs))); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, NewFiledGuardWorker(m.svc)); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, NewFiledGuardAllWorker(m.deps.DB, m.deps.Jobs)); err != nil {
		return err
	}
	r.AddPeriodic(PeriodicFiledGuard())
	if err := m.unitFactsJobs(r); err != nil { // ADR 0006 §5: the members' shared aggregates
		return err
	}
	if err := m.elsterJobs(r); err != nil { // §9.64 ELSTER notice mails
		return err
	}
	return m.bescheidJobs(r)
}

// EventHandler follows the purchase register's sources (mail, finance, documents, subscriptions,
// payroll); wired into the dispatcher in main.
func (m *Module) EventHandler() events.Handler {
	return NewEventHandler(m.deps.DB, m.deps.Jobs, m.deps.Sources, m.deps.Clock.Now, m.logger)
}

// EventKinds implements module.Module.
func (m *Module) EventKinds() []events.KindSpec { return KindSpecs() }

// Actions implements module.Module: the core's own. The registers' plan actions are their units'
// (registers_agent.go).
func (m *Module) Actions() []actions.Action {
	return []actions.Action{m.action, FindingStatusAction{}, NewItemDecideAction(m.svc), NewPersonCommuteAction(m.svc),
		NewApplicationsPlanAction(m.svc), NewExtraAction(m.svc)}
}

// Tools implements module.Module.
func (m *Module) Tools() []agenttools.Tool { return m.tools }

// Resolvers implements module.Module.
func (m *Module) Resolvers() []refs.Resolver {
	return []refs.Resolver{ItemResolver{}, FindingResolver{}}
}
