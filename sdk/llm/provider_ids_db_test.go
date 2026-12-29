package llm_test

import (
	"context"
	"crypto/sha256"
	"io/fs"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/llm"
)

// The rename migration rewrites stored "tokenfactory" labels to openai_compat without touching
// updated_at, and leaves other providers alone. It is idempotent, so the test runs its Up part
// again after storing old labels in a database that is already migrated.
func TestMigrationRenamesLegacyProviderID(t *testing.T) {
	d := dbtest.New(t)
	h := d.SeedHousehold(t)
	ctx := context.Background()
	past := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	docs := map[string]uuid.UUID{}
	for _, prov := range []string{"tokenfactory", llm.ProviderAnthropic} {
		var id uuid.UUID
		sum := sha256.Sum256([]byte(prov))
		d.MustExec(t, h.A, `INSERT INTO llm_calls (owner_id, household_id, task, provider, model, started_at, duration_ms, outcome)
			VALUES ($1, $2, 'document_extraction.v1', $3, 'example/model-1', $4, 1, 'ok')`, h.A.UserID, h.A.HouseholdID, prov, past)
		err := d.InScope(ctx, h.A, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `INSERT INTO documents (owner_id, household_id, blob_key, sha256, mime_type, size_bytes, title, source,
					extraction_provider, pages_proposal, created_at, updated_at)
				VALUES ($1, $2, $3, $4, 'application/pdf', 1, 'Rechnung', 'upload', $5, jsonb_build_object('pages', 1, 'provider', $5::text), $6, $6)
				RETURNING id`, h.A.UserID, h.A.HouseholdID, uuid.New(), sum[:], prov, past).Scan(&id)
		})
		if err != nil {
			t.Fatal(err)
		}
		docs[prov] = id
	}

	raw, err := fs.ReadFile(dbtest.CoreFS(t), "20270203190000_platform_llm_provider_ids.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, _, _ := strings.Cut(strings.SplitN(string(raw), "-- +goose Up", 2)[1], "-- +goose Down")
	owner, err := pgx.Connect(ctx, d.OwnerDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close(ctx)
	if _, err := owner.Exec(ctx, up); err != nil {
		t.Fatalf("migration: %v", err)
	}

	err = d.InScope(ctx, h.A, func(tx pgx.Tx) error {
		for prov, id := range docs {
			want := llm.CanonicalProvider(prov)
			var got, proposal string
			var updated time.Time
			if err := tx.QueryRow(ctx, `SELECT extraction_provider, pages_proposal ->> 'provider', updated_at FROM documents WHERE id = $1`, id).
				Scan(&got, &proposal, &updated); err != nil {
				return err
			}
			if got != want || proposal != want || !updated.Equal(past) {
				t.Errorf("document of %s: provider %q, proposal %q, updated_at %v", prov, got, proposal, updated)
			}
		}
		rows, err := tx.Query(ctx, `SELECT provider FROM llm_calls ORDER BY provider`)
		if err != nil {
			return err
		}
		got, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		if strings.Join(got, ",") != "anthropic,openai_compat" {
			t.Errorf("llm_calls providers = %v", got)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// RLS is forced again on every table the migration opened.
	var unforced []string
	rows, err := owner.Query(ctx, `SELECT relname FROM pg_class WHERE relname = ANY($1) AND NOT relforcerowsecurity ORDER BY relname`,
		[]string{"documents", "emails", "mail_extractions", "chat_messages", "payslips", "wage_certificates",
			"subscription_terms_suggestions", "utility_letters", "llm_calls"})
	if err != nil {
		t.Fatal(err)
	}
	if unforced, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil || len(unforced) != 0 {
		t.Fatalf("tables without FORCE RLS: %v %v", unforced, err)
	}
}
