package invest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/invest/port"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The fund type over MCP and in chat (ARCHITECTURE.md §9.84, the §9.67 plan/apply pattern):
// plan_fund_type sets an instrument's InvStG §2 fund category — the Teilfreistellung of §20 InvStG
// (Aktienfonds 30 %, Mischfonds 15 %, Immobilienfonds 60 %, Auslands-Immobilienfonds 80 %, sonstiger
// Fonds 0 %) — through the page's classification (ClassifyInstrument's store path: kind, category,
// confirmed, invest.instrument_updated). It answers R025 unclassified_fund. Only the instrument's
// owner can classify it; the spouse's private instruments are invisible (RLS), their shared ones
// are listed but refused.

// ActionFundTypeSet is the kind of the fund type action.
const ActionFundTypeSet = "invest.fund_type_set"

// ToolPlanFundType is the plan tool's name.
const ToolPlanFundType = "plan_fund_type"

// FundTypeParams are the action's parameters.
type FundTypeParams struct {
	InstrumentID uuid.UUID `json:"instrument_id"`
	Kind         string    `json:"kind"`
	FundCategory string    `json:"fund_category"`
}

// fundTypeState is an instrument's classification, before or after.
type fundTypeState struct {
	Kind         string `json:"kind"`
	FundCategory string `json:"fund_category,omitempty"`
	Confirmed    bool   `json:"confirmed"`
}

func fundTypeOf(in Instrument) fundTypeState {
	return fundTypeState{Kind: string(in.Kind), FundCategory: string(in.FundCategory), Confirmed: in.Confirmed}
}

// FundTypeResult is what the action did; Revert reads it.
type FundTypeResult struct {
	InstrumentID uuid.UUID     `json:"instrument_id"`
	ISIN         string        `json:"isin"`
	Name         string        `json:"name,omitempty"`
	Outcome      string        `json:"outcome"` // changed, unchanged
	From         fundTypeState `json:"from"`
	To           fundTypeState `json:"to"`
	// Teilfreistellung is the rate the new category gives (§20 InvStG).
	Teilfreistellung string `json:"teilfreistellung"`
}

// FundTypeAction classifies one of the caller's instruments in the proposal owner's scope.
type FundTypeAction struct{ s *Service }

// NewFundTypeAction builds the action.
func NewFundTypeAction(s *Service) FundTypeAction { return FundTypeAction{s: s} }

var (
	_ actions.Action        = FundTypeAction{}
	_ actions.DryRunner     = FundTypeAction{}
	_ actions.MCPApplicable = FundTypeAction{}
)

// Kind implements actions.Action.
func (FundTypeAction) Kind() string { return ActionFundTypeSet }

// DiffSpec implements actions.DiffSpecer.
func (FundTypeAction) DiffSpec() actions.DiffSpec {
	return actions.DiffSpec{Table: "instruments", Entity: SubjectInstrument, Field: "fund_type"}
}

// DryRunSafe implements actions.DryRunner: one instrument row and an outbox event in the
// transaction; the result carries no fresh ids or times.
func (FundTypeAction) DryRunSafe() {}

// MCPApplicable implements actions.MCPApplicable.
func (FundTypeAction) MCPApplicable() {}

// ParamsSchema implements actions.Action.
func (FundTypeAction) ParamsSchema() json.RawMessage {
	cats, _ := json.Marshal(port.AllFundCategories)
	return json.RawMessage(`{"type":"object","required":["instrument_id","kind","fund_category"],"additionalProperties":false,
		"properties":{"instrument_id":{"type":"string","format":"uuid"},"kind":{"type":"string","enum":["etf","fund"]},
		"fund_category":{"type":"string","enum":` + string(cats) + `}}}`)
}

func (p FundTypeParams) validate() (InstrumentKind, FundCategory, error) {
	kind, cat := InstrumentKind(p.Kind), FundCategory(p.FundCategory)
	if !kind.IsFund() || !cat.Valid() || p.InstrumentID == uuid.Nil {
		return "", "", fmt.Errorf("%w: a fund type needs an instrument, kind etf or fund and a fund category", ErrInvalid)
	}
	return kind, cat, nil
}

