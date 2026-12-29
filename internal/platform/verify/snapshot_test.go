package verify

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestReadOnlyDSN(t *testing.T) {
	for in, want := range map[string]string{
		"postgres://u:p@h:5432/db?sslmode=disable":                            "postgres://u:p@h:5432/db?default_transaction_read_only=on&sslmode=disable",
		"postgresql://u@h/db?default_transaction_read_only=off":               "postgresql://u@h/db?default_transaction_read_only=on",
		"host=h user=u dbname=db default_transaction_read_only=off":           "host=h user=u dbname=db default_transaction_read_only=off default_transaction_read_only=on",
		"postgres://u:p%40ss@h/db?application_name=lifeholder&sslmode=verify": "postgres://u:p%40ss@h/db?application_name=lifeholder&default_transaction_read_only=on&sslmode=verify",
	} {
		got, err := ReadOnlyDSN(in)
		if err != nil || got != want {
			t.Errorf("ReadOnlyDSN(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := ReadOnlyDSN(" "); err == nil {
		t.Error("an empty DSN is accepted")
	}
}

// Open's pools refuse every write on the server, on both roles and on every borrow: a session's
// SET cannot switch it off for the next borrower either, because RESET ALL (db's AfterRelease)
// goes back to the startup setting.
func TestOpenRefusesWrites(t *testing.T) {
	d := dbtest.New(t)
	h := d.SeedHousehold(t)
	ctx := context.Background()
	pools, err := Open(ctx, d.AppDSN, d.SystemDSN, slog.New(slog.DiscardHandler), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pools.Close)
	for i := range 6 {
		err := pools.InScope(ctx, h.A, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `UPDATE users SET display_name = 'x' WHERE id = lh_user_id()`)
			return err
		})
		if !IsReadOnlyViolation(err) {
			t.Fatalf("borrow %d: a scoped write: %v", i, err)
		}
	}
	for _, stmt := range []string{`UPDATE households SET name = 'x'`, `SELECT nextval(pg_get_serial_sequence('goose_db_version', 'id'))`,
		`CREATE TABLE verify_probe (x int)`} {
		err = pools.AsSystem(ctx, "test: a system write", func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, stmt)
			return err
		})
		if !IsReadOnlyViolation(err) {
			t.Errorf("%s on the system role: %v", stmt, err)
		}
	}
	// A SET by a bug does not outlive RESET ALL.
	dsn, _ := ReadOnlyDSN(d.AppDSN)
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	var ro string
	if _, err := conn.Exec(ctx, "SET default_transaction_read_only = off"); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, "RESET ALL"); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(ctx, "SHOW default_transaction_read_only").Scan(&ro); err != nil || ro != "on" {
		t.Errorf("after RESET ALL: %q, %v", ro, err)
	}
	// The ordinary pools are not read-only: CheckReadOnly says so.
	if err := CheckReadOnly(ctx, d.App()); !errors.Is(err, ErrNotReadOnly) {
		t.Errorf("CheckReadOnly on a writable pool: %v", err)
	}
}

