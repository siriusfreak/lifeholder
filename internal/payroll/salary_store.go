package payroll

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/internal/payroll/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Salary match rows (payslip_salary_matches) and their evidence links (payslip → transaction, role
// salary), always in the payslip owner's scope.

// linkRoleSalary is the evidence_links role of a payslip's salary credit.
const linkRoleSalary = "salary"

// linkRoleRepaid is the evidence_links role payslip → the owner's debit that pays a negative payout
// back to the employer (finance categorises that debit by it).
const linkRoleRepaid = finport.RoleRepaysPayout

// linkRoles are the roles of a payslip's links to bookings.
var linkRoles = []string{linkRoleSalary, linkRoleRepaid}

// storedMatch is a stored row as the matcher needs it.
type storedMatch struct {
	ID uuid.UUID
	matchRow
}

// row is the stored row to write back.
func (m storedMatch) row() matchRow { return m.matchRow }

// listOwnPayslipsSince returns the caller's own payslips from a month on, and older ones the owner
// settled by hand (their decision is re-checked against the bookings on every run).
func listOwnPayslipsSince(ctx context.Context, tx pgx.Tx, since time.Time) ([]Payslip, error) {
	rows, err := tx.Query(ctx, `SELECT `+payslipColumns+` FROM payslips WHERE owner_id = lh_user_id() AND (period >= $1
			OR id IN (SELECT payslip_id FROM payslip_salary_matches WHERE owner_id = lh_user_id() AND manual))
		ORDER BY period, created_at DESC`, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Payslip
	for rows.Next() {
		p, err := scanPayslip(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func ownMatches(ctx context.Context, tx pgx.Tx) ([]storedMatch, error) {
	rows, err := tx.Query(ctx, `SELECT id, COALESCE(payslip_id, '00000000-0000-0000-0000-000000000000'),
			COALESCE(transaction_id, '00000000-0000-0000-0000-000000000000'), booking_shared, status, manual, employer,
			expected::text, received::text, booking_date, COALESCE(confidence, 0)::float8, bonus, visibility, task_seq, task_sig
		FROM payslip_salary_matches WHERE owner_id = lh_user_id()`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (storedMatch, error) {
		var m storedMatch
		var vis string
		var expected, received *string
		if err := r.Scan(&m.ID, &m.PayslipID, &m.TransactionID, &m.BookingShared, &m.Status, &m.Manual, &m.Employer,
			&expected, &received, &m.BookingDate, &m.Confidence, &m.Bonus, &vis, &m.TaskSeq, &m.TaskSig); err != nil {
			return m, err
		}
		m.Visibility = scope.Visibility(vis)
		if err := (optDec{&m.Expected}).scan(expected); err != nil {
			return m, err
		}
		return m, (optDec{&m.Received}).scan(received)
	})
}

// othersSalaryCredits are the credits the other household member's payslips claim, as far as the
// caller can see them (household rows): never the caller's salary or bonus.
func othersSalaryCredits(ctx context.Context, tx pgx.Tx) (map[uuid.UUID]bool, error) {
	rows, err := tx.Query(ctx, `SELECT transaction_id FROM payslip_salary_matches
		WHERE owner_id <> lh_user_id() AND payslip_id IS NOT NULL AND transaction_id IS NOT NULL
		  AND status IN ('matched', 'differs', 'dismissed')`)
	if err != nil {
		return nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	out := make(map[uuid.UUID]bool, len(ids))
	for _, id := range ids {
		out[id] = true
	}
	return out, err
}

// matchRow is one row to write.
type matchRow struct {
	PayslipID     uuid.UUID
	TransactionID uuid.UUID
	BookingShared bool
	Status        string
	Manual        bool
	Employer      string
	Expected      *decimal.Decimal
	Received      *decimal.Decimal
	BookingDate   *time.Time
	Confidence    float64
	Bonus         bool
	Visibility    scope.Visibility
	// The «Зарплата не совпадает» episode: its number (the to-do's dedupe key) and what it is about
	// ("" while there is none).
	TaskSeq int
	TaskSig string
}

func uuidOrNil(id uuid.UUID) any {
	if id == uuid.Nil {
		return nil
	}
	return id
}

func dateOrNil(t *time.Time) any {
	if t == nil {
		return nil
	}
	return *t
}

func confidenceOrNil(c float64) any {
	if c <= 0 {
		return nil
	}
	return c
}

// upsertMatch writes a payslip's row (or an extra credit's) and returns its id.
func upsertMatch(ctx context.Context, tx pgx.Tx, sc scope.Scope, r matchRow) (uuid.UUID, error) {
	conflict := `(owner_id, payslip_id) WHERE payslip_id IS NOT NULL`
	if r.PayslipID == uuid.Nil {
		conflict = `(owner_id, transaction_id) WHERE payslip_id IS NULL`
	}
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO payslip_salary_matches (owner_id, household_id, visibility, payslip_id,
			transaction_id, booking_shared, status, manual, employer, expected, received, booking_date, confidence, bonus, task_seq,
			task_sig, checked_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10::numeric, $11::numeric, $12, $13, $14, $15, $16, now())
		ON CONFLICT `+conflict+` DO UPDATE SET visibility = EXCLUDED.visibility, transaction_id = EXCLUDED.transaction_id,
			booking_shared = EXCLUDED.booking_shared, status = EXCLUDED.status, manual = EXCLUDED.manual,
			employer = EXCLUDED.employer, expected = EXCLUDED.expected, received = EXCLUDED.received,
			booking_date = EXCLUDED.booking_date, confidence = EXCLUDED.confidence, bonus = EXCLUDED.bonus,
			task_seq = EXCLUDED.task_seq, task_sig = EXCLUDED.task_sig, checked_at = now()
		RETURNING id`,
		sc.UserID, sc.HouseholdID, string(r.Visibility), uuidOrNil(r.PayslipID), uuidOrNil(r.TransactionID), r.BookingShared,
		r.Status, r.Manual, truncate(r.Employer, 200), num(r.Expected), num(r.Received), dateOrNil(r.BookingDate),
		confidenceOrNil(r.Confidence), r.Bonus, r.TaskSeq, truncate(r.TaskSig, 100)).Scan(&id)
	return id, err
}

func deleteMatch(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	_, err := tx.Exec(ctx, `DELETE FROM payslip_salary_matches WHERE id = $1 AND owner_id = lh_user_id()`, id)
	return err
}

// syncSalaryLinks makes the caller's salary links (evidence_links payslip → transaction, role salary)
// follow their match rows: one link per row that names a credit for a payslip (matched, differs, or
// dismissed with a credit), with the row's visibility and confidence.
func syncSalaryLinks(ctx context.Context, tx pgx.Tx, sc scope.Scope) error {
	if _, err := tx.Exec(ctx, `DELETE FROM evidence_links l WHERE l.owner_id = lh_user_id() AND l.from_kind = $1
			AND l.to_kind = 'transaction' AND l.role = $2
			AND NOT EXISTS (SELECT 1 FROM payslip_salary_matches m WHERE m.owner_id = lh_user_id() AND m.payslip_id = l.from_id
				AND m.transaction_id = l.to_id AND m.status IN ('matched', 'differs', 'dismissed'))`,
		SubjectPayslip, linkRoleSalary); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO evidence_links (owner_id, household_id, visibility, from_kind, from_id, to_kind, to_id,
			role, confidence)
		SELECT $1, $2, m.visibility, $3, m.payslip_id, 'transaction', m.transaction_id, $4, m.confidence
		FROM payslip_salary_matches m
		WHERE m.owner_id = lh_user_id() AND m.payslip_id IS NOT NULL AND m.transaction_id IS NOT NULL
		  AND m.status IN ('matched', 'differs', 'dismissed')
		ON CONFLICT (owner_id, from_kind, from_id, to_kind, to_id, role) DO UPDATE SET visibility = EXCLUDED.visibility,
			confidence = EXCLUDED.confidence
		WHERE (evidence_links.visibility, evidence_links.confidence) IS DISTINCT FROM (EXCLUDED.visibility, EXCLUDED.confidence)`,
		sc.UserID, sc.HouseholdID, SubjectPayslip, linkRoleSalary)
	return err
}

// repayLink is a payslip's link to the debit that paid its negative payout back.
type repayLink struct {
	PayslipID, TransactionID uuid.UUID
	Visibility               scope.Visibility
	Confidence               float64
}

// syncRepayLinks makes the caller's repays_payout links (payslip → transaction) equal want and
// returns the payslips whose link appeared, went, or changed.
func syncRepayLinks(ctx context.Context, tx pgx.Tx, sc scope.Scope, want []repayLink) (map[uuid.UUID]bool, error) {
	rows, err := tx.Query(ctx, `SELECT id, from_id, to_id, visibility, COALESCE(confidence, 0)::float8 FROM evidence_links
		WHERE owner_id = lh_user_id() AND from_kind = $1 AND to_kind = 'transaction' AND role = $2`, SubjectPayslip, linkRoleRepaid)
	if err != nil {
		return nil, err
	}
	type have struct {
		id uuid.UUID
		repayLink
	}
	haves, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (have, error) {
		var h have
		var vis string
		err := r.Scan(&h.id, &h.PayslipID, &h.TransactionID, &vis, &h.Confidence)
		h.Visibility = scope.Visibility(vis)
		return h, err
	})
	if err != nil {
		return nil, err
	}
	type key struct{ slip, tx uuid.UUID }
	wantBy := make(map[key]repayLink, len(want))
	for _, w := range want {
		wantBy[key{w.PayslipID, w.TransactionID}] = w
	}
	changed := map[uuid.UUID]bool{}
	seen := map[key]bool{}
	for _, h := range haves {
		k := key{h.PayslipID, h.TransactionID}
		w, ok := wantBy[k]
		switch {
		case !ok || seen[k]:
			if _, err := tx.Exec(ctx, `DELETE FROM evidence_links WHERE id = $1`, h.id); err != nil {
				return nil, err
			}
			changed[h.PayslipID] = true
		case w.Visibility != h.Visibility || confidenceOrNil(w.Confidence) != confidenceOrNil(h.Confidence):
			if _, err := tx.Exec(ctx, `UPDATE evidence_links SET visibility = $2, confidence = $3 WHERE id = $1`, h.id,
				string(w.Visibility), confidenceOrNil(w.Confidence)); err != nil {
				return nil, err
			}
			changed[h.PayslipID] = true
		}
		seen[k] = true
	}
	for k, w := range wantBy {
		if seen[k] {
			continue
		}
		if _, err := tx.Exec(ctx, `INSERT INTO evidence_links (owner_id, household_id, visibility, from_kind, from_id, to_kind, to_id,
				role, confidence) VALUES ($1, $2, $3, $4, $5, 'transaction', $6, $7, $8)
			ON CONFLICT (owner_id, from_kind, from_id, to_kind, to_id, role) DO UPDATE SET visibility = EXCLUDED.visibility,
				confidence = EXCLUDED.confidence`,
			sc.UserID, sc.HouseholdID, string(w.Visibility), SubjectPayslip, w.PayslipID, w.TransactionID, linkRoleRepaid,
			confidenceOrNil(w.Confidence)); err != nil {
			return nil, err
		}
		changed[w.PayslipID] = true
	}
	return changed, nil
}

const matchColumns = `m.id, COALESCE(m.payslip_id, '00000000-0000-0000-0000-000000000000'),
	COALESCE(p.document_id, '00000000-0000-0000-0000-000000000000'), m.owner_id, m.employer,
	COALESCE(p.period, date_trunc('month', m.booking_date)::date), m.status,
	COALESCE(m.transaction_id, '00000000-0000-0000-0000-000000000000'), m.booking_date, m.expected::text, m.received::text,
	m.bonus, m.manual, COALESCE(m.confidence, 0)::float8, m.visibility`

// matchView is a row as the API and the port show it.
type matchView struct {
	ID uuid.UUID
	port.SalaryMatch
}

func scanMatches(rows pgx.Rows) ([]matchView, error) {
	defer rows.Close()
	var out []matchView
	for rows.Next() {
		var m matchView
		var expected, received *string
		var vis string
		var period *time.Time
		if err := rows.Scan(&m.ID, &m.PayslipID, &m.DocumentID, &m.PersonID, &m.Employer, &period, &m.Status, &m.TransactionID,
			&m.BookingDate, &expected, &received, &m.Bonus, &m.Manual, &m.Confidence, &vis); err != nil {
			return nil, err
		}
		if period != nil {
			m.Period = time.Date(period.Year(), period.Month(), 1, 0, 0, 0, 0, time.UTC)
		}
		if err := (optDec{&m.Expected}).scan(expected); err != nil {
			return nil, err
		}
		if err := (optDec{&m.Received}).scan(received); err != nil {
			return nil, err
		}
		m.Visibility = scope.Visibility(vis)
		out = append(out, m)
	}
	return out, rows.Err()
}

// listMatches returns the visible matches of a year (payslip month, or the credit's month for an
// extra credit).
func listMatches(ctx context.Context, tx pgx.Tx, year int) ([]matchView, error) {
	rows, err := tx.Query(ctx, `SELECT `+matchColumns+` FROM payslip_salary_matches m
		LEFT JOIN payslips p ON p.id = m.payslip_id
		WHERE COALESCE(p.period, m.booking_date) >= make_date($1, 1, 1) AND COALESCE(p.period, m.booking_date) < make_date($1 + 1, 1, 1)
		ORDER BY COALESCE(p.period, date_trunc('month', m.booking_date)::date) DESC, m.owner_id, m.booking_date`, year)
	if err != nil {
		return nil, err
	}
	return scanMatches(rows)
}

// matchesForTransactions returns the visible matches pointing at the transactions.
func matchesForTransactions(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) ([]matchView, error) {
	rows, err := tx.Query(ctx, `SELECT `+matchColumns+` FROM payslip_salary_matches m
		LEFT JOIN payslips p ON p.id = m.payslip_id
		WHERE m.transaction_id = ANY($1) ORDER BY m.booking_date, m.id`, ids)
	if err != nil {
		return nil, err
	}
	return scanMatches(rows)
}

// ownPayslip returns one of the caller's own payslips (ErrNotFound for another person's or a hidden one).
func ownPayslip(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Payslip, error) {
	p, err := scanPayslip(tx.QueryRow(ctx, `SELECT `+payslipColumns+` FROM payslips WHERE id = $1 AND owner_id = lh_user_id()`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Payslip{}, ErrNotFound
	}
	return p, err
}

// setMatchesVisibility follows a payslip document's visibility change. Making it private makes its
// matches private at once. Sharing it shares nothing here: whether the credit is still on a shared
// account is finance's to say, so the matching run that document.updated queues (EventHandler)
// shares the matches whose credit is shared, and a stale booking_shared never leaks one.
func setMatchesVisibility(ctx context.Context, tx pgx.Tx, documentID uuid.UUID, v scope.Visibility) error {
	if v == scope.Household {
		return nil
	}
	if _, err := tx.Exec(ctx, `UPDATE payslip_salary_matches m SET visibility = 'private'
		FROM payslips p WHERE p.id = m.payslip_id AND p.document_id = $1 AND m.visibility <> 'private'`, documentID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE evidence_links l SET visibility = m.visibility
		FROM payslip_salary_matches m JOIN payslips p ON p.id = m.payslip_id
		WHERE p.document_id = $1 AND l.owner_id = m.owner_id AND l.from_kind = $2 AND l.from_id = m.payslip_id
		  AND l.to_kind = 'transaction' AND l.to_id = m.transaction_id AND l.role = $3`,
		documentID, SubjectPayslip, linkRoleSalary); err != nil {
		return err
	}
	// The payback of a negative payout follows its payslip at once (the next run sets it again).
	_, err := tx.Exec(ctx, `UPDATE evidence_links SET visibility = 'private'
		WHERE from_kind = $2 AND role = $3 AND visibility <> 'private'
		  AND from_id IN (SELECT id FROM payslips WHERE document_id = $1)`, documentID, SubjectPayslip, linkRoleRepaid)
	return err
}

// deleteSalaryLinks removes the salary and payback links of a document's payslips (the match rows go
// by the FK).
func deleteSalaryLinks(ctx context.Context, tx pgx.Tx, documentID uuid.UUID) error {
	_, err := tx.Exec(ctx, `DELETE FROM evidence_links WHERE from_kind = $2 AND role = ANY($3)
		AND from_id IN (SELECT id FROM payslips WHERE document_id = $1)`, documentID, SubjectPayslip, linkRoles)
	return err
}
