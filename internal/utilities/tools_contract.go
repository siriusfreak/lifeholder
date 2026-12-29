package utilities

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// utilities_plan_contract: supply contracts as a plan the person applies — a new contract on a
// meter the caller sees, or corrections of an existing one (supplier, supply type and period,
// numbers, prices, Abschlag, terms, bonus, final bill). Each runs the page's own write (createTx,
// updateTx with Input.normalize, the overlap check and the contract's events and runs) in the
// plan's transaction. A new contract's id comes from the plan's id, so the dry run and the apply
// agree. The change keeps the contract's fields before and after (numbers cut to their last four
// characters, as energy_status shows them); the undo beside it keeps them whole with the price
// steps from before, and the revert sets them back while the contract is still as the plan left it
// (a new one is deleted).

// ActionContract is the kind of the contract action.
const ActionContract = "utilities.contract"

// ToolPlanContract plans it.
const ToolPlanContract = "utilities_plan_contract"

const maxPlanContracts = 10

// Contract operations (the change's op).
const (
	ContractOpCreate = "create"
	ContractOpEdit   = "edit"
)

// Contract fields a plan sets, in the order the diff shows them. Dates are YYYY-MM-DD, amounts
// decimal strings, flags "true"/"false"; "" clears. "meter" is a meter id; "shared" only for a new
// contract.
var contractFields = []string{"meter", "provider", "supply_type", "supply_from", "supply_to", "confirmed_on", "withdrawn_on",
	"contract_number", "customer_number", "unit_price_ct", "base_price_year", "abschlag", "period_start", "min_term_until",
	"price_guarantee_until", "notice_value", "notice_unit", "notice_month_end", "notice_anytime", "bonus_amount", "bonus_kind",
	"bonus_condition_months", "bonus_due_on", "bonus_paid_on", "final_bill_on", "final_balance", "shared"}

// ContractItem is one contract of the plan: ContractID nil makes a new one on MeterID.
type ContractItem struct {
	ContractID *uuid.UUID        `json:"contract_id,omitempty"`
	MeterID    *uuid.UUID        `json:"meter_id,omitempty"`
	Set        map[string]string `json:"set,omitempty"`
}

// ContractParams are the action's parameters.
type ContractParams struct {
	Contracts []ContractItem `json:"contracts"`
}

// ContractChange is what happened to one contract: the fields that differ before and after, as
// the person reads them (numbers cut to their last four characters, the meter by its kind and
// number). A new contract has no before.
type ContractChange struct {
	ID         uuid.UUID         `json:"id"`
	Op         string            `json:"op"`
	Kind       string            `json:"kind"`
	Visibility string            `json:"visibility"`
	Outcome    string            `json:"outcome"`
	Before     map[string]string `json:"before"`
	After      map[string]string `json:"after"`
}

// priceRow is a price step as the revert restores it.
type priceRow struct {
	ID        uuid.UUID        `json:"id"`
	ValidFrom string           `json:"valid_from"`
	UnitCt    *decimal.Decimal `json:"unit_price_ct,omitempty"`
	BaseMonth *decimal.Decimal `json:"base_price_month,omitempty"`
}

// contractUndo is what a changed contract's revert needs: its whole fields before and after, and its
// price steps before (a form price adds or rewrites one).
type contractUndo struct {
	ID     uuid.UUID         `json:"id"`
	Before map[string]string `json:"before,omitempty"`
	After  map[string]string `json:"after"`
	Prices []priceRow        `json:"prices,omitempty"`
}

// ContractResult is the action's result.
type ContractResult struct {
	Changes []ContractChange `json:"changes"`
	Undo    []contractUndo   `json:"undo,omitempty"`
}

// ContractAction creates and edits supply contracts in the proposal owner's scope with the page's
// checks: a meter or contract the caller sees (own, or shared), no overlapping supply on a meter.
type ContractAction struct{ svc *Service }

var (
	_ actions.Action        = ContractAction{}
	_ actions.DryRunner     = ContractAction{}
	_ actions.MCPApplicable = ContractAction{}
	_ actions.EmptyRefuser  = ContractAction{}
	_ actions.Differ        = ContractAction{}
	_ actions.DiffSpecer    = ContractAction{}
	_ actions.RiskClasser   = ContractAction{}
)

// Kind implements actions.Action.
func (ContractAction) Kind() string { return ActionContract }

// DryRunSafe implements actions.DryRunner: database rows, events and jobs only.
func (ContractAction) DryRunSafe() {}