// TestRunRefusalsAndPanics: a read path that logs a read-only refusal and goes on fails its
// section (the result is kept), one logged outside every section fails the run, a panicking
// collector fails only its section, and Run's own warnings are no refusal.
func TestRunRefusalsAndPanics(t *testing.T) {
	d := dbtest.New(t)
	h := d.SeedHousehold(t)
	ctx := context.Background()
	var logged bytes.Buffer
	refusals := NewRefusals(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelError}))
	logger := slog.New(refusals)
	pools, err := Open(ctx, d.AppDSN, d.SystemDSN, logger, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pools.Close)
	write := func(ctx context.Context, sc scope.Scope) error {
		return pools.InScope(ctx, sc, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `UPDATE users SET display_name = 'x' WHERE id = lh_user_id()`)
			return err
		})
	}
	opts := Options{DB: pools, At: time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC), Logger: logger, Refusals: refusals,
		Members: []Section{
			{Name: "swallows", Collect: func(ctx context.Context, sc scope.Scope) (any, error) {
				err := write(ctx, sc)
				logger.WarnContext(ctx, "cache: store failed", "error", err) // and goes on
				return map[string]any{"total": "1"}, nil
			}},
			{Name: "fails", Collect: func(ctx context.Context, sc scope.Scope) (any, error) { return nil, write(ctx, sc) }},
			{Name: "panics", Collect: func(context.Context, scope.Scope) (any, error) { panic("boom") }},
			{Name: "fine", Collect: func(context.Context, scope.Scope) (any, error) {
				go logger.Warn("detached", "error", write(ctx, h.A)) // no section's context
				time.Sleep(50 * time.Millisecond)
				return "ok", nil
			}},
		},
		Household: h.ID,
	}
	snap, err := Run(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, f := range snap.Failed {
		_, name, _ := strings.Cut(strings.TrimPrefix(f.Path, "/households/"+h.ID.String()+"/members/"), "/")
		if f.Path == "" {
			name = "(run)"
		}
		if got[name] == "" {
			got[name] = f.Err
		}
	}
	for name, want := range map[string]string{"swallows": "logged the refusal", "fails": "SQLSTATE 25006",
		"panics": "panicked: boom", "(run)": "outside the sections: detached"} {
		if !strings.Contains(got[name], want) {
			t.Errorf("%s: %q, want %q (failures %+v)", name, got[name], want, snap.Failed)
		}
	}
	if _, ok := got["fine"]; ok || strings.Contains(got["fails"], "logged the refusal") {
		t.Errorf("failures: %+v", snap.Failed)
	}
	m := snap.Tree["households"].(map[string]any)[h.ID.String()].(map[string]any)["members"].(map[string]any)[h.A.UserID.String()].(map[string]any)
	if m["swallows"].(map[string]any)["total"] != "1" || m["fine"] != "ok" {
		t.Errorf("member A: %v", m)
	}
	// The command's level still applies to what reaches its handler; nothing is left noted.
	if logged.Len() != 0 || refusals.rest() != nil {
		t.Errorf("below the handler's level: %q; left over: %v", logged.String(), refusals.rest())
	}
}

