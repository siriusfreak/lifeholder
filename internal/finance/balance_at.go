package finance

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Balances on a date (ADR 0006 §5). An account's balance at the end of a day is, in this order:
//
//  1. a value a person entered for that day or took from the bank's annual statement
//     (balance_statements): it always wins;
//  2. the bank's reported balance (accounts.balance at balance_at) walked to the day with the
//     bookings in between, exactly as net worth walks it (networth balanceOn): duplicates count in
//     no balance, and the bookings of a shared account that its owner hid from the caller count
//     through their per-day sums (finance_undisclosed_days). Its origin is provider when the
//     bank's balance is of that day, computed otherwise;
//  3. for an account without a reported balance, the newest entered or statement value before
//     the day, walked the same way (computed);
//  4. otherwise unknown: never a guess.
//
// Amounts are in the account's currency. Everything is read in the caller's scope.

// Balances implements port.BalanceReader and port.Statements.
type Balances struct{ db DB }

var (
	_ port.BalanceReader = Balances{}
	_ port.Statements    = Balances{}
)

// NewBalances builds the reader.
func NewBalances(db DB) Balances { return Balances{db: db} }

// duplicateCategory is the category of a booking that duplicates another (§9.15): it counts in no
// balance (networth's duplicateCategory).
const duplicateCategory = catDuplicate

// balanceAtSQL values every account visible to the caller ($2 NULL) or one ($2) at the end of $1.
// anchor_at is the day the walk starts from: the bank's balance date (the day asked for when the
// bank gave none), else the newest statement before the day for an account without a balance. A
// private account takes only its owner's values: one another member entered while it was shared
// (theirs, so its visibility did not follow the account's) never overrides the owner's figure.
const balanceAtSQL = `WITH acc AS (
	SELECT a.id, a.owner_id, a.name, a.kind, a.currency, a.visibility = 'household' AS shared,
		a.balance, a.balance_at, s.id AS st_id, s.amount AS st_amount, s.currency AS st_currency, s.origin AS st_origin,
		anc.id AS anc_id, anc.amount AS anc_amount,
		CASE WHEN a.balance IS NOT NULL THEN COALESCE(a.balance_at, $1::date) ELSE anc.on_date END AS anchor_at
	FROM accounts a
	LEFT JOIN balance_statements s ON s.subject_kind = 'account' AND s.subject_id = a.id AND s.on_date = $1::date
		AND (a.visibility = 'household' OR s.owner_id = a.owner_id)
	LEFT JOIN LATERAL (SELECT x.id, x.amount, x.on_date FROM balance_statements x
		WHERE x.subject_kind = 'account' AND x.subject_id = a.id AND x.on_date < $1::date
			AND (a.visibility = 'household' OR x.owner_id = a.owner_id)
		ORDER BY x.on_date DESC LIMIT 1) anc ON a.balance IS NULL
	WHERE ($2::uuid IS NULL OR a.id = $2::uuid)
)
SELECT acc.id, acc.owner_id, acc.name, acc.kind, acc.currency, acc.shared, acc.balance::text, acc.balance_at, acc.anchor_at,
	acc.st_id, acc.st_amount::text, acc.st_currency, acc.st_origin, acc.anc_id, acc.anc_amount::text,
	(SELECT COALESCE(sum(CASE WHEN t.booking_date > $1::date AND t.booking_date <= acc.anchor_at THEN -t.amount
			WHEN t.booking_date > acc.anchor_at AND t.booking_date <= $1::date THEN t.amount END), 0)
		FROM transactions t WHERE t.account_id = acc.id AND COALESCE(t.category_key, '') <> $3)::text,
	(SELECT COALESCE(sum(CASE WHEN u.day > $1::date AND u.day <= acc.anchor_at THEN -u.amount
			WHEN u.day > acc.anchor_at AND u.day <= $1::date THEN u.amount END), 0)
		FROM finance_undisclosed_days u WHERE u.account_id = acc.id AND acc.shared AND u.owner_id <> lh_user_id())::text
FROM acc ORDER BY acc.name, acc.id`

// BalanceAt implements port.BalanceReader.
func (b Balances) BalanceAt(ctx context.Context, sc scope.Scope, account uuid.UUID, on time.Time) (port.Balance, error) {
	out, err := b.balances(ctx, sc, &account, on)
	if err != nil {
		return port.Balance{}, err
	}
	if len(out) == 0 {
		return port.Balance{}, ErrNotFound
	}
	return out[0], nil
}

