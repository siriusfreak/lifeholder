package finance

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Debit watchdog (ARCHITECTURE.md §9.24). When bookings arrive, each new direct debit (a debit
// carrying a SEPA creditor id or a mandate reference) is judged against the account's history:
//
//   - new_creditor: no earlier booking on the account names this creditor;
//   - new_mandate: the creditor is known, the mandate reference is not;
//   - amount_jump: more than 1.5 × the median of the last (up to) six debits of the same mandate
//     (at least three); payment intermediaries (PayPal, Klarna) collect for many merchants, so
//     their amounts are not compared, but a new mandate of theirs still counts.
//
// The finding names the end of the refund right: booking day + 8 weeks for a debit under a mandate
// (§675x Abs. 2, 4 BGB), + 13 months without one (unauthorised, §675u, §676b Abs. 2 BGB). Only
// bookings from about when the guard started on the account are judged (watch_since, a week of
// bank lag before it), so a first import or a re-sync of history raises nothing.

// DebitReason says why a debit was flagged.
type DebitReason string

// Debit reasons.
const (
	DebitNewCreditor DebitReason = "new_creditor"
	DebitNewMandate  DebitReason = "new_mandate"
	DebitAmountJump  DebitReason = "amount_jump"
)

// Watchdog thresholds.
const (
	debitLag        = 7 // days of bank lag before watch_since that still count
	debitHistoryMax = 6
	debitHistoryMin = 3
	returnWeeks     = 8
	returnMonths    = 13
)

var jumpFactor = decimal.RequireFromString("1.5")

// DebitAlert is one finding as its viewers see it.
type DebitAlert struct {
	ID            uuid.UUID
	OwnerID       uuid.UUID
	Shared        bool
	AccountID     uuid.UUID
	AccountName   string
	TransactionID uuid.UUID
	BookingDate   time.Time
	Name          string
	Amount        decimal.Decimal
	Currency      string
	Median        *decimal.Decimal
	Reason        DebitReason
	ReturnBy      time.Time
	WithMandate   bool
	Dismissed     bool
	CreatedAt     time.Time
}

// debitTx is a debit as the watchdog judges it.
type debitTx struct {
	ID       uuid.UUID
	Date     time.Time
	Amount   decimal.Decimal
	Creditor string
	Mandate  string
	Name     string
	// Vis is the booking's visibility: an alert about a booking hidden from the other member
	// (hide.go) is private like the booking.
	Vis scope.Visibility
}

// before orders bookings by day, then id.
func (d debitTx) before(o debitTx) bool {
	if !d.Date.Equal(o.Date) {
		return d.Date.Before(o.Date)
	}
	return d.ID.String() < o.ID.String()
}

// intermediary reports whether a debit is collected by a payment provider for many merchants.
func intermediary(d debitTx) bool {
	if creditorInstitutions[strings.ToUpper(d.Creditor)] != "" {
		return true
	}
	n := strings.ToLower(d.Name)
	return strings.Contains(n, "paypal") || strings.Contains(n, "klarna")
}

// returnBy is the last day of the refund right.
func returnBy(d debitTx) time.Time {
	if d.Mandate != "" {
		return d.Date.AddDate(0, 0, 7*returnWeeks)
	}
	return d.Date.AddDate(0, returnMonths, 0)
}

// judgeDebit decides one debit against the account's other debits (history: every stored direct
// debit of the account, the new ones included). ok is false when nothing is wrong.
func judgeDebit(d debitTx, history []debitTx) (DebitReason, *decimal.Decimal, bool) {
	var earlier []debitTx
	for _, h := range history {
		if h.ID != d.ID && h.before(d) {
			earlier = append(earlier, h)
		}
	}
	if d.Creditor != "" && !slices.ContainsFunc(earlier, func(h debitTx) bool { return strings.EqualFold(h.Creditor, d.Creditor) }) {
		return DebitNewCreditor, nil, true
	}
	if d.Mandate != "" && !slices.ContainsFunc(earlier, func(h debitTx) bool {
		return h.Mandate == d.Mandate && strings.EqualFold(h.Creditor, d.Creditor)
	}) {
		if d.Creditor == "" {
			return DebitNewCreditor, nil, true
		}
		return DebitNewMandate, nil, true
	}
	if intermediary(d) {
		return "", nil, false
	}
	var same []decimal.Decimal
	for i := len(earlier) - 1; i >= 0 && len(same) < debitHistoryMax; i-- {
		h := earlier[i]
		if strings.EqualFold(h.Creditor, d.Creditor) && h.Mandate == d.Mandate {
			same = append(same, h.Amount.Abs())
		}
	}
	if len(same) < debitHistoryMin {
		return "", nil, false
	}
	m := medianOf(same)
	if d.Amount.Abs().GreaterThan(m.Mul(jumpFactor)) {
		return DebitAmountJump, &m, true
	}
	return "", nil, false
}

func medianOf(xs []decimal.Decimal) decimal.Decimal {
	s := slices.Clone(xs)
	slices.SortFunc(s, func(a, b decimal.Decimal) int { return a.Cmp(b) })
	n := len(s)
	if n%2 == 1 {
		return s[n/2]
	}
	return s[n/2-1].Add(s[n/2]).Div(decimal.NewFromInt(2)).Round(2)
}

// accountDebits are the direct debits stored on the account, by day.
func accountDebits(ctx context.Context, tx pgx.Tx, accountID uuid.UUID) ([]debitTx, error) {
	rows, err := tx.Query(ctx, `SELECT id, booking_date, amount::text, COALESCE(creditor_id, ''), COALESCE(mandate_ref, ''),
			COALESCE(NULLIF(counterparty, ''), display_name, ''), CASE WHEN hidden_by IS NOT NULL THEN 'private' ELSE visibility END
		FROM transactions WHERE account_id = $1 AND amount < 0
			AND (COALESCE(creditor_id, '') <> '' OR COALESCE(mandate_ref, '') <> '')
		ORDER BY booking_date, id`, accountID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (debitTx, error) {
		var d debitTx
		var amt, vis string
		if err := r.Scan(&d.ID, &d.Date, &amt, &d.Creditor, &d.Mandate, &d.Name, &vis); err != nil {
			return d, err
		}
		d.Vis = scope.Visibility(vis)
		d.Creditor, d.Mandate = strings.TrimSpace(d.Creditor), strings.TrimSpace(d.Mandate)
		var err error
		d.Amount, err = parseDecimal(amt)
		return d, err
	})
}

// watchDebits judges the debits among the bookings just stored on acct (ids), in the ingest's tx
// (the account owner's scope).
func (s *Service) watchDebits(ctx context.Context, tx pgx.Tx, acct Account, ids []uuid.UUID) error {
	if len(ids) == 0 {
		return nil
	}
	var since time.Time
	err := tx.QueryRow(ctx, `SELECT watch_since FROM finance_account_health WHERE account_id = $1`, acct.ID).Scan(&since)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // the guard has not seen the account yet: this is its first import
	}
	if err != nil {
		return err
	}
	from := time.Date(since.Year(), since.Month(), since.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, -debitLag)
	history, err := accountDebits(ctx, tx, acct.ID)
	if err != nil {
		return err
	}
	fresh := map[uuid.UUID]bool{}
	for _, id := range ids {
		fresh[id] = true
	}
	for _, d := range history {
		if !fresh[d.ID] || d.Date.Before(from) {
			continue
		}
		reason, median, ok := judgeDebit(d, history)
		if !ok {
			continue
		}
		due := returnBy(d)
		var id uuid.UUID
		err := tx.QueryRow(ctx, `INSERT INTO finance_debit_alerts (owner_id, household_id, visibility, account_id,
				transaction_id, reason, return_by, with_mandate, amount, median)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
			ON CONFLICT (transaction_id) DO NOTHING RETURNING id`,
			acct.OwnerID, acct.HouseholdID, string(d.Vis), acct.ID, d.ID, string(reason), due, d.Mandate != "",
			d.Amount.StringFixed(2), decimalText(median)).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		payload := map[string]any{"reason": string(reason), "return_by": due.Format(time.DateOnly),
			"amount": d.Amount.StringFixed(2), "currency": acct.Currency, "with_mandate": d.Mandate != ""}
		if err := s.publish(ctx, tx, subject{kind: SubjectTransaction, id: d.ID, owner: acct.OwnerID, hh: acct.HouseholdID,
			vis: d.Vis}, KindDebitAlert, "ingest", payload); err != nil {
			return err
		}
	}
	return nil
}