// Run lists every household and member, computes the sections in each member's scope, records a
// failing section in place, reads the ledgers and writes the same bytes twice.
func TestRun(t *testing.T) {
	d := dbtest.New(t)
	h := d.SeedHousehold(t)
	ctx := context.Background()
	var reasons []string
	pools, err := Open(ctx, d.AppDSN, d.SystemDSN, slog.New(slog.DiscardHandler), func(r string) { reasons = append(reasons, r) })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pools.Close)
	at := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	var seen []scope.Scope
	opts := Options{DB: pools, At: at,
		Members: []Section{
			{Name: "profile", Collect: func(ctx context.Context, sc scope.Scope) (any, error) {
				if got, ok := scope.From(ctx); !ok || got != sc {
					t.Errorf("the context carries %v, not %v", got, sc)
				}
				seen = append(seen, sc)
				var p struct {
					DisplayName string
					Role        string
					UpdatedAt   time.Time
				}
				err := pools.InScope(ctx, sc, func(tx pgx.Tx) error {
					return tx.QueryRow(ctx, `SELECT display_name, role, updated_at FROM users WHERE id = lh_user_id()`).
						Scan(&p.DisplayName, &p.Role, &p.UpdatedAt)
				})
				return p, err
			}},
			{Name: "writes", Collect: func(ctx context.Context, sc scope.Scope) (any, error) {
				return nil, pools.InScope(ctx, sc, func(tx pgx.Tx) error {
					_, err := tx.Exec(ctx, `UPDATE users SET display_name = 'x' WHERE id = lh_user_id()`)
					return err
				})
			}},
		},
		Households: []HouseholdSection{{Name: "units", Collect: func(_ context.Context, hh Household) (any, error) {
			return map[string]any{"members": len(hh.Members)}, nil
		}}},
	}
	snap, err := Run(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(seen) != 2 {
		t.Fatalf("members seen: %v", seen)
	}
	for _, r := range reasons {
		if !strings.HasPrefix(r, SystemReasonPrefix) {
			t.Errorf("system transaction %q", r)
		}
	}
	if len(reasons) != 2 {
		t.Errorf("system transactions: %v, want the ledgers and the fan-out", reasons)
	}
	if len(snap.Failed) != 2 || !strings.Contains(snap.Failed[0].Err, "read-only") {
		t.Errorf("failures: %+v", snap.Failed)
	}
	var first, second bytes.Buffer
	if err := snap.Write(&first); err != nil {
		t.Fatal(err)
	}
	snap2, err := Run(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	if err := snap2.Write(&second); err != nil {
		t.Fatal(err)
	}
	if first.String() != second.String() {
		t.Errorf("two runs differ:\n%s\n%s", first.String(), second.String())
	}
	out := first.String()
	hid, a := h.ID.String(), h.A.UserID.String()
	for _, s := range []string{`"format": 1`, `"as_of": "2026-12-25T12:00:00Z"`, `"goose_db_version": {`, `"river_migration": {`,
		`"` + hid + `": {`, `"units": {`, `"members": 2`, `"` + a + `": {`, `"display_name": "A"`, `"role": "owner"`,
		`"error": "ERROR: cannot execute UPDATE in a read-only transaction (SQLSTATE 25006)"`} {
		if !strings.Contains(out, s) {
			t.Errorf("snapshot lacks %s:\n%s", s, out)
		}
	}
	if strings.Contains(out, "updated_at") {
		t.Errorf("bookkeeping in the snapshot:\n%s", out)
	}
	tree := snap.Tree
	ledger := tree["ledgers"].(map[string]any)["goose_db_version"].(map[string]any)
	if versions := ledger["versions"].(map[string]any); len(versions) < 100 || versions[ledger["latest"].(string)] != "applied" {
		t.Errorf("core ledger: %d versions, latest %v", len(versions), ledger["latest"])
	}

	// --only and --household narrow the run; unknown names and households are refused.
	opts.Only, opts.Household = []string{"units"}, h.ID
	snap, err = Run(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := snap.Tree["ledgers"]; ok || len(snap.Failed) != 0 {
		t.Errorf("--only units: %v", snap.Tree)
	}
	opts.Only = []string{"tax"}
	if _, err := Run(ctx, opts); err == nil || !strings.Contains(err.Error(), "ledgers, profile, units, writes") {
		t.Errorf("an unknown section: %v", err)
	}
	opts.Only, opts.Household = nil, uuid.New()
	if _, err := Run(ctx, opts); err == nil {
		t.Error("an unknown household is accepted")
	}
	opts.Household = uuid.Nil
	opts.Members = append(opts.Members, Section{Name: "members", Collect: opts.Members[0].Collect})
	if _, err := Run(ctx, opts); err == nil {
		t.Error("a reserved section name is accepted")
	}
}

func TestParseAt(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 24, 23, 30, 0, 0, time.UTC) // already the 25th in Berlin
	for in, want := range map[string]string{
		"":                          "2026-12-25T11:00:00Z",
		"2026-03-29":                "2026-03-29T10:00:00Z", // the day summer time starts
		"2026-07-01T08:00:00+02:00": "2026-07-01T06:00:00Z",
	} {
		got, err := ParseAt(in, berlin, now)
		if err != nil || got.UTC().Format(time.RFC3339) != want {
			t.Errorf("ParseAt(%q) = %v, %v; want %s", in, got, err, want)
		}
	}
	for _, bad := range []string{"2026-13-01", "yesterday", "2026-12-25 12:00"} {
		if _, err := ParseAt(bad, berlin, now); err == nil {
			t.Errorf("ParseAt(%q) accepted", bad)
		}
	}
}
