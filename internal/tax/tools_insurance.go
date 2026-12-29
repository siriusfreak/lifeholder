package tax

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	insport "github.com/siriusfreak/lifeholder/internal/taxinsurance/port"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Insurances in chat and over MCP (ARCHITECTURE.md §9.73, the §9.67 plan/apply pattern): a read tool
// listing the person's visible policies with their type, where the type came from and what the
// register still needs (unknown ones first), and a plan tool that sets a policy's type, shares and
// review status — so R038 («what kind of insurance is this?») can be answered in the conversation.
// The policy's status is its items' (itemStatus): confirming (or typing) it confirms its tax items
// in the same transaction, and the revert takes them back with it.
// The action runs in the proposal owner's scope with the page's rules: RLS shows their own and the
// household's policies, never the spouse's private ones.

// ActionInsuranceSet is the kind of the insurance edit action.
const ActionInsuranceSet = "tax.insurance_set"

// Tool names.
const (
	ToolListInsurances = "list_insurances"
	ToolPlanInsurance  = "plan_insurance_update"
)

// InsuranceSetParams are the action's parameters; nil fields stay as they are.
type InsuranceSetParams struct {
	ID                    uuid.UUID `json:"id"`
	Type                  *string   `json:"type,omitempty"`
	Status                *string   `json:"status,omitempty"`
	RechtsschutzWorkShare *string   `json:"rechtsschutz_work_share,omitempty"`
	KfzHaftpflichtShare   *string   `json:"kfz_haftpflicht_share,omitempty"`
	UnfallWorkShare       *string   `json:"unfall_work_share,omitempty"`
	PKVBasisShare         *string   `json:"pkv_basis_share,omitempty"`
}

// insuranceState is what the action changes, before or after.
type insuranceState struct {
	Type                  string  `json:"type"`
	TypeSource            string  `json:"type_source"`
	Status                string  `json:"status"`
	RechtsschutzWorkShare *string `json:"rechtsschutz_work_share"`
	KfzHaftpflichtShare   *string `json:"kfz_haftpflicht_share"`
	UnfallWorkShare       *string `json:"unfall_work_share"`
	PKVBasisShare         *string `json:"pkv_basis_share"`
}

func stateOf(in Insurance) insuranceState {
	f := func(d *decimal.Decimal) *string {
		if d == nil {
			return nil
		}
		s := d.StringFixed(4)
		return &s
	}
	return insuranceState{Type: in.Type, TypeSource: in.TypeSource, Status: string(in.Status),
		RechtsschutzWorkShare: f(in.RechtsschutzWorkShare), KfzHaftpflichtShare: f(in.KfzHaftpflichtShare),
		UnfallWorkShare: f(in.UnfallWorkShare), PKVBasisShare: f(in.PKVBasisShare)}
}

func (st insuranceState) apply(in *Insurance) {
	f := func(s *string) *decimal.Decimal {
		if s == nil {
			return nil
		}
		d, err := decimal.NewFromString(*s)
		if err != nil {
			return nil
		}
		return &d
	}
	in.Type, in.TypeSource, in.Status = st.Type, st.TypeSource, InsuranceStatus(st.Status)
	in.RechtsschutzWorkShare, in.KfzHaftpflichtShare = f(st.RechtsschutzWorkShare), f(st.KfzHaftpflichtShare)
	in.UnfallWorkShare, in.PKVBasisShare = f(st.UnfallWorkShare), f(st.PKVBasisShare)
}

// InsuranceSetResult is what the action did; Revert reads it.
type InsuranceSetResult struct {
	ID      uuid.UUID      `json:"id"`
	Name    string         `json:"name"`
	Outcome string         `json:"outcome"` // changed, unchanged
	From    insuranceState `json:"from"`
	To      insuranceState `json:"to"`
}

// InsuranceSetAction edits one policy and queues the re-evaluation of this and last year.
type InsuranceSetAction struct {
	ins   JobClient
	now   func() int // the current year
	store insport.Store
}

