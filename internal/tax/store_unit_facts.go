package tax

import (
	"bytes"
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The store of unit facts (unit_facts.go; migrations/20270204200000_tax_unit_facts.sql): the
// members' opt-ins (tax_unit_fact_shares) and their aggregates (tax_unit_facts), read and written in
// the caller's scope.

// unitFactsFanOutSQL finds every member who shares a unit, once (the system role's ids).
const unitFactsFanOutSQL = `SELECT DISTINCT ON (owner_id) id, owner_id, household_id FROM tax_unit_fact_shares
	ORDER BY owner_id, id`

// yearUnitID is the unit year id is linked to (uuid.Nil: none).
func yearUnitID(ctx context.Context, tx pgx.Tx, yearID uuid.UUID) (uuid.UUID, error) {
	if yearID == uuid.Nil {
		return uuid.Nil, nil
	}
	var unit *uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT tax_unit_id FROM tax_years WHERE id = $1`, yearID).Scan(&unit); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return uuid.Nil, nil
		}
		return uuid.Nil, err
	}
	if unit == nil {
		return uuid.Nil, nil
	}
	return *unit, nil
}

// unitKind is a stored unit's kind.
func unitKind(ctx context.Context, tx pgx.Tx, unit uuid.UUID) (string, error) {
	var kind string
	err := tx.QueryRow(ctx, `SELECT kind FROM tax_units WHERE id = $1`, unit).Scan(&kind)
	return kind, err
}

// isUnitMember reports whether user's person is a member of unit.
func isUnitMember(ctx context.Context, tx pgx.Tx, unit, user uuid.UUID) (bool, error) {
	var member bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tax_unit_members m JOIN household_persons hp ON hp.id = m.person_id
		WHERE m.tax_unit_id = $1 AND hp.user_id = $2)`, unit, user).Scan(&member)
	return member, err
}

// listUnitSharingMembers are unit's members with a login, with their opt-in and their newest
// aggregate of year the caller can read.
func listUnitSharingMembers(ctx context.Context, tx pgx.Tx, sc scope.Scope, unit uuid.UUID, year int) ([]UnitSharingMember, error) {
	rows, err := tx.Query(ctx, `SELECT m.person_id, hp.user_id, hp.display_name, m.role, s.created_at,
			(SELECT max(f.computed_at) FROM tax_unit_facts f WHERE f.tax_unit_id = m.tax_unit_id AND f.year = $2
				AND f.owner_id = hp.user_id)
		FROM tax_unit_members m JOIN household_persons hp ON hp.id = m.person_id
		LEFT JOIN tax_unit_fact_shares s ON s.tax_unit_id = m.tax_unit_id AND s.owner_id = hp.user_id
		WHERE m.tax_unit_id = $1 AND hp.user_id IS NOT NULL
		ORDER BY m.role, hp.display_name, m.person_id`, unit, year)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (UnitSharingMember, error) {
		var m UnitSharingMember
		err := r.Scan(&m.PersonID, &m.UserID, &m.DisplayName, &m.Role, &m.SharedAt, &m.ComputedAt)
		m.Shared, m.Me = m.SharedAt != nil, m.UserID == sc.UserID
		return m, err
	})
}

// insertUnitShare opts the caller in for unit; added reports a new opt-in.
func insertUnitShare(ctx context.Context, tx pgx.Tx, sc scope.Scope, unit uuid.UUID) (added bool, err error) {
	tag, err := tx.Exec(ctx, `INSERT INTO tax_unit_fact_shares (owner_id, household_id, tax_unit_id) VALUES ($1, $2, $3)
		ON CONFLICT (owner_id, tax_unit_id) DO NOTHING`, sc.UserID, sc.HouseholdID, unit)
	return tag.RowsAffected() > 0, err
}

// deleteUnitShare opts the caller out of unit (the trigger deletes the caller's shared aggregates of
// it); removed reports that an opt-in existed.
func deleteUnitShare(ctx context.Context, tx pgx.Tx, sc scope.Scope, unit uuid.UUID) (removed bool, err error) {
	tag, err := tx.Exec(ctx, `DELETE FROM tax_unit_fact_shares WHERE owner_id = $1 AND tax_unit_id = $2`, sc.UserID, unit)
	return tag.RowsAffected() > 0, err
}

// lockUnitShare takes the caller's opt-in for unit FOR SHARE (an opt-out waits for the caller's
// transaction); ok false when there is none.
func lockUnitShare(ctx context.Context, tx pgx.Tx, sc scope.Scope, unit uuid.UUID) (bool, error) {
	var one int
	err := tx.QueryRow(ctx, `SELECT 1 FROM tax_unit_fact_shares WHERE owner_id = $1 AND tax_unit_id = $2 FOR SHARE`,
		sc.UserID, unit).Scan(&one)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// listUnitYears are the years linked to unit the caller sees.
func listUnitYears(ctx context.Context, tx pgx.Tx, unit uuid.UUID) ([]Year, error) {
	rows, err := tx.Query(ctx, `SELECT `+yearColumns+` FROM tax_years WHERE tax_unit_id = $1 ORDER BY year`, unit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Year, error) { return scanYear(r) })
}

