package budget

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// budget_plan_change (AGENT-FIRST §3.2, Этап 5): what a person changes about an envelope on
// «Бюджет» (its monthly limit, rollover) as a plan the person applies. Each change runs the page's own
// write (writeEnvelope: the update, the owner's alert run, the event) in the plan's transaction. The
// change keeps the envelope before and after; the revert sets it back while it is still as the plan
// left it. A new or removed envelope stays the page's: a record that does not exist yet has no
// visibility the server could check, and the class would fail closed.

// ActionChange is the kind of the envelope action.
const ActionChange = "budget.change"

// ToolPlanChange plans it.
const ToolPlanChange = "budget_plan_change"

// SubjectEnvelope is how an envelope appears in refs (budget_status) and in a plan's diff.
const SubjectEnvelope = "budget_envelope"

// SubjectPot is how a pot appears in budget_status.
const SubjectPot = "budget_pot"

const maxPlanChanges = 20

// EnvelopeChangeItem is one envelope of the plan: a nil field keeps what the envelope has.
type EnvelopeChangeItem struct {
	EnvelopeID uuid.UUID `json:"envelope_id"`
	Amount     string    `json:"amount,omitempty"`
	Rollover   *bool     `json:"rollover,omitempty"`
}

// ChangeParams are the action's parameters.
type ChangeParams struct {
	Changes []EnvelopeChangeItem `json:"changes"`
}

// EnvelopeChange is what happened to one envelope. Amounts are euro decimal strings.
type EnvelopeChange struct {
	ID          uuid.UUID `json:"id"`
	CategoryKey string    `json:"category_key"`
	// Category is the category's name in the plan author's language (the diff's label).
	Category   string `json:"category"`
	Visibility string `json:"visibility"`
	// Outcome: changed, or unchanged when the envelope already was as planned.
	Outcome        string `json:"outcome"`
	BeforeAmount   string `json:"before_amount"`
	AfterAmount    string `json:"after_amount"`
	BeforeRollover bool   `json:"before_rollover"`
	AfterRollover  bool   `json:"after_rollover"`
}

// ChangeResult is the action's result. Spent (per envelope id, euros) is what the current period
// starting PeriodStart has spent, so the person sees a new limit against it; both stand beside the
// changes, outside the plan's digest, so a booking that arrives before the apply leaves the plan
// valid.
type ChangeResult struct {
	Changes     []EnvelopeChange  `json:"changes"`
	PeriodStart string            `json:"period_start"`
	Spent       map[string]string `json:"spent"`
}

// ChangeAction changes envelopes in the proposal owner's scope with the page's checks: an envelope
// the caller sees (own, or the household's), a limit the page would take.
type ChangeAction struct{ svc *Service }

var (
	_ actions.Action        = ChangeAction{}
	_ actions.DryRunner     = ChangeAction{}
	_ actions.MCPApplicable = ChangeAction{}
	_ actions.EmptyRefuser  = ChangeAction{}
	_ actions.Differ        = ChangeAction{}
	_ actions.DiffSpecer    = ChangeAction{}
	_ actions.RiskClasser   = ChangeAction{}
)

// Kind implements actions.Action.
func (ChangeAction) Kind() string { return ActionChange }

// DryRunSafe implements actions.DryRunner: database rows, events and jobs only.
func (ChangeAction) DryRunSafe() {}

// MCPApplicable implements actions.MCPApplicable.
func (ChangeAction) MCPApplicable() {}

// RefuseEmpty implements actions.EmptyRefuser: envelopes already as planned are refused, not a card.
func (ChangeAction) RefuseEmpty() {}

// BaseRisk implements actions.RiskClasser: C1 for the person's own envelope; the server raises it for
// a household envelope (budget_plan_change's option says the same).
func (ChangeAction) BaseRisk() actions.Risk { return actions.RiskC1 }

// DiffSpec implements actions.DiffSpecer: the rows are envelopes, whose table says who sees them.
func (ChangeAction) DiffSpec() actions.DiffSpec {
	return actions.DiffSpec{Entity: SubjectEnvelope, Table: "budget_envelopes"}
}