var (
	_ actions.Action        = InsuranceSetAction{}
	_ actions.DryRunner     = InsuranceSetAction{}
	_ actions.MCPApplicable = InsuranceSetAction{}
)

// Kind implements actions.Action.
func (InsuranceSetAction) Kind() string { return ActionInsuranceSet }

// DiffSpec implements actions.DiffSpecer.
func (InsuranceSetAction) DiffSpec() actions.DiffSpec {
	return actions.DiffSpec{Table: "tax_insurances", Entity: SubjectInsurance}
}

// DryRunSafe implements actions.DryRunner: database rows and River jobs only; the result carries no
// fresh ids or times.
func (InsuranceSetAction) DryRunSafe() {}

// MCPApplicable implements actions.MCPApplicable.
func (InsuranceSetAction) MCPApplicable() {}

const shareSchema = `{"type":"string","pattern":"^(0(\\.[0-9]{1,4})?|1(\\.0{1,4})?)$"}`

// ParamsSchema implements actions.Action.
func (InsuranceSetAction) ParamsSchema() json.RawMessage {
	types, _ := json.Marshal(InsuranceTypes)
	return json.RawMessage(`{"type":"object","required":["id"],"additionalProperties":false,"properties":{
		"id":{"type":"string","format":"uuid"},
		"type":{"type":"string","enum":` + string(types) + `},
		"status":{"type":"string","enum":["confirmed","dismissed","ended","detected"]},
		"rechtsschutz_work_share":` + shareSchema + `,"kfz_haftpflicht_share":` + shareSchema + `,
		"unfall_work_share":` + shareSchema + `,"pkv_basis_share":` + shareSchema + `}}`)
}

func parseShare(s *string) (*decimal.Decimal, error) {
	if s == nil {
		return nil, nil
	}
	d, err := decimal.NewFromString(strings.TrimSpace(*s))
	if err != nil || d.IsNegative() || d.GreaterThan(decimal.NewFromInt(1)) {
		return nil, fmt.Errorf("%w: a share is a decimal between 0 and 1", ErrInvalid)
	}
	d = d.Round(4)
	return &d, nil
}

// target is the state params ask for, from the current one.
func (p InsuranceSetParams) target(cur Insurance) (Insurance, error) {
	next := cur
	if p.Type != nil {
		if !ValidInsuranceType(*p.Type) {
			return Insurance{}, fmt.Errorf("%w: type", ErrInvalid)
		}
		if *p.Type != cur.Type {
			next.Type, next.TypeSource = *p.Type, "user"
		}
	}
	if p.Status != nil {
		st := InsuranceStatus(*p.Status)
		if !slices.Contains([]InsuranceStatus{InsuranceDetected, InsuranceConfirmed, InsuranceDismissed, InsuranceEnded}, st) {
			return Insurance{}, fmt.Errorf("%w: status", ErrInvalid)
		}
		next.Status = st
	} else if p.Type != nil {
		next.Status = typedStatus(cur.Status) // typing a detected policy reviews it
	}
	for _, sh := range []struct {
		in  *string
		dst **decimal.Decimal
	}{{p.RechtsschutzWorkShare, &next.RechtsschutzWorkShare}, {p.KfzHaftpflichtShare, &next.KfzHaftpflichtShare},
		{p.UnfallWorkShare, &next.UnfallWorkShare}, {p.PKVBasisShare, &next.PKVBasisShare}} {
		d, err := parseShare(sh.in)
		if err != nil {
			return Insurance{}, err
		}
		if d != nil {
			*sh.dst = d
		}
	}
	return next, nil
}

