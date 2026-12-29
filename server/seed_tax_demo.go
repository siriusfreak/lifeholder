//go:build dev

package server

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// runDevCommand runs the dev-only subcommands (`go run -tags dev ./cmd/lifeholder <name>`); ok is
// false when args name none, and main then starts the server.
func runDevCommand(ctx context.Context, args []string, getenv func(string) string, stdout io.Writer) (code int, ok bool) {
	if len(args) == 0 || args[0] != "seed-tax-demo" {
		return 0, false
	}
	if err := seedTaxDemo(ctx, args[1:], getenv, stdout); err != nil {
		fmt.Fprintln(stdout, "seed-tax-demo:", err)
		return 1, true
	}
	return 0, true
}

// seedProvider marks every row the tax demo seed writes (llm_provider / extraction_provider /
// provider columns, the "demo:" subscription keys, the demo IBANs), so --reset finds them again.
const seedProvider = "seed-tax-demo"

// seedTaxDemoYear is the tax year of the dev seed (the end-to-end check's figures are for it).
const seedTaxDemoYear = 2025

// seedTaxDemo fills the dev household with the synthetic purchases and insurances of spec §13.1:
// Anna (the first HOUSEHOLD_MEMBERS email) and Boris (the second), the tax-year part of
// `lifeholder seed-demo` (demo_seeder.go) for 2025. Unlike seed-demo it runs next to a dev
// sign-in on any dev database, and its --reset deletes only its own rows.
func seedTaxDemo(ctx context.Context, args []string, getenv func(string) string, stdout io.Writer) error {
	fs := flag.NewFlagSet("seed-tax-demo", flag.ContinueOnError)
	fs.SetOutput(stdout)
	reset := fs.Bool("reset", false, "delete the earlier demo data (and the demo users' tax registers) first")
	backfill := fs.Bool("backfill", false, "also queue the confirmed tax backfill of 2025 and 2026 for both users")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if getenv("KUBERNETES_SERVICE_HOST") != "" {
		return errors.New("refused inside Kubernetes: the demo seed is for local dev databases only")
	}
	a, err := newApp(ctx, getenv, stdout)
	if err != nil {
		return err
	}
	defer a.close(context.WithoutCancel(ctx))
	if len(a.cfg.HouseholdMembers) < 2 {
		return errors.New("HOUSEHOLD_MEMBERS needs two emails (Anna = owner, Boris = spouse)")
	}
	s, err := newDemoSeeder(a, stdout, seedProvider, seedTaxDemoYear)
	if err != nil {
		return err
	}
	anna, err := s.member(ctx, a.cfg.HouseholdMembers[0], "Anna")
	if err != nil {
		return err
	}
	boris, err := s.member(ctx, a.cfg.HouseholdMembers[1], "Boris")
	if err != nil {
		return err
	}
	seeded, err := taxDemoSeeded(ctx, s, anna)
	if err != nil {
		return err
	}
	if seeded && !*reset {
		return errors.New("the demo data is already there; run with --reset to replace it")
	}
	if *reset {
		for _, u := range []scope.Scope{anna, boris} {
			if err := taxDemoReset(ctx, s, u); err != nil {
				return fmt.Errorf("reset: %w", err)
			}
		}
	}
	if err := s.taxAnna(ctx, anna); err != nil {
		return fmt.Errorf("anna: %w", err)
	}
	if err := s.taxBoris(ctx, boris); err != nil {
		return fmt.Errorf("boris: %w", err)
	}
	if *backfill {
		for _, u := range []scope.Scope{anna, boris} {
			for _, y := range []int{2025, 2026} {
				if err := s.tax.Service().StartPurchaseBackfill(ctx, u, y, true); err != nil {
					return fmt.Errorf("backfill %d: %w", y, err)
				}
			}
		}
	}
	fmt.Fprintln(stdout, "seed-tax-demo: done. Start `make run-dev`, open Taxes → Purchases 2025 (Налоги → Покупки 2025) and run the backfill"+
		" (or pass --backfill); DEV_AUTH_USER picks who you are.")
	return nil
}

func taxDemoSeeded(ctx context.Context, s *demoSeeder, anna scope.Scope) (bool, error) {
	var n int
	err := s.a.pools.InScope(ctx, anna, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM mail_extractions WHERE owner_id = lh_user_id() AND llm_provider = $1`,
			seedProvider).Scan(&n)
	})
	return n > 0, err
}

// taxDemoReset deletes the user's demo rows and the user's whole tax register (purchases,
// insurances and the items they made): the register is derived and the next refresh rebuilds it.
func taxDemoReset(ctx context.Context, s *demoSeeder, u scope.Scope) error {
	return s.a.pools.InScope(ctx, u, func(tx pgx.Tx) error {
		stmts := []string{
			`DELETE FROM tax_items WHERE owner_id = lh_user_id()
				AND (purchase_line_id IS NOT NULL OR asset_id IS NOT NULL OR insurance_id IS NOT NULL)`,
			`DELETE FROM tax_assets WHERE owner_id = lh_user_id()`,
			`DELETE FROM tax_purchases WHERE owner_id = lh_user_id()`,
			`DELETE FROM tax_purchase_prefs WHERE owner_id = lh_user_id()`,
			`DELETE FROM tax_insurances WHERE owner_id = lh_user_id()`,
			`DELETE FROM evidence_links WHERE owner_id = lh_user_id() AND (
				from_id IN (SELECT id FROM mail_extractions WHERE owner_id = lh_user_id() AND llm_provider = $1)
				OR from_id IN (SELECT id FROM documents WHERE owner_id = lh_user_id() AND extraction_provider = $1)
				OR to_id IN (SELECT t.id FROM transactions t JOIN accounts a ON a.id = t.account_id
					WHERE a.owner_id = lh_user_id() AND a.iban = ANY($2)))`,
			`DELETE FROM finance_receipt_matches WHERE owner_id = lh_user_id()
				AND extraction_id IN (SELECT id FROM mail_extractions WHERE owner_id = lh_user_id() AND llm_provider = $1)`,
			`DELETE FROM subscriptions WHERE owner_id = lh_user_id() AND notes LIKE $1 || '%'`,
			`DELETE FROM shipments WHERE owner_id = lh_user_id() AND tracking_number LIKE 'DEMO%'`,
			`DELETE FROM orders WHERE owner_id = lh_user_id() AND order_ref LIKE '302-90%'`,
			`DELETE FROM mail_extractions WHERE owner_id = lh_user_id() AND llm_provider = $1`,
			`DELETE FROM wage_certificates WHERE owner_id = lh_user_id() AND provider = $1`,
			`DELETE FROM documents WHERE owner_id = lh_user_id() AND extraction_provider = $1`,
			`DELETE FROM accounts WHERE owner_id = lh_user_id() AND iban = ANY($2)`,
		}
		ibans := []string{demoIBANAnna, demoIBANKlarna, demoIBANJoint}
		for _, q := range stmts {
			var args []any
			if strings.Contains(q, "$1") {
				args = append(args, seedProvider)
			}
			if strings.Contains(q, "$2") {
				if args == nil {
					q = strings.ReplaceAll(q, "$2", "$1")
				}
				args = append(args, ibans)
			}
			if _, err := tx.Exec(ctx, q, args...); err != nil {
				return fmt.Errorf("%.60s: %w", strings.Join(strings.Fields(q), " "), err)
			}
		}
		return nil
	})
}
