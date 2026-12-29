package utilities

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/jobstest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// utilities_plan_contract and utilities_plan_switch over the real AgentServer and decision engine:
// the plans change nothing, the server computes the class from the contracts and switches they
// touch, an apply writes what the page's forms write, and a revert sets everything back.

// approve is the author's approval in the app and the execution it enqueues.
func (e *agentEnv) approve(t *testing.T, s scope.Scope, id uuid.UUID) {
	t.Helper()
	if _, err := e.props.Approve(context.Background(), s, id); err != nil {
		t.Fatal(err)
	}
	if _, err := jobstest.Run(t, e.f.db, actions.NewExecutor(e.props, discard),
		actions.ExecuteArgs{ScopedArgs: jobs.Scoped(s), ProposalID: id}, nil); err != nil {
		t.Fatal(err)
	}
	pr, err := e.props.Get(context.Background(), s, id)
	if err != nil || pr.Status != actions.StatusExecuted {
		t.Fatalf("after approval = %s %v (%s)", pr.Status, err, pr.Error)
	}
}

func (e *agentEnv) status(t *testing.T, s scope.Scope, in EnergyStatusInput) EnergyStatusOutput {
	t.Helper()
	return statusOf(e.f.overview(t, s), in, false, s)
}

func (e *agentEnv) contract(t *testing.T, s scope.Scope, in Input) Contract {
	t.Helper()
	c, err := e.f.svc.Create(context.Background(), s, in)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func toolContract(t *testing.T, st EnergyStatusOutput, id uuid.UUID) ToolContract {
	t.Helper()
	for _, c := range st.Contracts {
		if c.Ref == SubjectContract+":"+id.String() {
			return c
		}
	}
	t.Fatalf("energy_status has no contract %s: %+v", id, st.Contracts)
	return ToolContract{}
}

func toolSwitch(t *testing.T, st EnergyStatusOutput, id uuid.UUID) ToolSwitch {
	t.Helper()
	for _, sw := range st.Switches {
		if sw.Ref == SubjectSwitch+":"+id.String() {
			return sw
		}
	}
	t.Fatalf("energy_status has no switch %s: %+v", id, st.Switches)
	return ToolSwitch{}
}

func diffRow(t *testing.T, pr actions.Proposal, id uuid.UUID, field string) actions.DiffRow {
	t.Helper()
	for _, r := range pr.Diff {
		if r.ID == id.String() && r.Field == field {
			return r
		}
	}
	t.Fatalf("no diff row %s.%s in %+v", id, field, pr.Diff)
	return actions.DiffRow{}
}

func cref(c Contract) string { return SubjectContract + ":" + c.ID.String() }

// A switch recorded with the new supplier (Neustrom, from 2026-10-01) as its old contract and no new
// one; the basic supply (Grundversorgung) by the Stadtwerke in between (2026-09-01…2026-09-30) had no
// contract, and the old Stromdiscount contract (since 2024-06-01) was never ended. Two plans fix it:
// the contracts (Stromdiscount ends, the Stadtwerke's basic supply is added), then the switch (from
// Stromdiscount, via the Stadtwerke, to Neustrom). Everything is shared, so both wait for the author
// in the app; reverting both brings the old shape back.
func TestPlanContractAndSwitchFixAMisrecordedSwitch(t *testing.T) {
	e := newAgentEnvAt(t, "2026-09-30")
	a, b := e.f.hh.A, e.f.hh.B
	ctx := context.Background()
	m := e.meter(t, a, "1ESY 0012 3456", true)
	discount := e.contract(t, a, Input{Kind: KindElectricity, Provider: "Stromdiscount Beispiel", MeterID: &m.ID, SupplyFrom: ptr(day("2024-06-01")),
		Abschlag: dec("95"), Reminders: true})
	neustrom := e.contract(t, a, Input{Kind: KindElectricity, Provider: "Neustrom AG", MeterID: &m.ID, SupplyFrom: ptr(day("2026-10-01")),
		ConfirmedOn: ptr(day("2026-09-12")), ContractNumber: "NS-2026-004711", Abschlag: dec("110"),
		Bonus: Bonus{Amount: dec("250"), Kind: "new_customer", DueOn: ptr(day("2027-03-31"))}, Reminders: true})
	sw, err := e.f.svc.CreateSwitch(ctx, a, SwitchInput{FromID: &neustrom.ID})
	if err != nil {
		t.Fatal(err)
	}
	wrong := toolSwitch(t, e.status(t, a, EnergyStatusInput{}), sw.ID)
	if wrong.FromRef != cref(neustrom) || wrong.ToRef != "" || wrong.ViaRef != "" {
		t.Fatalf("the broken switch = %+v", wrong)
	}

	// 1. The contracts.
	pr := e.planTool(t, ToolPlanContract, e.mcp(uuid.Nil), a, map[string]any{"contracts": []any{
		map[string]any{"contract": cref(discount), "supply_to": "2026-08-31"},
		map[string]any{"meter": SubjectMeter + ":" + m.ID.String(), "provider": "Stadtwerke Musterstadt GmbH",
			"supply_type": "basic_supply", "supply_from": "2026-09-01", "supply_to": "2026-09-30"},
	}})
	if pr.Risk != actions.RiskC2 || pr.Approval != actions.ApprovalApp || !slices.Contains(pr.RiskReasons, actions.ReasonShared) {
		t.Fatalf("contract plan = %s %s %v", pr.Risk, pr.Approval, pr.RiskReasons)
	}
	basic := newContractID(pr.ID, 1)
	if r := diffRow(t, pr, discount.ID, "supply_to"); r.Before != "" || r.After != "2026-08-31" || !r.Shared || r.Label != "Strom · Stromdiscount Beispiel" {
		t.Fatalf("Stromdiscount's row = %+v", r)
	}
	if r := diffRow(t, pr, basic, "supply_type"); r.After != SupplyBasic || !r.Shared || r.Reason != ContractOpCreate {
		t.Fatalf("the basic supply's row = %+v", r)
	}
	if r := diffRow(t, pr, basic, "provider"); !r.FreeText || r.After != "Stadtwerke Musterstadt GmbH" {
		t.Fatalf("the supplier's name = %+v", r)
	}
	if n := len(e.status(t, a, EnergyStatusInput{}).Contracts); n != 2 {
		t.Fatalf("the plan wrote: %d contracts", n)
	}
	if st := e.apply(t, a, pr.ID); st != actions.ApplyRefused {
		t.Fatalf("MCP applied a plan on shared contracts: %s", st)
	}
	e.approve(t, a, pr.ID)
	st := e.status(t, b, EnergyStatusInput{})
	if c := toolContract(t, st, discount.ID); c.SupplyTo != "2026-08-31" || c.Status != StatusEnded {
		t.Fatalf("Stromdiscount = %+v", c)
	}
	if c := toolContract(t, st, basic); c.SupplyType != SupplyBasic || c.SupplyFrom != "2026-09-01" || c.SupplyTo != "2026-09-30" ||
		c.ProviderText != "Stadtwerke Musterstadt GmbH" || !c.Shared || c.Notice == "" {
		t.Fatalf("the basic supply = %+v", c)
	}

	// 2. The switch: from Stromdiscount, via the Stadtwerke, to Neustrom, the confirmation done.
	vref := SubjectContract + ":" + basic.String()
	ps := e.planTool(t, ToolPlanSwitch, e.mcp(uuid.Nil), a, map[string]any{"switches": []any{map[string]any{
		"switch": SubjectSwitch + ":" + sw.ID.String(), "from_contract": cref(discount), "via_contract": vref, "to_contract": cref(neustrom),
		"expected_start": "2026-10-01", "steps": []any{map[string]any{"step": StepConfirm, "op": "done", "done_on": "2026-09-12"}},
	}}})
	if ps.Risk != actions.RiskC2 || ps.Approval != actions.ApprovalApp {
		t.Fatalf("switch plan = %s %s", ps.Risk, ps.Approval)
	}
	if r := diffRow(t, ps, sw.ID, "from_contract"); r.Before != "Neustrom AG · 2026-10-01…" || r.After != "Stromdiscount Beispiel · 2024-06-01…2026-08-31" ||
		!r.FreeText || !r.Shared {
		t.Fatalf("from row = %+v", r)
	}
	if r := diffRow(t, ps, sw.ID, "to_contract"); r.Before != "" || r.After != "Neustrom AG · 2026-10-01…" {
		t.Fatalf("to row = %+v", r)
	}
	if r := diffRow(t, ps, sw.ID, "step."+StepConfirm); r.After != "done 2026-09-12" {
		t.Fatalf("mark row = %+v", r)
	}
	e.approve(t, a, ps.ID)
	st = e.status(t, b, EnergyStatusInput{})
	fixed := toolSwitch(t, st, sw.ID)
	if fixed.FromRef != cref(discount) || fixed.ViaRef != vref || fixed.ToRef != cref(neustrom) || fixed.ExpectedStart != "2026-10-01" ||
		fixed.MeterRef != SubjectMeter+":"+m.ID.String() {
		t.Fatalf("the fixed switch = %+v", fixed)
	}
	if !slices.ContainsFunc(fixed.Steps, func(s ToolStep) bool { return s.Name == StepConfirm && s.State == StepDone }) {
		t.Fatalf("steps = %+v", fixed.Steps)
	}
	// What a client checks the fix by.
	if c := toolContract(t, st, neustrom.ID); c.SupplyFrom != "2026-10-01" || c.ContractLast4 != "4711" || c.Abschlag != "110" ||
		c.BonusDue != "2027-03-31" || c.BonusAmount != "250" || c.ConfirmedOn != "2026-09-12" {
		t.Fatalf("Neustrom = %+v", c)
	}

	// Reverting both brings the broken shape back.
	if _, err := e.props.RevertNow(ctx, a, ps.ID); err != nil {
		t.Fatal(err)
	}
	back := toolSwitch(t, e.status(t, a, EnergyStatusInput{}), sw.ID)
	if back.FromRef != cref(neustrom) || back.ViaRef != "" || back.ToRef != "" || back.ExpectedStart != "" ||
		slices.ContainsFunc(back.Steps, func(s ToolStep) bool { return s.Name == StepConfirm && s.State == StepDone }) {
		t.Fatalf("after reverting the switch = %+v", back)
	}
	rev, err := e.props.RevertNow(ctx, a, pr.ID)
	if err != nil {
		t.Fatal(err)
	}
	if rev.RevertReport != nil && len(rev.RevertReport.Skipped) > 0 {
		t.Fatalf("revert skipped %+v", rev.RevertReport.Skipped)
	}
	st = e.status(t, a, EnergyStatusInput{})
	if len(st.Contracts) != 2 || toolContract(t, st, discount.ID).SupplyTo != "" {
		t.Fatalf("after reverting the contracts = %+v", st.Contracts)
	}
}

// A private contract is C1: the agent applies its own correction, the preview shows the fields
// that change (numbers cut to their last four characters), and the revert puts the fields and the
// price step back, also a price the plan added.
func TestPlanContractEditOwnContractAndRevert(t *testing.T) {
	e := newAgentEnvAt(t, "2026-12-06")
	a := e.f.hh.A
	ctx := context.Background()
	no := false
	m := e.meter(t, a, "7GAS 0000 1234", false)
	c := e.contract(t, a, Input{Kind: KindElectricity, Provider: "Lekker", MeterID: &m.ID, SupplyFrom: ptr(day("2026-01-01")),
		ContractNumber: "LK-100200300", Abschlag: dec("80"), Shared: &no, Reminders: true})
	pr := e.planTool(t, ToolPlanContract, e.mcp(uuid.Nil), a, map[string]any{"contracts": []any{map[string]any{
		"contract": c.ID.String(), "contract_number": "LK-100200999", "abschlag": "95.50", "unit_price_ct": "31.2",
		"bonus_amount": "100", "bonus_kind": "switch", "bonus_due_on": "2027-03-01", "notice_value": "1", "notice_unit": "month",
	}}})
	if pr.Risk != actions.RiskC1 || pr.Approval != actions.ApprovalAgent || pr.Shared {
		t.Fatalf("own plan = %s %s shared=%v reasons=%v", pr.Risk, pr.Approval, pr.Shared, pr.RiskReasons)
	}
	if r := diffRow(t, pr, c.ID, "contract_number"); r.Before != "…0300" || r.After != "…0999" {
		t.Fatalf("number row = %+v", r)
	}
	if r := diffRow(t, pr, c.ID, "abschlag"); r.Before != "80" || r.After != "95.5" {
		t.Fatalf("abschlag row = %+v", r)
	}
	var preview ContractResult
	if err := json.Unmarshal(actions.ForModel(pr.Preview), &preview); err != nil || len(preview.Undo) != 0 {
		t.Fatalf("the model reads the undo: %s", actions.ForModel(pr.Preview))
	}
	if st := e.apply(t, a, pr.ID); st != actions.ApplyExecuted {
		t.Fatalf("apply = %s", st)
	}
	got := toolContract(t, e.status(t, a, EnergyStatusInput{}), c.ID)
	if got.Abschlag != "95.5" || got.ContractLast4 != "0999" || got.UnitPriceCt != "31.2" || got.BonusDue != "2027-03-01" ||
		got.BonusKind != "switch" || got.Notice != "1 month" {
		t.Fatalf("after apply = %+v", got)
	}
	if _, err := e.props.RevertNow(ctx, a, pr.ID); err != nil {
		t.Fatal(err)
	}
	got = toolContract(t, e.status(t, a, EnergyStatusInput{}), c.ID)
	if got.Abschlag != "80" || got.ContractLast4 != "0300" || got.UnitPriceCt != "" || got.BonusAmount != "" || got.Notice != "" {
		t.Fatalf("after revert = %+v", got)
	}

	// Changed by hand after the apply: the revert leaves it and says so.
	pr = e.planTool(t, ToolPlanContract, e.mcp(uuid.Nil), a, map[string]any{"contracts": []any{map[string]any{
		"contract": c.ID.String(), "supply_to": "2026-12-31"}}})
	if st := e.apply(t, a, pr.ID); st != actions.ApplyExecuted {
		t.Fatalf("apply = %s", st)
	}
	in := inputOf(mustContract(t, e, a, c.ID))
	in.Abschlag = dec("99")
	in.Shared = nil
	if _, err := e.f.svc.Update(ctx, a, c.ID, in); err != nil {
		t.Fatal(err)
	}
	rev, err := e.props.RevertNow(ctx, a, pr.ID)
	if err != nil {
		t.Fatal(err)
	}
	if rev.RevertReport == nil || len(rev.RevertReport.Skipped) != 1 || rev.RevertReport.Skipped[0].Reason != actions.SkipChangedSince {
		t.Fatalf("revert report = %+v", rev.RevertReport)
	}
	if got := toolContract(t, e.status(t, a, EnergyStatusInput{}), c.ID); got.SupplyTo != "2026-12-31" || got.Abschlag != "99" {
		t.Fatalf("the revert undid the person's edit: %+v", got)
	}
}

func mustContract(t *testing.T, e *agentEnv, s scope.Scope, id uuid.UUID) Contract {
	t.Helper()
	for _, v := range e.f.overview(t, s).Contracts {
		if v.ID == id {
			return v.Contract
		}
	}
	t.Fatalf("no contract %s", id)
	return Contract{}
}

// A switch closed with a step dismissed, and a new switch: each as a plan, each
// reverted exactly; energy_status lists a closed switch only with include_closed.
func TestPlanSwitchCloseDismissNewRevert(t *testing.T) {
	e := newAgentEnvAt(t, "2026-12-06")
	a := e.f.hh.A
	ctx := context.Background()
	no := false
	m := e.meter(t, a, "1ESY 0000 5555", false)
	old := e.contract(t, a, Input{Kind: KindElectricity, Provider: "Alt", MeterID: &m.ID, SupplyFrom: ptr(day("2024-01-01")),
		SupplyTo: ptr(day("2026-10-31")), Shared: &no})
	nw := e.contract(t, a, Input{Kind: KindElectricity, Provider: "Neu", MeterID: &m.ID, SupplyFrom: ptr(day("2026-11-01")), Shared: &no})
	sw, err := e.f.svc.CreateSwitch(ctx, a, SwitchInput{FromID: &old.ID, ToID: &nw.ID})
	if err != nil {
		t.Fatal(err)
	}
	pr := e.planTool(t, ToolPlanSwitch, e.mcp(uuid.Nil), a, map[string]any{"switches": []any{map[string]any{
		"switch": sw.ID.String(), "closed": true, "channel": "portal",
		"steps": []any{map[string]any{"step": StepFinalBillFrom, "op": "dismiss"}}}}})
	if pr.Risk != actions.RiskC1 || pr.Approval != actions.ApprovalAgent {
		t.Fatalf("own switch plan = %s %s %v", pr.Risk, pr.Approval, pr.RiskReasons)
	}
	if st := e.apply(t, a, pr.ID); st != actions.ApplyExecuted {
		t.Fatalf("apply = %s", st)
	}
	if st := e.status(t, a, EnergyStatusInput{}); slices.ContainsFunc(st.Switches, func(x ToolSwitch) bool { return x.Ref == SubjectSwitch+":"+sw.ID.String() }) {
		t.Fatal("a closed switch is listed without include_closed")
	}
	closed := toolSwitch(t, e.status(t, a, EnergyStatusInput{IncludeClosed: true}), sw.ID)
	if !closed.Closed || closed.Channel != "portal" ||
		!slices.ContainsFunc(closed.Steps, func(s ToolStep) bool { return s.Name == StepFinalBillFrom && s.State == StepDismissed }) {
		t.Fatalf("closed switch = %+v", closed)
	}
	if _, err := e.props.RevertNow(ctx, a, pr.ID); err != nil {
		t.Fatal(err)
	}
	open := toolSwitch(t, e.status(t, a, EnergyStatusInput{}), sw.ID)
	if open.Closed || open.Channel != "unknown" ||
		slices.ContainsFunc(open.Steps, func(s ToolStep) bool { return s.Name == StepFinalBillFrom && s.State == StepDismissed }) {
		t.Fatalf("after revert = %+v", open)
	}

	// A new switch on the meter: the server cannot read the visibility of a record that does not
	// exist yet, so the plan fails closed (C2, the author applies it in the app). Its revert
	// deletes it.
	pn := e.planTool(t, ToolPlanSwitch, e.mcp(uuid.Nil), a, map[string]any{"switches": []any{map[string]any{
		"to_contract": nw.ID.String(), "requested_on": "2026-10-01"}}})
	if pn.Risk != actions.RiskC2 || !slices.Contains(pn.RiskReasons, actions.ReasonUnverified) {
		t.Fatalf("new switch plan = %s %v", pn.Risk, pn.RiskReasons)
	}
	if st := e.apply(t, a, pn.ID); st != actions.ApplyRefused {
		t.Fatalf("MCP applied a new record = %s", st)
	}
	e.approve(t, a, pn.ID)
	made := newSwitchID(pn.ID, 0)
	if got := toolSwitch(t, e.status(t, a, EnergyStatusInput{}), made); got.ToRef != cref(nw) || got.RequestedOn != "2026-10-01" {
		t.Fatalf("new switch = %+v", got)
	}
	if _, err := e.props.RevertNow(ctx, a, pn.ID); err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(e.status(t, a, EnergyStatusInput{IncludeClosed: true}).Switches, func(x ToolSwitch) bool {
		return x.Ref == SubjectSwitch+":"+made.String()
	}) {
		t.Fatal("the revert left the new switch")
	}
}

// What the plans may not do: name a contract or meter the caller does not see, overlap another
// supply on the meter, share or unshare an existing contract, link contracts of two meters, mark an
// unknown step, or change nothing. Nothing is recorded.
func TestPlanContractAndSwitchRefuseWhatThePageRefuses(t *testing.T) {
	e := newAgentEnvAt(t, "2026-12-06")
	a, b := e.f.hh.A, e.f.hh.B
	ctx := context.Background()
	no := false
	theirs := e.meter(t, b, "1ESY 0000 9999", false)
	theirC := e.contract(t, b, Input{Kind: KindElectricity, Provider: "B", MeterID: &theirs.ID, Shared: &no})
	mine := e.meter(t, a, "1ESY 0000 1111", false)
	other := e.meter(t, a, "1ESY 0000 2222", false)
	c := e.contract(t, a, Input{Kind: KindElectricity, Provider: "A", MeterID: &mine.ID, SupplyFrom: ptr(day("2026-01-01")),
		SupplyTo: ptr(day("2026-12-31")), Shared: &no})
	c2 := e.contract(t, a, Input{Kind: KindElectricity, Provider: "C", MeterID: &other.ID, Shared: &no})
	sw, err := e.f.svc.CreateSwitch(ctx, a, SwitchInput{FromID: &c.ID})
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		tool string
		args map[string]any
	}{
		"spouse's private contract": {ToolPlanContract, map[string]any{"contracts": []any{map[string]any{"contract": cref(theirC), "abschlag": "1"}}}},
		"spouse's private meter": {ToolPlanContract, map[string]any{"contracts": []any{map[string]any{
			"meter": theirs.ID.String(), "provider": "X"}}}},
		"overlapping supply": {ToolPlanContract, map[string]any{"contracts": []any{map[string]any{
			"meter": mine.ID.String(), "provider": "X", "supply_from": "2026-06-01", "supply_to": "2026-07-01"}}}},
		"no provider":     {ToolPlanContract, map[string]any{"contracts": []any{map[string]any{"meter": mine.ID.String()}}}},
		"unshare":         {ToolPlanContract, map[string]any{"contracts": []any{map[string]any{"contract": cref(c), "shared": true}}}},
		"nothing":         {ToolPlanContract, map[string]any{"contracts": []any{map[string]any{"contract": cref(c)}}}},
		"already so":      {ToolPlanContract, map[string]any{"contracts": []any{map[string]any{"contract": cref(c), "provider": "A"}}}},
		"two meters":      {ToolPlanSwitch, map[string]any{"switches": []any{map[string]any{"switch": sw.ID.String(), "to_contract": cref(c2)}}}},
		"unknown step":    {ToolPlanSwitch, map[string]any{"switches": []any{map[string]any{"switch": sw.ID.String(), "steps": []any{map[string]any{"step": "pay_me", "op": "done"}}}}}},
		"no contract":     {ToolPlanSwitch, map[string]any{"switches": []any{map[string]any{"requested_on": "2026-12-01"}}}},
		"spouse contract": {ToolPlanSwitch, map[string]any{"switches": []any{map[string]any{"switch": sw.ID.String(), "to_contract": cref(theirC)}}}},
	} {
		if _, err := e.runTool(t, tc.tool, e.mcp(uuid.Nil), a, tc.args); err == nil {
			t.Errorf("%s: planned", name)
		}
	}
	if q, err := e.props.ListDecisions(ctx, a, actions.QueueFilter{}, actions.GroupNone); err != nil || q.Total != 0 {
		t.Fatalf("queue = %+v %v", q, err)
	}
}
