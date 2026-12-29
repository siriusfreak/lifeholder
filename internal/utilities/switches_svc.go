package utilities

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// ---- meters ----

// MeterInput is a meter as the person enters it.
type MeterInput struct {
	Kind        string
	MeterNumber string
	MaLo        string
	Unit        string
	Conversion  *decimal.Decimal
	Label       string
	Shared      *bool
}

// normalize checks in; l validates the meter-point id.
func (in *MeterInput) normalize(l legal) error {
	if !slices.Contains(Kinds, in.Kind) {
		return fmt.Errorf("%w: kind", ErrInvalid)
	}
	var err error
	if in.MeterNumber, err = clean(in.MeterNumber, 40); err != nil {
		return err
	}
	if in.Label, err = clean(in.Label, 80); err != nil {
		return err
	}
	if in.MaLo = normNumber(in.MaLo); in.MaLo != "" {
		id, ok := l.meterPointID(in.MaLo)
		if !ok {
			return fmt.Errorf("%w: not a meter-point id (MaLo: 11 digits)", ErrInvalid)
		}
		in.MaLo = id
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
	return nonNegative(in.Conversion, 100)
}

func meterUnique(err error) error {
	return uniqueAs(err, fmt.Errorf("%w: a meter with this number or MaLo exists", ErrInvalid))
}

// CreateMeter adds a meter owned by the caller (household unless Shared is false).
func (s *Service) CreateMeter(ctx context.Context, sc scope.Scope, in MeterInput) (Meter, error) {
	if err := in.normalize(s.legal(ctx, sc)); err != nil {
		return Meter{}, err
	}
	vis := scope.Household
	if in.Shared != nil {
		vis = visOf(*in.Shared)
	}
	var out Meter
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var id uuid.UUID
		if err := tx.QueryRow(ctx, `INSERT INTO utility_meters (owner_id, household_id, visibility, kind, meter_number, meter_norm,
				malo_id, unit, conversion, label) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) RETURNING id`,
			sc.UserID, sc.HouseholdID, string(vis), in.Kind, in.MeterNumber, normNumber(in.MeterNumber), nullStr(in.MaLo), in.Unit,
			in.Conversion, in.Label).Scan(&id); err != nil {
			return meterUnique(err)
		}
		var err error
		if out, err = getMeter(ctx, tx, id, false); err != nil {
			return err
		}
		return s.afterMeterChange(ctx, tx, sc, id)
	})
	return out, err
}