// Execute implements actions.Action; idempotent (a second run finds the policy at its target).
func (a InsuranceSetAction) Execute(ctx context.Context, run actions.Run) (json.RawMessage, error) {
	var p InsuranceSetParams
	if err := json.Unmarshal(run.Params, &p); err != nil {
		return nil, fmt.Errorf("%w: params", ErrInvalid)
	}
	cur, err := a.store.Get(ctx, run.Tx, p.ID, true)
	if err != nil {
		return nil, err
	}
	next, err := p.target(cur)
	if err != nil {
		return nil, err
	}
	res := InsuranceSetResult{ID: cur.ID, Name: truncate(cur.Name, 80), Outcome: "unchanged", From: stateOf(cur), To: stateOf(next)}
	if !sameState(res.From, res.To) {
		if err := a.store.Update(ctx, run.Tx, next); err != nil {
			return nil, err
		}
		if _, err := syncInsuranceItems(ctx, run.Tx, nil, &next.ID); err != nil { // the items take its status
			return nil, err
		}
		res.Outcome = "changed"
		if err := a.queueEvaluate(ctx, run); err != nil {
			return nil, err
		}
	}
	return json.Marshal(res)
}

func sameState(a, b insuranceState) bool {
	eq := func(x, y *string) bool { return x == nil && y == nil || x != nil && y != nil && *x == *y }
	return a.Type == b.Type && a.TypeSource == b.TypeSource && a.Status == b.Status && eq(a.RechtsschutzWorkShare, b.RechtsschutzWorkShare) && eq(a.KfzHaftpflichtShare, b.KfzHaftpflichtShare) &&
		eq(a.UnfallWorkShare, b.UnfallWorkShare) && eq(a.PKVBasisShare, b.PKVBasisShare)
}

// queueEvaluate re-evaluates this and last year (the items follow the register) through
// queueEvaluation: an evaluation that already ran does not swallow it, one working queues the follow-up.
func (a InsuranceSetAction) queueEvaluate(ctx context.Context, run actions.Run) error {
	if a.ins == nil || a.now == nil {
		return nil
	}
	y := a.now()
	for _, year := range []int{y, y - 1} {
		yr, err := findYear(ctx, run.Tx, year, false)
		if err != nil {
			continue
		}
		if err := queueEvaluation(ctx, a.ins, run.Tx, run.Scope, yr, 0, time.Now(), true); err != nil {
			return err
		}
	}
	return nil
}

// Revert implements actions.Action: a changed policy still at the target gets its earlier state
// back; one edited again since is left alone.
func (a InsuranceSetAction) Revert(ctx context.Context, run actions.Run, result json.RawMessage) error {
	var r InsuranceSetResult
	if err := json.Unmarshal(result, &r); err != nil {
		return fmt.Errorf("%w: result", ErrInvalid)
	}
	if r.Outcome != "changed" {
		return nil
	}
	cur, err := a.store.Get(ctx, run.Tx, r.ID, true)
	if err != nil {
		return err
	}
	if !sameState(stateOf(cur), r.To) {
		run.Skip(SubjectInsurance+":"+r.ID.String(), actions.SkipChangedSince)
		return nil
	}
	r.From.apply(&cur)
	if err := a.store.Update(ctx, run.Tx, cur); err != nil {
		return err
	}
	if _, err := syncInsuranceItems(ctx, run.Tx, nil, &cur.ID); err != nil {
		return err
	}
	return a.queueEvaluate(ctx, run)
}

// PlanInsuranceInput is plan_insurance_update's input.
type PlanInsuranceInput struct {
	ID                    string  `json:"id" jsonschema:"insurance id from list_insurances"`
	Type                  *string `json:"type,omitempty" jsonschema:"ins_type, e.g. kv_gkv_voluntary, rechtsschutz, haftpflicht (list_insurances lists them)"`
	Status                *string `json:"status,omitempty" jsonschema:"confirmed, dismissed (not the household's or not deductible at all), ended, detected"`
	RechtsschutzWorkShare *string `json:"rechtsschutz_work_share,omitempty" jsonschema:"share of a Rechtsschutz premium for Arbeitsrecht (Werbungskosten), 0..1, e.g. 0.4"`
	KfzHaftpflichtShare   *string `json:"kfz_haftpflicht_share,omitempty" jsonschema:"Haftpflicht share of a Kfz premium, 0..1"`
	UnfallWorkShare       *string `json:"unfall_work_share,omitempty" jsonschema:"work share of an Unfall premium, 0..1"`
	PKVBasisShare         *string `json:"pkv_basis_share,omitempty" jsonschema:"Basisabsicherung share of a private KV premium, 0..1"`
}