// Execute implements actions.Action; idempotent (a second run finds the instrument at its target).
func (a FundTypeAction) Execute(ctx context.Context, run actions.Run) (json.RawMessage, error) {
	var p FundTypeParams
	if err := json.Unmarshal(run.Params, &p); err != nil {
		return nil, fmt.Errorf("%w: params", ErrInvalid)
	}
	kind, cat, err := p.validate()
	if err != nil {
		return nil, err
	}
	in, err := getInstrument(ctx, run.Tx, p.InstrumentID)
	if err != nil {
		return nil, err
	}
	if in.OwnerID != run.Scope.UserID {
		return nil, ErrForbidden
	}
	to := fundTypeState{Kind: string(kind), FundCategory: string(cat), Confirmed: true}
	res := FundTypeResult{InstrumentID: in.ID, ISIN: in.ISIN, Name: truncateName(in.Name), Outcome: "unchanged",
		From: fundTypeOf(in), To: to, Teilfreistellung: cat.Teilfreistellung().String()}
	if res.From != to {
		if err := classifyInstrument(ctx, run.Tx, in.ID, kind, cat); err != nil {
			return nil, err
		}
		if err := a.s.publish(ctx, run.Tx, KindInstrumentUpdated, SubjectInstrument, in.ID, run.Scope.UserID,
			run.Scope.HouseholdID, in.Visibility, "user", nil); err != nil {
			return nil, err
		}
		res.Outcome = "changed"
	}
	return json.Marshal(res)
}

// Revert implements actions.Action: an instrument still at the target gets its earlier kind,
// category and confirmation back; one classified again since is left alone.
func (a FundTypeAction) Revert(ctx context.Context, run actions.Run, result json.RawMessage) error {
	var r FundTypeResult
	if err := json.Unmarshal(result, &r); err != nil {
		return fmt.Errorf("%w: result", ErrInvalid)
	}
	if r.Outcome != "changed" {
		return nil
	}
	in, err := getInstrument(ctx, run.Tx, r.InstrumentID)
	if err != nil {
		return err
	}
	if in.OwnerID != run.Scope.UserID || fundTypeOf(in) != r.To {
		run.Skip(SubjectInstrument+":"+r.InstrumentID.String(), actions.SkipChangedSince)
		return nil
	}
	if err := restoreInstrumentClass(ctx, run.Tx, in.ID, r.From); err != nil {
		return err
	}
	return a.s.publish(ctx, run.Tx, KindInstrumentUpdated, SubjectInstrument, in.ID, run.Scope.UserID,
		run.Scope.HouseholdID, in.Visibility, "user", nil)
}

// restoreInstrumentClass writes a stored classification back, confirmation included (a revert
// to an import's unconfirmed guess lets the next import refine it again).
func restoreInstrumentClass(ctx context.Context, tx pgx.Tx, id uuid.UUID, st fundTypeState) error {
	var c any
	if st.FundCategory != "" {
		c = st.FundCategory
	}
	_, err := tx.Exec(ctx, `UPDATE instruments SET kind = $2, fund_category = $3, confirmed = $4 WHERE id = $1`,
		id, st.Kind, c, st.Confirmed)
	return err
}

func truncateName(s string) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) > 80 {
		return string(r[:80])
	}
	return string(r)
}

// PlanFundTypeInput is plan_fund_type's input.
type PlanFundTypeInput struct {
	ISIN         string `json:"isin" jsonschema:"ISIN of one of your securities, e.g. from an R025 unclassified_fund finding or query_portfolio view instruments"`
	FundCategory string `json:"fund_category" jsonschema:"InvStG §2 fund type: aktienfonds (more than 50 % equities per its terms, §2 Abs. 6; 30 % Teilfreistellung), mischfonds (at least 25 % equities, §2 Abs. 7; 15 %), immobilienfonds (more than 50 % real estate, §2 Abs. 9; 60 %), auslands_immobilienfonds (more than 50 % foreign real estate; 80 %) or sonstiger_fonds (0 %: bond, money-market and commodity ETFs, anything below 25 % equities)"`
	Kind         string `json:"kind,omitempty" jsonschema:"etf or fund; default: the current kind when it is one of them, else etf"`
}