// UpdateMeter changes a meter (its owner, or either member of a shared one; only the owner shares it).
func (s *Service) UpdateMeter(ctx context.Context, sc scope.Scope, id uuid.UUID, in MeterInput) (Meter, error) {
	if err := in.normalize(s.legal(ctx, sc)); err != nil {
		return Meter{}, err
	}
	var out Meter
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		m, err := getMeter(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if m.Kind != in.Kind {
			return fmt.Errorf("%w: a meter keeps its kind", ErrInvalid)
		}
		if _, err := tx.Exec(ctx, `UPDATE utility_meters SET meter_number = $2, meter_norm = $3, malo_id = $4, unit = $5,
			conversion = $6, label = $7 WHERE id = $1`, id, in.MeterNumber, normNumber(in.MeterNumber), nullStr(in.MaLo), in.Unit,
			in.Conversion, in.Label); err != nil {
			return meterUnique(err)
		}
		// The contracts' mirrors (one release).
		if _, err := tx.Exec(ctx, `UPDATE utility_contracts SET meter_number = $2, unit = $3, conversion = $4 WHERE meter_id = $1`,
			id, in.MeterNumber, in.Unit, in.Conversion); err != nil {
			return err
		}
		if in.Shared != nil && visOf(*in.Shared) != m.Visibility {
			if m.OwnerID != sc.UserID {
				return ErrForbidden
			}
			if !*in.Shared {
				var shared bool
				if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM utility_contracts WHERE meter_id = $1 AND visibility = 'household')`,
					id).Scan(&shared); err != nil {
					return err
				}
				if shared {
					return fmt.Errorf("%w: a shared contract is on this meter", ErrInvalid)
				}
			}
			if err := setMeterVisibility(ctx, tx, id, visOf(*in.Shared)); err != nil {
				return err
			}
		}
		if out, err = getMeter(ctx, tx, id, false); err != nil {
			return err
		}
		pub := Contract{ID: id, OwnerID: m.OwnerID, Visibility: scope.Household}
		if m.Visibility == scope.Private && out.Visibility == scope.Private {
			pub.Visibility = scope.Private
		}
		return s.afterChange(ctx, tx, sc, pub)
	})
	return out, err
}

// DeleteMeter removes a meter with its readings (owner only); a meter with contracts stays.
func (s *Service) DeleteMeter(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		m, err := getMeter(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if m.OwnerID != sc.UserID {
			return ErrForbidden
		}
		if _, err := tx.Exec(ctx, `DELETE FROM utility_meters WHERE id = $1`, id); err != nil {
			var pg *pgconn.PgError
			if errors.As(err, &pg) && pg.Code == "23503" {
				return fmt.Errorf("%w: the meter has contracts", ErrInvalid)
			}
			return err
		}
		return s.publish(ctx, tx, sc, id, m.Visibility)
	})
}

// ---- prices ----

// PriceInput is a price step.
type PriceInput struct {
	ValidFrom      time.Time
	UnitPriceCt    *decimal.Decimal
	BasePriceMonth *decimal.Decimal
	Gross          bool
	Cause          string
	NotifiedOn     *time.Time
	SpecialUntil   *time.Time
	DocumentID     *uuid.UUID
}

// AddPrice adds (or replaces, same day) a price step of a contract.
func (s *Service) AddPrice(ctx context.Context, sc scope.Scope, contractID uuid.UUID, in PriceInput) (Price, error) {
	if in.Cause == "" {
		in.Cause = CauseAdjustment
	}
	if !slices.Contains([]string{CauseInitial, CauseAdjustment, CauseLevy}, in.Cause) {
		return Price{}, fmt.Errorf("%w: cause", ErrInvalid)
	}
	if in.UnitPriceCt == nil && in.BasePriceMonth == nil {
		return Price{}, fmt.Errorf("%w: a price", ErrInvalid)
	}
	if err := nonNegative(in.UnitPriceCt, 1000); err != nil {
		return Price{}, err
	}
	if err := nonNegative(in.BasePriceMonth, 10000); err != nil {
		return Price{}, err
	}
	in.ValidFrom = dayOf(in.ValidFrom)
	if in.ValidFrom.Year() < 1990 {
		return Price{}, fmt.Errorf("%w: date", ErrInvalid)
	}
	var out Price
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		c, err := getContract(ctx, tx, contractID, true)
		if err != nil {
			return err
		}
		if out, err = scanPrice(tx.QueryRow(ctx, `INSERT INTO utility_prices (owner_id, household_id, visibility, contract_id, valid_from,
				unit_price_ct, base_price_month, gross, cause, document_id, notified_on, special_until)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
			ON CONFLICT (contract_id, valid_from) DO UPDATE SET unit_price_ct = EXCLUDED.unit_price_ct,
				base_price_month = EXCLUDED.base_price_month, gross = EXCLUDED.gross, cause = EXCLUDED.cause,
				notified_on = EXCLUDED.notified_on, special_until = EXCLUDED.special_until
			RETURNING `+priceColumns, c.OwnerID, sc.HouseholdID, string(c.Visibility), c.ID, in.ValidFrom, in.UnitPriceCt,
			in.BasePriceMonth, in.Gross, in.Cause, in.DocumentID, dayPtrOf(in.NotifiedOn), dayPtrOf(in.SpecialUntil))); err != nil {
			return err
		}
		return s.afterChange(ctx, tx, sc, c)
	})
	return out, err
}

// DeletePrice removes a price step.
func (s *Service) DeletePrice(ctx context.Context, sc scope.Scope, contractID, priceID uuid.UUID) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		c, err := getContract(ctx, tx, contractID, false)
		if err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `DELETE FROM utility_prices WHERE id = $1 AND contract_id = $2`, priceID, contractID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return s.afterChange(ctx, tx, sc, c)
	})
}

// ---- switches ----

// SwitchInput is a switch as the person enters it.
type SwitchInput struct {
	MeterID       *uuid.UUID
	FromID        *uuid.UUID
	ViaID         *uuid.UUID
	ToID          *uuid.UUID
	RequestedOn   *time.Time
	Channel       string
	ExpectedStart *time.Time
}

// switchVisibility is household only when every linked contract is.
func switchVisibility(ctx context.Context, tx pgx.Tx, ids ...*uuid.UUID) (scope.Visibility, uuid.UUID, error) {
	vis := scope.Household
	var meter uuid.UUID
	n := 0
	for _, id := range ids {
		if id == nil {
			continue
		}
		c, err := getContract(ctx, tx, *id, false)
		if err != nil {
			return vis, meter, err
		}
		if meter != uuid.Nil && c.MeterID != meter {
			return vis, meter, ErrMeterMismatch
		}
		meter = c.MeterID
		if c.Visibility != scope.Household {
			vis = scope.Private
		}
		n++
	}
	if n == 0 {
		return vis, meter, fmt.Errorf("%w: a switch links at least one contract", ErrInvalid)
	}
	return vis, meter, nil
}

func (in *SwitchInput) normalize() error {
	if in.Channel == "" {
		in.Channel = "unknown"
	}
	if !slices.Contains([]string{"portal", "direct", "unknown"}, in.Channel) {
		return fmt.Errorf("%w: channel", ErrInvalid)
	}
	in.RequestedOn, in.ExpectedStart = dayPtrOf(in.RequestedOn), dayPtrOf(in.ExpectedStart)
	return nil
}

// CreateSwitch records a switch (owned by the caller; household only when all its contracts are).
func (s *Service) CreateSwitch(ctx context.Context, sc scope.Scope, in SwitchInput) (Switch, error) {
	if err := in.normalize(); err != nil {
		return Switch{}, err
	}
	var out Switch
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		out, err = s.createSwitchTx(ctx, tx, sc, in, nil)
		return err
	})
	return out, err
}

// createSwitchTx is CreateSwitch in tx with in normalized, and the new switch's id chosen by the caller
// (nil: a random one; utilities_plan_switch derives it from the plan, so its dry run and apply agree).
func (s *Service) createSwitchTx(ctx context.Context, tx pgx.Tx, sc scope.Scope, in SwitchInput, id *uuid.UUID) (Switch, error) {
	vis, meter, err := switchVisibility(ctx, tx, in.FromID, in.ViaID, in.ToID)
	if err != nil {
		return Switch{}, err
	}
	if in.MeterID != nil && *in.MeterID != meter {
		return Switch{}, ErrMeterMismatch
	}
	out, err := scanSwitch(tx.QueryRow(ctx, `INSERT INTO utility_switches (id, owner_id, household_id, visibility, meter_id,
			from_contract_id, via_contract_id, to_contract_id, requested_on, channel, expected_start)
		VALUES (COALESCE($11::uuid, gen_random_uuid()), $1, $2, $3, $4, $5, $6, $7, $8, $9, $10) RETURNING `+switchColumns,
		sc.UserID, sc.HouseholdID, string(vis), meter, in.FromID, in.ViaID, in.ToID, in.RequestedOn, in.Channel, in.ExpectedStart, id))
	if err != nil {
		return Switch{}, err
	}
	return out, s.afterChange(ctx, tx, sc, Contract{ID: out.ID, OwnerID: sc.UserID, Visibility: vis})
}

// UpdateSwitch replaces a switch's links and dates (owner, or either member of a household one); confirm takes a
// suggested switch over as the person's.
func (s *Service) UpdateSwitch(ctx context.Context, sc scope.Scope, id uuid.UUID, in SwitchInput) (Switch, error) {
	if err := in.normalize(); err != nil {
		return Switch{}, err
	}
	var out Switch
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		out, err = s.updateSwitchTx(ctx, tx, sc, id, in)
		return err
	})
	return out, err
}

// updateSwitchTx is UpdateSwitch in tx with in normalized.
func (s *Service) updateSwitchTx(ctx context.Context, tx pgx.Tx, sc scope.Scope, id uuid.UUID, in SwitchInput) (Switch, error) {
	cur, err := getSwitch(ctx, tx, id, true)
	if err != nil {
		return Switch{}, err
	}
	vis, meter, err := switchVisibility(ctx, tx, in.FromID, in.ViaID, in.ToID)
	if err != nil {
		return Switch{}, err
	}
	if meter != cur.MeterID {
		return Switch{}, ErrMeterMismatch
	}
	if vis != cur.Visibility && cur.OwnerID != sc.UserID {
		vis = cur.Visibility
		if cur.Visibility == scope.Household {
			return Switch{}, ErrForbidden // only the owner takes it private
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE utility_switches SET from_contract_id = $2, via_contract_id = $3, to_contract_id = $4,
		requested_on = $5, channel = $6, expected_start = $7, visibility = $8 WHERE id = $1`, id, in.FromID, in.ViaID, in.ToID,
		in.RequestedOn, in.Channel, in.ExpectedStart, string(vis)); err != nil {
		return Switch{}, err
	}
	out, err := getSwitch(ctx, tx, id, false)
	if err != nil {
		return Switch{}, err
	}
	return out, s.afterChange(ctx, tx, sc, Contract{ID: id, OwnerID: cur.OwnerID, Visibility: scope.Household})
}

// ConfirmSwitch takes a suggested switch over (it stops being a suggestion).
func (s *Service) ConfirmSwitch(ctx context.Context, sc scope.Scope, id uuid.UUID) (Switch, error) {
	var out Switch
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		cur, err := getSwitch(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE utility_switches SET suggested = false WHERE id = $1`, id); err != nil {
			return err
		}
		if err := s.announceSwitchClaims(ctx, tx, sc, cur); err != nil {
			return err
		}
		if out, err = getSwitch(ctx, tx, id, false); err != nil {
			return err
		}
		return s.afterChange(ctx, tx, sc, Contract{ID: id, OwnerID: cur.OwnerID, Visibility: cur.Visibility})
	})
	return out, err
}

// DeleteSwitch removes a switch (owner only); a suggestion deleted is not made again from the same letter (the
// row is kept closed instead).
func (s *Service) DeleteSwitch(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	var keys []string
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		cur, err := getSwitch(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if cur.OwnerID != sc.UserID {
			return ErrForbidden
		}
		keys = cur.TaskKeys
		if cur.Suggested && cur.SuggestedBy != nil {
			// The dismissed suggestion stays as a closed tombstone so the letter does not bring it back.
			if _, err := tx.Exec(ctx, `UPDATE utility_switches SET closed_at = now(), task_keys = '{}' WHERE id = $1`, id); err != nil {
				return err
			}
		} else if _, err := tx.Exec(ctx, `DELETE FROM utility_switches WHERE id = $1`, id); err != nil {
			return err
		}
		if err := s.announceSwitchClaims(ctx, tx, sc, cur); err != nil {
			return err
		}
		return s.publish(ctx, tx, sc, id, cur.Visibility)
	})
	if err != nil {
		return err
	}
	for _, k := range keys {
		s.closeTask(ctx, sc, k)
	}
	return nil
}

// announceSwitchClaims: the switch letters of its contracts are claimed only while a confirmed switch links them.
func (s *Service) announceSwitchClaims(ctx context.Context, tx pgx.Tx, sc scope.Scope, sw Switch) error {
	var ids []uuid.UUID
	for _, id := range []*uuid.UUID{sw.FromID, sw.ViaID, sw.ToID} {
		if id != nil {
			ids = append(ids, *id)
		}
	}
	return s.announceClaims(ctx, tx, sc, "user", `utility_letters.contract_id = ANY ($1)`, ids)
}

// MarkInput is a person's mark on a switch step.
type MarkInput struct {
	DoneOn     *time.Time
	Dismissed  bool
	Note       string
	DocumentID *uuid.UUID
}

var stepNames = []string{StepConfirm, StepStart, StepCancelPrev, StepReadingNew, StepReadingBasic, StepFinalBillFrom,
	StepFinalLateFrom, StepRefundFrom, StepFinalBillVia, StepFinalLateVia, StepRefundVia, StepBonusNew, StepBonusOld,
	"reading_reported_old", "reading_reported_new"}

// MarkStep records «done» or «not applicable» on a switch step.
func (s *Service) MarkStep(ctx context.Context, sc scope.Scope, switchID uuid.UUID, step string, in MarkInput) error {
	if !slices.Contains(stepNames, step) {
		return fmt.Errorf("%w: step", ErrInvalid)
	}
	if in.DoneOn == nil && !in.Dismissed {
		t := s.today()
		in.DoneOn = &t
	}
	note, err := clean(in.Note, 500)
	if err != nil {
		return err
	}
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		sw, err := getSwitch(ctx, tx, switchID, false)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO utility_switch_steps (owner_id, household_id, visibility, switch_id, step, done_on,
				dismissed, note, document_id, entered_by) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
			ON CONFLICT (switch_id, step) DO UPDATE SET done_on = EXCLUDED.done_on, dismissed = EXCLUDED.dismissed,
				note = EXCLUDED.note, document_id = EXCLUDED.document_id, entered_by = EXCLUDED.entered_by`,
			sw.OwnerID, sc.HouseholdID, string(sw.Visibility), sw.ID, step, dayPtrOf(in.DoneOn), in.Dismissed, note, in.DocumentID,
			sc.UserID); err != nil {
			return err
		}
		return s.afterChange(ctx, tx, sc, Contract{ID: sw.ID, OwnerID: sw.OwnerID, Visibility: sw.Visibility})
	})
}

