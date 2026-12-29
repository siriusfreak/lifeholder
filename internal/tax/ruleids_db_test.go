package tax

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/migrations"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// ruleIDRewrite is the migration of the rewrite step (ADR 0006 §3 step 2), ruleIDContract the contract
// step's (step 3, T10), which repeats the rewrite and then requires the namespace.
const (
	ruleIDRewrite  = "20270204120000_tax_rule_ids_rewrite.sql"
	ruleIDContract = "20270204230000_tax_rule_ids_contract.sql"
)

// bareStoredIDs rewrites the stored rule ids and item origins visible to the members back to the
// bare form: the rows the expand release (T2) writes after a rollback to it, and every row from
// before the rewrite.
func bareStoredIDs(t *testing.T, d *dbtest.DB, members ...scope.Scope) {
	t.Helper()
	for _, s := range members {
		d.MustExec(t, s, `UPDATE tax_findings SET rule_id = substr(rule_id, 4) WHERE rule_id ~ '^de:R[0-9]{3}$'`)
		d.MustExec(t, s, `UPDATE tax_items SET origin = 'rule:' || substr(origin, 9) WHERE origin ~ '^rule:de:R[0-9]{3}$'`)
	}
}

// runRuleIDMigration runs a section ("Up" or "Down") of the rewrite migration as the owner, as a
// start of the release does (a goose Down never runs in production; the test pins it anyway).
func runRuleIDMigration(t *testing.T, d *dbtest.DB, section string) {
	t.Helper()
	if err := ruleIDMigration(t, d, ruleIDRewrite, section); err != nil {
		t.Fatalf("%s %s: %v", ruleIDRewrite, section, err)
	}
}

