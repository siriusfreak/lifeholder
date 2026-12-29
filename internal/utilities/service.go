package utilities

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/platform/regimes"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/utilitylaw"
	subsport "github.com/siriusfreak/lifeholder/internal/subscriptions/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Service is the module's use cases.
type Service struct {
	db        DB
	publisher events.Publisher
	jobs      Inserter
	bookings  Bookings
	bills     Bills
	tasks     Tasks
	law       regimes.Resolver[utilitylaw.Law] // nil: no statutory deadlines
	extractor Extractor
	letters   Letters     // nil: no energy-letter pass
	recv      Receivables // nil: no refund or bonus receivables
	promos    Promos      // nil: no double-bonus check
	scans     scanLimiter
	clock     clock.Clock
	loc       *time.Location
	logger    *slog.Logger
}

func (s *Service) today() time.Time { return dayOf(s.clock.Now().In(s.loc)) }

// Input is a contract as the person enters it (the whole form).
type Input struct {
	Kind           string
	Provider       string
	Payee          string
	CustomerNumber string
	// MeterID picks the meter (nil: the visible meter of the kind with MeterNumber, else a new one).
	MeterID        *uuid.UUID
	MeterNumber    string
	Unit           string
	Conversion     *decimal.Decimal
	UnitPriceCt    *decimal.Decimal
	BasePriceYear  *decimal.Decimal
	Abschlag       *decimal.Decimal
	PeriodStart    *time.Time
	GuaranteeUntil *time.Time
	SubscriptionID *uuid.UUID
	Reminders      bool
	Notes          string
	// Shared: household-visible (default for a new contract). Only the owner changes it.
	Shared *bool

	SupplyType     string
	SupplyFrom     *time.Time
	SupplyTo       *time.Time
	ConfirmedOn    *time.Time
	WithdrawnOn    *time.Time
	ContractNumber string
	MinTermUntil   *time.Time
	Notice         Notice
	GuaranteeScope string
	Bonus          Bonus
	FinalBill      FinalBill

	// Origin and SourceLetterID are set by a letter's apply only.
	Origin         string
	SourceLetterID *uuid.UUID
}

func clean(s string, max int) (string, error) {
	s = strings.TrimSpace(strings.ToValidUTF8(s, ""))
	if utf8.RuneCountInString(s) > max {
		return "", fmt.Errorf("%w: text too long", ErrInvalid)
	}
	return s, nil
}

func nonNegative(d *decimal.Decimal, max int64) error {
	if d != nil && (d.IsNegative() || d.GreaterThan(decimal.NewFromInt(max))) {
		return fmt.Errorf("%w: amount out of range", ErrInvalid)
	}
	return nil
}

func dayPtrOf(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	d := dayOf(*t)
	return &d
}

// normalize checks and completes in under the household's energy-supply law l (its supply types
// and their statutory notice and end).
func (in *Input) normalize(l legal) error {
	if !slices.Contains(Kinds, in.Kind) {
		return fmt.Errorf("%w: kind", ErrInvalid)
	}
	var err error
	if in.Provider, err = clean(in.Provider, 120); err != nil {
		return err
	}
	if in.Provider == "" {
		return fmt.Errorf("%w: provider", ErrInvalid)
	}
	for _, f := range []struct {
		p   *string
		max int
	}{{&in.Payee, 120}, {&in.CustomerNumber, 60}, {&in.MeterNumber, 40}, {&in.Notes, 1000}, {&in.ContractNumber, 60}} {
		if *f.p, err = clean(*f.p, f.max); err != nil {
			return err
		}
	}
	if in.Unit == "" {
		in.Unit = UnitKWh
		if in.Kind == KindWater {
			in.Unit = UnitM3
		}
	}
	if in.Unit != UnitKWh && in.Unit != UnitM3 {
		return fmt.Errorf("%w: unit", ErrInvalid)
	}
	if in.Conversion != nil && !in.Conversion.IsPositive() {
		in.Conversion = nil
	}
	for _, x := range []struct {
		d   *decimal.Decimal
		max int64
	}{{in.UnitPriceCt, 100000}, {in.BasePriceYear, 100000}, {in.Abschlag, 100000}, {in.Conversion, 100}, {in.Bonus.Amount, 100000}} {
		if err := nonNegative(x.d, x.max); err != nil {
			return err
		}
	}
	if in.Bonus.Amount != nil && !in.Bonus.Amount.IsPositive() {
		in.Bonus.Amount = nil
	}
	if in.FinalBill.Balance != nil && in.FinalBill.Balance.Abs().GreaterThan(decimal.NewFromInt(1_000_000)) {
		return fmt.Errorf("%w: final balance", ErrInvalid)
	}
	if in.SupplyType == "" {
		in.SupplyType = SupplyNormal
	}
	if !slices.Contains(l.supplyTypes(), in.SupplyType) {
		return fmt.Errorf("%w: supply type", ErrInvalid)
	}
	for _, p := range []**time.Time{&in.SupplyFrom, &in.SupplyTo, &in.ConfirmedOn, &in.WithdrawnOn, &in.MinTermUntil, &in.PeriodStart,
		&in.GuaranteeUntil, &in.Bonus.DueOn, &in.Bonus.PaidOn, &in.FinalBill.On} {
		*p = dayPtrOf(*p)
	}
	if in.SupplyFrom != nil && in.SupplyTo != nil && in.SupplyTo.Before(*in.SupplyFrom) {
		return fmt.Errorf("%w: supply period", ErrInvalid)
	}
	switch in.SupplyType {
	case SupplyBasic:
		// The Grundversorgung is cancellable at any time with two weeks' notice (§20 Abs. 1 StromGVV/GasGVV).
		if in.Notice.Value == nil {
			v := l.BasicNoticeDays(time.Now())
			in.Notice = Notice{Value: &v, Unit: "day", Anytime: true}
		}
		in.MinTermUntil = nil
	case SupplySubstitute:
		// No notice; it ends by law after three months (§38 Abs. 2 EnWG).
		in.Notice, in.MinTermUntil = Notice{}, nil
		if in.SupplyFrom != nil {
			end := l.SubstituteEnd(*in.SupplyFrom)
			if in.SupplyTo == nil || in.SupplyTo.After(end) {
				in.SupplyTo = &end
			}
		}
	}
	if in.Notice.Value != nil {
		if *in.Notice.Value < 0 || *in.Notice.Value > 400 || !slices.Contains([]string{"day", "week", "month"}, in.Notice.Unit) {
			return fmt.Errorf("%w: notice", ErrInvalid)
		}
	} else {
		in.Notice.Unit = ""
	}
	if in.GuaranteeScope != "" && in.GuaranteeScope != "full" && in.GuaranteeScope != "excluding_levies" {
		return fmt.Errorf("%w: guarantee scope", ErrInvalid)
	}
	if in.Bonus.Kind != "" && !slices.Contains([]string{"instant", "new_customer", "switch"}, in.Bonus.Kind) {
		return fmt.Errorf("%w: bonus kind", ErrInvalid)
	}
	if in.Bonus.ConditionMonths != nil && (*in.Bonus.ConditionMonths < 0 || *in.Bonus.ConditionMonths > 60) {
		return fmt.Errorf("%w: bonus months", ErrInvalid)
	}
	if in.Origin == "" {
		in.Origin = OriginManual
	}
	return nil
}

