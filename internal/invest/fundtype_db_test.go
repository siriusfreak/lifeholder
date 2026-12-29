package invest

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/invest/port"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// recordingPlanner is agenttools.Planner keeping the last proposal.
type recordingPlanner struct{ last agenttools.Proposal }

func (p *recordingPlanner) Plan(_ context.Context, _ scope.Scope, pr agenttools.Proposal) (agenttools.PlanResult, error) {
	p.last = pr
	return agenttools.PlanResult{ID: uuid.New()}, nil
}

// R025 unclassified_fund over MCP (§9.84): plan_fund_type plans the type of the caller's ETF, the
// action classifies it through the page's store path (Teilfreistellung applied, the warning gone,
// invest.instrument_updated published), Revert brings the import's unconfirmed state back; the
// spouse can neither see a private instrument nor classify a shared one.
func TestPlanFundType(t *testing.T) {
	f := newFixture(t)
	a, b := f.hh.A, f.hh.B
	im, err := f.svc.ImportTRCSV(ctx, a, ImportFile{Filename: "x.csv", Data: readFixture(t, "tr_export.batch.json")})
	if err != nil {
		t.Fatal(err)
	}
	const etf = "IE00BK5BQT80"
	ins, err := f.svc.Instruments(ctx, a, ListAll)
	if err != nil || len(ins) != 2 || ins[0].ISIN != etf || ins[0].FundCategory != "" {
		t.Fatalf("instruments = %+v %v", ins, err)
	}
	out, err := queryPortfolio(ctx, f.svc, a, QueryPortfolioInput{View: "instruments"}, t0)
	if err != nil || len(out.Instruments) != 2 || !out.Instruments[0].FundTypeUnknown || !out.Instruments[0].Mine ||
		out.Instruments[1].FundTypeUnknown {
		t.Fatalf("instruments view = %+v %v", out, err)
	}
	if bi, err := f.svc.Instruments(ctx, b, ListAll); err != nil || len(bi) != 0 {
		t.Fatalf("spouse sees private instruments: %+v %v", bi, err)
	}

	// Plan: a bond ETF is a sonstiger Fonds; this one is an equity ETF.
	pl := &recordingPlanner{}
	tool, err := NewPlanFundTypeTool(f.svc, pl)
	if err != nil || tool.Name() != ToolPlanFundType || !tool.Mutating() || !agenttools.IsCorrection(tool) {
		t.Fatalf("tool = %v %v", tool, err)
	}
	params, summary, err := planFundType(ctx, f.svc, a, PlanFundTypeInput{ISIN: strings.ToLower(etf), FundCategory: "aktienfonds"})
	if err != nil || !strings.Contains(summary, "unknown → aktienfonds") || !strings.Contains(summary, "30 %") {
		t.Fatalf("plan = %+v %q %v", params, summary, err)
	}
	p := params.(FundTypeParams)
	if p.Kind != string(InstrumentETF) || p.FundCategory != "aktienfonds" {
		t.Fatalf("params = %+v", p)
	}
	for _, bad := range []PlanFundTypeInput{{ISIN: etf, FundCategory: "anleihefonds"}, {ISIN: "XX", FundCategory: "aktienfonds"},
		{ISIN: etf, FundCategory: "mischfonds", Kind: "stock"}} {
		if _, _, err := planFundType(ctx, f.svc, a, bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("plan %+v: %v", bad, err)
		}
	}
	if _, _, err := planFundType(ctx, f.svc, b, PlanFundTypeInput{ISIN: etf, FundCategory: "mischfonds"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("spouse planned a private instrument: %v", err)
	}

	act := NewFundTypeAction(f.svc)
	reg, err := actions.NewRegistry(act)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(p)
	if err := reg.ValidateParams(ActionFundTypeSet, raw); err != nil {
		t.Fatalf("params %s: %v", raw, err)
	}
	run := func(s scope.Scope, fn func(actions.Run) error) error {
		return f.db.InScope(ctx, s, func(tx pgx.Tx) error {
			return fn(actions.Run{ProposalID: uuid.New(), Scope: s, Params: raw, Tx: tx})
		})
	}
	var res json.RawMessage
	if err := run(a, func(r actions.Run) error {
		var err error
		res, err = act.Execute(ctx, r)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var fr FundTypeResult
	if err := json.Unmarshal(res, &fr); err != nil || fr.Outcome != "changed" || fr.From.Confirmed || fr.From.FundCategory != "" ||
		fr.Teilfreistellung != "0.3" {
		t.Fatalf("result = %+v %v", fr, err)
	}
	if count(f.eventKinds(t, a), KindInstrumentUpdated) != 1 {
		t.Error("no invest.instrument_updated")
	}
	ci, err := f.svc.CapitalIncome(ctx, a, 2026)
	if err != nil || len(ci.Accounts) != 1 || ci.Accounts[0].Lines.Funds[0].Category != port.Aktienfonds ||
		slices.Contains(ci.Accounts[0].Warnings, "unclassified_fund:"+etf) {
		t.Fatalf("capital income after = %+v %v", ci, err)
	}
	// Idempotent: a second run changes nothing.
	if err := run(a, func(r actions.Run) error {
		again, err := act.Execute(ctx, r)
		if err == nil && !strings.Contains(string(again), `"outcome":"unchanged"`) {
			t.Errorf("second run = %s", again)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}

	// Shared: the spouse sees the instrument but cannot classify it.
	shared := scope.Household
	if _, err := f.svc.UpdateAccount(ctx, a, *im.AccountID, AccountPatch{Visibility: &shared}); err != nil {
		t.Fatal(err)
	}
	if bi, err := f.svc.Instruments(ctx, b, ListAll); err != nil || len(bi) != 2 {
		t.Fatalf("spouse instruments after sharing = %+v %v", bi, err)
	}
	if err := run(b, func(r actions.Run) error { _, err := act.Execute(ctx, r); return err }); !errors.Is(err, ErrForbidden) {
		t.Errorf("spouse classified a shared instrument: %v", err)
	}
	if _, _, err := planFundType(ctx, f.svc, b, PlanFundTypeInput{ISIN: etf, FundCategory: "mischfonds"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("spouse planned a shared instrument: %v", err)
	}

	// Revert: back to the import's unconfirmed guess, the warning returns.
	if err := run(a, func(r actions.Run) error { return act.Revert(ctx, r, res) }); err != nil {
		t.Fatal(err)
	}
	ins, err = f.svc.Instruments(ctx, a, ListMine)
	if err != nil || ins[0].ISIN != etf || ins[0].FundCategory != "" || ins[0].Confirmed {
		t.Fatalf("after revert = %+v %v", ins, err)
	}
	ci, err = f.svc.CapitalIncome(ctx, a, 2026)
	if err != nil || !slices.Contains(ci.Accounts[0].Warnings, "unclassified_fund:"+etf) {
		t.Fatalf("capital income after revert = %+v %v", ci, err)
	}
	// A type set again since the plan is left alone by its revert.
	if err := run(a, func(r actions.Run) error { _, err := act.Execute(ctx, r); return err }); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.ClassifyInstrument(ctx, a, fr.InstrumentID, InstrumentETF, port.SonstigerFonds); err != nil {
		t.Fatal(err)
	}
	if err := run(a, func(r actions.Run) error { return act.Revert(ctx, r, res) }); err != nil {
		t.Fatal(err)
	}
	if ins, _ := f.svc.Instruments(ctx, a, ListMine); ins[0].FundCategory != port.SonstigerFonds || !ins[0].Confirmed {
		t.Errorf("revert overwrote a later classification: %+v", ins[0])
	}
}
