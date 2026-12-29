package tax

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// How a person claims the commute of a year over MCP (ARCHITECTURE.md §9.86, the §9.67 plan/apply
// pattern): plan_tax_person sets a person's commute_mode — auto (the year's pass costs replace the
// Entfernungspauschale when higher, §9 Abs. 2 S. 2 EStG) or pauschale (the Entfernungspauschale
// only). The action runs the year settings' use case (updatePersonTx) in the proposal owner's scope:
// either spouse may set either person, as on the page.

// ActionPersonCommute is the kind of the commute mode action.
const ActionPersonCommute = "tax.person_commute"

// ToolPlanPerson plans it.
const ToolPlanPerson = "plan_tax_person"

// PersonCommuteParams are the action's parameters.
type PersonCommuteParams struct {
	Year        int       `json:"year"`
	UserID      uuid.UUID `json:"user_id"`
	CommuteMode string    `json:"commute_mode"`
}

// PersonCommuteResult is what the action did; Revert reads it.
type PersonCommuteResult struct {
	Year    int       `json:"year"`
	UserID  uuid.UUID `json:"user_id"`
	Person  string    `json:"person"`
	From    string    `json:"from"`
	To      string    `json:"to"`
	Outcome string    `json:"outcome"` // changed, unchanged
}

// PersonCommuteAction sets a person's commute mode of a year.
type PersonCommuteAction struct{ s *Service }

// NewPersonCommuteAction builds the action.
func NewPersonCommuteAction(s *Service) PersonCommuteAction { return PersonCommuteAction{s: s} }

var (
	_ actions.Action        = PersonCommuteAction{}
	_ actions.DryRunner     = PersonCommuteAction{}
	_ actions.MCPApplicable = PersonCommuteAction{}
)

// Kind implements actions.Action.
func (PersonCommuteAction) Kind() string { return ActionPersonCommute }

// DiffSpec implements actions.DiffSpecer.
func (PersonCommuteAction) DiffSpec() actions.DiffSpec {
	return actions.DiffSpec{Entity: "tax_person", Field: "commute_mode"}
}

// DryRunSafe implements actions.DryRunner: database rows and outbox events in the transaction.
func (PersonCommuteAction) DryRunSafe() {}

// MCPApplicable implements actions.MCPApplicable.
func (PersonCommuteAction) MCPApplicable() {}

