package invest

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The owner's unvested RSU schedule (§9.75): EquatePlus «Upcoming asset availability»
// (UPCOMING_ASSET_AVAILABILITY.csv) lists every future vest — Plan, Available from («5 Jan 2027»,
// «15 Sept 2027»), Instrument type, Quantity, Current value, Current value (unit) — as the plan
// valued it when the file was made. It is a snapshot: an import replaces the whole schedule. The
// shares are no holding until they vest (no cost, no value in «Стоимость»); the invest page lists
// them apart at the latest price of the employer's security. The equateplus plugin reads the file
// (invest.PlanReader's ReadSchedule).

// UpcomingVests is the owner's schedule from today on.
type UpcomingVests struct {
	Items []UpcomingVest
	// Shares and ValueEUR sum the items (ValueEUR over those with a value; Unvalued counts the rest).
	Shares   decimal.Decimal
	ValueEUR decimal.Decimal
	Unvalued int
	// ISIN, Name, PriceEUR and PriceDate describe the price used (empty without one).
	ISIN, Name string
	PriceEUR   *decimal.Decimal
	PriceDate  *time.Time
	// Filename and ImportedAt are the snapshot's (zero without one); Past counts the vests of the
	// file that lie before today (not listed).
	Filename   string
	ImportedAt *time.Time
	Past       int
}

// ImportUpcomingVests replaces the caller's schedule with the file's and returns it.
func (s *Service) ImportUpcomingVests(ctx context.Context, sc scope.Scope, f ImportFile) (UpcomingVests, error) {
	read, err := s.planReader(BrokerEquatePlus)
	if err != nil {
		return UpcomingVests{}, err
	}
	items, err := read.ReadSchedule(f.Data)
	if err != nil {
		return UpcomingVests{}, err
	}
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM invest_upcoming_vests WHERE owner_id = lh_user_id()`); err != nil {
			return err
		}
		for _, v := range items {
			var val, ccy any
			if v.FileValue != nil {
				val, ccy = v.FileValue.Round(2).String(), v.FileCurrency
			}
			if _, err := tx.Exec(ctx, `INSERT INTO invest_upcoming_vests (owner_id, household_id, plan, instrument_type,
				available_on, quantity, value, value_currency, filename) VALUES ($1, $2, $3, $4, $5, $6::numeric, $7::numeric, $8, $9)`,
				sc.UserID, sc.HouseholdID, v.Plan, v.InstrumentType, v.Date, v.Shares.String(), val, ccy, truncate(f.Filename, 255)); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return UpcomingVests{}, err
	}
	return s.UpcomingVests(ctx, sc)
}

// UpcomingVests returns the caller's schedule from today on, valued at the latest price of the
// employer's security (the share plan account's). Only the owner's own (private).
func (s *Service) UpcomingVests(ctx context.Context, sc scope.Scope) (UpcomingVests, error) {
	out := UpcomingVests{}
	today := dateOnly(s.clock.Now())
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT plan, instrument_type, available_on, quantity::text, value::text,
			COALESCE(value_currency, ''), filename, imported_at FROM invest_upcoming_vests
			WHERE owner_id = lh_user_id() ORDER BY available_on, id`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var v UpcomingVest
			var qty string
			var val *string
			var imported time.Time
			if err := rows.Scan(&v.Plan, &v.InstrumentType, &v.Date, &qty, &val, &v.FileCurrency, &out.Filename, &imported); err != nil {
				rows.Close()
				return err
			}
			out.ImportedAt = &imported
			v.Shares = dec(qty)
			if val != nil {
				d := dec(*val)
				v.FileValue = &d
			}
			if v.Date.Before(today) {
				out.Past++
				continue
			}
			out.Items = append(out.Items, v)
		}
		rows.Close()
		if err := rows.Err(); err != nil || len(out.Items) == 0 {
			return err
		}
		acct, err := findAccount(ctx, tx, BrokerEquatePlus)
		if err != nil || acct == nil {
			return err
		}
		if out.ISIN, err = accountISIN(ctx, tx, acct.ID); err != nil || out.ISIN == "" {
			return err
		}
		var price decimal.Decimal
		var asOf time.Time
		var priceText string
		err = tx.QueryRow(ctx, `SELECT i.name, p.price_eur::text, p.as_of FROM instrument_prices p
			JOIN instruments i ON i.id = p.instrument_id WHERE i.isin = $1 AND p.price_eur > 0
			ORDER BY p.as_of DESC, p.updated_at DESC LIMIT 1`, out.ISIN).Scan(&out.Name, &priceText, &asOf)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		price = dec(priceText)
		out.PriceEUR, out.PriceDate = &price, &asOf
		return nil
	})
	if err != nil {
		return UpcomingVests{}, err
	}
	for i := range out.Items {
		v := &out.Items[i]
		switch {
		case out.PriceEUR != nil:
			val := v.Shares.Mul(*out.PriceEUR).Round(2)
			v.ValueEUR, v.ValueSource = &val, "price"
		case v.FileValue != nil && v.FileCurrency == "EUR":
			val := *v.FileValue
			v.ValueEUR, v.ValueSource = &val, "file"
		}
		out.Shares = out.Shares.Add(v.Shares)
		if v.ValueEUR != nil {
			out.ValueEUR = out.ValueEUR.Add(*v.ValueEUR)
		} else {
			out.Unvalued++
		}
	}
	return out, nil
}