// ParamsSchema implements actions.Action.
func (ChangeAction) ParamsSchema() json.RawMessage {
	return json.RawMessage(fmt.Sprintf(`{"type":"object","required":["changes"],"additionalProperties":false,
		"properties":{"changes":{"type":"array","minItems":1,"maxItems":%d,"items":{"type":"object",
		"required":["envelope_id"],"additionalProperties":false,"properties":{
		"envelope_id":{"type":"string","format":"uuid"},
		"amount":{"type":"string","pattern":"^[0-9]{1,7}(\\.[0-9]{1,2})?$"},
		"rollover":{"type":"boolean"}}}}}}`, maxPlanChanges))
}

// amount is the item's new limit, checked as the page checks it (nil: kept).
func (it EnvelopeChangeItem) amount() (*decimal.Decimal, error) {
	if it.Amount == "" {
		return nil, nil
	}
	d, err := decimal.NewFromString(it.Amount)
	if err != nil || !validAmount(d, maxAmount) {
		return nil, fmt.Errorf("%w: amount (a positive limit up to 1000000 euros, in cents at most)", ErrInvalid)
	}
	return &d, nil
}

func (p ChangeParams) check() error {
	if len(p.Changes) == 0 || len(p.Changes) > maxPlanChanges {
		return fmt.Errorf("%w: 1..%d envelopes", ErrInvalid, maxPlanChanges)
	}
	seen := map[uuid.UUID]bool{}
	for _, it := range p.Changes {
		if it.EnvelopeID == uuid.Nil {
			return fmt.Errorf("%w: envelope", ErrInvalid)
		}
		if it.Amount == "" && it.Rollover == nil {
			return fmt.Errorf("%w: a change sets amount or rollover", ErrInvalid)
		}
		if _, err := it.amount(); err != nil {
			return err
		}
		if seen[it.EnvelopeID] {
			return fmt.Errorf("%w: one change per envelope", ErrInvalid)
		}
		seen[it.EnvelopeID] = true
	}
	return nil
}

// Execute implements actions.Action; idempotent (a second run finds each envelope as planned).
func (a ChangeAction) Execute(ctx context.Context, run actions.Run) (json.RawMessage, error) {
	var p ChangeParams
	if err := json.Unmarshal(run.Params, &p); err != nil {
		return nil, fmt.Errorf("%w: params", ErrInvalid)
	}
	if err := p.check(); err != nil {
		return nil, err
	}
	set, err := getSettings(ctx, run.Tx)
	if err != nil {
		return nil, err
	}
	period := set.Rule(a.svc.calendar(ctx, run.Scope)).PeriodAt(a.svc.today())
	spent, err := a.spentNow(ctx, run.Scope)
	if err != nil {
		return nil, err
	}
	res := ChangeResult{Changes: []EnvelopeChange{}, PeriodStart: period.Start.Format("2006-01-02"), Spent: map[string]string{}}
	locale, err := userLocale(ctx, run.Tx)
	if err != nil {
		return nil, err
	}
	origin := "action:" + run.ProposalID.String()
	for _, it := range p.Changes {
		e, err := getEnvelope(ctx, run.Tx, it.EnvelopeID)
		if err != nil {
			return nil, err
		}
		ch := EnvelopeChange{ID: e.ID, CategoryKey: e.CategoryKey, Category: a.svc.categoryName(e.CategoryKey, locale),
			Visibility: string(e.Visibility), Outcome: "unchanged",
			BeforeAmount: e.Amount.StringFixed(2), BeforeRollover: e.Rollover}
		res.Spent[e.ID.String()] = spent[e.ID].StringFixed(2)
		next := e
		if amt, _ := it.amount(); amt != nil {
			next.Amount = *amt
		}
		if it.Rollover != nil {
			next.Rollover = *it.Rollover
		}
		if !next.Amount.Equal(e.Amount) || next.Rollover != e.Rollover {
			if _, err := a.svc.writeEnvelope(ctx, run.Tx, run.Scope, next, origin); err != nil {
				return nil, err
			}
			ch.Outcome = "changed"
		}
		ch.AfterAmount, ch.AfterRollover = next.Amount.StringFixed(2), next.Rollover
		res.Changes = append(res.Changes, ch)
	}
	return json.Marshal(res)
}

