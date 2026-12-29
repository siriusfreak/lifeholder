package finance

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// BookingReader implements port.Bookings for the subscriptions module: bookings with the fields
// that identify a recurring payment, read in the caller's scope (RLS decides what is visible; the
// linked receipts are the caller's own links and the household's shared ones).
type BookingReader struct{ db DB }

var _ port.Bookings = BookingReader{}

// NewBookingReader builds the reader.
func NewBookingReader(db DB) BookingReader { return BookingReader{db: db} }

// Bookings implements port.Bookings.
func (r BookingReader) Bookings(ctx context.Context, sc scope.Scope, f port.BookingFilter) ([]port.Booking, error) {
	var since any
	if !f.Since.IsZero() {
		since = f.Since
	}
	var out []port.Booking
	err := r.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		// Shared: a booking hidden from some members is shared with nobody (hide.go).
		rows, err := tx.Query(ctx, `SELECT t.id, t.owner_id, t.account_id, a.name, t.visibility = 'household' AND t.hidden_by IS NULL,
				t.booking_date,
				t.amount::text, t.currency, COALESCE(NULLIF(t.display_name, ''), t.counterparty), COALESCE(t.counterparty_iban, ''),
				COALESCE(t.creditor_id, ''), COALESCE(t.mandate_ref, ''), t.purpose, t.merchant_key, t.merchant_name,
				COALESCE(t.category_key, ''), t.is_transfer,
				(SELECT coalesce(jsonb_agg(jsonb_build_object('id', l.from_id, 'owner', l.owner_id,
						'shared', l.visibility = 'household') ORDER BY l.from_id), '[]')
					FROM evidence_links l WHERE l.to_kind = 'transaction' AND l.to_id = t.id
					  AND l.from_kind = 'mail_extraction' AND l.role = 'payment')
			FROM transactions t JOIN accounts a ON a.id = t.account_id
			WHERE ($1::date IS NULL OR t.booking_date >= $1) AND (NOT $2 OR t.owner_id = lh_user_id())
			ORDER BY t.booking_date, t.id`, since, f.OwnOnly)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var b port.Booking
			var amount string
			var links []byte
			if err := rows.Scan(&b.ID, &b.OwnerID, &b.AccountID, &b.AccountName, &b.Shared, &b.BookingDate, &amount,
				&b.Currency, &b.Name, &b.CounterpartyIBAN, &b.CreditorID, &b.MandateRef, &b.Purpose, &b.MerchantKey,
				&b.MerchantName, &b.CategoryKey, &b.IsTransfer, &links); err != nil {
				return err
			}
			if b.Amount, err = parseDecimal(amount); err != nil {
				return err
			}
			var ls []struct {
				ID     uuid.UUID `json:"id"`
				Owner  uuid.UUID `json:"owner"`
				Shared bool      `json:"shared"`
			}
			if err := json.Unmarshal(links, &ls); err != nil {
				return err
			}
			for _, l := range ls {
				b.Payables = append(b.Payables, port.LinkedPayable{ExtractionID: l.ID, OwnerID: l.Owner, Shared: l.Shared})
			}
			out = append(out, b)
		}
		return rows.Err()
	})
	return out, err
}

var _ port.Undisclosed = BookingReader{}

// UndisclosedDays implements port.Undisclosed: the per-day sums of the hidden bookings of the shared
// accounts the caller sees but does not own (finance_undisclosed_days; hide.go).
func (r BookingReader) UndisclosedDays(ctx context.Context, sc scope.Scope, since time.Time) ([]port.UndisclosedDay, error) {
	var from any
	if !since.IsZero() {
		from = since
	}
	var out []port.UndisclosedDay
	err := r.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT u.account_id, u.day, u.currency, u.amount::text FROM finance_undisclosed_days u
			JOIN accounts a ON a.id = u.account_id AND a.visibility = 'household'
			WHERE u.owner_id <> lh_user_id() AND ($1::date IS NULL OR u.day >= $1)
			ORDER BY u.day, u.account_id`, from)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (port.UndisclosedDay, error) {
			var d port.UndisclosedDay
			var amount string
			if err := row.Scan(&d.AccountID, &d.Day, &d.Currency, &amount); err != nil {
				return d, err
			}
			var err error
			d.Amount, err = parseDecimal(amount)
			return d, err
		})
		return err
	})
	return out, err
}

// BookingAccounts implements port.Bookings.
func (r BookingReader) BookingAccounts(ctx context.Context, sc scope.Scope) ([]port.AccountRef, error) {
	var out []port.AccountRef
	err := r.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, owner_id, name, COALESCE(bank_name, ''), right(COALESCE(iban, ''), 4),
				visibility = 'household' FROM accounts ORDER BY name, id`)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (port.AccountRef, error) {
			var a port.AccountRef
			err := r.Scan(&a.ID, &a.OwnerID, &a.Name, &a.BankName, &a.IBANTail, &a.Shared)
			return a, err
		})
		return err
	})
	return out, err
}
