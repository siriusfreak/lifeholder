package index

import (
	"context"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/dbtest"
)

// The language table is one source with two readers: Go (FTSConfig, ChunkLang) and SQL
// (lh_fts_config, which generated columns call). This holds them to each other and to the
// server's own list of configurations, so a Postgres that ships a new Snowball configuration fails
// here until the table and a new migration map it.
func TestLanguagesMatchPostgres(t *testing.T) {
	d := dbtest.New(t)
	ctx := context.Background()
	var cfgs []string
	got := map[string]string{}
	codes := []string{LangSimple, "", "xx", "german", "DE", "de-AT"}
	for _, l := range languages {
		codes = append(codes, l.Code)
	}
	if err := d.Unscoped(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT cfgname::text FROM pg_ts_config
			WHERE cfgnamespace = 'pg_catalog'::regnamespace AND cfgname <> 'simple' ORDER BY cfgname`)
		if err != nil {
			return err
		}
		if cfgs, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
			return err
		}
		for _, c := range codes {
			var cfg string
			if err := tx.QueryRow(ctx, `SELECT lh_fts_config($1)::text`, c).Scan(&cfg); err != nil {
				return err
			}
			got[c] = cfg
		}
		var null string
		if err := tx.QueryRow(ctx, `SELECT lh_fts_config(NULL)::text`).Scan(&null); err != nil {
			return err
		}
		got["<null>"] = null
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(cfgs) < 25 {
		t.Fatalf("only %d configurations on the server: %v", len(cfgs), cfgs)
	}
	var mapped []string
	for _, l := range languages {
		if l.Config != "" {
			mapped = append(mapped, l.Config)
		}
	}
	slices.Sort(mapped)
	for _, c := range cfgs {
		if !slices.Contains(mapped, c) {
			t.Errorf("Postgres configuration %q has no code in the language table (and lh_fts_config)", c)
		}
	}
	for _, c := range mapped {
		if !slices.Contains(cfgs, c) {
			t.Errorf("the language table maps to %q, which Postgres does not have", c)
		}
	}
	for c, cfg := range got {
		want := "simple"
		if c != "<null>" {
			want = FTSConfig(c)
		}
		if cfg != want {
			t.Errorf("lh_fts_config(%q) = %q, Go's FTSConfig says %q", c, cfg, want)
		}
	}
}
