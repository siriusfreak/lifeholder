package utilities

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// contractColumns read a contract with its meter's number, unit and factor (the contract's own columns are
// the mirrors of one release, §9.71).
const contractColumns = `c.id, c.owner_id, c.visibility, c.kind, c.provider, c.payee, c.customer_number, c.meter_id,
	COALESCE(m.meter_number, c.meter_number), COALESCE(m.unit, c.unit), COALESCE(m.conversion, c.conversion),
	c.unit_price_ct, c.base_price_year, c.abschlag, c.period_start, c.price_guarantee_until, c.subscription_id, c.reminders,
	c.notes, c.guarantee_task_key, c.gap_task_key, c.checked_at, c.created_at,
	c.supply_type, c.supply_from, c.supply_to, c.confirmed_on, c.withdrawn_on, c.contract_number, c.min_term_until,
	c.notice_value, COALESCE(c.notice_unit, ''), c.notice_month_end, c.notice_anytime, COALESCE(c.price_guarantee_scope, ''),
	c.bonus_amount, COALESCE(c.bonus_kind, ''), c.bonus_condition_months, c.bonus_due_on, c.bonus_paid_on,
	c.final_bill_document_id, c.final_bill_on, c.final_balance, c.origin, c.source_letter_id, c.switch_task_keys, c.late_debits`

const contractFrom = ` FROM utility_contracts c LEFT JOIN utility_meters m ON m.id = c.meter_id`

func scanContract(row pgx.Row) (Contract, error) {
	var c Contract
	var vis string
	var late []byte
	err := row.Scan(&c.ID, &c.OwnerID, &vis, &c.Kind, &c.Provider, &c.Payee, &c.CustomerNumber, &c.MeterID, &c.MeterNumber,
		&c.Unit, &c.Conversion, &c.UnitPriceCt, &c.BasePriceYear, &c.Abschlag, &c.PeriodStart, &c.GuaranteeUntil,
		&c.SubscriptionID, &c.Reminders, &c.Notes, &c.GuaranteeTaskKey, &c.GapTaskKey, &c.CheckedAt, &c.CreatedAt,
		&c.SupplyType, &c.SupplyFrom, &c.SupplyTo, &c.ConfirmedOn, &c.WithdrawnOn, &c.ContractNumber, &c.MinTermUntil,
		&c.Notice.Value, &c.Notice.Unit, &c.Notice.MonthEnd, &c.Notice.Anytime, &c.GuaranteeScope,
		&c.Bonus.Amount, &c.Bonus.Kind, &c.Bonus.ConditionMonths, &c.Bonus.DueOn, &c.Bonus.PaidOn,
		&c.FinalBill.DocumentID, &c.FinalBill.On, &c.FinalBill.Balance, &c.Origin, &c.SourceLetterID, &c.SwitchTaskKeys, &late)
	if errors.Is(err, pgx.ErrNoRows) {
		return c, ErrNotFound
	}
	if err == nil && len(late) > 0 {
		_ = json.Unmarshal(late, &c.LateDebits)
	}
	c.Visibility = scope.Visibility(vis)
	return c, err
}

func listContracts(ctx context.Context, tx pgx.Tx) ([]Contract, error) {
	rows, err := tx.Query(ctx, `SELECT `+contractColumns+contractFrom+`
		ORDER BY c.kind, c.meter_id, COALESCE(c.supply_from, c.created_at::date), c.created_at, c.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Contract
	for rows.Next() {
		c, err := scanContract(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func getContract(ctx context.Context, tx pgx.Tx, id uuid.UUID, lock bool) (Contract, error) {
	q := `SELECT ` + contractColumns + contractFrom + ` WHERE c.id = $1`
	if lock {
		q += ` FOR UPDATE OF c`
	}
	return scanContract(tx.QueryRow(ctx, q, id))
}

const meterColumns = `id, owner_id, visibility, kind, meter_number, meter_norm, COALESCE(malo_id, ''), unit, conversion, label, created_at`

func scanMeter(row pgx.Row) (Meter, error) {
	var m Meter
	var vis string
	err := row.Scan(&m.ID, &m.OwnerID, &vis, &m.Kind, &m.MeterNumber, &m.MeterNorm, &m.MaLo, &m.Unit, &m.Conversion, &m.Label,
		&m.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return m, ErrNotFound
	}
	m.Visibility = scope.Visibility(vis)
	return m, err
}

func listMeters(ctx context.Context, tx pgx.Tx) ([]Meter, error) {
	rows, err := tx.Query(ctx, `SELECT `+meterColumns+` FROM utility_meters ORDER BY kind, created_at, id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Meter, error) { return scanMeter(r) })
}