// MCPApplicable implements actions.MCPApplicable.
func (ContractAction) MCPApplicable() {}

// RefuseEmpty implements actions.EmptyRefuser.
func (ContractAction) RefuseEmpty() {}

// BaseRisk implements actions.RiskClasser: C1 for the person's own contract; the server raises it
// for a shared one (and for a new one, whose visibility it cannot read before it exists).
func (ContractAction) BaseRisk() actions.Risk { return actions.RiskC1 }

// DiffSpec implements actions.DiffSpecer.
func (ContractAction) DiffSpec() actions.DiffSpec {
	return actions.DiffSpec{Entity: SubjectContract, Table: "utility_contracts"}
}

// ParamsSchema implements actions.Action.
func (ContractAction) ParamsSchema() json.RawMessage {
	keys := make([]string, len(contractFields))
	for i, f := range contractFields {
		keys[i] = strconv.Quote(f)
	}
	return json.RawMessage(fmt.Sprintf(`{"type":"object","required":["contracts"],"additionalProperties":false,
		"properties":{"contracts":{"type":"array","minItems":1,"maxItems":%d,"items":{"type":"object",
		"additionalProperties":false,"properties":{
		"contract_id":{"type":"string","format":"uuid"},"meter_id":{"type":"string","format":"uuid"},
		"set":{"type":"object","propertyNames":{"enum":[%s]},"additionalProperties":{"type":"string","maxLength":120}}}}}}}`,
		maxPlanContracts, strings.Join(keys, ",")))
}

func optDay(s string) (*time.Time, error) {
	if s == "" {
		return nil, nil
	}
	d, err := time.Parse(time.DateOnly, s)
	if err != nil {
		return nil, err
	}
	return &d, nil
}

func optDec(s string) (*decimal.Decimal, error) {
	if s == "" {
		return nil, nil
	}
	d, err := decimal.NewFromString(s)
	if err != nil {
		return nil, err
	}
	return &d, nil
}

func optInt(s string) (*int, error) {
	if s == "" {
		return nil, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return nil, err
	}
	return &n, nil
}

func flag(b bool) string { return strconv.FormatBool(b) }

func intStr(n *int) string {
	if n == nil {
		return ""
	}
	return strconv.Itoa(*n)
}

// setField sets one field of in from its plan value. "meter" and "shared" are the caller's.
func setField(in *Input, key, v string) error {
	var err error
	switch key {
	case "provider":
		in.Provider = v
	case "supply_type":
		in.SupplyType = v
	case "supply_from":
		in.SupplyFrom, err = optDay(v)
	case "supply_to":
		in.SupplyTo, err = optDay(v)
	case "confirmed_on":
		in.ConfirmedOn, err = optDay(v)
	case "withdrawn_on":
		in.WithdrawnOn, err = optDay(v)
	case "contract_number":
		in.ContractNumber = v
	case "customer_number":
		in.CustomerNumber = v
	case "unit_price_ct":
		in.UnitPriceCt, err = optDec(v)
	case "base_price_year":
		in.BasePriceYear, err = optDec(v)
	case "abschlag":
		in.Abschlag, err = optDec(v)
	case "period_start":
		in.PeriodStart, err = optDay(v)
	case "min_term_until":
		in.MinTermUntil, err = optDay(v)
	case "price_guarantee_until":
		in.GuaranteeUntil, err = optDay(v)
	case "notice_value":
		in.Notice.Value, err = optInt(v)
	case "notice_unit":
		in.Notice.Unit = v
	case "notice_month_end":
		in.Notice.MonthEnd, err = strconv.ParseBool(v)
	case "notice_anytime":
		in.Notice.Anytime, err = strconv.ParseBool(v)
	case "bonus_amount":
		in.Bonus.Amount, err = optDec(v)
	case "bonus_kind":
		in.Bonus.Kind = v
	case "bonus_condition_months":
		in.Bonus.ConditionMonths, err = optInt(v)
	case "bonus_due_on":
		in.Bonus.DueOn, err = optDay(v)
	case "bonus_paid_on":
		in.Bonus.PaidOn, err = optDay(v)
	case "final_bill_on":
		in.FinalBill.On, err = optDay(v)
	case "final_balance":
		in.FinalBill.Balance, err = optDec(v)
	case "meter", "shared":
	default:
		return fmt.Errorf("%w: unknown field %s", ErrInvalid, key)
	}
	if err != nil {
		return fmt.Errorf("%w: %s", ErrInvalid, key)
	}
	return nil
}

