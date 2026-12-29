package budget

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Every query runs in the caller's scope; RLS decides what is visible (household rows to both
// members, private rows to their owner) and the co-owned policies let either member change a
// household envelope, pot or the settings.

func getSettings(ctx context.Context, tx pgx.Tx) (Settings, error) {
	s := DefaultSettings()
	var day int16
	err := tx.QueryRow(ctx, `SELECT period_mode, anchor_day, payday_person_id, learned_on FROM budget_settings
		WHERE household_id = lh_household_id()`).Scan(&s.Mode, &day, &s.PaydayPerson, &s.LearnedOn)
	if errors.Is(err, pgx.ErrNoRows) {
		return s, nil
	}
	if err != nil {
		return Settings{}, err
	}
	s.AnchorDay, s.Saved = int(day), true
	s.LearnedOn = civilPtr(s.LearnedOn)
	return s, nil
}

// saveSettings upserts the household's row (either member; the first one to save owns it).
func saveSettings(ctx context.Context, tx pgx.Tx, sc scope.Scope, s Settings) error {
	_, err := tx.Exec(ctx, `INSERT INTO budget_settings (owner_id, household_id, period_mode, anchor_day, payday_person_id, learned_on)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (household_id) DO UPDATE SET period_mode = EXCLUDED.period_mode, anchor_day = EXCLUDED.anchor_day,
			payday_person_id = EXCLUDED.payday_person_id, learned_on = EXCLUDED.learned_on`,
		sc.UserID, sc.HouseholdID, s.Mode, s.AnchorDay, s.PaydayPerson, s.LearnedOn)
	return err
}

// setLearnedAnchor stores the pay day the payday person's run learnt, only while they still are it and
// only when it changed (learned_on is when it was last learnt differently), so a daily run is quiet.
func setLearnedAnchor(ctx context.Context, tx pgx.Tx, person uuid.UUID, day int, on time.Time) (bool, error) {
	tag, err := tx.Exec(ctx, `UPDATE budget_settings SET anchor_day = $2, learned_on = $3
		WHERE household_id = lh_household_id() AND period_mode = 'payday' AND payday_person_id = $1
			AND (anchor_day <> $2 OR learned_on IS NULL)`, person, day, on)
	return tag.RowsAffected() > 0, err
}

func householdMembers(ctx context.Context, tx pgx.Tx) ([]uuid.UUID, error) {
	rows, err := tx.Query(ctx, `SELECT id FROM users WHERE household_id = lh_household_id() ORDER BY id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

func userLocale(ctx context.Context, tx pgx.Tx) (string, error) {
	var l string
	err := tx.QueryRow(ctx, `SELECT locale FROM users WHERE id = lh_user_id()`).Scan(&l)
	if l != "ru" {
		l = "en"
	}
	return l, err
}

// ---- envelopes ----

const envelopeColumns = `id, owner_id, visibility, category_key, amount::text, rollover, source, since`

func scanEnvelope(r pgx.Row) (Envelope, error) {
	var e Envelope
	var vis, amount string
	if err := r.Scan(&e.ID, &e.OwnerID, &vis, &e.CategoryKey, &amount, &e.Rollover, &e.Source, &e.Since); err != nil {
		return Envelope{}, err
	}
	e.Visibility, e.Amount, e.Since = scope.Visibility(vis), decimal.RequireFromString(amount), civil(e.Since)
	return e, nil
}

func listEnvelopes(ctx context.Context, tx pgx.Tx) ([]Envelope, error) {
	rows, err := tx.Query(ctx, `SELECT `+envelopeColumns+` FROM budget_envelopes
		ORDER BY visibility, category_key, id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Envelope, error) { return scanEnvelope(r) })
}

