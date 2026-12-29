package tax

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// SQL of the filed guard (R110, ARCHITECTURE.md §9.56): the baseline snapshots of a filed year's
// records and the findings about them.

// listFiledYears returns the tax years the caller sees, by year.
func listFiledYears(ctx context.Context, tx pgx.Tx) ([]filedYear, error) {
	var years []filedYear
	rows, err := tx.Query(ctx, `SELECT id, year, status FROM tax_years ORDER BY year`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var y filedYear
		var status string
		if err := rows.Scan(&y.id, &y.year, &status); err != nil {
			rows.Close()
			return nil, err
		}
		y.status = YearStatus(status)
		years = append(years, y)
	}
	rows.Close()
	return years, rows.Err()
}

// deleteFiledSnapshots drops the baseline of a year (it is open again).
func deleteFiledSnapshots(ctx context.Context, tx pgx.Tx, yearID uuid.UUID) error {
	_, err := tx.Exec(ctx, `DELETE FROM tax_filed_snapshots WHERE tax_year_id = $1`, yearID)
	return err
}

// listFiledSubjects returns the bookings and documents the year's items (not rejected) cite, and
// whether a household item cites them.
func listFiledSubjects(ctx context.Context, tx pgx.Tx, yearID uuid.UUID) ([]filedSubject, error) {
	var subjects []filedSubject
	rows, err := tx.Query(ctx, `SELECT l.to_kind, l.to_id, bool_or(i.visibility = 'household')
			FROM evidence_links l JOIN tax_items i ON i.id = l.from_id
			WHERE l.from_kind = 'tax_item' AND i.tax_year_id = $1 AND i.status <> 'rejected'
				AND l.to_kind IN ('transaction', 'document')
			GROUP BY l.to_kind, l.to_id ORDER BY l.to_kind, l.to_id`, yearID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var fs filedSubject
		if err := rows.Scan(&fs.kind, &fs.id, &fs.household); err != nil {
			rows.Close()
			return nil, err
		}
		subjects = append(subjects, fs)
	}
	rows.Close()
	return subjects, rows.Err()
}

// eachFiledSnapshot passes the year's snapshots the caller sees to f.
func eachFiledSnapshot(ctx context.Context, tx pgx.Tx, yearID uuid.UUID, f func(filedSnapshot)) error {
	rows, err := tx.Query(ctx, `SELECT subject_kind, subject_id, visibility, owner_id = lh_user_id(), record_owner_id, state
			FROM tax_filed_snapshots WHERE tax_year_id = $1`, yearID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var sn filedSnapshot
		var vis string
		var raw []byte
		if err := rows.Scan(&sn.kind, &sn.id, &vis, &sn.mine, &sn.recordOwner, &raw); err != nil {
			return err
		}
		sn.vis = scope.Visibility(vis)
		if err := json.Unmarshal(raw, &sn.fields); err != nil {
			return err
		}
		f(sn)
	}
	return rows.Err()
}

// insertFiledSnapshot stores the caller's baseline of a record (once); it returns 1 when stored.
func insertFiledSnapshot(ctx context.Context, tx pgx.Tx, sc scope.Scope, vis scope.Visibility, yearID uuid.UUID,
	fs filedSubject, recordOwner uuid.UUID, raw []byte) (int, error) {
	tag, err := tx.Exec(ctx, `INSERT INTO tax_filed_snapshots (owner_id, household_id, visibility, tax_year_id,
					subject_kind, subject_id, record_owner_id, state) VALUES ($1, $2, $3, $4, $5, $6, $7, $8) ON CONFLICT DO NOTHING`,
		sc.UserID, sc.HouseholdID, string(vis), yearID, fs.kind, fs.id, recordOwner, raw)
	return int(tag.RowsAffected()), err
}

// anyFiledYear reports whether the caller sees a year that is not open.
func anyFiledYear(ctx context.Context, tx pgx.Tx) (bool, error) {
	var any bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tax_years WHERE status <> 'open')`).Scan(&any)
	return any, err
}

// otherMembers are the other members of the caller's household.
func otherMembers(ctx context.Context, tx pgx.Tx, self uuid.UUID) ([]uuid.UUID, error) {
	rows, err := tx.Query(ctx, `SELECT id FROM users WHERE id <> $1 ORDER BY id`, self)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

// fanOutFiledMembersSQL lists each member of a household with a filed year as a jobs.FanOut target.
const fanOutFiledMembersSQL = `SELECT DISTINCT u.id, u.id, u.household_id FROM tax_years y JOIN users u ON u.household_id = y.household_id
		  WHERE y.status <> 'open'`

// openFiledFindings lists the open R110 findings about one record the caller sees.
func openFiledFindings(ctx context.Context, tx pgx.Tx, yearID uuid.UUID, fs filedSubject) ([]uuid.UUID, error) {
	rows, err := tx.Query(ctx, `SELECT id FROM tax_findings WHERE tax_year_id = $1 AND rule_id = ANY($2) AND status = 'open'
		AND starts_with(key, $3)`, yearID, storedRules(RuleFiledChanged), fs.kind+":"+fs.id.String()+":")
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

// resolveRule resolves the open findings of one rule in a year that
// are not in keep: the caller's own and the shared ones (a shared finding is about a shared record
// both members see alike).
func resolveRule(ctx context.Context, tx pgx.Tx, yearID uuid.UUID, rule string, keep []uuid.UUID) (int, error) {
	if keep == nil {
		keep = []uuid.UUID{}
	}
	tag, err := tx.Exec(ctx, `UPDATE tax_findings SET status = 'resolved'
		WHERE tax_year_id = $1 AND rule_id = ANY($2) AND (owner_id = lh_user_id() OR visibility = 'household') AND status = 'open'
			AND NOT (id = ANY($3))`,
		yearID, storedRules(rule), keep)
	return int(tag.RowsAffected()), err
}