// ruleIDMigration runs a section of file as the owner and checks that FORCE and the touch triggers
// are back on afterwards (on success; a failed file's transaction rolls back).
func ruleIDMigration(t *testing.T, d *dbtest.DB, file, section string) error {
	t.Helper()
	ctx := context.Background()
	raw, err := fs.ReadFile(migrations.FS, file)
	if err != nil {
		t.Fatal(err)
	}
	_, rest, ok := strings.Cut(string(raw), "-- +goose Up")
	up, down, ok2 := strings.Cut(rest, "-- +goose Down")
	if !ok || !ok2 {
		t.Fatalf("%s: no Up and Down sections", file)
	}
	sql := up
	if section == "Down" {
		sql = down
	}
	owner, err := pgx.Connect(ctx, d.OwnerDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close(ctx)
	sql = strings.NewReplacer("-- +goose StatementBegin", "", "-- +goose StatementEnd", "").Replace(sql)
	if _, err := owner.Exec(ctx, "BEGIN;\n"+sql+"\nCOMMIT;"); err != nil {
		return err
	}
	// FORCE is back on every table the migration opened, and the touch triggers fire again.
	var open []string
	rows, err := owner.Query(ctx, `SELECT c.relname FROM pg_class c WHERE c.relname = ANY($1) AND NOT c.relforcerowsecurity
		UNION ALL SELECT g.tgname FROM pg_trigger g WHERE g.tgname = ANY($2) AND g.tgenabled <> 'O' ORDER BY 1`,
		[]string{"tax_years", "tax_findings", "tax_items"}, []string{"tax_findings_touch", "tax_items_touch"})
	if err != nil {
		t.Fatal(err)
	}
	if open, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil || len(open) != 0 {
		t.Fatalf("after %s: tables without FORCE or disabled triggers: %v %v", section, open, err)
	}
	return nil
}

// countIDForms counts the bare and the qualified rule ids and origins the member sees.
func countIDForms(t *testing.T, d *dbtest.DB, s scope.Scope) (bare, qualified int) {
	t.Helper()
	if err := d.InScope(context.Background(), s, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT
			(SELECT count(*) FROM tax_findings WHERE rule_id ~ '^R') + (SELECT count(*) FROM tax_items WHERE origin ~ '^rule:R'),
			(SELECT count(*) FROM tax_findings WHERE rule_id ~ '^de:') + (SELECT count(*) FROM tax_items WHERE origin ~ '^rule:de:')`).
			Scan(&bare, &qualified)
	}); err != nil {
		t.Fatal(err)
	}
	return bare, qualified
}

// storedTaxRows is what the member sees of the rule columns: per row its local rule (findings) or
// origin (items), its year and updated_at, and the per-year count of each local rule id, which the
// rewrite must leave as they are (roadmap T7).
func storedTaxRows(t *testing.T, d *dbtest.DB, s scope.Scope) (rows map[uuid.UUID]string, perRule map[string]int) {
	t.Helper()
	ctx := context.Background()
	rows, perRule = map[uuid.UUID]string{}, map[string]int{}
	if err := d.InScope(ctx, s, func(tx pgx.Tx) error {
		r, err := tx.Query(ctx, `SELECT f.id, y.year, f.rule_id, f.updated_at FROM tax_findings f JOIN tax_years y ON y.id = f.tax_year_id
			UNION ALL SELECT i.id, y.year, i.origin, i.updated_at FROM tax_items i JOIN tax_years y ON y.id = i.tax_year_id`)
		if err != nil {
			return err
		}
		defer r.Close()
		for r.Next() {
			var id uuid.UUID
			var year int
			var rule string
			var at time.Time
			if err := r.Scan(&id, &year, &rule, &at); err != nil {
				return err
			}
			local := localOrigin(localRule(rule))
			rows[id] = fmt.Sprintf("%d %s %s", year, local, at.UTC().Format(time.RFC3339Nano))
			perRule[fmt.Sprintf("%d %s", year, local)]++
		}
		return r.Err()
	}); err != nil {
		t.Fatal(err)
	}
	return rows, perRule
}

// The store writes and matches the qualified form only (the contract, T10): every finding and item an
// evaluation writes is qualified, reads back local, and the CHECKs refuse a bare id.
func TestRuleIDsQualifiedOnly(t *testing.T) {
	d := dbtest.New(t)
	hh := seedCouple(t, d)
	a := hh.A
	ctx := context.Background()
	var yearID uuid.UUID
	if err := d.InScope(ctx, a, func(tx pgx.Tx) error {
		y, _, err := ensureYear(ctx, tx, a, 2025)
		if err != nil {
			return err
		}
		yearID = y.ID
		f, created, err := upsertFinding(ctx, tx, a, y.ID, Draft{RuleID: "R022", Key: "k", Severity: SevInfo, Form: FormN}, time.Now())
		if err != nil || !created || f.RuleID != "R022" {
			return fmt.Errorf("upsert: %+v %v %v", f, created, err)
		}
		if _, created, err = upsertFinding(ctx, tx, a, y.ID, Draft{RuleID: "de:R022", Key: "k", Severity: SevInfo, Form: FormN},
			time.Now()); err != nil || created {
			return fmt.Errorf("the qualified form of the same rule created a second finding: %v %v", created, err)
		}
		_, ok, err := insertItem(ctx, tx, newItemRow{scope: a, visibility: scope.Household, yearID: y.ID, category: CatArbeitsmittel,
			desc: "x", amount: dec("1"), share: dec("1"), status: ItemSuggested, origin: "rule:R013", originKey: "transaction:1"})
		if err != nil || !ok {
			return fmt.Errorf("insert item: %v %v", ok, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if bare, q := countIDForms(t, d, a); bare != 0 || q != 2 {
		t.Errorf("stored %d bare and %d qualified ids", bare, q)
	}
	for _, q := range []string{
		`INSERT INTO tax_findings (owner_id, household_id, visibility, tax_year_id, rule_id, rule_version, key, severity, form)
			VALUES ($1, $2, 'household', $3, 'R010', 'v', 'k2', 'info', 'N')`,
		`INSERT INTO tax_items (owner_id, household_id, visibility, tax_year_id, category, description, amount, status, origin)
			VALUES ($1, $2, 'household', $3, 'wk.arbeitsmittel', 'x', 1, 'suggested', 'rule:R013')`,
	} {
		err := d.InScope(ctx, a, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, q, a.UserID, a.HouseholdID, yearID)
			return err
		})
		if err == nil || !strings.Contains(err.Error(), "check") {
			t.Errorf("a bare id was stored: %v", err)
		}
	}
}

// The rewrite migration qualifies every bare id of every member, private rows included, keeps
// updated_at and the count per local id and year, leaves manual and other namespaces' origins and a
// bare row whose qualified twin exists alone (instead of failing the start), and can run twice.
func TestRuleIDRewriteMigration(t *testing.T) {
	d := dbtest.New(t, dbtest.WithMigrations(preContract(t))) // bare ids exist only before the contract
	hh := seedCouple(t, d)
	a, b := hh.A, hh.B
	ctx := context.Background()
	past := time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)
	var yearID uuid.UUID
	if err := d.InScope(ctx, a, func(tx pgx.Tx) error {
		y, _, err := ensureYear(ctx, tx, a, 2025)
		yearID = y.ID
		return err
	}); err != nil {
		t.Fatal(err)
	}
	// Rows as the expand release (or any release before this one) wrote them, straight in SQL.
	finding := func(s scope.Scope, vis scope.Visibility, rule, key string) {
		t.Helper()
		d.MustExec(t, s, `INSERT INTO tax_findings (owner_id, household_id, visibility, tax_year_id, rule_id, rule_version, key,
			severity, form, first_seen_at, last_seen_at, created_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, 'v', $6, 'info', 'N', $7, $7, $7, $7)`,
			s.UserID, s.HouseholdID, string(vis), yearID, rule, key, past)
	}
	item := func(s scope.Scope, vis scope.Visibility, origin, key string) {
		t.Helper()
		var k any
		if key != "" {
			k = key
		}
		d.MustExec(t, s, `INSERT INTO tax_items (owner_id, household_id, visibility, tax_year_id, category, description, amount,
			status, origin, origin_key, created_at, updated_at)
			VALUES ($1, $2, $3, $4, 'wk.arbeitsmittel', 'x', 1, 'suggested', $5, $6, $7, $7)`,
			s.UserID, s.HouseholdID, string(vis), yearID, origin, k, past)
	}
	finding(a, scope.Household, "R010", "shared")
	finding(a, scope.Private, "R021", "mine")
	finding(b, scope.Private, "R021", "mine") // the other member's: the owner rewrites it, RLS or not
	finding(b, scope.Household, "R130", "couple")
	finding(a, scope.Household, "core:PARAMS_FINAL", "params")
	finding(a, scope.Household, "R016", "twin") // the expand release never writes a twin; the
	finding(a, scope.Household, "de:R016", "twin")
	item(a, scope.Household, "rule:R013", "transaction:1")
	item(b, scope.Private, "rule:R088", "transaction:2")
	item(a, scope.Household, "rule:R040", "") // no origin key, no unique index
	item(a, scope.Household, "rule:R040", "")
	item(a, scope.Household, "manual", "")
	item(a, scope.Private, "rule:R032", "transaction:3")
	item(a, scope.Private, "rule:de:R032", "transaction:3") // a twin

	beforeA, perRuleA := storedTaxRows(t, d, a)
	beforeB, perRuleB := storedTaxRows(t, d, b)
	runRuleIDMigration(t, d, "Up")
	for name, s := range map[string]scope.Scope{"anna": a, "boris": b} {
		before, perRule := beforeA, perRuleA
		if s == b {
			before, perRule = beforeB, perRuleB
		}
		after, perRuleAfter := storedTaxRows(t, d, s)
		if fmt.Sprint(after) != fmt.Sprint(before) || fmt.Sprint(perRuleAfter) != fmt.Sprint(perRule) {
			t.Errorf("%s: rows or counts per local id changed:\n%v\n%v\n%v\n%v", name, before, after, perRule, perRuleAfter)
		}
	}
	want := map[string]int{"de:R010": 1, "de:R021": 2, "de:R130": 1, "core:PARAMS_FINAL": 1, "R016": 1, "de:R016": 1,
		"rule:de:R013": 1, "rule:de:R088": 1, "rule:de:R040": 2, "manual": 1, "rule:R032": 1, "rule:de:R032": 1}
	owner, err := pgx.Connect(ctx, d.OwnerDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close(ctx)
	read := func() map[string]int {
		t.Helper()
		out := map[string]int{}
		if _, err := owner.Exec(ctx, `ALTER TABLE tax_findings NO FORCE ROW LEVEL SECURITY; ALTER TABLE tax_items NO FORCE ROW LEVEL SECURITY`); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if _, err := owner.Exec(ctx, `ALTER TABLE tax_findings FORCE ROW LEVEL SECURITY; ALTER TABLE tax_items FORCE ROW LEVEL SECURITY`); err != nil {
				t.Fatal(err)
			}
		}()
		rows, err := owner.Query(ctx, `SELECT rule_id FROM tax_findings UNION ALL SELECT origin FROM tax_items`)
		if err != nil {
			t.Fatal(err)
		}
		vals, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range vals {
			out[v]++
		}
		return out
	}
	if got := read(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("stored after the rewrite:\n got %v\nwant %v", got, want)
	}
	// Idempotent: a second run changes nothing.
	runRuleIDMigration(t, d, "Up")
	if again := read(); fmt.Sprint(again) != fmt.Sprint(want) {
		t.Errorf("a second run changed the stored ids: %v", again)
	}
	// Down strips the namespace again where no bare twin is stored.
	runRuleIDMigration(t, d, "Down")
	wantDown := map[string]int{"R010": 1, "R021": 2, "R130": 1, "core:PARAMS_FINAL": 1, "R016": 1, "de:R016": 1,
		"rule:R013": 1, "rule:R088": 1, "rule:R040": 2, "manual": 1, "rule:R032": 1, "rule:de:R032": 1}
	if down := read(); fmt.Sprint(down) != fmt.Sprint(wantDown) {
		t.Errorf("stored after Down:\n got %v\nwant %v", down, wantDown)
	}
	if after, _ := storedTaxRows(t, d, a); fmt.Sprint(after) != fmt.Sprint(beforeA) {
		t.Errorf("Down moved updated_at or a local id:\n%v\n%v", beforeA, after)
	}

	// The contract (T10) repeats the rewrite, then stops on the bare twins with a clear message and
	// changes nothing; without them it qualifies the rest and requires the namespace.
	err = ruleIDMigration(t, d, ruleIDContract, "Up")
	if err == nil || !strings.Contains(err.Error(), "1 tax finding(s) and 1 tax item(s) still have a rule id without a namespace") {
		t.Fatalf("the contract over bare twins = %v", err)
	}
	if down := read(); fmt.Sprint(down) != fmt.Sprint(wantDown) {
		t.Errorf("a refused contract changed the stored ids:\n got %v\nwant %v", down, wantDown)
	}
	runRuleIDMigration(t, d, "Up") // what the previous release's start did; the twins stay bare
	d.MustExec(t, a, `UPDATE tax_findings SET key = 'untwinned' WHERE rule_id = 'R016'`)
	d.MustExec(t, a, `DELETE FROM tax_items WHERE origin = 'rule:R032'`)
	d.MustExec(t, a, `UPDATE tax_findings SET rule_id = 'R010' WHERE rule_id = 'de:R010'`) // the expand release after a rollback
	if err := ruleIDMigration(t, d, ruleIDContract, "Up"); err != nil {
		t.Fatalf("the contract: %v", err)
	}
	wantContract := map[string]int{"de:R010": 1, "de:R021": 2, "de:R130": 1, "core:PARAMS_FINAL": 1, "de:R016": 2,
		"rule:de:R013": 1, "rule:de:R088": 1, "rule:de:R040": 2, "manual": 1, "rule:de:R032": 1}
	if got := read(); fmt.Sprint(got) != fmt.Sprint(wantContract) {
		t.Errorf("stored after the contract:\n got %v\nwant %v", got, wantContract)
	}
	if err := d.InScope(ctx, a, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE tax_findings SET rule_id = 'R010' WHERE rule_id = 'de:R010'`)
		return err
	}); err == nil || !strings.Contains(err.Error(), "tax_findings_rule_id_check") {
		t.Errorf("a bare id after the contract = %v", err)
	}
}

