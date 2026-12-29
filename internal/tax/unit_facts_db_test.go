package tax

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/shopspring/decimal"

	taxv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/tax/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/tax/v1/taxv1connect"
	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
	"github.com/siriusfreak/lifeholder/sdk/taxsys"
)

// unitFactsFixture is a married couple (A, B) with persons, a system that needs every member's
// balances on 1 January 2025, finance's balances as the provider and a recording job client.
type unitFactsFixture struct {
	*unitsFixture
	jobs *recordingInserter
	a, b scope.Scope
}

var unitJan = time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)

// scopedBank is a finance balance reader as the port promises it: every account the caller's scope
// reads (RLS decides), with its stored balance (finance's own walk is tested in finance).
type scopedBank struct{ db DB }

func (b scopedBank) BalanceAt(context.Context, scope.Scope, uuid.UUID, time.Time) (finport.Balance, error) {
	return finport.Balance{}, ErrNotFound
}

func (b scopedBank) BalancesAt(ctx context.Context, sc scope.Scope, on time.Time) ([]finport.Balance, error) {
	var out []finport.Balance
	err := b.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, owner_id, name, kind, currency, visibility = 'household', balance::text
			FROM accounts ORDER BY name`)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (finport.Balance, error) {
			x := finport.Balance{On: on, Origin: finport.OriginUnknown}
			var bal *string
			err := r.Scan(&x.AccountID, &x.OwnerID, &x.Name, &x.Kind, &x.Currency, &x.Shared, &bal)
			if bal != nil {
				d := decimal.RequireFromString(*bal)
				x.Amount, x.Origin = &d, finport.OriginProvider
			}
			return x, err
		})
		return err
	})
	return out, err
}

func newUnitFactsFixture(t *testing.T, needs bool) *unitFactsFixture {
	t.Helper()
	f := &unitFactsFixture{unitsFixture: newUnitsFixture(t, 2), jobs: &recordingInserter{}}
	f.a, f.b = f.hh.Adults[0], f.hh.Adults[1]
	f.relate(t, f.hh.AdultPersons[0], f.hh.AdultPersons[1], "married", false)
	f.svc.jobs = f.jobs
	if needs {
		f.svc.unitNeedsFor = func(year int) []taxsys.FactRequest {
			if year != 2025 {
				return nil
			}
			return []taxsys.FactRequest{taxsys.On(taxsys.FactBalancesAt, unitJan)}
		}
	}
	if err := f.svc.UseFactSources(BalanceFacts{Bank: scopedBank{f.db}}); err != nil {
		t.Fatal(err)
	}
	return f
}

// account adds a file-imported account with a balance on 1 January 2025 (balance "" = none).
func (f *unitFactsFixture) account(t *testing.T, sc scope.Scope, vis scope.Visibility, kind, name, balance string) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	var bal, at any
	if balance != "" {
		bal, at = balance, unitJan
	}
	if err := f.db.InScope(context.Background(), sc, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `INSERT INTO accounts (owner_id, household_id, visibility, source, name, kind,
			balance, balance_at) VALUES ($1, $2, $3, 'file', $4, $5, $6::numeric, $7) RETURNING id`,
			sc.UserID, sc.HouseholdID, string(vis), name, kind, bal, at).Scan(&id)
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

func (f *unitFactsFixture) evaluate(t *testing.T, sc scope.Scope) {
	t.Helper()
	if _, err := f.svc.Evaluate(context.Background(), sc, 2025, "user"); err != nil {
		t.Fatal(err)
	}
}

// priv is the viewer's open core:PRIV01 findings by key.
func (f *unitFactsFixture) priv(t *testing.T, sc scope.Scope) map[string]Finding {
	t.Helper()
	out := map[string]Finding{}
	if err := f.db.InScope(context.Background(), sc, func(tx pgx.Tx) error {
		y, err := findYear(context.Background(), tx, 2025, false)
		if err != nil {
			return err
		}
		fs, err := listFindings(context.Background(), tx, y.ID, []FindingStatus{FindingOpen})
		for _, x := range fs {
			if x.RuleID == RulePrivNotShared {
				out[x.Key] = x
			}
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

func (f *unitFactsFixture) count(t *testing.T, sc scope.Scope, q string, args ...any) int {
	t.Helper()
	var n int
	if err := f.db.InScope(context.Background(), sc, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), q, args...).Scan(&n)
	}); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return n
}

// queuedKinds counts the queued jobs by kind and forgets them.
func (f *unitFactsFixture) queuedKinds() map[string]int {
	f.jobs.mu.Lock()
	defer f.jobs.mu.Unlock()
	out := map[string]int{}
	for _, a := range f.jobs.args {
		out[a.Kind()]++
	}
	f.jobs.args = nil
	return out
}

func (f *unitFactsFixture) queued(kind string) int {
	f.jobs.mu.Lock()
	defer f.jobs.mu.Unlock()
	n := 0
	for _, a := range f.jobs.args {
		if a.Kind() == kind {
			n++
		}
	}
	f.jobs.args = nil
	return n
}

// The RLS suite of T9: a partner's accounts are never readable, not even through the facts the
// caller's scope gathers; only the aggregate the partner's own job writes after the partner opted in,
// and only while the opt-in lasts. Until then the viewer's evaluation says so (core:PRIV01, private).
func TestUnitFactsPartnerPrivacy(t *testing.T) {
	f := newUnitFactsFixture(t, true)
	ctx := context.Background()
	f.account(t, f.a, scope.Private, "savings", "A savings", "1000.00")
	f.account(t, f.a, scope.Household, "checking", "Joint", "500.00")
	bSavings := f.account(t, f.b, scope.Private, "savings", "B secret savings", "2000.00")
	bGiro := f.account(t, f.b, scope.Private, "checking", "B giro", "")
	partner := []any{[]uuid.UUID{bSavings, bGiro}}

	// A never reads B's private accounts, directly or through what A's scope gathers.
	if n := f.count(t, f.a, `SELECT count(*) FROM accounts WHERE id = ANY($1)`, partner...); n != 0 {
		t.Fatalf("A reads %d of B's private accounts", n)
	}
	bal, err := BalanceFacts{Bank: scopedBank{f.db}}.BalancesAt(ctx, f.a, unitJan)
	if err != nil {
		t.Fatal(err)
	}
	if len(bal) != 2 || slices.ContainsFunc(bal, func(b taxsys.Balance) bool { return b.OwnerID == f.b.UserID }) {
		t.Fatalf("A's balances: %+v", bal)
	}

	// Nobody shares: each one's evaluation raises PRIV01 about the other, private to the viewer.
	f.evaluate(t, f.a)
	f.evaluate(t, f.b)
	bKey, aKey := f.hh.AdultPersons[1].String(), f.hh.AdultPersons[0].String()
	pa, pb := f.priv(t, f.a), f.priv(t, f.b)
	if x, ok := pa[bKey]; !ok || len(pa) != 1 || x.Variant != "" || x.Visibility != scope.Private || x.Params["member"] != "B" ||
		x.Params["facts"] != "balances_at.20250101" {
		t.Fatalf("A's PRIV01: %+v", pa)
	}
	if _, ok := pb[aKey]; !ok || len(pb) != 1 {
		t.Fatalf("B's PRIV01 (A's must stay A's): %+v", pb)
	}

	sh, err := f.svc.UnitSharing(ctx, f.b, 2025)
	if err != nil {
		t.Fatal(err)
	}
	if !sh.Available || sh.UnitKind != UnitCouple || !slices.Equal(sh.Needed, []string{"balances_at.20250101"}) ||
		len(sh.Members) != 2 || sh.Members[0].UserID != f.a.UserID || !sh.Members[1].Me || sh.Members[0].Shared || sh.Members[1].Shared {
		t.Fatalf("B's sharing: %+v", sh)
	}

	// A cannot write an aggregate without opting in, nor one in B's name, nor B's opt-in.
	unit := sh.UnitID
	for _, q := range []string{
		`INSERT INTO tax_unit_facts (owner_id, household_id, visibility, tax_unit_id, year, kind, figures, computed_at)
			VALUES ($1, $2, 'household', $3, 2025, 'balances_at.20250101', '{}', now())`,
		`INSERT INTO tax_unit_fact_shares (owner_id, household_id, tax_unit_id) VALUES ($4, $2, $3)`,
	} {
		err := f.db.InScope(ctx, f.a, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, q, f.a.UserID, f.a.HouseholdID, unit, f.b.UserID)
			return err
		})
		if err == nil {
			t.Errorf("A wrote %s", q)
		}
	}

	// B opts in: B's job is queued; until it ran, A's PRIV01 says the figures are on their way.
	if sh, err = f.svc.SetUnitSharing(ctx, f.b, 2025, true); err != nil || !sh.Members[1].Shared {
		t.Fatalf("opt in: %+v %v", sh, err)
	}
	if n := f.queuedKinds(); n[UnitFactsArgs{}.Kind()] != 1 || n[EvaluateArgs{}.Kind()] != 2 {
		t.Errorf("queued at the opt-in: %v", n)
	}
	f.evaluate(t, f.a)
	if x := f.priv(t, f.a)[bKey]; x.Variant != "pending" {
		t.Errorf("A's PRIV01 after B's opt-in: %+v", x)
	}

	// B's job writes B's aggregate in B's scope and queues the unit's evaluations.
	run, err := f.svc.RefreshUnitFacts(ctx, f.b)
	if err != nil || run.Written != 1 {
		t.Fatalf("refresh %+v %v", run, err)
	}
	if n := f.queued(EvaluateArgs{}.Kind()); n != 2 {
		t.Errorf("%d evaluations queued after the aggregate changed", n)
	}
	facts, err := f.svc.UnitFacts(ctx, f.a, 2025)
	if err != nil || len(facts) != 1 || facts[0].OwnerID != f.b.UserID || facts[0].Key != "balances_at.20250101" {
		t.Fatalf("A's unit facts: %+v %v", facts, err)
	}
	var agg BalanceAggregate
	if err := json.Unmarshal(facts[0].Figures, &agg); err != nil {
		t.Fatal(err)
	}
	if agg.Accounts != 1 || agg.Unknown != 1 || len(agg.Totals) != 2 || agg.Totals[1].Kind != "savings" ||
		agg.Totals[1].Amount.String() != "2000" {
		t.Errorf("B's aggregate: %s", facts[0].Figures)
	}
	for _, leak := range []string{bSavings.String(), bGiro.String(), "secret", "giro"} {
		if strings.Contains(strings.ToLower(string(facts[0].Figures)), strings.ToLower(leak)) {
			t.Errorf("the aggregate names %q: %s", leak, facts[0].Figures)
		}
	}
	// Still: B's accounts stay B's, the aggregate is all A gets.
	if n := f.count(t, f.a, `SELECT count(*) FROM accounts WHERE id = ANY($1)`, partner...); n != 0 {
		t.Fatalf("A reads %d of B's private accounts after the opt-in", n)
	}
	if mine, err := f.svc.UnitFacts(ctx, f.b, 2025); err != nil || len(mine) != 0 {
		t.Errorf("B's own aggregate among what B reads of the others: %+v %v", mine, err)
	}
	f.evaluate(t, f.a)
	if p := f.priv(t, f.a); len(p) != 0 {
		t.Errorf("A's PRIV01 once B's aggregate exists: %+v", p)
	}
	if p := f.priv(t, f.b); len(p) != 1 {
		t.Errorf("B's PRIV01 about A (A does not share): %+v", p)
	}

	// Nothing changed: kept, nothing queued; a new balance is written again.
	if run, err := f.svc.RefreshUnitFacts(ctx, f.b); err != nil || run.Kept != 1 || run.Written != 0 {
		t.Errorf("second refresh %+v %v", run, err)
	}
	if n := f.queued(EvaluateArgs{}.Kind()); n != 0 {
		t.Errorf("%d evaluations queued without a change", n)
	}
	f.exec(t, f.b, `UPDATE accounts SET balance = 2100 WHERE id = $1`, bSavings)
	if run, err := f.svc.RefreshUnitFacts(ctx, f.b); err != nil || run.Written != 1 {
		t.Errorf("refresh after a new balance %+v %v", run, err)
	}
	// A cannot change or delete B's aggregate.
	if n := f.count(t, f.a, `WITH d AS (DELETE FROM tax_unit_facts WHERE owner_id = $1 RETURNING 1) SELECT count(*) FROM d`,
		f.b.UserID); n != 0 {
		t.Errorf("A deleted %d of B's aggregates", n)
	}

	// B opts out: the aggregates go in the same transaction, the unit's evaluations are queued.
	f.queued("")
	if sh, err = f.svc.SetUnitSharing(ctx, f.b, 2025, false); err != nil || sh.Members[1].Shared {
		t.Fatalf("opt out: %+v %v", sh, err)
	}
	if n := f.queued(EvaluateArgs{}.Kind()); n != 2 {
		t.Errorf("%d evaluations queued after the opt-out", n)
	}
	if n := f.count(t, f.b, `SELECT count(*) FROM tax_unit_facts`); n != 0 {
		t.Errorf("%d aggregates left after the opt-out", n)
	}
	if run, err := f.svc.RefreshUnitFacts(ctx, f.b); err != nil || run != (UnitFactsRun{}) {
		t.Errorf("refresh after the opt-out %+v %v", run, err)
	}
	f.evaluate(t, f.a)
	if x := f.priv(t, f.a)[bKey]; x.Variant != "" {
		t.Errorf("A's PRIV01 after B's opt-out: %+v", x)
	}
}

// A refresh that runs while the member opts out never leaves an aggregate behind: the database
// refuses a shared aggregate without its owner's opt-in, and writeUnitFacts finds the opt-in gone.
func TestUnitFactsWriteAfterOptOut(t *testing.T) {
	f := newUnitFactsFixture(t, true)
	ctx := context.Background()
	f.account(t, f.b, scope.Private, "savings", "S", "10.00")
	if _, err := f.svc.SetUnitSharing(ctx, f.b, 2025, true); err != nil {
		t.Fatal(err)
	}
	sh, _ := f.svc.UnitSharing(ctx, f.b, 2025)
	var yearID uuid.UUID
	if err := f.db.InScope(ctx, f.b, func(tx pgx.Tx) error {
		y, err := findYear(ctx, tx, 2025, false)
		yearID = y.ID
		return err
	}); err != nil {
		t.Fatal(err)
	}
	f.queued("")
	if _, err := f.svc.SetUnitSharing(ctx, f.b, 2025, false); err != nil {
		t.Fatal(err)
	}
	// Nothing was written yet, but the others' "pending" PRIV01 is no longer true: re-evaluated.
	if n := f.queued(EvaluateArgs{}.Kind()); n != 2 {
		t.Errorf("%d evaluations queued by an opt-out before the job ran", n)
	}
	if err := f.db.InScope(ctx, f.b, func(tx pgx.Tx) error {
		r, err := f.svc.writeUnitFacts(ctx, tx, f.b, unitYear{unit: sh.UnitID, yearID: yearID, year: 2025},
			map[string][]byte{"balances_at.20250101": []byte(`{"accounts":1}`)}, nil)
		if r != (UnitFactsRun{}) {
			t.Errorf("written after the opt-out: %+v", r)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if n := f.count(t, f.b, `SELECT count(*) FROM tax_unit_facts`); n != 0 {
		t.Errorf("%d aggregates", n)
	}
}

// review: a year relinked to another unit (its derivation changed) leaves no shared aggregate of the
// old unit behind. Nobody reads those any more and the card shows only the year's unit, so the member
// could not opt out of them: the member's next refresh deletes them.
func TestUnitFactsRelinkedYearDropsOldAggregates(t *testing.T) {
	f := newUnitFactsFixture(t, true)
	ctx := context.Background()
	f.account(t, f.b, scope.Private, "savings", "S", "10.00")
	if _, err := f.svc.SetUnitSharing(ctx, f.b, 2025, true); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.RefreshUnitFacts(ctx, f.b); err != nil {
		t.Fatal(err)
	}
	if n := f.count(t, f.a, `SELECT count(*) FROM tax_unit_facts WHERE owner_id = $1`, f.b.UserID); n != 1 {
		t.Fatalf("%d of B's aggregates readable by A after the refresh", n)
	}
	// The year moves to another unit of the household, as ensureYearUnit does when the derivation
	// changes (the old unit and B's opt-in for it stay).
	if err := f.db.InScope(ctx, f.a, func(tx pgx.Tx) error {
		var unit uuid.UUID
		if err := tx.QueryRow(ctx, `INSERT INTO tax_units (owner_id, household_id, visibility, jurisdiction, kind)
			SELECT $1, $2, visibility, jurisdiction, kind FROM tax_units WHERE id = (SELECT tax_unit_id FROM tax_years
				WHERE year = 2025) RETURNING id`, f.a.UserID, f.a.HouseholdID).Scan(&unit); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE tax_years SET tax_unit_id = $1 WHERE year = 2025`, unit)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	run, err := f.svc.RefreshUnitFacts(ctx, f.b)
	if err != nil {
		t.Fatal(err)
	}
	if run.Removed != 1 || run.Written != 0 {
		t.Errorf("refresh after the relink: %+v", run)
	}
	if n := f.count(t, f.a, `SELECT count(*) FROM tax_unit_facts WHERE owner_id = $1`, f.b.UserID); n != 0 {
		t.Errorf("%d of B's aggregates of the old unit still readable by A", n)
	}
}

