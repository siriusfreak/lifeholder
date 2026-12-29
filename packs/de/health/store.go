package health

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Every query runs in the caller's scope and adds owner_id = lh_user_id(): health rows are private
// (CHECK), so RLS alone already hides the spouse's; the filter keeps the intent visible.

func getProfile(ctx context.Context, tx pgx.Tx) (Profile, error) {
	p := DefaultProfile()
	var m, d int16
	err := tx.QueryRow(ctx, `SELECT insurer_name, insurer_iban, member_no, watch_zusatz, bonus_programme,
			bonus_deadline_month, bonus_deadline_day, bonusheft FROM health_profiles WHERE owner_id = lh_user_id()`).
		Scan(&p.InsurerName, &p.InsurerIBAN, &p.MemberNo, &p.WatchZusatz, &p.BonusProgramme, &m, &d, &p.Bonusheft)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, nil
	}
	if err != nil {
		return Profile{}, err
	}
	p.BonusDeadlineMonth, p.BonusDeadlineDay, p.Saved = int(m), int(d), true
	return p, nil
}

func saveProfile(ctx context.Context, tx pgx.Tx, sc scope.Scope, p Profile) error {
	_, err := tx.Exec(ctx, `INSERT INTO health_profiles (owner_id, household_id, insurer_name, insurer_iban, watch_zusatz,
			bonus_programme, bonus_deadline_month, bonus_deadline_day, bonusheft, member_no)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		ON CONFLICT (owner_id) DO UPDATE SET insurer_name = EXCLUDED.insurer_name, insurer_iban = EXCLUDED.insurer_iban,
			member_no = EXCLUDED.member_no, watch_zusatz = EXCLUDED.watch_zusatz, bonus_programme = EXCLUDED.bonus_programme,
			bonus_deadline_month = EXCLUDED.bonus_deadline_month, bonus_deadline_day = EXCLUDED.bonus_deadline_day,
			bonusheft = EXCLUDED.bonusheft`,
		sc.UserID, sc.HouseholdID, p.InsurerName, p.InsurerIBAN, p.WatchZusatz, p.BonusProgramme, p.BonusDeadlineMonth,
		p.BonusDeadlineDay, p.Bonusheft, p.MemberNo)
	return err
}

const entryColumns = `id, kind, done_on, title, source, status, created_at`

func scanEntry(r pgx.Row) (Entry, error) {
	var e Entry
	var k string
	err := r.Scan(&e.ID, &k, &e.DoneOn, &e.Title, &e.Source, &e.Status, &e.CreatedAt)
	e.Kind = Kind(k)
	e.DoneOn = civil(e.DoneOn)
	return e, err
}

// listEntries returns the caller's entries with done_on in [from, to), oldest first.
func listEntries(ctx context.Context, tx pgx.Tx, from, to time.Time) ([]Entry, error) {
	rows, err := tx.Query(ctx, `SELECT `+entryColumns+` FROM health_bonus_entries
		WHERE owner_id = lh_user_id() AND done_on >= $1 AND done_on < $2 ORDER BY done_on, created_at, id`, from, to)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Entry, error) { return scanEntry(r) })
}