// newPlanInsurance builds plan_insurance_update.
func newPlanInsurance(s *Service, planner agenttools.Planner) (agenttools.Tool, error) {
	return agenttools.NewPlanning(ToolPlanInsurance,
		"Plans setting an insurance's tax type, its shares (Rechtsschutz Arbeitsrecht share, Kfz Haftpflicht share, "+
			"Unfall work share, PKV Basis share) or its review status, e.g. to answer an R038 finding. Ids and types "+
			"come from list_insurances. Returns a plan with a preview; nothing changes until it is applied.",
		ActionInsuranceSet, planner,
		func(ctx context.Context, sc scope.Scope, in PlanInsuranceInput) (any, string, error) {
			id, err := uuid.Parse(strings.TrimSpace(in.ID))
			if err != nil {
				return nil, "", fmt.Errorf("%w: insurance id", ErrInvalid)
			}
			p := InsuranceSetParams{ID: id, Type: in.Type, Status: in.Status, RechtsschutzWorkShare: in.RechtsschutzWorkShare,
				KfzHaftpflichtShare: in.KfzHaftpflichtShare, UnfallWorkShare: in.UnfallWorkShare, PKVBasisShare: in.PKVBasisShare}
			if p.Type == nil && p.Status == nil && p.RechtsschutzWorkShare == nil && p.KfzHaftpflichtShare == nil &&
				p.UnfallWorkShare == nil && p.PKVBasisShare == nil {
				return nil, "", fmt.Errorf("%w: nothing to change", ErrInvalid)
			}
			var cur Insurance
			if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
				var err error
				cur, err = s.insurance.Get(ctx, tx, id, false)
				return err
			}); err != nil {
				return nil, "", err
			}
			next, err := p.target(cur)
			if err != nil {
				return nil, "", err
			}
			var parts []string
			if next.Type != cur.Type {
				parts = append(parts, fmt.Sprintf("type %s → %s", cur.Type, next.Type))
			}
			if next.Status != cur.Status {
				parts = append(parts, fmt.Sprintf("status %s → %s", cur.Status, next.Status))
			}
			for _, sh := range []struct {
				name     string
				from, to *decimal.Decimal
			}{{"Rechtsschutz work share", cur.RechtsschutzWorkShare, next.RechtsschutzWorkShare},
				{"Kfz Haftpflicht share", cur.KfzHaftpflichtShare, next.KfzHaftpflichtShare},
				{"Unfall work share", cur.UnfallWorkShare, next.UnfallWorkShare},
				{"PKV Basis share", cur.PKVBasisShare, next.PKVBasisShare}} {
				if sh.to != nil && (sh.from == nil || !sh.from.Equal(*sh.to)) {
					parts = append(parts, fmt.Sprintf("%s %s", sh.name, sh.to.StringFixed(2)))
				}
			}
			if len(parts) == 0 {
				parts = append(parts, "no change")
			}
			return p, fmt.Sprintf("Insurance «%s» (%s): %s", truncate(cur.Name, 60), truncate(cur.Insurer, 40),
				strings.Join(parts, ", ")), nil
		})
}

// ListInsurancesInput is list_insurances' input.
type ListInsurancesInput struct {
	Year int `json:"year" jsonschema:"tax year whose amounts and open questions to show, e.g. 2025"`
}

// InsuranceOut is one policy for the model. Free text from detected records is in *_text fields.
type InsuranceOut struct {
	ID           string            `json:"id"`
	NameText     string            `json:"name_text"`
	InsurerText  string            `json:"insurer_text"`
	Type         string            `json:"type"`
	TypeSource   string            `json:"type_source"` // rule | llm | document | user
	Status       string            `json:"status"`
	Origin       string            `json:"origin"`
	Pool         string            `json:"pool"`
	Missing      []string          `json:"missing,omitempty"`
	Candidates   []string          `json:"candidate_types,omitempty"`
	Policyholder string            `json:"policyholder"` // me | spouse | unknown
	Visibility   string            `json:"visibility"`
	PaidEUR      string            `json:"paid_eur"`
	Deductible   string            `json:"deductible_eur"`
	Shares       map[string]string `json:"shares,omitempty"`
}

