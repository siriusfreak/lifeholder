package db_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/db"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
)

// An installation from before the first public release (its newest migration 20270203180000)
// upgrades with its members intact: the bound Keycloak subjects become oidc_sub (still unique, so
// the next sign-in finds the same member), every stored language stays as it was (a household that
// ran in Russian keeps Russian) and the secondary-provider opt-in survives. Only a member added
// after the upgrade starts in English.
func TestUpgradeFromPreR1KeepsMembers(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t, dbtest.WithMigrations(prodAt(t, "20270203180000")))
	hh, owner, spouse, unbound := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	if err := d.AsSystem(ctx, "test", func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO households (id, name) VALUES ($1, 'deployed')`, hh); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO users (id, household_id, keycloak_sub, email, role, locale, llm_fallback_private) VALUES
			($2, $1, 'kc-owner', 'owner@example.test', 'owner', 'ru', true),
			($3, $1, 'kc-spouse', 'spouse@example.test', 'member', 'ru', false),
			($4, $1, NULL, 'later@example.test', 'member', 'ru', false)`, hh, owner, spouse, unbound)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	if err := db.Migrate(ctx, d.OwnerDSN, preContract(t), discard); err != nil {
		t.Fatal(err)
	}

	type member struct {
		sub      *string
		locale   string
		fallback bool
	}
	got := map[uuid.UUID]member{}
	if err := d.AsSystem(ctx, "test", func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, oidc_sub, locale, llm_fallback_private FROM users WHERE household_id = $1`, hh)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id uuid.UUID
			var m member
			if err := rows.Scan(&id, &m.sub, &m.locale, &m.fallback); err != nil {
				return err
			}
			got[id] = m
		}
		return rows.Err()
	}); err != nil {
		t.Fatal(err)
	}
	sub := func(id uuid.UUID) string {
		if s := got[id].sub; s != nil {
			return *s
		}
		return "<null>"
	}
	if len(got) != 3 || sub(owner) != "kc-owner" || sub(spouse) != "kc-spouse" || got[unbound].sub != nil {
		t.Fatalf("subjects after upgrade: owner %s, spouse %s, unbound %s (%d members)", sub(owner), sub(spouse), sub(unbound), len(got))
	}
	for id, m := range got {
		if m.locale != "ru" {
			t.Errorf("member %s: locale %q after upgrade, want the stored ru", id, m.locale)
		}
	}
	if !got[owner].fallback || got[spouse].fallback {
		t.Errorf("secondary-provider opt-in: owner %v, spouse %v", got[owner].fallback, got[spouse].fallback)
	}

	// The subject stays unique under its new name, and a member seeded now starts in English.
	if err := d.AsSystem(ctx, "test", func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE users SET oidc_sub = 'kc-owner' WHERE id = $1`, unbound)
		return err
	}); err == nil {
		t.Error("a second member bound to the owner's subject")
	}
	var locale string
	if err := d.AsSystem(ctx, "test", func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `INSERT INTO users (household_id, email) VALUES ($1, 'new@example.test') RETURNING locale`, hh).
			Scan(&locale)
	}); err != nil {
		t.Fatal(err)
	}
	if locale != "en" {
		t.Errorf("new member's locale = %q, want en", locale)
	}
}