// A German year needs no unit fact: the opt-in works and says so, the job writes nothing, and no
// evaluation raises PRIV01 or is queued by the opt-in.
func TestUnitFactsGermanUnchanged(t *testing.T) {
	f := newUnitFactsFixture(t, false)
	ctx := context.Background()
	f.account(t, f.b, scope.Private, "savings", "S", "10.00")
	f.evaluate(t, f.a)
	if p := f.priv(t, f.a); len(p) != 0 {
		t.Fatalf("PRIV01 on a German year: %+v", p)
	}
	sh, err := f.svc.SetUnitSharing(ctx, f.b, 2025, true)
	if err != nil || !sh.Available || len(sh.Needed) != 0 || !sh.Members[1].Shared {
		t.Fatalf("opt in: %+v %v", sh, err)
	}
	f.queued("")
	if run, err := f.svc.RefreshUnitFacts(ctx, f.b); err != nil || run != (UnitFactsRun{}) {
		t.Errorf("refresh %+v %v", run, err)
	}
	if _, err := f.svc.SetUnitSharing(ctx, f.b, 2025, false); err != nil {
		t.Fatal(err)
	}
	if n := f.queued(EvaluateArgs{}.Kind()); n != 0 {
		t.Errorf("%d evaluations queued", n)
	}
	// A year without parameters is refused; an unstored year has no unit yet.
	if _, err := f.svc.UnitSharing(ctx, f.a, 2019); err == nil {
		t.Error("2019 answered")
	}
	if sh, err := f.svc.UnitSharing(ctx, f.a, 2026); err != nil || sh.Available || sh.Year != 2026 {
		t.Errorf("an unstored year: %+v %v", sh, err)
	}
}