func visOf(shared bool) scope.Visibility {
	if shared {
		return scope.Household
	}
	return scope.Private
}

func nullStr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// resolveMeter finds or makes the meter a contract's input names: the given one, the visible meter of the kind
// with the same number (own first), or a new one of the caller's with the contract's visibility. A household
// contract shares its private meter (owner only) so the spouse sees what the contract is on.
func resolveMeter(ctx context.Context, tx pgx.Tx, sc scope.Scope, in Input, vis scope.Visibility, current *Contract) (Meter, error) {
	var m Meter
	var err error
	norm := normNumber(in.MeterNumber)
	switch {
	case in.MeterID != nil:
		if m, err = getMeter(ctx, tx, *in.MeterID, true); err != nil {
			return m, err
		}
	case current != nil && (norm == "" || norm == normNumber(current.MeterNumber)):
		if m, err = getMeter(ctx, tx, current.MeterID, true); err != nil {
			return m, err
		}
	default:
		found := false
		if norm != "" {
			rows, err := tx.Query(ctx, `SELECT `+meterColumns+` FROM utility_meters WHERE kind = $1 AND meter_norm = $2
				ORDER BY (owner_id = lh_user_id()) DESC, created_at LIMIT 1`, in.Kind, norm)
			if err != nil {
				return m, err
			}
			ms, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Meter, error) { return scanMeter(r) })
			if err != nil {
				return m, err
			}
			if len(ms) == 1 {
				m, found = ms[0], true
			}
		}
		// A changed number on an existing contract whose meter nobody else uses renumbers that meter.
		if !found && current != nil {
			var others int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM utility_contracts WHERE meter_id = $1 AND id <> $2`, current.MeterID,
				current.ID).Scan(&others); err != nil {
				return m, err
			}
			if others == 0 {
				if m, err = getMeter(ctx, tx, current.MeterID, true); err != nil {
					return m, err
				}
				found = true
			}
		}
		if !found {
			if err := tx.QueryRow(ctx, `INSERT INTO utility_meters (owner_id, household_id, visibility, kind, meter_number, meter_norm,
					unit, conversion) VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING `+meterColumns,
				sc.UserID, sc.HouseholdID, string(vis), in.Kind, in.MeterNumber, norm, in.Unit, in.Conversion).Scan(
				&m.ID, &m.OwnerID, new(string), &m.Kind, &m.MeterNumber, &m.MeterNorm, &m.MaLo, &m.Unit, &m.Conversion, &m.Label,
				&m.CreatedAt); err != nil {
				return m, err
			}
			m.Visibility = vis
			return m, nil
		}
	}
	if m.Kind != in.Kind {
		return m, fmt.Errorf("%w: the meter is of another kind", ErrInvalid)
	}
	// Keep the meter's number, unit and factor in step with the form (who may edit the meter).
	if m.OwnerID == sc.UserID || m.Visibility == scope.Household {
		num := m.MeterNumber
		if in.MeterNumber != "" {
			num = in.MeterNumber
		}
		if num != m.MeterNumber || in.Unit != m.Unit || !decEq(in.Conversion, m.Conversion) {
			if _, err := tx.Exec(ctx, `UPDATE utility_meters SET meter_number = $2, meter_norm = $3, unit = $4, conversion = $5 WHERE id = $1`,
				m.ID, num, normNumber(num), in.Unit, in.Conversion); err != nil {
				return m, uniqueAs(err, fmt.Errorf("%w: another meter has this number", ErrInvalid))
			}
			m.MeterNumber, m.MeterNorm, m.Unit, m.Conversion = num, normNumber(num), in.Unit, in.Conversion
		}
	}
	if vis == scope.Household && m.Visibility == scope.Private {
		if m.OwnerID != sc.UserID {
			return m, ErrForbidden
		}
		if err := setMeterVisibility(ctx, tx, m.ID, scope.Household); err != nil {
			return m, err
		}
		m.Visibility = scope.Household
	}
	return m, nil
}

func setMeterVisibility(ctx context.Context, tx pgx.Tx, id uuid.UUID, vis scope.Visibility) error {
	for _, q := range []string{`UPDATE utility_meters SET visibility = $2 WHERE id = $1`,
		`UPDATE utility_readings SET visibility = $2 WHERE meter_id = $1`} {
		if _, err := tx.Exec(ctx, q, id, string(vis)); err != nil {
			return err
		}
	}
	return nil
}

func decEq(a, b *decimal.Decimal) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Equal(*b)
}

// uniqueAs maps a unique violation to repl.
func uniqueAs(err, repl error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return repl
	}
	return err
}

// checkOverlap refuses a supply period that overlaps another contract on the meter (withdrawn ones aside). An
// open end before a later start is no overlap: the open supply runs until the later one replaces it (the new
// supplier's confirmation comes before the old supply's end is known).
func checkOverlap(ctx context.Context, tx pgx.Tx, meter uuid.UUID, self *uuid.UUID, from, to *time.Time, withdrawn bool) error {
	if withdrawn {
		return nil
	}
	var n int
	err := tx.QueryRow(ctx, `SELECT count(*) FROM utility_contracts WHERE meter_id = $1 AND ($2::uuid IS NULL OR id <> $2)
		AND withdrawn_on IS NULL
		AND COALESCE(supply_from, '-infinity'::date) <= COALESCE($4::date, 'infinity'::date)
		AND COALESCE($3::date, '-infinity'::date) <= COALESCE(supply_to, 'infinity'::date)
		AND NOT (supply_to IS NULL AND COALESCE(supply_from, '-infinity'::date) < COALESCE($3::date, '-infinity'::date))
		AND NOT ($4::date IS NULL AND COALESCE($3::date, '-infinity'::date) < COALESCE(supply_from, '-infinity'::date))`,
		meter, self, from, to).Scan(&n)
	if err != nil {
		return err
	}
	if n > 0 {
		return ErrOverlap
	}
	return nil
}

// contractArgs are the columns Create and Update write ($2…).
func contractArgs(in Input, m Meter) []any {
	return []any{in.Kind, in.Provider, in.Payee, in.CustomerNumber, m.MeterNumber, m.Unit, m.Conversion, in.UnitPriceCt,
		in.BasePriceYear, in.Abschlag, in.PeriodStart, in.GuaranteeUntil, in.SubscriptionID, in.Reminders, in.Notes, m.ID,
		in.SupplyType, in.SupplyFrom, in.SupplyTo, in.ConfirmedOn, in.WithdrawnOn, in.ContractNumber, in.MinTermUntil,
		in.Notice.Value, nullStr(in.Notice.Unit), in.Notice.MonthEnd, in.Notice.Anytime, nullStr(in.GuaranteeScope),
		in.Bonus.Amount, nullStr(in.Bonus.Kind), in.Bonus.ConditionMonths, in.Bonus.DueOn, in.Bonus.PaidOn,
		in.FinalBill.DocumentID, in.FinalBill.On, in.FinalBill.Balance}
}

const contractSet = `kind = $2, provider = $3, payee = $4, customer_number = $5, meter_number = $6, unit = $7, conversion = $8,
	unit_price_ct = $9, base_price_year = $10, abschlag = $11, period_start = $12, price_guarantee_until = $13,
	subscription_id = $14, reminders = $15, notes = $16, meter_id = $17, supply_type = $18, supply_from = $19, supply_to = $20,
	confirmed_on = $21, withdrawn_on = $22, contract_number = $23, min_term_until = $24, notice_value = $25, notice_unit = $26,
	notice_month_end = $27, notice_anytime = $28, price_guarantee_scope = $29, bonus_amount = $30, bonus_kind = $31,
	bonus_condition_months = $32, bonus_due_on = $33, bonus_paid_on = $34, final_bill_document_id = $35, final_bill_on = $36,
	final_balance = $37`

// Create stores a new contract owned by the caller (household-visible unless Shared is false).
func (s *Service) Create(ctx context.Context, sc scope.Scope, in Input) (Contract, error) {
	if err := in.normalize(s.legal(ctx, sc)); err != nil {
		return Contract{}, err
	}
	vis := scope.Household
	if in.Shared != nil {
		vis = visOf(*in.Shared)
	}
	if in.Origin == OriginMail {
		vis = scope.Private
	}
	var out Contract
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if out, err = s.createTx(ctx, tx, sc, in, vis); err != nil {
			return err
		}
		return s.afterChange(ctx, tx, sc, out)
	})
	return out, err
}

func (s *Service) createTx(ctx context.Context, tx pgx.Tx, sc scope.Scope, in Input, vis scope.Visibility) (Contract, error) {
	return s.createTxID(ctx, tx, sc, in, vis, nil)
}

// createTxID is createTx with the new contract's id chosen by the caller (nil: a random one); a plan's
// dry run and its apply make the same id, so their results agree (utilities_plan_contract).
func (s *Service) createTxID(ctx context.Context, tx pgx.Tx, sc scope.Scope, in Input, vis scope.Visibility, id *uuid.UUID) (Contract, error) {
	m, err := resolveMeter(ctx, tx, sc, in, vis, nil)
	if err != nil {
		return Contract{}, err
	}
	if err := checkOverlap(ctx, tx, m.ID, nil, in.SupplyFrom, in.SupplyTo, in.WithdrawnOn != nil); err != nil {
		return Contract{}, err
	}
	args := append([]any{sc.UserID, sc.HouseholdID, string(vis)}, contractArgs(in, m)...)
	args = append(args, in.Origin, in.SourceLetterID, id)
	var newID uuid.UUID
	if err := tx.QueryRow(ctx, `INSERT INTO utility_contracts (id, owner_id, household_id, visibility, kind, provider, payee,
			customer_number, meter_number, unit, conversion, unit_price_ct, base_price_year, abschlag, period_start,
			price_guarantee_until, subscription_id, reminders, notes, meter_id, supply_type, supply_from, supply_to, confirmed_on,
			withdrawn_on, contract_number, min_term_until, notice_value, notice_unit, notice_month_end, notice_anytime,
			price_guarantee_scope, bonus_amount, bonus_kind, bonus_condition_months, bonus_due_on, bonus_paid_on,
			final_bill_document_id, final_bill_on, final_balance, origin, source_letter_id)
		VALUES (COALESCE($42::uuid, gen_random_uuid()), $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16,
			$17, $18, $19, $20, $21, $22, $23, $24, $25, $26, $27, $28, $29, $30, $31, $32, $33, $34, $35, $36, $37, $38, $39, $40,
			$41) RETURNING id`, args...).Scan(&newID); err != nil {
		return Contract{}, err
	}
	if in.UnitPriceCt != nil || in.BasePriceYear != nil {
		if err := upsertInitialPrice(ctx, tx, sc, newID, vis, in); err != nil {
			return Contract{}, err
		}
	}
	return getContract(ctx, tx, newID, false)
}

// priceStart is the day the form's price applies from: the supply start, else the billing year, else today.
func priceStart(in Input, created time.Time) time.Time {
	switch {
	case in.SupplyFrom != nil:
		return *in.SupplyFrom
	case in.PeriodStart != nil:
		return *in.PeriodStart
	}
	return dayOf(created)
}

// upsertInitialPrice keeps the form's price as a step: it replaces the step in force on the price's start
// day, else adds the initial one.
func upsertInitialPrice(ctx context.Context, tx pgx.Tx, sc scope.Scope, contract uuid.UUID, vis scope.Visibility, in Input) error {
	var owner uuid.UUID
	var created time.Time
	if err := tx.QueryRow(ctx, `SELECT owner_id, created_at FROM utility_contracts WHERE id = $1`, contract).Scan(&owner, &created); err != nil {
		return err
	}
	var month *decimal.Decimal
	if in.BasePriceYear != nil {
		v := in.BasePriceYear.Div(decimal.NewFromInt(12)).Round(2)
		month = &v
	}
	var stepID *uuid.UUID
	err := tx.QueryRow(ctx, `SELECT id FROM utility_prices WHERE contract_id = $1 AND valid_from <= GREATEST($2::date, CURRENT_DATE)
		ORDER BY valid_from DESC LIMIT 1`, contract, priceStart(in, created)).Scan(&stepID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if stepID != nil {
		_, err = tx.Exec(ctx, `UPDATE utility_prices SET unit_price_ct = $2, base_price_month = $3 WHERE id = $1`, *stepID, in.UnitPriceCt,
			month)
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO utility_prices (owner_id, household_id, visibility, contract_id, valid_from, unit_price_ct,
			base_price_month, cause) VALUES ($1, $2, $3, $4, $5, $6, $7, 'initial') ON CONFLICT (contract_id, valid_from) DO NOTHING`,
		owner, sc.HouseholdID, string(vis), contract, priceStart(in, created), in.UnitPriceCt, month)
	return err
}