// spentNow is what the current period has spent per envelope the caller sees (the preview's
// context; nothing when the bookings cannot be read).
func (a ChangeAction) spentNow(ctx context.Context, sc scope.Scope) (map[uuid.UUID]decimal.Decimal, error) {
	out := map[uuid.UUID]decimal.Decimal{}
	if a.svc.spending == nil {
		return out, nil
	}
	o, err := a.svc.Overview(ctx, sc, nil)
	if err != nil {
		return nil, err
	}
	for _, e := range o.Envelopes {
		out[e.ID] = e.Spent
	}
	return out, nil
}

// Revert implements actions.Action: an envelope still as the plan left it gets its limit and rollover
// from before back; one changed since, or gone, is left alone and reported.
func (a ChangeAction) Revert(ctx context.Context, run actions.Run, result json.RawMessage) error {
	var r ChangeResult
	if err := json.Unmarshal(result, &r); err != nil {
		return fmt.Errorf("%w: result", ErrInvalid)
	}
	origin := "action:" + run.ProposalID.String()
	for _, ch := range r.Changes {
		if ch.Outcome != "changed" {
			continue
		}
		ref := SubjectEnvelope + ":" + ch.ID.String()
		e, err := getEnvelope(ctx, run.Tx, ch.ID)
		if errors.Is(err, ErrNotFound) {
			run.Skip(ref, actions.SkipDeleted)
			continue
		} else if err != nil {
			return err
		}
		after, err1 := decimal.NewFromString(ch.AfterAmount)
		before, err2 := decimal.NewFromString(ch.BeforeAmount)
		if err1 != nil || err2 != nil {
			return fmt.Errorf("%w: result", ErrInvalid)
		}
		if !e.Amount.Equal(after) || e.Rollover != ch.AfterRollover {
			run.Skip(ref, actions.SkipChangedSince)
			continue
		}
		e.Amount, e.Rollover = before, ch.BeforeRollover
		if _, err := a.svc.writeEnvelope(ctx, run.Tx, run.Scope, e, origin); err != nil {
			return err
		}
	}
	return nil
}

// Diff implements actions.Differ: one row per changed field of each changed envelope, labelled with
// its category's name (the card's lead names it again in the reader's language).
func (ChangeAction) Diff(_, preview json.RawMessage) ([]actions.DiffRow, error) {
	var r ChangeResult
	if err := json.Unmarshal(preview, &r); err != nil {
		return nil, err
	}
	rows := []actions.DiffRow{}
	for _, ch := range r.Changes {
		if ch.Outcome != "changed" {
			continue
		}
		label := ch.Category
		if label == "" {
			label = ch.CategoryKey
		}
		base := actions.DiffRow{Entity: SubjectEnvelope, ID: ch.ID.String(), Label: label, Name: label,
			Shared: ch.Visibility == string(scope.Household)}
		for _, f := range [][3]string{{"amount", ch.BeforeAmount, ch.AfterAmount},
			{"rollover", strconv.FormatBool(ch.BeforeRollover), strconv.FormatBool(ch.AfterRollover)}} {
			if f[1] == f[2] {
				continue
			}
			row := base
			row.Field, row.Before, row.After = f[0], f[1], f[2]
			rows = append(rows, row)
		}
	}
	return rows, nil
}

// envelopeID reads an envelope's ref (budget_envelope:<id>) or bare id.
func envelopeID(s string) (uuid.UUID, error) {
	id, err := uuid.Parse(trimRef(s, SubjectEnvelope))
	if err != nil {
		return uuid.Nil, fmt.Errorf("%w: envelope: a ref from budget_status (budget_envelope:<id>)", ErrInvalid)
	}
	return id, nil
}

// checkEnvelopes says whether every envelope of p is one the caller sees (RLS).
func (s *Service) checkEnvelopes(ctx context.Context, sc scope.Scope, p ChangeParams) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		for _, it := range p.Changes {
			if _, err := getEnvelope(ctx, tx, it.EnvelopeID); err != nil {
				return err
			}
		}
		return nil
	})
}