// contractFieldsOf is a contract's fields as a plan names them, whole.
func contractFieldsOf(c Contract) map[string]string {
	return map[string]string{"meter": c.MeterID.String(), "provider": c.Provider, "supply_type": c.SupplyType,
		"supply_from": dstr(c.SupplyFrom), "supply_to": dstr(c.SupplyTo), "confirmed_on": dstr(c.ConfirmedOn),
		"withdrawn_on": dstr(c.WithdrawnOn), "contract_number": c.ContractNumber, "customer_number": c.CustomerNumber,
		"unit_price_ct": decstr(c.UnitPriceCt), "base_price_year": decstr(c.BasePriceYear), "abschlag": decstr(c.Abschlag),
		"period_start": dstr(c.PeriodStart), "min_term_until": dstr(c.MinTermUntil), "price_guarantee_until": dstr(c.GuaranteeUntil),
		"notice_value": intStr(c.Notice.Value), "notice_unit": c.Notice.Unit, "notice_month_end": flag(c.Notice.MonthEnd),
		"notice_anytime": flag(c.Notice.Anytime), "bonus_amount": decstr(c.Bonus.Amount), "bonus_kind": c.Bonus.Kind,
		"bonus_condition_months": intStr(c.Bonus.ConditionMonths), "bonus_due_on": dstr(c.Bonus.DueOn),
		"bonus_paid_on": dstr(c.Bonus.PaidOn), "final_bill_on": dstr(c.FinalBill.On), "final_balance": decstr(c.FinalBill.Balance),
		"shared": flag(c.Visibility == scope.Household)}
}

// inputOf is the form as the contract fills it: an edit changes only what the plan sets.
func inputOf(c Contract) Input {
	shared := c.Visibility == scope.Household
	return Input{Kind: c.Kind, Provider: c.Provider, Payee: c.Payee, CustomerNumber: c.CustomerNumber, MeterID: &c.MeterID,
		MeterNumber: c.MeterNumber, Unit: c.Unit, Conversion: c.Conversion, UnitPriceCt: c.UnitPriceCt, BasePriceYear: c.BasePriceYear,
		Abschlag: c.Abschlag, PeriodStart: c.PeriodStart, GuaranteeUntil: c.GuaranteeUntil, SubscriptionID: c.SubscriptionID,
		Reminders: c.Reminders, Notes: c.Notes, Shared: &shared, SupplyType: c.SupplyType, SupplyFrom: c.SupplyFrom,
		SupplyTo: c.SupplyTo, ConfirmedOn: c.ConfirmedOn, WithdrawnOn: c.WithdrawnOn, ContractNumber: c.ContractNumber,
		MinTermUntil: c.MinTermUntil, Notice: c.Notice, GuaranteeScope: c.GuaranteeScope, Bonus: c.Bonus, FinalBill: c.FinalBill,
		Origin: c.Origin, SourceLetterID: c.SourceLetterID}
}

// onMeter points in at meter m (its number, unit and factor stay the meter's).
func (in *Input) onMeter(m Meter) {
	in.MeterID, in.MeterNumber, in.Unit, in.Conversion = &m.ID, m.MeterNumber, m.Unit, m.Conversion
}

// meterLabel names a meter as the diff shows it: «Strom …3456».
func meterLabel(m Meter) string {
	name := kindTitle[m.Kind]
	if name == "" {
		name = m.Kind
	}
	if n := last4(m.MeterNumber); n != "" {
		name += " …" + n
	}
	return name
}

// shown is a field's value as the change shows it.
func shown(ctx context.Context, tx pgx.Tx, key, v string) (string, error) {
	switch {
	case v == "":
		return "", nil
	case key == "contract_number" || key == "customer_number":
		return "…" + last4(v), nil
	case key == "meter":
		id, err := uuid.Parse(v)
		if err != nil {
			return v, nil
		}
		m, err := getMeter(ctx, tx, id, false)
		if errors.Is(err, ErrNotFound) {
			return SubjectMeter + ":" + v, nil
		}
		if err != nil {
			return "", err
		}
		return meterLabel(m), nil
	}
	return v, nil
}