// ListInsurancesOutput is list_insurances' answer.
type ListInsurancesOutput struct {
	Year       int            `json:"year"`
	Insurances []InsuranceOut `json:"insurances"`
	// Types are the valid type values with their Höchstbetrag pool.
	Types   map[string]string `json:"types"`
	FixHint string            `json:"fix_hint"`
}

// newListInsurances builds list_insurances.
func newListInsurances(s *Service) (agenttools.Tool, error) {
	return agenttools.NewFunc(ToolListInsurances,
		"Lists the person's insurances in the tax register of a year (own and shared ones, never the spouse's private "+
			"ones) with type, where the type came from, the Höchstbetrag pool, what is still missing (R038: unknown_type, "+
			"rechtsschutz_split, kfz_split, pkv_basis, gkv_voluntary, contract_start, policyholder) and the amount paid; "+
			"unknown types and open questions first. Fix with plan_insurance_update.",
		func(ctx context.Context, sc scope.Scope, in ListInsurancesInput) (ListInsurancesOutput, error) {
			return listInsurancesForAgent(ctx, s, sc, in.Year)
		})
}

func listInsurancesForAgent(ctx context.Context, s *Service, sc scope.Scope, year int) (ListInsurancesOutput, error) {
	if year == 0 {
		year = s.clock.Now().Year() - 1
	}
	ov, err := s.InsurancesOverview(ctx, sc, year)
	if err != nil {
		return ListInsurancesOutput{}, err
	}
	out := ListInsurancesOutput{Year: year, Insurances: []InsuranceOut{}, Types: map[string]string{},
		FixHint: "plan_insurance_update{id, type?, rechtsschutz_work_share?, kfz_haftpflicht_share?, unfall_work_share?, pkv_basis_share?, status?}"}
	for _, t := range InsuranceTypes {
		out.Types[t] = insTypes[t].Pool
	}
	for _, r := range ov.Rows {
		o := InsuranceOut{ID: r.ID.String(), NameText: truncate(r.Name, 120), InsurerText: truncate(r.Insurer, 120),
			Type: r.Type, TypeSource: r.TypeSource, Status: string(r.Status), Origin: r.Origin, Pool: r.Pool,
			Missing: r.Missing, Candidates: r.Candidates, Policyholder: "unknown", Visibility: string(r.Visibility),
			PaidEUR: "0.00", Deductible: r.Deductible.StringFixed(2)}
		if r.PolicyholderUserID != nil {
			o.Policyholder = "spouse"
			if *r.PolicyholderUserID == sc.UserID {
				o.Policyholder = "me"
			}
		}
		if r.Year != nil {
			y := *r.Year
			y.ResolveAmount()
			o.PaidEUR = y.AmountEUR.StringFixed(2)
		}
		shares := map[string]string{}
		for k, v := range map[string]*decimal.Decimal{"rechtsschutz_work_share": r.RechtsschutzWorkShare,
			"kfz_haftpflicht_share": r.KfzHaftpflichtShare, "unfall_work_share": r.UnfallWorkShare, "pkv_basis_share": r.PKVBasisShare} {
			if v != nil {
				shares[k] = v.StringFixed(4)
			}
		}
		if len(shares) > 0 {
			o.Shares = shares
		}
		out.Insurances = append(out.Insurances, o)
	}
	rank := func(o InsuranceOut) int {
		switch {
		case o.Status == string(InsuranceDismissed):
			return 3
		case o.Type == InsUnknown:
			return 0
		case len(o.Missing) > 0:
			return 1
		}
		return 2
	}
	slices.SortStableFunc(out.Insurances, func(a, b InsuranceOut) int { return rank(a) - rank(b) })
	return out, nil
}