// ParamsSchema implements actions.Action.
func (PersonCommuteAction) ParamsSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","required":["year","user_id","commute_mode"],"additionalProperties":false,
		"properties":{"year":{"type":"integer","minimum":2000,"maximum":2100},
		"user_id":{"type":"string","format":"uuid"},
		"commute_mode":{"type":"string","enum":["auto","pauschale"]}}}`)
}

// currentPerson is the person's settings of the year as the scope sees them (defaults when the year
// or the row is not stored yet).
func currentPerson(ctx context.Context, tx pgx.Tx, sc scope.Scope, year int, user uuid.UUID) (Person, error) {
	y, err := findYear(ctx, tx, year, false)
	switch {
	case isNotFound(err):
		y = defaultYear(year, sc)
	case err != nil:
		return Person{}, err
	}
	persons, err := listPersons(ctx, tx, y.ID)
	if err != nil {
		return Person{}, err
	}
	i := slices.IndexFunc(persons, func(x Person) bool { return x.UserID == user })
	if i < 0 {
		return Person{}, ErrNotAMember
	}
	p := persons[i]
	if p.CommuteMode == "" {
		p.CommuteMode = CommuteAuto
	}
	return p, nil
}

// set stores the mode through the year settings' use case.
func (a PersonCommuteAction) set(ctx context.Context, run actions.Run, year int, user uuid.UUID, to CommuteMode) error {
	_, err := a.s.updatePersonTx(ctx, run.Tx, run.Scope, year, user, PersonPatch{CommuteMode: &to})
	return err
}

// Execute implements actions.Action; idempotent (a second run finds the person at the target).
func (a PersonCommuteAction) Execute(ctx context.Context, run actions.Run) (json.RawMessage, error) {
	var p PersonCommuteParams
	if err := json.Unmarshal(run.Params, &p); err != nil {
		return nil, fmt.Errorf("%w: params", ErrInvalid)
	}
	to := CommuteMode(p.CommuteMode)
	if !to.Valid() {
		return nil, fmt.Errorf("%w: commute mode", ErrInvalid)
	}
	if _, err := a.s.system(p.Year); err != nil {
		return nil, err
	}
	cur, err := currentPerson(ctx, run.Tx, run.Scope, p.Year, p.UserID)
	if err != nil {
		return nil, err
	}
	res := PersonCommuteResult{Year: p.Year, UserID: p.UserID, Person: cur.DisplayName, From: string(cur.CommuteMode),
		To: string(to), Outcome: "unchanged"}
	if cur.CommuteMode != to {
		if err := a.set(ctx, run, p.Year, p.UserID, to); err != nil {
			return nil, err
		}
		res.Outcome = "changed"
	}
	return json.Marshal(res)
}

// Revert implements actions.Action: a person still at the target gets the former mode back; one
// changed again since is left alone.
func (a PersonCommuteAction) Revert(ctx context.Context, run actions.Run, result json.RawMessage) error {
	var r PersonCommuteResult
	if err := json.Unmarshal(result, &r); err != nil {
		return fmt.Errorf("%w: result", ErrInvalid)
	}
	if r.Outcome != "changed" {
		return nil
	}
	from := CommuteMode(r.From)
	if !from.Valid() {
		return fmt.Errorf("%w: result", ErrInvalid)
	}
	cur, err := currentPerson(ctx, run.Tx, run.Scope, r.Year, r.UserID)
	if err != nil {
		return err
	}
	if string(cur.CommuteMode) != r.To {
		run.Skip("tax_person:"+r.UserID.String(), actions.SkipChangedSince)
		return nil
	}
	return a.set(ctx, run, r.Year, r.UserID, from)
}

// PlanPersonInput is plan_tax_person's input.
type PlanPersonInput struct {
	Year        int    `json:"year" jsonschema:"tax year, e.g. 2025"`
	Person      string `json:"person" jsonschema:"owner, spouse or a display name as in tax_summary persons"`
	CommuteMode string `json:"commute_mode" jsonschema:"auto (actual public-transport pass costs replace the Entfernungspauschale when higher, §9 Abs. 2 S. 2 EStG) or pauschale (the Entfernungspauschale only: office days × km, pass costs never claimed)"`
}

// newPlanPerson builds plan_tax_person.
func newPlanPerson(s *Service, planner agenttools.Planner) (agenttools.Tool, error) {
	return agenttools.NewPlanning(ToolPlanPerson,
		"Plans how a person claims the commute of a tax year (R010, Anlage N): commute_mode auto lets the year's "+
			"public-transport pass costs from the bank bookings replace the Entfernungspauschale when higher; "+
			"pauschale claims only the Entfernungspauschale (office days × km) and never the pass costs — e.g. "+
			"when a pass was bought for private use and the person had few office days. tax_summary shows each "+
			"person's current commute_mode. Returns a plan with a preview; nothing changes until it is applied.",
		ActionPersonCommute, planner,
		func(ctx context.Context, sc scope.Scope, in PlanPersonInput) (any, string, error) {
			return planPerson(ctx, s, sc, in)
		})
}

func planPerson(ctx context.Context, s *Service, sc scope.Scope, in PlanPersonInput) (any, string, error) {
	if in.Year < 2000 || in.Year > 2100 {
		return nil, "", fmt.Errorf("%w: year", ErrInvalid)
	}
	if _, err := s.system(in.Year); err != nil {
		return nil, "", err
	}
	mode := CommuteMode(in.CommuteMode)
	if !mode.Valid() {
		return nil, "", fmt.Errorf("%w: commute_mode must be auto or pauschale", ErrInvalid)
	}
	user, err := resolvePerson(ctx, s, sc, in.Person)
	if err != nil {
		return nil, "", err
	}
	var cur Person
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		cur, err = currentPerson(ctx, tx, sc, in.Year, *user)
		return err
	}); err != nil {
		return nil, "", err
	}
	return PersonCommuteParams{Year: in.Year, UserID: *user, CommuteMode: string(mode)},
		fmt.Sprintf("Commute %d of %s: %s → %s", in.Year, cur.DisplayName, cur.CommuteMode, mode), nil
}