func getEntry(ctx context.Context, tx pgx.Tx, id uuid.UUID, lock bool) (Entry, error) {
	q := `SELECT ` + entryColumns + ` FROM health_bonus_entries WHERE id = $1 AND owner_id = lh_user_id()`
	if lock {
		q += ` FOR UPDATE`
	}
	e, err := scanEntry(tx.QueryRow(ctx, q, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Entry{}, ErrNotFound
	}
	return e, err
}

func insertEntry(ctx context.Context, tx pgx.Tx, sc scope.Scope, e Entry, ref string) (Entry, bool, error) {
	var refArg any
	if ref != "" {
		refArg = ref
	}
	out, err := scanEntry(tx.QueryRow(ctx, `INSERT INTO health_bonus_entries (owner_id, household_id, kind, done_on, title, source,
			calendar_ref, status) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		ON CONFLICT (owner_id, calendar_ref) WHERE calendar_ref IS NOT NULL DO NOTHING
		RETURNING `+entryColumns, sc.UserID, sc.HouseholdID, string(e.Kind), e.DoneOn, e.Title, e.Source, refArg, e.Status))
	if errors.Is(err, pgx.ErrNoRows) {
		return Entry{}, false, nil
	}
	return out, err == nil, err
}

func updateEntry(ctx context.Context, tx pgx.Tx, e Entry) error {
	_, err := tx.Exec(ctx, `UPDATE health_bonus_entries SET kind = $2, done_on = $3, title = $4, status = $5
		WHERE id = $1 AND owner_id = lh_user_id()`, e.ID, string(e.Kind), e.DoneOn, e.Title, e.Status)
	return err
}

func deleteEntry(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	_, err := tx.Exec(ctx, `DELETE FROM health_bonus_entries WHERE id = $1 AND owner_id = lh_user_id()`, id)
	return err
}

// dropStaleProposals deletes calendar proposals of [from, to) whose event is gone (keep: the refs
// still in the calendar). Confirmed and dismissed entries stay.
func dropStaleProposals(ctx context.Context, tx pgx.Tx, from, to time.Time, keep []string) (int64, error) {
	if keep == nil {
		keep = []string{}
	}
	tag, err := tx.Exec(ctx, `DELETE FROM health_bonus_entries WHERE owner_id = lh_user_id() AND source = 'calendar'
		AND status = 'proposed' AND done_on >= $1 AND done_on < $2 AND NOT (calendar_ref = ANY($3))`, from, to, keep)
	return tag.RowsAffected(), err
}

func getYear(ctx context.Context, tx pgx.Tx, year int) (BonusYear, error) {
	y := BonusYear{Year: year}
	var amount *string
	err := tx.QueryRow(ctx, `SELECT submitted_on, payout_amount::text, paid_on, payout_tx_ids, payout_manual
		FROM health_bonus_years WHERE owner_id = lh_user_id() AND year = $1`, year).
		Scan(&y.SubmittedOn, &amount, &y.PaidOn, &y.PayoutTxIDs, &y.PayoutManual)
	if errors.Is(err, pgx.ErrNoRows) {
		return y, nil
	}
	if err != nil {
		return BonusYear{}, err
	}
	if amount != nil {
		a := decimal.RequireFromString(*amount)
		y.PayoutAmount = &a
	}
	y.SubmittedOn, y.PaidOn = civilPtr(y.SubmittedOn), civilPtr(y.PaidOn)
	return y, nil
}

// saveYear upserts the year's row and returns its id.
func saveYear(ctx context.Context, tx pgx.Tx, sc scope.Scope, y BonusYear) (uuid.UUID, error) {
	var amount any
	if y.PayoutAmount != nil {
		amount = y.PayoutAmount.StringFixed(2)
	}
	ids := y.PayoutTxIDs
	if ids == nil {
		ids = []uuid.UUID{}
	}
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO health_bonus_years (owner_id, household_id, year, submitted_on, payout_amount, paid_on,
			payout_tx_ids, payout_manual) VALUES ($1, $2, $3, $4, $5::numeric, $6, $7, $8)
		ON CONFLICT (owner_id, year) DO UPDATE SET submitted_on = EXCLUDED.submitted_on, payout_amount = EXCLUDED.payout_amount,
			paid_on = EXCLUDED.paid_on, payout_tx_ids = EXCLUDED.payout_tx_ids, payout_manual = EXCLUDED.payout_manual
		RETURNING id`, sc.UserID, sc.HouseholdID, y.Year, y.SubmittedOn, amount, y.PaidOn, ids, y.PayoutManual).Scan(&id)
	return id, err
}

// listPaidYears returns the caller's years with a payout (for health/port).
func listPaidYears(ctx context.Context, tx pgx.Tx, year int) ([]BonusYear, error) {
	rows, err := tx.Query(ctx, `SELECT year FROM health_bonus_years WHERE owner_id = lh_user_id() AND payout_amount IS NOT NULL
		AND extract(year FROM paid_on) = $1 ORDER BY year`, year)
	if err != nil {
		return nil, err
	}
	years, err := pgx.CollectRows(rows, pgx.RowTo[int16])
	if err != nil {
		return nil, err
	}
	out := make([]BonusYear, 0, len(years))
	for _, y := range years {
		by, err := getYear(ctx, tx, int(y))
		if err != nil {
			return nil, err
		}
		out = append(out, by)
	}
	return out, nil
}

// userGivenName is the first word of the caller's display name (folded), or "" when shorter than
// three letters: it names the person in a joint-account booking's purpose.
func userGivenName(ctx context.Context, tx pgx.Tx) (string, error) {
	var n string
	if err := tx.QueryRow(ctx, `SELECT display_name FROM users WHERE id = lh_user_id()`).Scan(&n); err != nil {
		return "", err
	}
	ws := words(n)
	if len(ws) == 0 || len([]rune(ws[0])) < 3 {
		return "", nil
	}
	return ws[0], nil
}

func userLocale(ctx context.Context, tx pgx.Tx) (string, error) {
	var l string
	err := tx.QueryRow(ctx, `SELECT locale FROM users WHERE id = lh_user_id()`).Scan(&l)
	if l != "ru" {
		l = "en"
	}
	return l, err
}

func civil(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

func civilPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	c := civil(*t)
	return &c
}