// changeOf is the change between two whole field sets: the fields that differ, as shown.
func changeOf(ctx context.Context, tx pgx.Tx, before, after map[string]string) (map[string]string, map[string]string, error) {
	b, a := map[string]string{}, map[string]string{}
	for _, k := range contractFields {
		// A new contract's flags that are off say nothing.
		if before[k] == after[k] || (len(before) == 0 && after[k] == "false") {
			continue
		}
		var err error
		if b[k], err = shown(ctx, tx, k, before[k]); err != nil {
			return nil, nil, err
		}
		if a[k], err = shown(ctx, tx, k, after[k]); err != nil {
			return nil, nil, err
		}
	}
	return b, a, nil
}

func (p ContractParams) check() error {
	if len(p.Contracts) == 0 || len(p.Contracts) > maxPlanContracts {
		return fmt.Errorf("%w: 1..%d contracts", ErrInvalid, maxPlanContracts)
	}
	seen := map[uuid.UUID]bool{}
	for _, it := range p.Contracts {
		for k, v := range it.Set {
			if !slices.Contains(contractFields, k) || setField(&Input{}, k, v) != nil {
				return fmt.Errorf("%w: %s", ErrInvalid, k)
			}
		}
		if it.ContractID == nil {
			if it.MeterID == nil || strings.TrimSpace(it.Set["provider"]) == "" {
				return fmt.Errorf("%w: a new contract needs a meter and a provider", ErrInvalid)
			}
			continue
		}
		if _, ok := it.Set["shared"]; ok {
			return fmt.Errorf("%w: shared is set for a new contract only; who sees a contract changes in the app", ErrInvalid)
		}
		if seen[*it.ContractID] {
			return fmt.Errorf("%w: one change per contract", ErrInvalid)
		}
		seen[*it.ContractID] = true
		if len(it.Set) == 0 && it.MeterID == nil {
			return fmt.Errorf("%w: nothing to change", ErrInvalid)
		}
	}
	return nil
}

// newContractID is the id the plan's i-th new contract gets: the same in the dry run and the apply.
func newContractID(proposal uuid.UUID, i int) uuid.UUID {
	return uuid.NewSHA1(proposal, []byte(SubjectContract+":"+strconv.Itoa(i)))
}

func readPrices(ctx context.Context, tx pgx.Tx, contract uuid.UUID) ([]priceRow, error) {
	rows, err := tx.Query(ctx, `SELECT id, valid_from, unit_price_ct, base_price_month FROM utility_prices WHERE contract_id = $1
		ORDER BY valid_from, id`, contract)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (priceRow, error) {
		var p priceRow
		var from time.Time
		err := r.Scan(&p.ID, &from, &p.UnitCt, &p.BaseMonth)
		p.ValidFrom = from.Format(time.DateOnly)
		return p, err
	})
}

// Execute implements actions.Action.
func (a ContractAction) Execute(ctx context.Context, run actions.Run) (json.RawMessage, error) {
	var p ContractParams
	if err := json.Unmarshal(run.Params, &p); err != nil {
		return nil, fmt.Errorf("%w: params", ErrInvalid)
	}
	if err := p.check(); err != nil {
		return nil, err
	}
	res := ContractResult{Changes: []ContractChange{}}
	for i, it := range p.Contracts {
		var ch ContractChange
		var u contractUndo
		var err error
		if it.ContractID == nil {
			ch, u, err = a.create(ctx, run, it, newContractID(run.ProposalID, i))
		} else {
			ch, u, err = a.edit(ctx, run, it)
		}
		if err != nil {
			return nil, err
		}
		res.Changes = append(res.Changes, ch)
		if ch.Outcome == "changed" {
			res.Undo = append(res.Undo, u)
		}
	}
	return json.Marshal(res)
}