// instrumentByISIN finds the caller's own instrument with the ISIN (instruments are per owner).
func instrumentByISIN(ctx context.Context, tx pgx.Tx, owner uuid.UUID, isin string) (Instrument, error) {
	return scanInstrument(tx.QueryRow(ctx, `SELECT `+instrumentColumns+` FROM instruments i WHERE i.owner_id = $1 AND i.isin = $2`,
		owner, isin))
}

// NewPlanFundTypeTool builds plan_fund_type.
func NewPlanFundTypeTool(s *Service, planner agenttools.Planner) (agenttools.Tool, error) {
	return agenttools.NewPlanning(ToolPlanFundType,
		"Plans setting the investment fund type (InvStG §2) of one of your securities by ISIN, which decides the "+
			"Teilfreistellung (§20 InvStG) on distributions, Vorabpauschale and sale gains: aktienfonds 30 %, mischfonds "+
			"15 %, immobilienfonds 60 %, auslands_immobilienfonds 80 %, sonstiger_fonds 0 % (a bond ETF is a sonstiger "+
			"Fonds). Answers R025 «fund type unknown». The type is the fund's own declaration (factsheet / "+
			"Anlagebedingungen), not a guess from the name. Returns a plan with a preview; nothing changes until it is "+
			"applied, and it can be reverted.",
		ActionFundTypeSet, planner,
		func(ctx context.Context, sc scope.Scope, in PlanFundTypeInput) (any, string, error) {
			return planFundType(ctx, s, sc, in)
		})
}

func planFundType(ctx context.Context, s *Service, sc scope.Scope, in PlanFundTypeInput) (any, string, error) {
	isin := strings.ToUpper(strings.TrimSpace(in.ISIN))
	if !ValidISIN(isin) {
		return nil, "", fmt.Errorf("%w: isin", ErrInvalid)
	}
	cat := FundCategory(strings.ToLower(strings.TrimSpace(in.FundCategory)))
	if !cat.Valid() {
		return nil, "", fmt.Errorf("%w: fund_category must be one of aktienfonds, mischfonds, immobilienfonds, "+
			"auslands_immobilienfonds, sonstiger_fonds", ErrInvalid)
	}
	var cur Instrument
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		cur, err = instrumentByISIN(ctx, tx, sc.UserID, isin)
		return err
	}); errors.Is(err, ErrNotFound) {
		return nil, "", fmt.Errorf("%w: no security %s of yours (only the owner sets a fund type)", ErrNotFound, isin)
	} else if err != nil {
		return nil, "", err
	}
	kind := InstrumentKind(strings.ToLower(strings.TrimSpace(in.Kind)))
	switch {
	case kind == "" && cur.Kind.IsFund():
		kind = cur.Kind
	case kind == "":
		kind = InstrumentETF
	case !kind.IsFund():
		return nil, "", fmt.Errorf("%w: kind must be etf or fund", ErrInvalid)
	}
	p := FundTypeParams{InstrumentID: cur.ID, Kind: string(kind), FundCategory: string(cat)}
	from := "unknown"
	if cur.FundCategory != "" {
		from = string(cur.FundCategory)
	}
	if !cur.Kind.IsFund() {
		from = "not a fund (" + string(cur.Kind) + ")"
	}
	pct := cat.Teilfreistellung().Shift(2).String()
	return p, fmt.Sprintf("Fund type of %s «%s»: %s → %s (%s, Teilfreistellung %s %%)", isin, truncateName(cur.Name), from, cat,
		kind, pct), nil
}

// Instruments lists the securities visible in sc (own and the household's, RLS) within ls, funds
// without a type first (they carry R025 unclassified_fund), then by ISIN.
func (s *Service) Instruments(ctx context.Context, sc scope.Scope, ls ListScope) ([]Instrument, error) {
	var out []Instrument
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+instrumentColumns+` FROM instruments i WHERE `+scopePredicate("i", "$1")+`
			ORDER BY (i.kind IN ('etf', 'fund') AND i.fund_category IS NULL) DESC, i.isin, i.owner_id`, ls.orAll())
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			in, err := scanInstrument(rows)
			if err != nil {
				return err
			}
			out = append(out, in)
		}
		return rows.Err()
	})
	return out, err
}
