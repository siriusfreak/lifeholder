package finance

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Summary is the KPI row and category breakdown of a period. Sums are EUR bookings only;
// transfers between own accounts count neither as income nor as spending.
type Summary struct {
	From, To time.Time
	Income   decimal.Decimal
	Expenses decimal.Decimal
	// Internal is the money that left an account for another own account or a broker in the
	// period (positive): paired and excluded from income and spending. Duplicates do not count.
	Internal     decimal.Decimal
	Transactions int64
	Review       int64
	TaxRelevant  int64
	ByCategory   []CategorySum
}

// CategorySum is the spending (negative) of one top-level category ("" = not categorised yet).
type CategorySum struct {
	Category string
	Amount   decimal.Decimal
	Count    int64
}

// SummaryFilter narrows the period totals the way TxFilter narrows the list (zero = no filter).
type SummaryFilter struct {
	AccountID *uuid.UUID
	Category  string // a parent key includes its children
	TaxTag    TaxTag
	Query     string
}

// Summary computes the totals of [from, to] in the list scope, narrowed by f. The review count
// is the whole queue of the scope: it ignores the period and f.
func (s *Service) Summary(ctx context.Context, sc scope.Scope, ls ListScope, from, to time.Time, f SummaryFilter) (Summary, error) {
	if !ls.Valid() || to.Before(from) || (f.TaxTag != "" && !knownTaxTag(f.TaxTag)) {
		return Summary{}, fmt.Errorf("%w: period, scope or filter", ErrInvalid)
	}
	out := Summary{From: from, To: to}
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		// «Mine» counts what is the caller's: their bookings, and a part of a split the caller is
		// named for (a part named for the other member is theirs).
		const where = `($1 = 'all' OR ($1 = 'mine' AND ` + splitPerson + ` = lh_user_id())
			OR ($1 = 'household' AND t.visibility = 'household' AND t.hidden_by IS NULL))`
		// $4..$7: the same filters as listTransactions; the category is the story's purchase's for
		// a booking that nets against it (stories_summary.go).
		const filtered = ` AND ($4::uuid IS NULL OR t.account_id = $4)
			AND ($5 = '' OR ` + splitCategory + ` = $5 OR ` + splitCategory + ` LIKE $5 || '.%')
			AND ($6 = '' OR ` + splitTaxTag + ` = $6)
			AND ($7 = '' OR t.counterparty ILIKE $7 OR t.purpose ILIKE $7 OR t.merchant_name ILIKE $7)`
		args := []any{string(ls.orAll()), from, to, f.AccountID, f.Category, string(f.TaxTag), likePattern(f.Query)}
		var income, expenses, internal string
		// Stories count net: a reimbursement, a refund or a P2P reversal is no income; it nets
		// against its purchase's spending (stories_summary.go).
		// Money out under an income category takes back income (incomeBack); it is no expense.
		if err := tx.QueryRow(ctx, `SELECT COALESCE(sum(`+splitAmount+`) FILTER (WHERE (t.amount > 0 AND NOT t.is_transfer
					AND NOT `+storyMember+`) OR `+incomeBack+`), 0)::text,
				COALESCE(sum(`+splitAmount+`) FILTER (WHERE `+storySpending+` AND NOT `+incomeBack+`), 0)::text,
				COALESCE(-sum(t.amount) FILTER (WHERE t.amount < 0 AND t.is_transfer
					AND t.category_key IS DISTINCT FROM 'transfers.duplicate'), 0)::text, count(DISTINCT t.id),
				count(DISTINCT t.id) FILTER (WHERE `+splitTaxTag+` IS NOT NULL)
			FROM transactions t`+storyJoin+splitJoin+` WHERE `+where+` AND t.booking_date BETWEEN $2 AND $3 AND t.currency = 'EUR'`+filtered,
			args...).Scan(&income, &expenses, &internal, &out.Transactions, &out.TaxRelevant); err != nil {
			return err
		}
		var err error
		if out.Internal, err = parseDecimal(internal); err != nil {
			return err
		}
		if out.Income, err = parseDecimal(income); err != nil {
			return err
		}
		if out.Expenses, err = parseDecimal(expenses); err != nil {
			return err
		}
		const whereTx = `($1 = 'all' OR ($1 = 'mine' AND t.owner_id = lh_user_id())
			OR ($1 = 'household' AND t.visibility = 'household' AND t.hidden_by IS NULL))`
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM transactions t WHERE `+whereTx+` AND `+awaitingCategory,
			string(ls.orAll())).Scan(&out.Review); err != nil {
			return err
		}
		// Spending only: an uncategorised salary must not cancel out the uncategorised purchases of
		// the same bucket (the overview's "spending by category" showed nothing for a fresh import).
		rows, err := tx.Query(ctx, `SELECT COALESCE(split_part(`+splitCategory+`, '.', 1), ''), sum(`+splitAmount+`)::text,
				count(DISTINCT t.id)
			FROM transactions t`+storyJoin+splitJoin+` WHERE `+where+` AND t.booking_date BETWEEN $2 AND $3 AND t.currency = 'EUR'
				AND `+storySpending+` AND NOT `+incomeBack+filtered+`
			GROUP BY 1 ORDER BY sum(`+splitAmount+`)`, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var cs CategorySum
			var amount string
			if err := rows.Scan(&cs.Category, &amount, &cs.Count); err != nil {
				return err
			}
			if cs.Amount, err = parseDecimal(amount); err != nil {
				return err
			}
			out.ByCategory = append(out.ByCategory, cs)
		}
		return rows.Err()
	})
	return out, err
}

// TaxReader implements port.TaxReader over the service's database.
type TaxReader struct{ db DB }

var _ port.TaxReader = TaxReader{}

// NewTaxReader builds the reader for the tax module.
func NewTaxReader(db DB) TaxReader { return TaxReader{db: db} }

func yearRange(year int) (time.Time, time.Time, error) {
	if year < 2000 || year > 2100 {
		return time.Time{}, time.Time{}, fmt.Errorf("%w: year", ErrInvalid)
	}
	return time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(year+1, 1, 1, 0, 0, 0, 0, time.UTC), nil
}

// Totals implements port.TaxReader.
func (r TaxReader) Totals(ctx context.Context, sc scope.Scope, year int, categoryKeys []string) ([]port.CategoryTotal, error) {
	from, to, err := yearRange(year)
	if err != nil {
		return nil, err
	}
	for _, k := range categoryKeys {
		if _, ok := LookupCategory(k); !ok {
			return nil, fmt.Errorf("%w: unknown category %q", ErrInvalid, k)
		}
	}
	var out []port.CategoryTotal
	err = r.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var rows pgx.Rows
		var err error
		if len(categoryKeys) == 0 {
			rows, err = tx.Query(ctx, `SELECT COALESCE(sp.category_key, t.category_key), t.owner_id,
					t.visibility = 'household' AND t.hidden_by IS NULL, sum(COALESCE(sp.amount, t.amount))::text, count(DISTINCT t.id)
				FROM transactions t LEFT JOIN finance_tx_split_parts sp ON sp.tx_id = t.id
				WHERE t.category_key IS NOT NULL AND t.booking_date >= $1 AND t.booking_date < $2
				  AND t.currency = 'EUR' AND NOT t.is_transfer
				GROUP BY 1, 2, 3 ORDER BY 1, 2, 3`, from, to)
		} else {
			rows, err = tx.Query(ctx, `SELECT k.key, t.owner_id, t.visibility = 'household' AND t.hidden_by IS NULL,
					sum(COALESCE(sp.amount, t.amount))::text, count(DISTINCT t.id)
				FROM unnest($3::text[]) AS k(key)
				CROSS JOIN transactions t LEFT JOIN finance_tx_split_parts sp ON sp.tx_id = t.id
				WHERE (COALESCE(sp.category_key, t.category_key) = k.key OR COALESCE(sp.category_key, t.category_key) LIKE k.key || '.%')
				  AND t.booking_date >= $1 AND t.booking_date < $2 AND t.currency = 'EUR' AND NOT t.is_transfer
				GROUP BY 1, 2, 3 ORDER BY 1, 2, 3`, from, to, categoryKeys)
		}
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var ct port.CategoryTotal
			var amount string
			if err := rows.Scan(&ct.CategoryKey, &ct.OwnerID, &ct.Shared, &amount, &ct.Count); err != nil {
				return err
			}
			if ct.Amount, err = parseDecimal(amount); err != nil {
				return err
			}
			out = append(out, ct)
		}
		return rows.Err()
	})
	return out, err
}

// ListTaxRelevant implements port.TaxReader.
func (r TaxReader) ListTaxRelevant(ctx context.Context, sc scope.Scope, year int) ([]port.TaxRelevantTx, error) {
	from, to, err := yearRange(year)
	if err != nil {
		return nil, err
	}
	var out []port.TaxRelevantTx
	err = r.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		// A split booking is listed once per tagged part, with the part's amount and category (§9.47).
		rows, err := tx.Query(ctx, `SELECT t.id, t.owner_id, t.account_id, t.visibility = 'household' AND t.hidden_by IS NULL,
				t.booking_date,
				COALESCE(sp.amount, t.amount)::text, t.currency, t.counterparty, COALESCE(t.counterparty_iban, ''), t.purpose,
				COALESCE(sp.category_key, t.category_key, ''), COALESCE(sp.tax_tag, t.tax_tag),
				COALESCE(t.category_source, ''), COALESCE(t.category_confidence, 0)::float8
			FROM transactions t LEFT JOIN finance_tx_split_parts sp ON sp.tx_id = t.id
			WHERE COALESCE(sp.tax_tag, t.tax_tag) IS NOT NULL AND t.booking_date >= $1 AND t.booking_date < $2 AND NOT t.is_transfer
			ORDER BY t.booking_date, t.id, sp.position`, from, to)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var t port.TaxRelevantTx
			var amount string
			if err := rows.Scan(&t.ID, &t.OwnerID, &t.AccountID, &t.Shared, &t.BookingDate, &amount, &t.Currency,
				&t.Counterparty, &t.CounterpartyIBAN, &t.Purpose, &t.CategoryKey, &t.TaxTag, &t.CategorySource,
				&t.Confidence); err != nil {
				return err
			}
			if t.Amount, err = parseDecimal(amount); err != nil {
				return err
			}
			t.Confirmed = t.CategorySource == string(SourceUser) || t.CategorySource == string(SourceUserRule) ||
				t.CategorySource == string(SourceSplit)
			out = append(out, t)
		}
		return rows.Err()
	})
	return out, err
}