func getEnvelope(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Envelope, error) {
	e, err := scanEnvelope(tx.QueryRow(ctx, `SELECT `+envelopeColumns+` FROM budget_envelopes WHERE id = $1 FOR UPDATE`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Envelope{}, ErrNotFound
	}
	return e, err
}

func insertEnvelope(ctx context.Context, tx pgx.Tx, sc scope.Scope, e Envelope) (Envelope, error) {
	out, err := scanEnvelope(tx.QueryRow(ctx, `INSERT INTO budget_envelopes (owner_id, household_id, visibility, category_key,
			amount, rollover, source, since) VALUES ($1, $2, $3, $4, $5::numeric, $6, $7, $8) RETURNING `+envelopeColumns,
		sc.UserID, sc.HouseholdID, string(e.Visibility), e.CategoryKey, e.Amount.StringFixed(2), e.Rollover, e.Source, e.Since))
	if isUnique(err) {
		return Envelope{}, ErrConflict
	}
	return out, err
}

func updateEnvelope(ctx context.Context, tx pgx.Tx, e Envelope) (Envelope, error) {
	out, err := scanEnvelope(tx.QueryRow(ctx, `UPDATE budget_envelopes SET amount = $2::numeric, rollover = $3, source = $4
		WHERE id = $1 RETURNING `+envelopeColumns, e.ID, e.Amount.StringFixed(2), e.Rollover, e.Source))
	if errors.Is(err, pgx.ErrNoRows) {
		return Envelope{}, ErrNotFound
	}
	return out, err
}

func deleteEnvelope(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
	tag, err := tx.Exec(ctx, `DELETE FROM budget_envelopes WHERE id = $1`, id)
	return tag.RowsAffected() > 0, err
}

// ---- pots ----

const potColumns = `id, owner_id, visibility, name, target::text, target_date, monthly::text, account_id, archived`

func scanPot(r pgx.Row) (Pot, error) {
	var p Pot
	var vis, target string
	var monthly *string
	if err := r.Scan(&p.ID, &p.OwnerID, &vis, &p.Name, &target, &p.TargetDate, &monthly, &p.AccountID, &p.Archived); err != nil {
		return Pot{}, err
	}
	p.Visibility, p.Target, p.TargetDate = scope.Visibility(vis), decimal.RequireFromString(target), civilPtr(p.TargetDate)
	if monthly != nil {
		m := decimal.RequireFromString(*monthly)
		p.Monthly = &m
	}
	return p, nil
}

func listPots(ctx context.Context, tx pgx.Tx) ([]Pot, error) {
	rows, err := tx.Query(ctx, `SELECT `+potColumns+` FROM budget_pots ORDER BY archived, created_at, id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Pot, error) { return scanPot(r) })
}

func getPot(ctx context.Context, tx pgx.Tx, id uuid.UUID, lock bool) (Pot, error) {
	q := `SELECT ` + potColumns + ` FROM budget_pots WHERE id = $1`
	if lock {
		q += ` FOR UPDATE`
	}
	p, err := scanPot(tx.QueryRow(ctx, q, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Pot{}, ErrNotFound
	}
	return p, err
}

func monthlyArg(m *decimal.Decimal) any {
	if m == nil {
		return nil
	}
	return m.StringFixed(2)
}

func insertPot(ctx context.Context, tx pgx.Tx, sc scope.Scope, p Pot) (Pot, error) {
	out, err := scanPot(tx.QueryRow(ctx, `INSERT INTO budget_pots (owner_id, household_id, visibility, name, target, target_date,
			monthly, account_id) VALUES ($1, $2, $3, $4, $5::numeric, $6, $7::numeric, $8) RETURNING `+potColumns,
		sc.UserID, sc.HouseholdID, string(p.Visibility), p.Name, p.Target.StringFixed(2), p.TargetDate, monthlyArg(p.Monthly), p.AccountID))
	if isUnique(err) {
		return Pot{}, ErrConflict
	}
	return out, err
}

func updatePot(ctx context.Context, tx pgx.Tx, p Pot) (Pot, error) {
	out, err := scanPot(tx.QueryRow(ctx, `UPDATE budget_pots SET name = $2, target = $3::numeric, target_date = $4,
			monthly = $5::numeric, account_id = $6, archived = $7 WHERE id = $1 RETURNING `+potColumns,
		p.ID, p.Name, p.Target.StringFixed(2), p.TargetDate, monthlyArg(p.Monthly), p.AccountID, p.Archived))
	if errors.Is(err, pgx.ErrNoRows) {
		return Pot{}, ErrNotFound
	}
	if isUnique(err) {
		return Pot{}, ErrConflict
	}
	return out, err
}

func deletePot(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
	tag, err := tx.Exec(ctx, `DELETE FROM budget_pots WHERE id = $1`, id)
	return tag.RowsAffected() > 0, err
}

// moveTotals sums the visible moves per pot.
func moveTotals(ctx context.Context, tx pgx.Tx) (map[uuid.UUID]decimal.Decimal, error) {
	rows, err := tx.Query(ctx, `SELECT pot_id, sum(amount)::text FROM budget_pot_moves GROUP BY pot_id`)
	if err != nil {
		return nil, err
	}
	out := map[uuid.UUID]decimal.Decimal{}
	_, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (struct{}, error) {
		var id uuid.UUID
		var s string
		if err := r.Scan(&id, &s); err != nil {
			return struct{}{}, err
		}
		out[id] = decimal.RequireFromString(s)
		return struct{}{}, nil
	})
	return out, err
}

const moveColumns = `id, pot_id, owner_id, day, amount::text, note`

func scanMove(r pgx.Row) (Move, error) {
	var m Move
	var amount string
	if err := r.Scan(&m.ID, &m.PotID, &m.OwnerID, &m.Day, &amount, &m.Note); err != nil {
		return Move{}, err
	}
	m.Amount, m.Day = decimal.RequireFromString(amount), civil(m.Day)
	return m, nil
}

// recentMoves returns up to perPot newest moves of each visible pot.
func recentMoves(ctx context.Context, tx pgx.Tx, perPot int) (map[uuid.UUID][]Move, error) {
	rows, err := tx.Query(ctx, `SELECT `+moveColumns+` FROM (SELECT *, row_number() OVER (PARTITION BY pot_id
			ORDER BY day DESC, created_at DESC, id) AS n FROM budget_pot_moves) m WHERE n <= $1 ORDER BY pot_id, day DESC, n`, perPot)
	if err != nil {
		return nil, err
	}
	ms, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Move, error) { return scanMove(r) })
	if err != nil {
		return nil, err
	}
	out := map[uuid.UUID][]Move{}
	for _, m := range ms {
		out[m.PotID] = append(out[m.PotID], m)
	}
	return out, nil
}

func insertMove(ctx context.Context, tx pgx.Tx, sc scope.Scope, vis scope.Visibility, m Move) (Move, error) {
	return scanMove(tx.QueryRow(ctx, `INSERT INTO budget_pot_moves (owner_id, household_id, visibility, pot_id, day, amount, note)
		VALUES ($1, $2, $3, $4, $5, $6::numeric, $7) RETURNING `+moveColumns,
		sc.UserID, sc.HouseholdID, string(vis), m.PotID, m.Day, m.Amount.StringFixed(2), m.Note))
}

// deleteMove deletes one of the caller's own moves of the pot.
func deleteMove(ctx context.Context, tx pgx.Tx, potID, id uuid.UUID) (bool, error) {
	tag, err := tx.Exec(ctx, `DELETE FROM budget_pot_moves WHERE id = $1 AND pot_id = $2 AND owner_id = lh_user_id()`, id, potID)
	return tag.RowsAffected() > 0, err
}

// ---- allowance ----

func getAllowance(ctx context.Context, tx pgx.Tx) (*Allowance, error) {
	var a Allowance
	var amount string
	err := tx.QueryRow(ctx, `SELECT amount::text, account_ids, share_total FROM budget_allowances WHERE owner_id = lh_user_id()`).
		Scan(&amount, &a.AccountIDs, &a.ShareTotal)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	a.Amount = decimal.RequireFromString(amount)
	return &a, nil
}

func saveAllowance(ctx context.Context, tx pgx.Tx, sc scope.Scope, a Allowance) error {
	ids := a.AccountIDs
	if ids == nil {
		ids = []uuid.UUID{}
	}
	_, err := tx.Exec(ctx, `INSERT INTO budget_allowances (owner_id, household_id, amount, account_ids, share_total)
		VALUES ($1, $2, $3::numeric, $4, $5)
		ON CONFLICT (owner_id) DO UPDATE SET amount = EXCLUDED.amount, account_ids = EXCLUDED.account_ids,
			share_total = EXCLUDED.share_total`, sc.UserID, sc.HouseholdID, a.Amount.StringFixed(2), ids, a.ShareTotal)
	return err
}

func deleteAllowance(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `DELETE FROM budget_allowances WHERE owner_id = lh_user_id()`)
	return err
}

// partnerShare is the other member's shared allowance total (RLS shows it only while it exists).
func partnerShare(ctx context.Context, tx pgx.Tx) (*AllowanceShare, error) {
	var s AllowanceShare
	var amount, spent string
	err := tx.QueryRow(ctx, `SELECT owner_id, period_start, period_end, amount::text, spent::text, updated_at
		FROM budget_allowance_shares WHERE owner_id <> lh_user_id() AND household_id = lh_household_id()
		ORDER BY updated_at DESC LIMIT 1`).Scan(&s.OwnerID, &s.PeriodStart, &s.PeriodEnd, &amount, &spent, &s.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	s.Amount, s.Spent = decimal.RequireFromString(amount), decimal.RequireFromString(spent)
	s.PeriodStart, s.PeriodEnd = civil(s.PeriodStart), civil(s.PeriodEnd)
	return &s, nil
}

// upsertShare writes the caller's shared total; changed says whether anything the partner sees moved.
func upsertShare(ctx context.Context, tx pgx.Tx, sc scope.Scope, s AllowanceShare) (bool, error) {
	tag, err := tx.Exec(ctx, `INSERT INTO budget_allowance_shares (owner_id, household_id, period_start, period_end, amount, spent)
		VALUES ($1, $2, $3, $4, $5::numeric, $6::numeric)
		ON CONFLICT (owner_id) DO UPDATE SET period_start = EXCLUDED.period_start, period_end = EXCLUDED.period_end,
			amount = EXCLUDED.amount, spent = EXCLUDED.spent
		WHERE (budget_allowance_shares.period_start, budget_allowance_shares.period_end, budget_allowance_shares.amount,
			budget_allowance_shares.spent) IS DISTINCT FROM (EXCLUDED.period_start, EXCLUDED.period_end, EXCLUDED.amount, EXCLUDED.spent)`,
		sc.UserID, sc.HouseholdID, s.PeriodStart, s.PeriodEnd, s.Amount.StringFixed(2), s.Spent.StringFixed(2))
	return tag.RowsAffected() > 0, err
}

// deleteShare removes the caller's shared total (opt-out, no allowance).
func deleteShare(ctx context.Context, tx pgx.Tx) (bool, error) {
	tag, err := tx.Exec(ctx, `DELETE FROM budget_allowance_shares WHERE owner_id = lh_user_id()`)
	return tag.RowsAffected() > 0, err
}

func isUnique(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "23505"
}

func civilPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	c := civil(*t)
	return &c
}

// rememberAlert records an alert to-do the caller's run opened (or found open).
func rememberAlert(ctx context.Context, tx pgx.Tx, sc scope.Scope, key string) error {
	_, err := tx.Exec(ctx, `INSERT INTO budget_alert_keys (owner_id, household_id, dedupe_key) VALUES ($1, $2, $3)
		ON CONFLICT (owner_id, dedupe_key) DO NOTHING`, sc.UserID, sc.HouseholdID, key)
	return err
}

// alertKeys is the caller's recorded alert to-dos.
func alertKeys(ctx context.Context, tx pgx.Tx) ([]string, error) {
	rows, err := tx.Query(ctx, `SELECT dedupe_key FROM budget_alert_keys WHERE owner_id = lh_user_id() ORDER BY dedupe_key`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func forgetAlert(ctx context.Context, tx pgx.Tx, key string) error {
	_, err := tx.Exec(ctx, `DELETE FROM budget_alert_keys WHERE owner_id = lh_user_id() AND dedupe_key = $1`, key)
	return err
}