// listSharedUnitYears are the years of every unit the caller shares.
func listSharedUnitYears(ctx context.Context, tx pgx.Tx, sc scope.Scope) ([]unitYear, error) {
	rows, err := tx.Query(ctx, `SELECT s.tax_unit_id, y.id, y.year FROM tax_unit_fact_shares s
		JOIN tax_years y ON y.tax_unit_id = s.tax_unit_id WHERE s.owner_id = $1 ORDER BY y.year, s.tax_unit_id`, sc.UserID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (unitYear, error) {
		var t unitYear
		err := r.Scan(&t.unit, &t.yearID, &t.year)
		return t, err
	})
}

// upsertUnitFact writes the caller's aggregate key of t with household visibility; changed reports
// new figures.
func upsertUnitFact(ctx context.Context, tx pgx.Tx, sc scope.Scope, t unitYear, key string, figures []byte,
	now time.Time) (changed bool, err error) {
	err = tx.QueryRow(ctx, `WITH old AS (SELECT figures FROM tax_unit_facts
			WHERE owner_id = $1 AND tax_unit_id = $3 AND year = $4 AND kind = $5)
		INSERT INTO tax_unit_facts (owner_id, household_id, visibility, tax_unit_id, year, kind, figures, computed_at)
		VALUES ($1, $2, 'household', $3, $4, $5, $6, $7)
		ON CONFLICT (owner_id, tax_unit_id, year, kind) DO UPDATE SET figures = EXCLUDED.figures,
			computed_at = EXCLUDED.computed_at, visibility = 'household'
		RETURNING (SELECT figures FROM old) IS DISTINCT FROM tax_unit_facts.figures`,
		sc.UserID, sc.HouseholdID, t.unit, t.year, key, figures, now).Scan(&changed)
	return changed, err
}

// deleteUnitFactsExcept deletes the caller's aggregates of t whose kind is not in held.
func deleteUnitFactsExcept(ctx context.Context, tx pgx.Tx, sc scope.Scope, t unitYear, held []string) (int, error) {
	tag, err := tx.Exec(ctx, `DELETE FROM tax_unit_facts WHERE owner_id = $1 AND tax_unit_id = $2 AND year = $3
		AND NOT (kind = ANY($4))`, sc.UserID, t.unit, t.year, held)
	return int(tag.RowsAffected()), err
}

// deleteUnlinkedUnitFacts deletes the caller's aggregates of a unit and year that no year links to
// any more (the year was relinked to another unit). A household unit's years are household-visible
// (a year links only a unit of its own visibility), so RLS hides none of them from the caller.
func deleteUnlinkedUnitFacts(ctx context.Context, tx pgx.Tx, sc scope.Scope) (int, error) {
	tag, err := tx.Exec(ctx, `DELETE FROM tax_unit_facts f WHERE f.owner_id = $1 AND NOT EXISTS (
		SELECT 1 FROM tax_years y WHERE y.tax_unit_id = f.tax_unit_id AND y.year = f.year)`, sc.UserID)
	return int(tag.RowsAffected()), err
}

// listUnitFacts are the other members' shared aggregates of unit and year: none unless the caller is
// a member of unit (owner decision #27) for a period that overlaps the year (T10). The RESTRICTIVE policy of
// migrations/20270204220000_tax_unit_facts_members.sql hides them from anyone else already; the
// query says the same, so a reader never depends on the policy alone.
func listUnitFacts(ctx context.Context, tx pgx.Tx, sc scope.Scope, unit uuid.UUID, year int) ([]UnitFact, error) {
	rows, err := tx.Query(ctx, `SELECT f.owner_id, f.tax_unit_id, f.year, f.kind, f.figures, f.computed_at FROM tax_unit_facts f
		WHERE f.tax_unit_id = $1 AND f.year = $2 AND f.visibility = 'household' AND f.owner_id <> $3
			AND EXISTS (SELECT 1 FROM tax_unit_members m JOIN household_persons hp ON hp.id = m.person_id
				WHERE m.tax_unit_id = f.tax_unit_id AND hp.user_id = $3
					AND (m.from_date IS NULL OR m.from_date <= make_date(f.year, 12, 31))
					AND (m.to_date IS NULL OR m.to_date >= make_date(f.year, 1, 1)))
		ORDER BY f.owner_id, f.kind`,
		unit, year, sc.UserID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (UnitFact, error) {
		var f UnitFact
		var raw []byte
		err := r.Scan(&f.OwnerID, &f.UnitID, &f.Year, &f.Key, &raw, &f.ComputedAt)
		f.Figures = bytes.Clone(raw)
		return f, err
	})
}
