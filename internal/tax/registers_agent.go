package tax

import (
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
)

// The agent tools of four tax registers and the actions their plan tools record (ADR 0001 §6:
// absent means absent everywhere). They compute from the core's snapshot and rules, as the
// registers' RPCs do, so the core builds them and main hands them to the register's unit
// (taxtrips, taxpurchases, taxinsurance, taxworkroom), which registers them: a register disabled on
// its own takes its tools and their actions with it. Without a planner only the read tools are
// built; the actions are built either way, as the core's own are.

// RegisterAgent is what one register contributes to the agent: its tools and the actions its plan
// tools record.
type RegisterAgent struct {
	Tools   []agenttools.Tool
	Actions []actions.Action
}

// TripsAgent is the trips register's (§9.81): list_trips, plan_trip and its action tax.trip_plan.
func (m *Module) TripsAgent() (RegisterAgent, error) {
	list, err := newListTrips(m.svc, m.deps.Planner)
	if err != nil {
		return RegisterAgent{}, err
	}
	return m.registerAgent(list, newPlanTrip, NewTripPlanAction(m.svc))
}

// PurchasesAgent is the purchase register's (§9.70): list_tax_purchases, plan_tax_purchases and
// its action tax.purchase_decide.
func (m *Module) PurchasesAgent() (RegisterAgent, error) {
	list, err := newListPurchases(m.svc)
	if err != nil {
		return RegisterAgent{}, err
	}
	return m.registerAgent(list, newPlanPurchases, NewPurchaseDecideAction(m.svc))
}

// InsuranceAgent is the insurance register's (§9.73): list_insurances, plan_insurance_update and
// its action tax.insurance_set.
func (m *Module) InsuranceAgent() (RegisterAgent, error) {
	list, err := newListInsurances(m.svc)
	if err != nil {
		return RegisterAgent{}, err
	}
	return m.registerAgent(list, newPlanInsurance, m.InsuranceAction())
}

// ArbeitszimmerAgent is the Arbeitszimmer's (§9.74): arbeitszimmer_status and plan_arbeitszimmer.
// Its action tax.arbeitszimmer_set is taxworkroom's own.
func (m *Module) ArbeitszimmerAgent() (RegisterAgent, error) {
	tools, err := newAZTools(m.svc, m.deps.Planner)
	if err != nil {
		return RegisterAgent{}, err
	}
	return RegisterAgent{Tools: tools}, nil
}

// registerAgent is a register's read tool, its plan tool when the module has a planner, and the
// action the plan records.
func (m *Module) registerAgent(read agenttools.Tool, plan func(*Service, agenttools.Planner) (agenttools.Tool, error),
	act actions.Action) (RegisterAgent, error) {
	out := RegisterAgent{Tools: []agenttools.Tool{read}, Actions: []actions.Action{act}}
	if m.deps.Planner == nil {
		return out, nil
	}
	p, err := plan(m.svc, m.deps.Planner)
	if err != nil {
		return RegisterAgent{}, err
	}
	out.Tools = append(out.Tools, p)
	return out, nil
}