// afterChange matches the caller's unmatched letters again (a meter or contract may now be there for them),
// publishes the event and queues the caller's run (and the owner's, when they differ).
func (s *Service) afterChange(ctx context.Context, tx pgx.Tx, sc scope.Scope, c Contract) error {
	if err := s.rematchLetters(ctx, tx, sc); err != nil {
		return err
	}
	if err := queueRun(ctx, s.jobs, tx, sc, nil); err != nil {
		return err
	}
	if c.OwnerID != sc.UserID && c.OwnerID != uuid.Nil {
		if err := queueRun(ctx, s.jobs, tx, scope.Scope{UserID: c.OwnerID, HouseholdID: sc.HouseholdID}, nil); err != nil {
			return err
		}
	}
	return s.publish(ctx, tx, sc, c.ID, c.Visibility)
}

func (s *Service) publish(ctx context.Context, tx pgx.Tx, sc scope.Scope, id uuid.UUID, vis scope.Visibility) error {
	return s.publisher.Publish(ctx, tx, events.Event{Kind: KindUpdated, SubjectKind: SubjectContract, SubjectID: id,
		OwnerID: sc.UserID, HouseholdID: sc.HouseholdID, Visibility: vis, Origin: "user"})
}

// Update replaces a contract's fields. Both members edit a shared contract; only the owner shares or
// unshares it. Unsharing drops the other member's payment sums (their accounts stay theirs) and makes the
// price steps private with it; the meter (and its readings) goes private when no shared contract is left on it.
func (s *Service) Update(ctx context.Context, sc scope.Scope, id uuid.UUID, in Input) (Contract, error) {
	if err := in.normalize(s.legal(ctx, sc)); err != nil {
		return Contract{}, err
	}
	var out Contract
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		out, err = s.updateTx(ctx, tx, sc, id, in)
		return err
	})
	return out, err
}