func (a ContractAction) create(ctx context.Context, run actions.Run, it ContractItem, id uuid.UUID) (ContractChange, contractUndo, error) {
	tx, sc := run.Tx, run.Scope
	if c, err := getContract(ctx, tx, id, false); err == nil {
		// A retried run finds the contract it made.
		after := contractFieldsOf(c)
		b, af, err := changeOf(ctx, tx, map[string]string{}, after)
		return ContractChange{ID: id, Op: ContractOpCreate, Kind: c.Kind, Visibility: string(c.Visibility), Outcome: "changed",
			Before: b, After: af}, contractUndo{ID: id, After: after}, err
	} else if !errors.Is(err, ErrNotFound) {
		return ContractChange{}, contractUndo{}, err
	}
	m, err := getMeter(ctx, tx, *it.MeterID, false)
	if err != nil {
		return ContractChange{}, contractUndo{}, err
	}
	in := Input{Kind: m.Kind, Reminders: true}
	in.onMeter(m)
	for k, v := range it.Set {
		if err := setField(&in, k, v); err != nil {
			return ContractChange{}, contractUndo{}, err
		}
	}
	vis := scope.Household
	if v, ok := it.Set["shared"]; ok && v == "false" {
		vis = scope.Private
	}
	if err := in.normalize(a.svc.legal(ctx, run.Scope)); err != nil {
		return ContractChange{}, contractUndo{}, err
	}
	c, err := a.svc.createTxID(ctx, tx, sc, in, vis, &id)
	if err != nil {
		return ContractChange{}, contractUndo{}, err
	}
	if err := a.svc.afterChange(ctx, tx, sc, c); err != nil {
		return ContractChange{}, contractUndo{}, err
	}
	after := contractFieldsOf(c)
	b, af, err := changeOf(ctx, tx, map[string]string{}, after)
	return ContractChange{ID: c.ID, Op: ContractOpCreate, Kind: c.Kind, Visibility: string(c.Visibility), Outcome: "changed",
		Before: b, After: af}, contractUndo{ID: c.ID, After: after}, err
}

func (a ContractAction) edit(ctx context.Context, run actions.Run, it ContractItem) (ContractChange, contractUndo, error) {
	tx, sc := run.Tx, run.Scope
	c, err := getContract(ctx, tx, *it.ContractID, true)
	if err != nil {
		return ContractChange{}, contractUndo{}, err
	}
	before := contractFieldsOf(c)
	prices, err := readPrices(ctx, tx, c.ID)
	if err != nil {
		return ContractChange{}, contractUndo{}, err
	}
	in := inputOf(c)
	in.Shared = nil
	if it.MeterID != nil && *it.MeterID != c.MeterID {
		m, err := getMeter(ctx, tx, *it.MeterID, false)
		if err != nil {
			return ContractChange{}, contractUndo{}, err
		}
		if m.Kind != c.Kind {
			return ContractChange{}, contractUndo{}, fmt.Errorf("%w: the meter is of another kind", ErrInvalid)
		}
		in.onMeter(m)
	}
	for k, v := range it.Set {
		if err := setField(&in, k, v); err != nil {
			return ContractChange{}, contractUndo{}, err
		}
	}
	if err := in.normalize(a.svc.legal(ctx, run.Scope)); err != nil {
		return ContractChange{}, contractUndo{}, err
	}
	ch := ContractChange{ID: c.ID, Op: ContractOpEdit, Kind: c.Kind, Visibility: string(c.Visibility), Outcome: "unchanged",
		Before: map[string]string{}, After: map[string]string{}}
	out, err := a.svc.updateTx(ctx, tx, sc, c.ID, in)
	if err != nil {
		return ContractChange{}, contractUndo{}, err
	}
	after := contractFieldsOf(out)
	if maps.Equal(before, after) {
		return ch, contractUndo{}, nil
	}
	if ch.Before, ch.After, err = changeOf(ctx, tx, before, after); err != nil {
		return ContractChange{}, contractUndo{}, err
	}
	ch.Outcome = "changed"
	return ch, contractUndo{ID: c.ID, Before: before, After: after, Prices: prices}, nil
}

// Revert implements actions.Action: a contract still as the plan left it gets its fields and price
// steps from before back (a new one is deleted, as the page's delete does); one changed since, or
// gone, is left alone and reported.
func (a ContractAction) Revert(ctx context.Context, run actions.Run, result json.RawMessage) error {
	var r ContractResult
	if err := json.Unmarshal(result, &r); err != nil {
		return fmt.Errorf("%w: result", ErrInvalid)
	}
	undo := map[uuid.UUID]contractUndo{}
	for _, u := range r.Undo {
		undo[u.ID] = u
	}
	var closeKeys []string
	for _, ch := range r.Changes {
		if ch.Outcome != "changed" {
			continue
		}
		ref := SubjectContract + ":" + ch.ID.String()
		u, ok := undo[ch.ID]
		if !ok {
			run.Skip(ref, actions.SkipChangedSince)
			continue
		}
		c, err := getContract(ctx, run.Tx, ch.ID, true)
		if errors.Is(err, ErrNotFound) {
			run.Skip(ref, actions.SkipDeleted)
			continue
		} else if err != nil {
			return err
		}
		if !maps.Equal(contractFieldsOf(c), u.After) {
			run.Skip(ref, actions.SkipChangedSince)
			continue
		}
		if ch.Op == ContractOpCreate {
			keys, done, err := a.revertCreate(ctx, run, c)
			if err != nil {
				return err
			}
			if !done {
				run.Skip(ref, actions.SkipChangedSince)
			}
			closeKeys = append(closeKeys, keys...)
			continue
		}
		if err := a.revertEdit(ctx, run, c, u); err != nil {
			return err
		}
	}
	for _, k := range closeKeys {
		a.svc.closeTask(ctx, run.Scope, k)
	}
	return nil
}