// A household evaluated by this release (qualified rows), its ids made bare as the expand release
// writes them (a rollback), then the contract's migration and an evaluation once more: every finding
// and item reads back as before, nothing is created or suggested anew, and the migration keeps
// updated_at and the findings per local id and year.
func TestEvaluationAcrossTheRuleIDRewrite(t *testing.T) {
	d := dbtest.New(t, dbtest.WithMigrations(preContract(t))) // bare ids exist only before the contract
	ctx := context.Background()
	lab := newGoldenLabels()
	anna, boris := goldenSeedHousehold(t, d, lab)
	src := &goldenSources{wages: map[int][]WageSummary{}}
	clk := clock.NewFake(time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC))
	jobs := &recordingInserter{}
	catalog, err := events.NewCatalog(KindSpecs()...)
	if err != nil {
		t.Fatal(err)
	}
	svc := withModules(NewService(d, events.NewOutbox(catalog, jobs, clk), Sources{Wages: src, Capital: src, Subscriptions: src},
		clk, discard)).WithPurchases(PurchaseOptions{Jobs: jobs})
	members := map[uuid.UUID]scope.Scope{anna.UserID: anna, boris.UserID: boris}
	for _, y := range goldenYears {
		h := goldenDemoHousehold(y, 2, lab)
		src.wages[y] = h.wages
		src.subs = append(src.subs, h.subs...)
		if _, err := svc.UpdateYear(ctx, anna, y, YearPatch{Assessment: &h.assessment}); err != nil {
			t.Fatal(err)
		}
		for _, p := range h.persons {
			if _, err := svc.UpdatePerson(ctx, anna, y, p.user, p.patch); err != nil {
				t.Fatal(err)
			}
		}
		for _, it := range h.items {
			if _, err := svc.CreateItem(ctx, members[it.owner], y, it.item); err != nil {
				t.Fatal(err)
			}
		}
		for _, gp := range h.purchases {
			goldenSeedPurchase(t, d, members[gp.owner], gp, lab)
		}
	}
	evaluate := func(round string) (created, suggested int) {
		t.Helper()
		for _, y := range goldenYears {
			for _, s := range []scope.Scope{anna, boris} {
				res, err := svc.Evaluate(ctx, s, y, "system")
				if err != nil {
					t.Fatalf("%s: evaluate %d: %v", round, y, err)
				}
				created, suggested = created+res.Created, suggested+res.Suggested
				clk.Advance(time.Minute)
			}
		}
		return created, suggested
	}
	views := func() string {
		t.Helper()
		out := map[string]any{}
		for _, y := range goldenYears {
			goldenLabelItems(t, svc, y, lab, anna, boris)
			for name, s := range map[string]scope.Scope{"anna": anna, "boris": boris} {
				out[fmt.Sprintf("%d/%s", y, name)] = goldenServiceView(t, svc, s, y, lab)
			}
		}
		b, err := json.MarshalIndent(out, "", " ")
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	evaluate("first")
	evaluate("settled") // a second run reaches the fixed point (a confirmed policy's rerun, R036 parts)
	before := views()
	bare0, q0 := countIDForms(t, d, anna)
	if bare0 != 0 || q0 == 0 {
		t.Fatalf("this release's evaluation stored %d bare and %d qualified ids", bare0, q0)
	}
	unchanged := func(round string) {
		t.Helper()
		if created, suggested := evaluate(round); created != 0 || suggested != 0 {
			t.Errorf("%s: the evaluation created %d findings and suggested %d items", round, created, suggested)
		}
		if after := views(); after != before {
			t.Errorf("%s: the views changed:\n%s", round, goldenLineDiff([]byte(before), []byte(after)))
		}
	}

	// A rollback to the expand release: its bare form. This release reads only the qualified form
	// since the contract, whose migration (repeating the rewrite) runs before it serves.
	bareStoredIDs(t, d, anna, boris)
	if bare, q := countIDForms(t, d, anna); bare != q0 || q != 0 {
		t.Errorf("after the rollback anna sees %d bare and %d qualified ids, want %d and 0", bare, q, q0)
	}

	// The contract: every id qualified, updated_at and the findings per local id and year kept.
	rowsA, perRuleA := storedTaxRows(t, d, anna)
	rowsB, perRuleB := storedTaxRows(t, d, boris)
	if err := ruleIDMigration(t, d, ruleIDContract, "Up"); err != nil {
		t.Fatal(err)
	}
	afterA, afterRuleA := storedTaxRows(t, d, anna)
	afterB, afterRuleB := storedTaxRows(t, d, boris)
	if fmt.Sprint(afterA) != fmt.Sprint(rowsA) || fmt.Sprint(afterB) != fmt.Sprint(rowsB) ||
		fmt.Sprint(afterRuleA) != fmt.Sprint(perRuleA) || fmt.Sprint(afterRuleB) != fmt.Sprint(perRuleB) {
		t.Errorf("the rewrite moved updated_at or changed the findings per local id and year:\n%v\n%v", perRuleA, afterRuleA)
	}
	if bare, q := countIDForms(t, d, anna); bare != 0 || q != q0 {
		t.Errorf("after the rewrite anna sees %d bare and %d qualified ids, want 0 and %d", bare, q, q0)
	}
	unchanged("after the rewrite")
	if bare, q := countIDForms(t, d, anna); bare != 0 || q != q0 {
		t.Errorf("after the last evaluation anna sees %d bare and %d qualified ids, want 0 and %d", bare, q, q0)
	}
}