// updateTx is Update in tx, with in normalized already (utilities_plan_contract runs it in the plan's
// transaction).
func (s *Service) updateTx(ctx context.Context, tx pgx.Tx, sc scope.Scope, id uuid.UUID, in Input) (Contract, error) {
	var out Contract
	err := func() error {
		c, err := getContract(ctx, tx, id, true)
		if err != nil {
			return err
		}
		vis := c.Visibility
		if in.Shared != nil && visOf(*in.Shared) != c.Visibility {
			if c.OwnerID != sc.UserID {
				return ErrForbidden
			}
			vis = visOf(*in.Shared)
		}
		m, err := resolveMeter(ctx, tx, sc, in, vis, &c)
		if err != nil {
			return err
		}
		if err := checkOverlap(ctx, tx, m.ID, &id, in.SupplyFrom, in.SupplyTo, in.WithdrawnOn != nil); err != nil {
			return err
		}
		args := append([]any{id}, contractArgs(in, m)...)
		if _, err := tx.Exec(ctx, `UPDATE utility_contracts SET `+contractSet+` WHERE id = $1`, args...); err != nil {
			return err
		}
		if (in.UnitPriceCt != nil || in.BasePriceYear != nil) && (!decEq(in.UnitPriceCt, c.UnitPriceCt) || !decEq(in.BasePriceYear, c.BasePriceYear)) {
			if err := upsertInitialPrice(ctx, tx, sc, id, c.Visibility, in); err != nil {
				return err
			}
		}
		if vis != c.Visibility {
			if vis == scope.Private {
				if _, err := tx.Exec(ctx, `DELETE FROM utility_payments WHERE contract_id = $1 AND payer_id <> owner_id`, id); err != nil {
					return err
				}
			}
			for _, q := range []string{`UPDATE utility_contracts SET visibility = $2 WHERE id = $1`,
				`UPDATE utility_payments SET visibility = $2 WHERE contract_id = $1`,
				`UPDATE utility_prices SET visibility = $2 WHERE contract_id = $1`,
				`UPDATE utility_switches SET visibility = 'private' WHERE $2 = 'private' AND owner_id = lh_user_id()
					AND $1 IN (from_contract_id, via_contract_id, to_contract_id)`} {
				if _, err := tx.Exec(ctx, q, id, string(vis)); err != nil {
					return err
				}
			}
			if vis == scope.Private && m.OwnerID == sc.UserID {
				var shared bool
				if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM utility_contracts WHERE meter_id = $1 AND visibility = 'household')`,
					m.ID).Scan(&shared); err != nil {
					return err
				}
				if !shared {
					if err := setMeterVisibility(ctx, tx, m.ID, scope.Private); err != nil {
						return err
					}
				}
			}
		}
		if out, err = getContract(ctx, tx, id, false); err != nil {
			return err
		}
		pub := out
		if vis != c.Visibility {
			pub.Visibility = scope.Household // the spouse's UI must drop a contract that went private
		}
		return s.afterChange(ctx, tx, sc, pub)
	}()
	return out, err
}

// Delete removes a contract with its payment sums and price steps (owner only); the meter and its readings
// stay, and its to-dos close.
func (s *Service) Delete(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	var c Contract
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if c, err = getContract(ctx, tx, id, true); err != nil {
			return err
		}
		if c.OwnerID != sc.UserID {
			return ErrForbidden
		}
		if _, err := tx.Exec(ctx, `DELETE FROM utility_contracts WHERE id = $1`, id); err != nil {
			return err
		}
		// A switch left without any contract goes with it.
		if _, err := tx.Exec(ctx, `DELETE FROM utility_switches WHERE owner_id = lh_user_id() AND from_contract_id IS NULL
			AND via_contract_id IS NULL AND to_contract_id IS NULL`); err != nil {
			return err
		}
		return s.publish(ctx, tx, sc, id, c.Visibility)
	})
	if err != nil {
		return err
	}
	for _, k := range append([]string{c.GuaranteeTaskKey, c.GapTaskKey}, c.SwitchTaskKeys...) {
		s.closeTask(ctx, sc, k)
	}
	// The reading reminder goes with the last own contract that wanted it.
	if _, err := s.syncTasks(ctx, sc, s.today()); err != nil {
		s.logger.WarnContext(ctx, "utilities: syncing to-dos after a delete failed", "err", err)
	}
	return nil
}

// ReadingInput is a reading the person confirmed.
type ReadingInput struct {
	ReadOn     time.Time
	Value      decimal.Decimal
	Source     string
	Kind       string
	DocumentID *uuid.UUID
}

func (in *ReadingInput) normalize(today time.Time) error {
	if in.Source == "" {
		in.Source = SourceManual
	}
	if !slices.Contains(Sources, in.Source) {
		return fmt.Errorf("%w: source", ErrInvalid)
	}
	if in.Kind == "" {
		in.Kind = ReadingActual
	}
	if !slices.Contains([]string{ReadingActual, ReadingEstimated, ReadingSupplierEstimate}, in.Kind) {
		return fmt.Errorf("%w: reading kind", ErrInvalid)
	}
	if in.Value.IsNegative() || in.Value.GreaterThan(decimal.NewFromInt(999_999_999)) {
		return fmt.Errorf("%w: value", ErrInvalid)
	}
	in.ReadOn = dayOf(in.ReadOn)
	if in.ReadOn.IsZero() || in.ReadOn.After(today.AddDate(0, 0, 1)) || in.ReadOn.Year() < 1990 {
		return fmt.Errorf("%w: date", ErrInvalid)
	}
	return nil
}

// AddReading stores a reading on the contract's meter (one per meter and day: a second one replaces it).
func (s *Service) AddReading(ctx context.Context, sc scope.Scope, contractID uuid.UUID, in ReadingInput) (Reading, error) {
	if err := in.normalize(s.today()); err != nil {
		return Reading{}, err
	}
	var out Reading
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		c, err := getContract(ctx, tx, contractID, false)
		if err != nil {
			return err
		}
		if out, err = insertReading(ctx, tx, sc, c.MeterID, &c.ID, in, true, nil); err != nil {
			return err
		}
		return s.afterChange(ctx, tx, sc, c)
	})
	return out, err
}

// AddMeterReading stores a reading on a meter; the contract supplying that day is kept as a hint.
func (s *Service) AddMeterReading(ctx context.Context, sc scope.Scope, meterID uuid.UUID, in ReadingInput) (Reading, error) {
	if err := in.normalize(s.today()); err != nil {
		return Reading{}, err
	}
	var out Reading
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if out, err = insertReading(ctx, tx, sc, meterID, nil, in, true, nil); err != nil {
			return err
		}
		return s.afterMeterChange(ctx, tx, sc, meterID)
	})
	return out, err
}

// afterMeterChange publishes for the meter's first visible contract (or the meter) and queues the runs.
func (s *Service) afterMeterChange(ctx context.Context, tx pgx.Tx, sc scope.Scope, meterID uuid.UUID) error {
	m, err := getMeter(ctx, tx, meterID, false)
	if err != nil {
		return err
	}
	return s.afterChange(ctx, tx, sc, Contract{ID: meterID, OwnerID: m.OwnerID, Visibility: m.Visibility})
}

// insertReading writes a reading on a meter: the row is the meter owner's with its visibility, entered_by the
// caller. replace false keeps an existing reading of that day (the additive letter readings). vis private (a
// reading from a private letter, letterVisibility) makes it the caller's private row instead, whoever owns the meter.
func insertReading(ctx context.Context, tx pgx.Tx, sc scope.Scope, meterID uuid.UUID, contract *uuid.UUID, in ReadingInput,
	replace bool, vis *scope.Visibility) (Reading, error) {
	m, err := getMeter(ctx, tx, meterID, false)
	if err != nil {
		return Reading{}, err
	}
	owner, rowVis := m.OwnerID, m.Visibility
	if vis != nil && *vis == scope.Private {
		owner, rowVis = sc.UserID, scope.Private
	}
	if contract == nil {
		var id uuid.UUID
		err := tx.QueryRow(ctx, `SELECT id FROM utility_contracts WHERE meter_id = $1 AND withdrawn_on IS NULL
			AND COALESCE(supply_from, '-infinity'::date) <= $2 AND COALESCE(supply_to, 'infinity'::date) >= $2
			ORDER BY supply_from DESC NULLS LAST LIMIT 1`, meterID, in.ReadOn).Scan(&id)
		if err == nil {
			contract = &id
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return Reading{}, err
		}
	}
	conflict := `DO UPDATE SET value = EXCLUDED.value, source = EXCLUDED.source, kind = EXCLUDED.kind,
		entered_by = EXCLUDED.entered_by, document_id = EXCLUDED.document_id, contract_id = EXCLUDED.contract_id`
	if !replace {
		conflict = `DO NOTHING`
	}
	var out Reading
	err = tx.QueryRow(ctx, `INSERT INTO utility_readings (owner_id, household_id, visibility, meter_id, contract_id, entered_by,
			read_on, value, source, kind, document_id) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
		ON CONFLICT (meter_id, read_on) `+conflict+`
		RETURNING id, meter_id, contract_id, entered_by, read_on, value, source, kind, document_id`,
		owner, sc.HouseholdID, string(rowVis), m.ID, contract, sc.UserID, in.ReadOn, in.Value, in.Source, in.Kind,
		in.DocumentID).Scan(&out.ID, &out.MeterID, &out.ContractID, &out.EnteredBy, &out.ReadOn, &out.Value, &out.Source, &out.Kind,
		&out.DocumentID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Reading{}, errReadingExists
	}
	return out, err
}

var errReadingExists = errors.New("utilities: a reading of that day exists")

// DeleteReading removes a reading (own meter, or a shared one).
func (s *Service) DeleteReading(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var meter uuid.UUID
		err := tx.QueryRow(ctx, `DELETE FROM utility_readings WHERE id = $1 RETURNING meter_id`, id).Scan(&meter)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return s.afterMeterChange(ctx, tx, sc, meter)
	})
}

// RequestRun queues the caller's run now («Проверить сейчас»).
func (s *Service) RequestRun(ctx context.Context, sc scope.Scope) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error { return queueRun(ctx, s.jobs, tx, sc, nil) })
}

// contracts lists the contracts the caller sees.
func (s *Service) contracts(ctx context.Context, sc scope.Scope) ([]Contract, error) {
	var out []Contract
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		out, err = listContracts(ctx, tx)
		return err
	})
	return out, err
}

// View is a contract with its readings, payments, projection and bill checks.
type View struct {
	Contract
	Status string
	// Readings are the meter's.
	Readings   []Reading
	Payments   []MonthPaid
	Prices     []Price
	Current    *Price
	Projection *Projection
	NoProj     string
	Estimate   *Estimate
	NoEstimate string
	// Findings on the contract (final_bill_deviates).
	Findings []string
	Bills    []BillCheck
}

// MeterView is a meter with its readings and consumption per year.
type MeterView struct {
	Meter
	Readings  []Reading
	Years     []MeterYear
	Contracts []uuid.UUID // in supply order
}

// SwitchView is a switch with its computed state and steps.
type SwitchView struct {
	Switch
	State string
	Steps []Step
	Next  *Step
}

// LetterView is a letter waiting for the person, with what it would change.
type LetterView struct {
	Letter
	Diffs []Diff
	// NewContract: no contract matched, apply makes one.
	NewContract bool
}

// Overview is the page.
type Overview struct {
	Today     time.Time
	Contracts []View
	Meters    []MeterView
	Switches  []SwitchView
	Letters   []LetterView
	Alerts    []Step
	ScanReady bool
	// LettersReady: the energy-letter pass is available (an LLM and the documents read port).
	LettersReady bool
}

// Overview reads the contracts the caller sees with everything computed on read.
func (s *Service) Overview(ctx context.Context, sc scope.Scope) (Overview, error) {
	today := s.today()
	o := Overview{Today: today, Contracts: []View{}, Meters: []MeterView{}, Switches: []SwitchView{}, Letters: []LetterView{},
		Alerts: []Step{}, ScanReady: s.extractor != nil, LettersReady: s.extractor != nil && s.letters != nil}
	var w world
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		w, err = readWorld(ctx, tx, sc.UserID)
		return err
	}); err != nil {
		return o, err
	}
	w.law = s.legal(ctx, sc)
	recv, promos := s.receivableState(ctx, sc, w)
	// One lookup for every contract's numbers; each contract then takes the bills naming its own.
	var bills []Bill
	if s.bills != nil {
		var all []string
		for _, c := range w.contracts {
			all = append(all, needles(c)...)
		}
		if len(all) > 0 {
			var err error
			if bills, err = s.bills.BillDocuments(ctx, sc, all); err != nil {
				return o, err
			}
		}
	}
	for _, c := range w.contracts {
		v := s.contractView(c, w, today)
		v.Bills = []BillCheck{}
		own := needles(c)
		for _, b := range bills {
			if !slices.ContainsFunc(b.Matched, func(m string) bool { return slices.Contains(own, m) }) {
				continue
			}
			if bc := CheckBill(c, b, v.Readings, v.Payments); bc.PeriodFrom != nil || bc.Balance != nil {
				v.Bills = append(v.Bills, bc)
			}
			if len(v.Bills) == 3 {
				break
			}
		}
		o.Contracts = append(o.Contracts, v)
		o.Alerts = append(o.Alerts, contractAlerts(s.alertInput(c, w, today))...)
	}
	for _, m := range w.meters {
		mv := MeterView{Meter: m, Readings: w.readings[m.ID], Years: MeterYears(m.Kind, w.readings[m.ID], today), Contracts: []uuid.UUID{}}
		if mv.Readings == nil {
			mv.Readings = []Reading{}
		}
		for _, c := range w.onMeter(m.ID) {
			mv.Contracts = append(mv.Contracts, c.ID)
		}
		o.Meters = append(o.Meters, mv)
	}
	for _, sw := range w.switches {
		if sw.ClosedAt != nil && sw.Suggested {
			continue // a rejected suggestion's tombstone is no switch
		}
		in := s.switchInput(sw, w, recv, promos, today)
		steps := switchSteps(in)
		for _, a := range o.Alerts {
			if a.Name == StepReswitch && in.To != nil && a.ContractID != nil && *a.ContractID == in.To.ID {
				steps = append(steps, a)
			}
		}
		sv := SwitchView{Switch: sw, Steps: steps, State: switchState(in, steps)}
		sv.Next = nextStep(steps)
		o.Switches = append(o.Switches, sv)
	}
	for _, l := range w.letters {
		if l.Status != LetterNew && l.Status != LetterUnmatched && l.Status != LetterPartial {
			continue
		}
		lv := LetterView{Letter: l}
		var c *Contract
		if l.ContractID != nil {
			c = w.contract(l.ContractID)
		}
		var rs []Reading
		var ps []Price
		if c != nil {
			ps = w.prices[c.ID]
		}
		if l.MeterID != nil {
			rs = w.readings[*l.MeterID]
		}
		lv.NewContract = c == nil
		lv.Diffs = diffLetter(l.Facts, c, ps, rs)
		if l.Facts.MaLo != "" && l.MeterID != nil {
			if m := w.meter(*l.MeterID); m != nil && m.MaLo == l.Facts.MaLo {
				lv.Diffs = slices.DeleteFunc(lv.Diffs, func(d Diff) bool { return d.Field == FieldMaLo })
			}
		}
		lv.Diffs = slices.DeleteFunc(lv.Diffs, func(d Diff) bool { return slices.Contains(l.AppliedFields, d.Field) })
		o.Letters = append(o.Letters, lv)
	}
	return o, nil
}

// contractView computes a contract's view on today.
func (s *Service) contractView(c Contract, w world, today time.Time) View {
	v := View{Contract: c, Status: c.Status(today), Readings: w.readings[c.MeterID], Payments: mergeMonths(w.payments[c.ID]),
		Prices: w.prices[c.ID], Findings: []string{}}
	if v.Readings == nil {
		v.Readings = []Reading{}
	}
	if v.Prices == nil {
		v.Prices = []Price{}
	}
	ct, by, step := PriceAt(c, v.Prices, today)
	v.Current = step
	v.UnitPriceCt, v.BasePriceYear = ct, by
	if p, why := ProjectSteps(c, v.Prices, v.Readings, v.Payments, today); why == "" {
		v.Projection = &p
	} else {
		v.NoProj = why
	}
	if e, why := EstimateSettlement(c, v.Prices, v.Readings, v.Payments, today); e != nil {
		v.Estimate = e
		if c.FinalBill.Balance != nil && !e.Open && e.deviates(*c.FinalBill.Balance) {
			v.Findings = append(v.Findings, "final_bill_deviates")
		}
	} else {
		v.NoEstimate = why
	}
	return v
}

// alertInput is a contract's alert input from the world.
func (s *Service) alertInput(c Contract, w world, today time.Time) alertInput {
	in := alertInput{C: c, Prices: w.prices[c.ID], Today: today, Locale: w.locale, Law: w.law}
	for _, sw := range w.switches {
		if sw.ClosedAt != nil && sw.Suggested {
			continue // a rejected suggestion (its tombstone) says nothing
		}
		if (sw.FromID != nil && *sw.FromID == c.ID) || (sw.ViaID != nil && *sw.ViaID == c.ID) {
			in.NewerSwitch = in.NewerSwitch || (sw.FromID != nil && *sw.FromID == c.ID && !sw.Suggested)
			if to := w.contract(sw.ToID); to != nil && to.WithdrawnOn == nil && (to.ConfirmedOn != nil || to.Status(today) == StatusActive) {
				in.ConfirmedSwitch = true
			}
		}
		if sw.FromID != nil && *sw.FromID == c.ID && sw.ViaID == nil && sw.ToID == nil && !sw.Suggested {
			in.NewerSwitch = true
		}
	}
	return in
}

// switchInput is a switch's step input from the world.
func (s *Service) switchInput(sw Switch, w world, recv map[string]string, promos []subsport.BonusPromo, today time.Time) switchInput {
	in := switchInput{Sw: sw, From: w.contract(sw.FromID), Via: w.contract(sw.ViaID), To: w.contract(sw.ToID),
		Readings: w.readings[sw.MeterID], Marks: w.marks[sw.ID], Recv: recv, Promos: promos, Today: today, Locale: w.locale, Law: w.law}
	for _, l := range w.letters {
		if l.MeterID != nil && *l.MeterID == sw.MeterID {
			in.Letters = append(in.Letters, l)
		}
	}
	return in
}

// receivableState reads the status of the receivables the steps watch, and the subscriptions' bonus promos.
func (s *Service) receivableState(ctx context.Context, sc scope.Scope, w world) (map[string]string, []subsport.BonusPromo) {
	recv := map[string]string{}
	var promos []subsport.BonusPromo
	if s.promos != nil {
		var err error
		if promos, err = s.promos.BonusPromos(ctx, sc); err != nil {
			s.logger.WarnContext(ctx, "utilities: reading bonus promos", "err", err)
		}
	}
	if s.recv == nil {
		return recv, promos
	}
	var keys []string
	for _, c := range w.contracts {
		keys = append(keys, "utilities.refund:"+c.ID.String(), "utilities.bonus:"+c.ID.String())
	}
	for _, p := range promos {
		keys = append(keys, "subscriptions.promo_bonus:"+p.PromoID.String())
	}
	got, err := s.recv.ReceivableStatuses(ctx, sc, keys)
	if err != nil {
		s.logger.WarnContext(ctx, "utilities: reading receivable statuses", "err", err)
		return recv, promos
	}
	return got, promos
}

// mergeMonths adds up the members' sums per month (Mine: the caller paid part of it).
func mergeMonths(ms []MonthPaid) []MonthPaid {
	out := []MonthPaid{}
	for _, m := range ms {
		i := slices.IndexFunc(out, func(x MonthPaid) bool { return x.Month.Equal(m.Month) })
		if i < 0 {
			out = append(out, m)
			continue
		}
		out[i].Amount = out[i].Amount.Add(m.Amount)
		out[i].Count += m.Count
		out[i].Mine = out[i].Mine || m.Mine
	}
	slices.SortFunc(out, func(a, b MonthPaid) int { return a.Month.Compare(b.Month) })
	return out
}

// needles are the numbers a bill of the contract carries, lower-cased without spaces (as
// documents.BillDocuments compares them): at least 6 characters, 4 of them digits (a short number turns
// up in unrelated letters).
func needles(c Contract) []string {
	var out []string
	for _, n := range []string{c.MeterNumber, c.CustomerNumber} {
		k := strings.ToLower(strings.Join(strings.Fields(n), ""))
		digits := 0
		for _, r := range k {
			if r >= '0' && r <= '9' {
				digits++
			}
		}
		if len([]rune(k)) >= 6 && digits >= 4 && !slices.Contains(out, k) {
			out = append(out, k)
		}
	}
	return out
}