// revertCreate deletes a contract the plan made (its owner only, as the page's delete); a switch
// left without any contract goes with it.
func (a ContractAction) revertCreate(ctx context.Context, run actions.Run, c Contract) ([]string, bool, error) {
	tag, err := run.Tx.Exec(ctx, `DELETE FROM utility_contracts WHERE id = $1 AND owner_id = lh_user_id()`, c.ID)
	if err != nil || tag.RowsAffected() == 0 {
		return nil, false, err
	}
	if _, err := run.Tx.Exec(ctx, `DELETE FROM utility_switches WHERE owner_id = lh_user_id() AND from_contract_id IS NULL
		AND via_contract_id IS NULL AND to_contract_id IS NULL`); err != nil {
		return nil, false, err
	}
	if err := queueRun(ctx, a.svc.jobs, run.Tx, run.Scope, nil); err != nil {
		return nil, false, err
	}
	return append([]string{c.GuaranteeTaskKey, c.GapTaskKey}, c.SwitchTaskKeys...), true,
		a.svc.publish(ctx, run.Tx, run.Scope, c.ID, c.Visibility)
}

// revertEdit writes the fields from before through the page's update and puts the price steps back
// as they were.
func (a ContractAction) revertEdit(ctx context.Context, run actions.Run, c Contract, u contractUndo) error {
	in := inputOf(c)
	in.Shared = nil
	if id, err := uuid.Parse(u.Before["meter"]); err == nil && id != c.MeterID {
		m, err := getMeter(ctx, run.Tx, id, false)
		if err != nil {
			return err
		}
		in.onMeter(m)
	}
	for _, k := range contractFields {
		if v, ok := u.Before[k]; ok {
			if err := setField(&in, k, v); err != nil {
				return err
			}
		}
	}
	if err := in.normalize(a.svc.legal(ctx, run.Scope)); err != nil {
		return err
	}
	if _, err := a.svc.updateTx(ctx, run.Tx, run.Scope, c.ID, in); err != nil {
		return err
	}
	keep := make([]uuid.UUID, 0, len(u.Prices))
	for _, p := range u.Prices {
		keep = append(keep, p.ID)
		if _, err := run.Tx.Exec(ctx, `UPDATE utility_prices SET valid_from = $3, unit_price_ct = $4, base_price_month = $5
			WHERE id = $1 AND contract_id = $2`, p.ID, c.ID, p.ValidFrom, p.UnitCt, p.BaseMonth); err != nil {
			return err
		}
	}
	_, err := run.Tx.Exec(ctx, `DELETE FROM utility_prices WHERE contract_id = $1 AND NOT (id = ANY ($2))`, c.ID, keep)
	return err
}

// Diff implements actions.Differ: one row per changed field of each contract, labelled with the
// contract's kind and supplier (a new contract's rows are shared when the household will see it;
// the server reads an existing one's visibility itself).
func (ContractAction) Diff(_, preview json.RawMessage) ([]actions.DiffRow, error) {
	var r ContractResult
	if err := json.Unmarshal(preview, &r); err != nil {
		return nil, err
	}
	rows := []actions.DiffRow{}
	for _, ch := range r.Changes {
		if ch.Outcome != "changed" {
			continue
		}
		base := actions.DiffRow{Entity: SubjectContract, ID: ch.ID.String(), Reason: ch.Op,
			Shared: ch.Op == ContractOpCreate && ch.Visibility == string(scope.Household)}
		if ch.Op == ContractOpCreate {
			// No resolver finds a contract before it exists: the label is the resolver's own.
			base.Label = kindTitle[ch.Kind] + " · " + ch.After["provider"]
		}
		for _, f := range contractFields {
			b, okB := ch.Before[f]
			af, okA := ch.After[f]
			if (!okB && !okA) || b == af {
				continue
			}
			row := base
			row.Field, row.Before, row.After = f, b, af
			// A supplier's name is text someone typed or a letter carried.
			row.FreeText = f == "provider"
			rows = append(rows, row)
		}
	}
	return rows, nil
}