// UnmarkStep removes a mark.
func (s *Service) UnmarkStep(ctx context.Context, sc scope.Scope, switchID uuid.UUID, step string) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		sw, err := getSwitch(ctx, tx, switchID, false)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM utility_switch_steps WHERE switch_id = $1 AND step = $2`, switchID, step); err != nil {
			return err
		}
		return s.afterChange(ctx, tx, sc, Contract{ID: sw.ID, OwnerID: sw.OwnerID, Visibility: sw.Visibility})
	})
}

// SupplyEnds implements utilities/port.SupplyEnds: the last supply day per linked subscription the caller sees.
func (s *Service) SupplyEnds(ctx context.Context, sc scope.Scope) (map[uuid.UUID]time.Time, error) {
	out := map[uuid.UUID]time.Time{}
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT subscription_id, max(supply_to) FROM utility_contracts
			WHERE subscription_id IS NOT NULL AND supply_to IS NOT NULL AND withdrawn_on IS NULL GROUP BY subscription_id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id uuid.UUID
			var t time.Time
			if err := rows.Scan(&id, &t); err != nil {
				return err
			}
			out[id] = t
		}
		return rows.Err()
	})
	return out, err
}

// LinkedSubscriptions implements utilities/port.SupplyEnds: the subscriptions a visible utility contract is linked to.
func (s *Service) LinkedSubscriptions(ctx context.Context, sc scope.Scope) (map[uuid.UUID]bool, error) {
	out := map[uuid.UUID]bool{}
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT DISTINCT subscription_id FROM utility_contracts
			WHERE subscription_id IS NOT NULL AND withdrawn_on IS NULL`)
		if err != nil {
			return err
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		for _, id := range ids {
			out[id] = true
		}
		return err
	})
	return out, err
}