// BalancesAt implements port.BalanceReader.
func (b Balances) BalancesAt(ctx context.Context, sc scope.Scope, on time.Time) ([]port.Balance, error) {
	return b.balances(ctx, sc, nil, on)
}

func (b Balances) balances(ctx context.Context, sc scope.Scope, account *uuid.UUID, on time.Time) ([]port.Balance, error) {
	day := balanceDay(on)
	var out []port.Balance
	err := b.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, balanceAtSQL, day, account, duplicateCategory)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r balanceRow
			if err := rows.Scan(&r.id, &r.owner, &r.name, &r.kind, &r.currency, &r.shared, &r.balance, &r.balanceAt, &r.anchorAt,
				&r.stID, &r.stAmount, &r.stCurrency, &r.stOrigin, &r.ancID, &r.ancAmount, &r.walk, &r.undisclosed); err != nil {
				return err
			}
			bal, err := r.value(day)
			if err != nil {
				return err
			}
			out = append(out, bal)
		}
		return rows.Err()
	})
	return out, err
}

type balanceRow struct {
	id, owner            uuid.UUID
	name, kind, currency string
	shared               bool
	balance              *string
	balanceAt, anchorAt  *time.Time
	stID, ancID          *uuid.UUID
	stAmount, stCurrency *string
	stOrigin, ancAmount  *string
	walk, undisclosed    string
}

// value is the row's balance on day (see the order at the top of the file).
func (r balanceRow) value(day time.Time) (port.Balance, error) {
	out := port.Balance{AccountID: r.id, OwnerID: r.owner, Name: r.name, Kind: r.kind, Currency: r.currency, Shared: r.shared,
		On: day}
	if r.stID != nil && r.stAmount != nil && r.stOrigin != nil {
		a, err := parseDecimal(*r.stAmount)
		if err != nil {
			return out, err
		}
		out.Amount, out.Origin, out.StatementID = &a, *r.stOrigin, r.stID
		if r.stCurrency != nil {
			out.Currency = *r.stCurrency
		}
		return out, nil
	}
	var anchor decimal.Decimal
	switch {
	case r.balance != nil:
		a, err := parseDecimal(*r.balance)
		if err != nil {
			return out, err
		}
		anchor = a
	case r.ancID != nil && r.ancAmount != nil:
		a, err := parseDecimal(*r.ancAmount)
		if err != nil {
			return out, err
		}
		anchor = a
	default:
		out.Origin, out.Reason = port.OriginUnknown, port.ReasonNoBalance
		return out, nil
	}
	walk, err := parseDecimal(r.walk)
	if err != nil {
		return out, err
	}
	hidden, err := parseDecimal(r.undisclosed)
	if err != nil {
		return out, err
	}
	v := anchor.Add(walk).Add(hidden)
	out.Amount = &v
	out.Origin = port.OriginComputed
	if r.balance != nil && r.balanceAt != nil && balanceDay(*r.balanceAt).Equal(day) {
		out.Origin = port.OriginProvider
	}
	if out.Origin == port.OriginComputed && r.anchorAt != nil {
		at := balanceDay(*r.anchorAt)
		out.AnchorOn = &at
	}
	return out, nil
}

// balanceDay is t's calendar day as UTC midnight.
func balanceDay(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

// ---- entered and statement values (balance_statements) ----

const statementColumns = `id, owner_id, visibility = 'household', subject_kind, subject_id, on_date, amount::text, currency, origin,
	document_id, COALESCE(note, '')`

func scanStatement(row pgx.Row) (port.Statement, error) {
	var st port.Statement
	var amount string
	if err := row.Scan(&st.ID, &st.OwnerID, &st.Shared, &st.SubjectKind, &st.SubjectID, &st.On, &amount, &st.Currency,
		&st.Origin, &st.DocumentID, &st.Note); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return st, ErrNotFound
		}
		return st, err
	}
	var err error
	st.Amount, err = parseDecimal(amount)
	st.On = balanceDay(st.On)
	return st, err
}

// StatementsAt implements port.Statements: the values of day on the caller sees, by subject.
func (b Balances) StatementsAt(ctx context.Context, sc scope.Scope, on time.Time) ([]port.Statement, error) {
	var out []port.Statement
	err := b.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+statementColumns+` FROM balance_statements WHERE on_date = $1
			ORDER BY subject_kind, subject_id`, balanceDay(on))
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (port.Statement, error) { return scanStatement(r) })
		return err
	})
	return out, err
}

