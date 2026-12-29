package actions

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/siriusfreak/lifeholder/sdk/dbtest"
)

// The database's copy of the quorum rule (lh_action_quorum_of, migration 20270204180000) computes
// what parsePolicy and quorumOf compute, for every policy shape a household row can hold.
func TestQuorumGuardMirrorsTheGoRule(t *testing.T) {
	d := dbtest.New(t)
	ctx := context.Background()
	policies := []string{
		`{}`,
		`{"shared_c3": "any_other_adult", "veto": "any"}`,
		`{"shared_c3": "all_adults", "veto": "any"}`,
		`{"shared_c3": "majority", "veto": "majority"}`,
		`{"shared_c3": "majority", "veto": "none"}`,
		`{"shared_c3": "none", "veto": "none"}`,
		`{"shared_c3": "none"}`,
		`{"veto": "majority"}`,
		`{"shared_c3": null, "veto": null}`,
		`{"shared_c3": "everyone", "veto": "nobody"}`,
		`{"shared_c3": 1, "veto": "none"}`,
		`{"shared_c3": "none", "veto": true}`,
		`{"shared_c3": ["none"], "veto": {}}`,
		`{"shared_c3": "none", "veto": "none", "later": "a rule of a later release"}`,
	}
	if err := d.AsSystem(ctx, "test", func(tx pgx.Tx) error {
		for _, raw := range policies {
			pol := parsePolicy([]byte(raw))
			for n := range 7 {
				want := quorumOf(pol, members(n))
				var needed, vetoes int
				if err := tx.QueryRow(ctx, `SELECT needed, vetoes FROM lh_action_quorum_of($1::jsonb, $2)`, raw, n).
					Scan(&needed, &vetoes); err != nil {
					return err
				}
				if needed != want.needed || vetoes != want.vetoes {
					t.Errorf("%s of %d: SQL %d/%d, Go %d/%d", raw, n, needed, vetoes, want.needed, want.vetoes)
				}
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// The guard's refusal reaches callers as ErrForbidden; other privilege errors (RLS) stay as they are.
func TestQuorumGuardErr(t *testing.T) {
	guard := &pgconn.PgError{Code: "42501", Message: "proposed_actions: the approval quorum is not the household's"}
	if err := quorumGuardErr(guard); !errors.Is(err, ErrForbidden) {
		t.Fatalf("guard = %v", err)
	}
	rls := &pgconn.PgError{Code: "42501", Message: "new row violates row-level security policy"}
	if err := quorumGuardErr(rls); !errors.Is(err, rls) || errors.Is(err, ErrForbidden) {
		t.Fatalf("rls = %v", err)
	}
}