func getMeter(ctx context.Context, tx pgx.Tx, id uuid.UUID, lock bool) (Meter, error) {
	q := `SELECT ` + meterColumns + ` FROM utility_meters WHERE id = $1`
	if lock {
		q += ` FOR UPDATE`
	}
	return scanMeter(tx.QueryRow(ctx, q, id))
}

// listReadings returns the readings the caller sees per meter, oldest first.
func listReadings(ctx context.Context, tx pgx.Tx) (map[uuid.UUID][]Reading, error) {
	rows, err := tx.Query(ctx, `SELECT id, meter_id, contract_id, entered_by, read_on, value, source, kind, document_id
		FROM utility_readings ORDER BY meter_id, read_on`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uuid.UUID][]Reading{}
	for rows.Next() {
		var r Reading
		if err := rows.Scan(&r.ID, &r.MeterID, &r.ContractID, &r.EnteredBy, &r.ReadOn, &r.Value, &r.Source, &r.Kind,
			&r.DocumentID); err != nil {
			return nil, err
		}
		out[r.MeterID] = append(out[r.MeterID], r)
	}
	return out, rows.Err()
}

func listPayments(ctx context.Context, tx pgx.Tx, me uuid.UUID) (map[uuid.UUID][]MonthPaid, error) {
	rows, err := tx.Query(ctx, `SELECT contract_id, payer_id, month, amount, count FROM utility_payments ORDER BY contract_id, month`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uuid.UUID][]MonthPaid{}
	for rows.Next() {
		var id, payer uuid.UUID
		var m MonthPaid
		if err := rows.Scan(&id, &payer, &m.Month, &m.Amount, &m.Count); err != nil {
			return nil, err
		}
		m.Mine = payer == me
		out[id] = append(out[id], m)
	}
	return out, rows.Err()
}

const priceColumns = `id, contract_id, valid_from, unit_price_ct, base_price_month, gross, cause, document_id, notified_on, special_until`

func scanPrice(row pgx.Row) (Price, error) {
	var p Price
	err := row.Scan(&p.ID, &p.ContractID, &p.ValidFrom, &p.UnitPriceCt, &p.BasePriceMonth, &p.Gross, &p.Cause, &p.DocumentID,
		&p.NotifiedOn, &p.SpecialUntil)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, ErrNotFound
	}
	return p, err
}

// listPrices returns the price steps the caller sees per contract, oldest first.
func listPrices(ctx context.Context, tx pgx.Tx) (map[uuid.UUID][]Price, error) {
	rows, err := tx.Query(ctx, `SELECT `+priceColumns+` FROM utility_prices ORDER BY contract_id, valid_from`)
	if err != nil {
		return nil, err
	}
	ps, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Price, error) { return scanPrice(r) })
	if err != nil {
		return nil, err
	}
	out := map[uuid.UUID][]Price{}
	for _, p := range ps {
		out[p.ContractID] = append(out[p.ContractID], p)
	}
	return out, nil
}

const switchColumns = `id, owner_id, visibility, meter_id, from_contract_id, via_contract_id, to_contract_id, requested_on, channel,
	expected_start, origin, suggested, suggested_by, task_keys, closed_at, created_at`

func scanSwitch(row pgx.Row) (Switch, error) {
	var s Switch
	var vis string
	err := row.Scan(&s.ID, &s.OwnerID, &vis, &s.MeterID, &s.FromID, &s.ViaID, &s.ToID, &s.RequestedOn, &s.Channel,
		&s.ExpectedStart, &s.Origin, &s.Suggested, &s.SuggestedBy, &s.TaskKeys, &s.ClosedAt, &s.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return s, ErrNotFound
	}
	s.Visibility = scope.Visibility(vis)
	return s, err
}