// maxDebitAlerts bounds the list (newest first).
const maxDebitAlerts = 50

// DebitAlerts lists the watchdog's findings visible to the caller: open ones, and dismissed ones
// when all is set.
func (s *Service) DebitAlerts(ctx context.Context, sc scope.Scope, all bool) ([]DebitAlert, error) {
	var out []DebitAlert
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT d.id, d.owner_id, d.visibility = 'household', d.account_id, a.name, d.transaction_id,
				t.booking_date, COALESCE(NULLIF(t.counterparty, ''), NULLIF(t.display_name, ''), t.merchant_name, ''),
				d.amount::text, t.currency, d.median::text, d.reason, d.return_by, d.with_mandate, d.status = 'dismissed',
				d.created_at
			FROM finance_debit_alerts d JOIN transactions t ON t.id = d.transaction_id JOIN accounts a ON a.id = d.account_id
			WHERE $1 OR d.status = 'open'
			ORDER BY d.status = 'dismissed', t.booking_date DESC, d.id LIMIT $2`, all, maxDebitAlerts)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var d DebitAlert
			var amount string
			var median *string
			var reason string
			if err := rows.Scan(&d.ID, &d.OwnerID, &d.Shared, &d.AccountID, &d.AccountName, &d.TransactionID, &d.BookingDate,
				&d.Name, &amount, &d.Currency, &median, &reason, &d.ReturnBy, &d.WithMandate, &d.Dismissed, &d.CreatedAt); err != nil {
				return err
			}
			d.Reason = DebitReason(reason)
			if d.Amount, err = parseDecimal(amount); err != nil {
				return err
			}
			if d.Median, err = scanDecimal(median); err != nil {
				return err
			}
			out = append(out, d)
		}
		return rows.Err()
	})
	return out, err
}

// DismissDebitAlert marks a finding as checked (the owner of the account only).
func (s *Service) DismissDebitAlert(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var owner uuid.UUID
		err := tx.QueryRow(ctx, `SELECT owner_id FROM finance_debit_alerts WHERE id = $1`, id).Scan(&owner)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if owner != sc.UserID {
			return ErrForbidden
		}
		_, err = tx.Exec(ctx, `UPDATE finance_debit_alerts SET status = 'dismissed' WHERE id = $1`, id)
		return err
	})
}