// statementBound is the largest value a statement holds (the column's CHECK).
var statementBound = decimal.NewFromInt(1_000_000_000)

// validStatement checks a value before it is stored.
func validStatement(in port.Statement) error {
	switch {
	case in.SubjectKind != port.SubjectBankAccount && in.SubjectKind != port.SubjectBrokerAccount:
		return fmt.Errorf("%w: subject kind %q", ErrInvalid, in.SubjectKind)
	case in.SubjectID == uuid.Nil:
		return fmt.Errorf("%w: subject", ErrInvalid)
	case in.Origin != port.OriginEntered && in.Origin != port.OriginStatement:
		return fmt.Errorf("%w: origin %q", ErrInvalid, in.Origin)
	case in.On.Year() < 2000 || in.On.Year() > 2100:
		return fmt.Errorf("%w: day", ErrInvalid)
	case in.Amount.Abs().GreaterThan(statementBound) || !in.Amount.Equal(in.Amount.Round(2)):
		return fmt.Errorf("%w: amount", ErrInvalid)
	case in.Currency != "" && !currencyCode(in.Currency):
		return fmt.Errorf("%w: currency", ErrInvalid)
	case utf8.RuneCountInString(strings.TrimSpace(in.Note)) > 300:
		return fmt.Errorf("%w: note", ErrInvalid)
	}
	return nil
}

func currencyCode(s string) bool {
	if len(s) != 3 {
		return false
	}
	for _, r := range s {
		if r < 'A' || r > 'Z' {
			return false
		}
	}
	return true
}

// PutStatement stores the caller's value for a subject and day, replacing the value of that day
// the caller owns. A bank account's value takes the account's visibility (the caller must see the
// account) and follows it when the account is shared or unshared (setAccountVisibility); a broker
// account's takes in.Shared, which the caller reads from invest in the same scope (finance cannot
// check that the caller sees the broker account, so the readers apply a private broker account's
// values only when they are its owner's). A value of that day the other member stored is theirs:
// ErrForbidden.
func (b Balances) PutStatement(ctx context.Context, sc scope.Scope, in port.Statement) (port.Statement, error) {
	if err := validStatement(in); err != nil {
		return port.Statement{}, err
	}
	if in.Currency == "" {
		in.Currency = "EUR"
	}
	var note any
	if n := strings.TrimSpace(in.Note); n != "" {
		note = n
	}
	var out port.Statement
	err := b.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		shared := in.Shared
		if in.SubjectKind == port.SubjectBankAccount {
			if err := tx.QueryRow(ctx, `SELECT visibility = 'household' FROM accounts WHERE id = $1`, in.SubjectID).
				Scan(&shared); errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			} else if err != nil {
				return err
			}
		}
		vis := scope.Private
		if shared {
			vis = scope.Household
		}
		// The day's value of another member is theirs (the update policy would refuse it anyway).
		var owner uuid.UUID
		err := tx.QueryRow(ctx, `SELECT owner_id FROM balance_statements WHERE subject_kind = $1 AND subject_id = $2
			AND on_date = $3`, in.SubjectKind, in.SubjectID, balanceDay(in.On)).Scan(&owner)
		switch {
		case err == nil && owner != sc.UserID:
			return ErrForbidden
		case err != nil && !errors.Is(err, pgx.ErrNoRows):
			return err
		}
		out, err = scanStatement(tx.QueryRow(ctx, `INSERT INTO balance_statements (owner_id, household_id, visibility,
				subject_kind, subject_id, on_date, amount, currency, origin, document_id, note)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
			ON CONFLICT (household_id, subject_kind, subject_id, on_date) DO UPDATE SET visibility = EXCLUDED.visibility,
				amount = EXCLUDED.amount, currency = EXCLUDED.currency, origin = EXCLUDED.origin,
				document_id = EXCLUDED.document_id, note = EXCLUDED.note
			WHERE balance_statements.owner_id = lh_user_id()
			RETURNING `+statementColumns,
			sc.UserID, sc.HouseholdID, string(vis), in.SubjectKind, in.SubjectID, balanceDay(in.On), in.Amount, in.Currency, in.Origin,
			in.DocumentID, note))
		if errors.Is(err, ErrNotFound) {
			return ErrForbidden // the other member stored the day's value meanwhile
		}
		return err
	})
	return out, err
}

// DeleteStatement removes one of the caller's values.
func (b Balances) DeleteStatement(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	return b.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM balance_statements WHERE id = $1 AND owner_id = lh_user_id()`, id)
		if err == nil && tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return err
	})
}