func listSwitches(ctx context.Context, tx pgx.Tx) ([]Switch, error) {
	rows, err := tx.Query(ctx, `SELECT `+switchColumns+` FROM utility_switches ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Switch, error) { return scanSwitch(r) })
}

func getSwitch(ctx context.Context, tx pgx.Tx, id uuid.UUID, lock bool) (Switch, error) {
	q := `SELECT ` + switchColumns + ` FROM utility_switches WHERE id = $1`
	if lock {
		q += ` FOR UPDATE`
	}
	return scanSwitch(tx.QueryRow(ctx, q, id))
}

// listMarks returns the step marks the caller sees per switch.
func listMarks(ctx context.Context, tx pgx.Tx) (map[uuid.UUID]map[string]StepMark, error) {
	rows, err := tx.Query(ctx, `SELECT switch_id, step, done_on, dismissed, note, document_id, entered_by FROM utility_switch_steps`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uuid.UUID]map[string]StepMark{}
	for rows.Next() {
		var m StepMark
		if err := rows.Scan(&m.SwitchID, &m.Step, &m.DoneOn, &m.Dismissed, &m.Note, &m.DocumentID, &m.EnteredBy); err != nil {
			return nil, err
		}
		if out[m.SwitchID] == nil {
			out[m.SwitchID] = map[string]StepMark{}
		}
		out[m.SwitchID][m.Step] = m
	}
	return out, rows.Err()
}

// userLocale is the caller's UI locale as stored (users.locale, ADR 0009 §3); the texts pick it
// with the fallback chain, so a locale without a text of its own reads English.
func userLocale(ctx context.Context, tx pgx.Tx) (string, error) {
	var l string
	err := tx.QueryRow(ctx, `SELECT locale FROM users WHERE id = lh_user_id()`).Scan(&l)
	if l == "" {
		l = "en"
	}
	return l, err
}

// world is everything the caller sees, read in one transaction.
type world struct {
	locale    string
	contracts []Contract
	meters    []Meter
	readings  map[uuid.UUID][]Reading // per meter
	payments  map[uuid.UUID][]MonthPaid
	prices    map[uuid.UUID][]Price
	switches  []Switch
	marks     map[uuid.UUID]map[string]StepMark
	letters   []Letter
	// law is the household's energy-supply law, which the reader sets (readWorld reads rows only).
	law legal
}

func readWorld(ctx context.Context, tx pgx.Tx, me uuid.UUID) (world, error) {
	var w world
	var err error
	if w.locale, err = userLocale(ctx, tx); err != nil {
		return w, err
	}
	if w.contracts, err = listContracts(ctx, tx); err != nil {
		return w, err
	}
	if w.meters, err = listMeters(ctx, tx); err != nil {
		return w, err
	}
	if w.readings, err = listReadings(ctx, tx); err != nil {
		return w, err
	}
	if w.payments, err = listPayments(ctx, tx, me); err != nil {
		return w, err
	}
	if w.prices, err = listPrices(ctx, tx); err != nil {
		return w, err
	}
	if w.switches, err = listSwitches(ctx, tx); err != nil {
		return w, err
	}
	if w.marks, err = listMarks(ctx, tx); err != nil {
		return w, err
	}
	w.letters, err = listLetters(ctx, tx, "")
	return w, err
}

func (w world) contract(id *uuid.UUID) *Contract {
	if id == nil {
		return nil
	}
	for i := range w.contracts {
		if w.contracts[i].ID == *id {
			return &w.contracts[i]
		}
	}
	return nil
}

func (w world) meter(id uuid.UUID) *Meter {
	for i := range w.meters {
		if w.meters[i].ID == id {
			return &w.meters[i]
		}
	}
	return nil
}

// onMeter are the visible contracts of a meter in supply order.
func (w world) onMeter(id uuid.UUID) []Contract {
	var out []Contract
	for _, c := range w.contracts {
		if c.MeterID == id {
			out = append(out, c)
		}
	}
	return out
}

func dayPtr(t time.Time) *time.Time { d := dayOf(t); return &d }
