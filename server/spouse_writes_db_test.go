package server

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/dbtest"
)

// TestSpouseCannotWriteOwnersSensitiveRows writes as the spouse (B) against the real database with
// RLS: rows of A that B can read (a shared identity document, A's binder items after the dead-man
// switch fired, the open release) can never be changed or deleted by B, B cannot turn A's
// Mahnung into a household case item, and none of A's private pension, Mahnung, holder or switch
// rows are visible or writable to B (§9.39, §9.40, §9.42, §9.43, §9.44).
func TestSpouseCannotWriteOwnersSensitiveRows(t *testing.T) {
	db := dbtest.New(t)
	ctx := context.Background()
	h := db.SeedHousehold(t)
	a, b := h.A, h.B

	var permitDoc, holder, item, release, letter, profile, caseID uuid.UUID
	if err := db.InScope(ctx, a, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO permit_holders (owner_id, household_id, name, is_self)
			VALUES ($1, $2, 'Anna', true) RETURNING id`, a.UserID, a.HouseholdID).Scan(&holder); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO permit_documents (owner_id, household_id, visibility, holder_id, kind,
				source, number_tail, notes) VALUES ($1, $2, 'household', $3, 'passport', 'manual', '1234', 'Safe: Schrank')
			RETURNING id`, a.UserID, a.HouseholdID, holder).Scan(&permitDoc); err != nil {
			return err
		}
		// A released binder item (household) and the open release the spouse sees.
		if err := tx.QueryRow(ctx, `INSERT INTO emergency_items (owner_id, household_id, visibility, source_key, section, title)
			VALUES ($1, $2, 'household', $3, 'documents', 'Reisepass') RETURNING id`, a.UserID, a.HouseholdID,
			"permit:"+permitDoc.String()).Scan(&item); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO emergency_settings (owner_id, household_id, deadman_days, released_at)
			VALUES ($1, $2, 14, now())`, a.UserID, a.HouseholdID); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO emergency_releases (owner_id, household_id, released_at, last_seen_at, days)
			VALUES ($1, $2, now(), now() - interval '14 days', 14) RETURNING id`, a.UserID, a.HouseholdID).Scan(&release); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO dunning_letters (owner_id, household_id, source, stage)
			VALUES ($1, $2, 'manual', 'inkasso') RETURNING id`, a.UserID, a.HouseholdID).Scan(&letter); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO pension_profiles (owner_id, household_id) VALUES ($1, $2) RETURNING id`,
			a.UserID, a.HouseholdID).Scan(&profile); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `INSERT INTO cases (owner_id, household_id, visibility, title)
			VALUES ($1, $2, 'household', 'Streit Inkasso') RETURNING id`, a.UserID, a.HouseholdID).Scan(&caseID)
	}); err != nil {
		t.Fatal(err)
	}

	// B reads what A shared, and nothing else.
	count := func(q string, id uuid.UUID) int {
		t.Helper()
		var n int
		if err := db.InScope(ctx, b, func(tx pgx.Tx) error { return tx.QueryRow(ctx, q, id).Scan(&n) }); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return n
	}
	if count(`SELECT count(*) FROM permit_documents WHERE id = $1`, permitDoc) != 1 ||
		count(`SELECT count(*) FROM emergency_items WHERE id = $1`, item) != 1 ||
		count(`SELECT count(*) FROM emergency_releases WHERE id = $1`, release) != 1 {
		t.Fatal("B does not see what A shared")
	}
	for table, id := range map[string]uuid.UUID{"permit_holders": holder, "dunning_letters": letter,
		"pension_profiles": profile} {
		if count(`SELECT count(*) FROM `+table+` WHERE id = $1`, id) != 0 {
			t.Errorf("B reads A's private %s row", table)
		}
	}
	if count(`SELECT count(*) FROM emergency_settings WHERE owner_id = $1`, a.UserID) != 0 {
		t.Error("B learns whether A's dead-man switch is armed")
	}

	// B's writes on A's rows: each either touches nothing or is refused.
	writes := map[string]string{
		"edit shared passport":   `UPDATE permit_documents SET number_tail = '9999', notes = 'x' WHERE id = $1`,
		"delete shared passport": `DELETE FROM permit_documents WHERE id = $1`,
		"edit released item":     `UPDATE emergency_items SET title = 'x', visibility = 'household' WHERE id = $1`,
		"delete released item":   `DELETE FROM emergency_items WHERE id = $1`,
		"end A's release":        `UPDATE emergency_releases SET ended_at = now() WHERE id = $1`,
		"delete A's release":     `DELETE FROM emergency_releases WHERE id = $1`,
		"edit A's holder":        `UPDATE permit_holders SET name = 'x' WHERE id = $1`,
		"dismiss A's letter":     `UPDATE dunning_letters SET status = 'dismissed' WHERE id = $1`,
		"delete A's letter":      `DELETE FROM dunning_letters WHERE id = $1`,
		"edit A's pension":       `UPDATE pension_profiles SET info_reminder = NOT info_reminder WHERE id = $1`,
		"make A's case private":  `UPDATE cases SET visibility = 'private' WHERE id = $1`,
	}
	ids := map[string]uuid.UUID{"edit shared passport": permitDoc, "delete shared passport": permitDoc,
		"edit released item": item, "delete released item": item, "end A's release": release, "delete A's release": release,
		"edit A's holder": holder, "dismiss A's letter": letter, "delete A's letter": letter, "edit A's pension": profile,
		"make A's case private": caseID}
	for name, q := range writes {
		var n int64
		err := db.InScope(ctx, b, func(tx pgx.Tx) error {
			tag, err := tx.Exec(ctx, q, ids[name])
			n = tag.RowsAffected()
			return err
		})
		if err == nil && n != 0 {
			t.Errorf("%s: B changed %d of A's rows", name, n)
		}
	}
	var tail, title string
	var ended bool
	if err := db.InScope(ctx, a, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT number_tail FROM permit_documents WHERE id = $1`, permitDoc).Scan(&tail); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT title FROM emergency_items WHERE id = $1`, item).Scan(&title); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT ended_at IS NOT NULL FROM emergency_releases WHERE id = $1`, release).Scan(&ended)
	}); err != nil {
		t.Fatal(err)
	}
	if tail != "1234" || title != "Reisepass" || ended {
		t.Errorf("A's rows changed by B: tail %q title %q ended %v", tail, title, ended)
	}

	// A Mahnung on a household case is never a household item, whoever adds it.
	for _, s := range []struct {
		name  string
		owner bool
	}{{"A", true}, {"B", false}} {
		sc := a
		if !s.owner {
			sc = b
		}
		err := db.InScope(ctx, sc, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO case_items (owner_id, household_id, visibility, case_id, subject_kind, subject_id)
				VALUES ($1, $2, 'household', $3, 'dunning_letter', $4)`, sc.UserID, sc.HouseholdID, caseID, letter)
			return err
		})
		if err == nil {
			t.Errorf("%s stored a household dunning_letter case item", s.name)
		}
	}
}