// The fan-out finds every member who shares, once.
func TestUnitFactsFanOut(t *testing.T) {
	f := newUnitFactsFixture(t, true)
	ctx := context.Background()
	for _, sc := range []scope.Scope{f.a, f.b} {
		if _, err := f.svc.SetUnitSharing(ctx, sc, 2025, true); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.svc.SetUnitSharing(ctx, f.a, 2026, true); err != nil {
		t.Fatal(err)
	}
	ins := &recordingInserter{}
	if err := NewUnitFactsAllWorker(f.db, ins).Work(ctx, &river.Job[UnitFactsAllArgs]{}); err != nil {
		t.Fatal(err)
	}
	var users []uuid.UUID
	for _, a := range ins.args {
		users = append(users, a.(UnitFactsArgs).UserID)
	}
	slices.SortFunc(users, func(x, y uuid.UUID) int { return strings.Compare(x.String(), y.String()) })
	want := []uuid.UUID{f.a.UserID, f.b.UserID}
	slices.SortFunc(want, func(x, y uuid.UUID) int { return strings.Compare(x.String(), y.String()) })
	if !slices.Equal(users, want) {
		t.Errorf("fan-out %v, want %v", users, want)
	}
}

// The RPCs carry the opt-in: GetTaxUnitSharing reads, UpdateTaxUnitSharing switches the caller only.
func TestRPCUnitSharing(t *testing.T) {
	f := newUnitFactsFixture(t, true)
	who := f.a
	h := rpctest.Mount(t, &who, func(*http.ServeMux, httpx.Chain) {}, func(s *rpc.Servers) {
		taxv1connect.RegisterTaxServiceHandler(s.Public, NewTaxRPC(f.svc))
	})
	var up taxv1.UpdateTaxUnitSharingResponse
	if code, reason := rpctest.Call(t, h, taxv1connect.TaxServiceUpdateTaxUnitSharingProcedure,
		&taxv1.UpdateTaxUnitSharingRequest{Year: 2025, Shared: true}, &up); code != http.StatusOK {
		t.Fatalf("UpdateTaxUnitSharing: %d %s", code, reason)
	}
	who = f.b
	var get taxv1.GetTaxUnitSharingResponse
	if code, reason := rpctest.Call(t, h, taxv1connect.TaxServiceGetTaxUnitSharingProcedure,
		&taxv1.GetTaxUnitSharingRequest{Year: 2025}, &get); code != http.StatusOK {
		t.Fatalf("GetTaxUnitSharing: %d %s", code, reason)
	}
	sh := get.GetSharing()
	if !sh.GetAvailable() || sh.GetUnitKind() != UnitCouple || !slices.Equal(sh.GetNeededFacts(), []string{"balances_at.20250101"}) ||
		len(sh.GetMembers()) != 2 {
		t.Fatalf("sharing %v", sh)
	}
	a, b := sh.GetMembers()[0], sh.GetMembers()[1]
	if a.GetUserId() != f.a.UserID.String() || !a.GetShared() || a.GetSharedAt() == nil || a.GetMe() || a.GetRole() != UnitRoleTaxpayer ||
		b.GetShared() || !b.GetMe() || b.GetDisplayName() != "B" || b.GetComputedAt() != nil {
		t.Errorf("members %v / %v", a, b)
	}
	if code, _ := rpctest.Call(t, h, taxv1connect.TaxServiceGetTaxUnitSharingProcedure,
		&taxv1.GetTaxUnitSharingRequest{Year: 1999}, &get); code != http.StatusBadRequest {
		t.Errorf("year 1999: %d", code)
	}
}
