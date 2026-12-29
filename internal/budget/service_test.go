package budget

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	budgetport "github.com/siriusfreak/lifeholder/internal/budget/port"
	payport "github.com/siriusfreak/lifeholder/internal/payroll/port"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

var bg = context.Background()

func TestIsolation(t *testing.T) {
	d := dbtest.New(t)
	insert := func(q string) dbtest.InsertFunc {
		return func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			var id uuid.UUID
			err := tx.QueryRow(ctx, q, s.UserID, s.HouseholdID, string(v)).Scan(&id)
			return id, err
		}
	}
	read := func(table string) dbtest.ReadFunc {
		return func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
			var n int
			err := tx.QueryRow(ctx, `SELECT count(*) FROM `+table+` WHERE id = $1`, id).Scan(&n)
			return n == 1, err
		}
	}
	t.Run("budget_envelopes", func(t *testing.T) {
		dbtest.AssertIsolation(t, d, insert(`INSERT INTO budget_envelopes (owner_id, household_id, visibility, category_key, amount,
			source, since) VALUES ($1, $2, $3, 'groceries', 400, 'shared', '2026-11-01') RETURNING id`), read("budget_envelopes"))
	})
	t.Run("budget_pots", func(t *testing.T) {
		dbtest.AssertIsolation(t, d, insert(`INSERT INTO budget_pots (owner_id, household_id, visibility, name, target)
			VALUES ($1, $2, $3, 'Urlaub', 2000) RETURNING id`), read("budget_pots"))
	})
	t.Run("budget_pot_moves", func(t *testing.T) {
		dbtest.AssertIsolation(t, d, insert(`WITH p AS (INSERT INTO budget_pots (owner_id, household_id, visibility, name, target)
			VALUES ($1, $2, $3, 'X', 10) RETURNING id)
			INSERT INTO budget_pot_moves (owner_id, household_id, visibility, pot_id, day, amount)
			SELECT $1, $2, $3, id, '2026-11-01', 5 FROM p RETURNING id`), read("budget_pot_moves"))
	})
	t.Run("budget_allowances", func(t *testing.T) {
		dbtest.AssertIsolation(t, d, insert(`INSERT INTO budget_allowances (owner_id, household_id, visibility, amount)
			VALUES ($1, $2, $3, 200) RETURNING id`), read("budget_allowances"), dbtest.PrivateOnly())
	})
	t.Run("budget_alert_keys", func(t *testing.T) {
		dbtest.AssertIsolation(t, d, insert(`INSERT INTO budget_alert_keys (owner_id, household_id, visibility, dedupe_key)
			VALUES ($1, $2, $3, 'budget.alert:x') RETURNING id`), read("budget_alert_keys"), dbtest.PrivateOnly())
	})
	// Household-only tables: the spouse sees them, nobody outside the household does, and nobody
	// may store a private row.
	for _, c := range []struct{ table, insert string }{
		{"budget_settings", `INSERT INTO budget_settings (owner_id, household_id, visibility) VALUES ($1, $2, $3) RETURNING id`},
		{"budget_allowance_shares", `INSERT INTO budget_allowance_shares (owner_id, household_id, visibility, period_start,
			period_end, amount, spent) VALUES ($1, $2, $3, '2026-11-01', '2026-12-01', 200, 50) RETURNING id`},
	} {
		t.Run(c.table, func(t *testing.T) {
			hh := d.SeedHousehold(t)
			stranger := d.SeedHousehold(t).A
			if err := d.InScope(bg, hh.A, func(tx pgx.Tx) error {
				_, err := insert(c.insert)(bg, tx, hh.A, scope.Private)
				return err
			}); err == nil {
				t.Error("private row accepted")
			}
			var id uuid.UUID
			if err := d.InScope(bg, hh.A, func(tx pgx.Tx) error {
				var err error
				id, err = insert(c.insert)(bg, tx, hh.A, scope.Household)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			for _, s := range []struct {
				sc   scope.Scope
				want bool
			}{{hh.A, true}, {hh.B, true}, {stranger, false}} {
				var ok bool
				if err := d.InScope(bg, s.sc, func(tx pgx.Tx) error {
					var err error
					ok, err = read(c.table)(bg, tx, id)
					return err
				}); err != nil {
					t.Fatal(err)
				}
				if ok != s.want {
					t.Errorf("%v sees: %v", s.sc.UserID, ok)
				}
			}
		})
	}
	t.Run("share is owner-written", func(t *testing.T) {
		hh := d.SeedHousehold(t)
		if err := d.InScope(bg, hh.A, func(tx pgx.Tx) error {
			_, err := tx.Exec(bg, `INSERT INTO budget_allowance_shares (owner_id, household_id, period_start, period_end, amount, spent)
				VALUES ($1, $2, '2026-11-01', '2026-12-01', 200, 50)`, hh.A.UserID, hh.A.HouseholdID)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		var n int64
		if err := d.InScope(bg, hh.B, func(tx pgx.Tx) error {
			tag, err := tx.Exec(bg, `UPDATE budget_allowance_shares SET spent = 0`)
			n = tag.RowsAffected()
			return err
		}); err != nil || n != 0 {
			t.Errorf("spouse changed the share: %d %v", n, err)
		}
	})
}

func TestSettingsPaydayIsLearntAndShared(t *testing.T) {
	f := newFixture(t, at("2026-11-21"))
	a, b := f.hh.A, f.hh.B
	// Before any settings: the calendar month.
	if o := f.overview(t, a); o.Settings.Saved || !o.Period.Start.Equal(at("2026-11-01")) {
		t.Fatalf("default %+v", o.Period)
	}
	// A picks B's pay day; B's check learns it (B's salary matches are private to B).
	set, err := f.svc.SaveSettings(bg, a, SettingsInput{Mode: ModePayday, AnchorDay: 1, PaydayPerson: "partner"})
	if err != nil || set.PaydayPerson == nil || *set.PaydayPerson != b.UserID {
		t.Fatalf("save %+v %v", set, err)
	}
	if cs := f.jobs.checks(); len(cs) != 1 || cs[0].UserID != b.UserID {
		t.Errorf("queued %+v", cs)
	}
	for _, day := range []string{"2026-08-27", "2026-09-25", "2026-10-27"} {
		dd := at(day)
		f.salary.by[b.UserID] = append(f.salary.by[b.UserID], payport.SalaryMatch{PayslipID: uuid.New(), PersonID: b.UserID,
			Status: payport.SalaryMatched, TransactionID: uuid.New(), BookingDate: &dd})
	}
	if r := f.check(t, a); r.Learned {
		t.Error("A learnt B's pay day")
	}
	if r := f.check(t, b); !r.Learned {
		t.Error("B did not learn")
	}
	for _, s := range []scope.Scope{a, b} {
		o := f.overview(t, s)
		if o.Settings.AnchorDay != 27 || o.Settings.LearnedOn == nil || !o.Period.Start.Equal(at("2026-10-27")) ||
			!o.Period.End.Equal(at("2026-11-27")) {
			t.Errorf("period %+v %+v", o.Settings, o.Period)
		}
	}
	if r := f.check(t, b); r.Learned {
		t.Error("learnt twice")
	}
	// Co-owned: B changes the household's rule.
	if _, err := f.svc.SaveSettings(bg, b, SettingsInput{Mode: ModeDay, AnchorDay: 15}); err != nil {
		t.Fatal(err)
	}
	if o := f.overview(t, a); o.Settings.Mode != ModeDay || !o.Period.Start.Equal(at("2026-11-15")) {
		t.Errorf("B's change %+v", o.Settings)
	}
	if _, err := f.svc.SaveSettings(bg, a, SettingsInput{Mode: "weekly", AnchorDay: 1}); !errors.Is(err, ErrInvalid) {
		t.Errorf("bad mode %v", err)
	}
}

func TestEnvelopesHouseholdAndPrivate(t *testing.T) {
	f := newFixture(t, at("2026-11-21"))
	a, b := f.hh.A, f.hh.B
	joint := f.fin.account(a.UserID, true, "checking", "1000")
	aOwn := f.fin.account(a.UserID, false, "checking", "500")
	f.fin.book(b.UserID, joint, true, "2026-11-03", "-150", "groceries.supermarket")
	f.fin.book(a.UserID, joint, true, "2026-11-10", "-200", "groceries")
	f.fin.book(a.UserID, aOwn, false, "2026-11-11", "-70", "groceries")

	hhEnv, err := f.svc.CreateEnvelope(bg, a, EnvelopeInput{CategoryKey: "groceries", Amount: dec("400"), Source: SourceShared, Shared: true})
	if err != nil {
		t.Fatal(err)
	}
	if !hhEnv.Spent.Equal(dec("350")) || hhEnv.Level != LevelWarn {
		t.Errorf("A's view %+v", hhEnv)
	}
	if _, err := f.svc.CreateEnvelope(bg, b, EnvelopeInput{CategoryKey: "groceries", Amount: dec("1"), Source: SourceShared, Shared: true}); !errors.Is(err, ErrConflict) {
		t.Errorf("duplicate household envelope %v", err)
	}
	if _, err := f.svc.CreateEnvelope(bg, a, EnvelopeInput{CategoryKey: "dining", Amount: dec("1"), Source: SourceMine, Shared: true}); !errors.Is(err, ErrInvalid) {
		t.Errorf("household mine %v", err)
	}
	if _, err := f.svc.CreateEnvelope(bg, a, EnvelopeInput{CategoryKey: "income.salary", Amount: dec("1"), Source: SourceAll}); !errors.Is(err, ErrInvalid) {
		t.Errorf("income envelope %v", err)
	}
	mine, err := f.svc.CreateEnvelope(bg, a, EnvelopeInput{CategoryKey: "groceries", Amount: dec("100"), Source: SourceMine})
	if err != nil || !mine.Spent.Equal(dec("70")) {
		t.Fatalf("private %+v %v", mine, err)
	}
	// B sees the same household figure, and not A's private envelope.
	ob := f.overview(t, b)
	if len(ob.Envelopes) != 1 || ob.Envelopes[0].ID != hhEnv.ID || !ob.Envelopes[0].Spent.Equal(dec("350")) {
		t.Fatalf("B's view %+v", ob.Envelopes)
	}
	// Co-owned: B raises the household cap; B cannot touch A's private envelope.
	up, err := f.svc.UpdateEnvelope(bg, b, hhEnv.ID, EnvelopeUpdate{Amount: dec("500"), Rollover: true, Source: SourceShared})
	if err != nil || !up.Limit.Equal(dec("500")) || up.Level != LevelOK {
		t.Errorf("B update %+v %v", up, err)
	}
	if _, err := f.svc.UpdateEnvelope(bg, b, mine.ID, EnvelopeUpdate{Amount: dec("1"), Source: SourceMine}); !errors.Is(err, ErrNotFound) {
		t.Errorf("B updated A's private %v", err)
	}
	if err := f.svc.DeleteEnvelope(bg, b, mine.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("B deleted A's private %v", err)
	}
	if err := f.svc.DeleteEnvelope(bg, b, hhEnv.ID); err != nil {
		t.Errorf("B delete household %v", err)
	}
	if o := f.overview(t, a); len(o.Envelopes) != 1 || o.Envelopes[0].ID != mine.ID {
		t.Errorf("after delete %+v", o.Envelopes)
	}
}

func TestAllowanceShownOnlyAsOptedInTotal(t *testing.T) {
	f := newFixture(t, at("2026-11-21"))
	a, b := f.hh.A, f.hh.B
	aOwn := f.fin.account(a.UserID, false, "checking", "500")
	joint := f.fin.account(a.UserID, true, "checking", "1000")
	bOwn := f.fin.account(b.UserID, false, "card", "")
	f.fin.book(a.UserID, aOwn, false, "2026-11-05", "-45.50", "dining.restaurant")
	f.fin.book(a.UserID, aOwn, false, "2026-11-06", "-30", "shopping.clothing")
	f.fin.book(a.UserID, joint, true, "2026-11-07", "-99", "dining")

	if _, err := f.svc.SaveAllowance(bg, a, Allowance{Amount: dec("100"), AccountIDs: []uuid.UUID{joint}}); !errors.Is(err, ErrInvalid) {
		t.Errorf("shared account in allowance %v", err)
	}
	if _, err := f.svc.SaveAllowance(bg, a, Allowance{Amount: dec("100"), AccountIDs: []uuid.UUID{bOwn}}); !errors.Is(err, ErrInvalid) {
		t.Errorf("partner's account in allowance %v", err)
	}
	st, err := f.svc.SaveAllowance(bg, a, Allowance{Amount: dec("100")})
	if err != nil || !st.Spent.Equal(dec("75.50")) || st.Percent != 75 {
		t.Fatalf("allowance %+v %v", st, err)
	}
	f.check(t, a)
	// Opt-in off: the partner sees nothing at all — not the limit, not a row.
	ob := f.overview(t, b)
	if ob.Partner != nil || ob.Allowance != nil {
		t.Errorf("B sees %+v %+v", ob.Partner, ob.Allowance)
	}
	if n := f.count(t, b, `SELECT count(*) FROM budget_allowances`) + f.count(t, b, `SELECT count(*) FROM budget_allowance_shares`); n != 0 {
		t.Errorf("B reads %d allowance rows", n)
	}
	// Opt-in on: only the total.
	if _, err := f.svc.SaveAllowance(bg, a, Allowance{Amount: dec("100"), ShareTotal: true}); err != nil {
		t.Fatal(err)
	}
	ob = f.overview(t, b)
	if ob.Partner == nil || !ob.Partner.Amount.Equal(dec("100")) || !ob.Partner.Spent.Equal(dec("75.50")) || ob.Partner.OwnerID != a.UserID {
		t.Fatalf("B's partner view %+v", ob.Partner)
	}
	// A's spending moves the total on A's next run; B's run never writes it.
	f.fin.book(a.UserID, aOwn, false, "2026-11-20", "-10", "leisure")
	f.check(t, b)
	if ob = f.overview(t, b); !ob.Partner.Spent.Equal(dec("75.50")) {
		t.Errorf("B's run moved A's total")
	}
	if r := f.check(t, a); !r.ShareChanged {
		t.Error("share not refreshed")
	}
	if ob = f.overview(t, b); !ob.Partner.Spent.Equal(dec("85.50")) {
		t.Errorf("refreshed %+v", ob.Partner)
	}
	if oa := f.overview(t, a); oa.Partner != nil {
		t.Errorf("A sees own share as the partner's")
	}
	// Opt-out removes it at once.
	if _, err := f.svc.SaveAllowance(bg, a, Allowance{Amount: dec("100")}); err != nil {
		t.Fatal(err)
	}
	if ob = f.overview(t, b); ob.Partner != nil {
		t.Errorf("still shared after opt-out")
	}
	if err := f.svc.DeleteAllowance(bg, a); err != nil {
		t.Fatal(err)
	}
	if oa := f.overview(t, a); oa.Allowance != nil {
		t.Error("allowance kept")
	}
}

func (f *fixture) count(t *testing.T, s scope.Scope, q string) int {
	t.Helper()
	var n int
	if err := f.db.InScope(bg, s, func(tx pgx.Tx) error { return tx.QueryRow(bg, q).Scan(&n) }); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestAlertsThroughTasks(t *testing.T) {
	f := newFixture(t, at("2026-11-21"))
	a, b := f.hh.A, f.hh.B
	joint := f.fin.account(a.UserID, true, "checking", "1000")
	aOwn := f.fin.account(a.UserID, false, "checking", "1000")
	env, err := f.svc.CreateEnvelope(bg, a, EnvelopeInput{CategoryKey: "dining", Amount: dec("100"), Source: SourceShared, Shared: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.SaveAllowance(bg, a, Allowance{Amount: dec("50")}); err != nil {
		t.Fatal(err)
	}
	p := Rule{Mode: ModeMonth}.PeriodAt(at("2026-11-21"))
	k80, k100 := alertKey(sourceEnvelope, env.ID, p, 80), alertKey(sourceEnvelope, env.ID, p, 100)

	f.fin.book(b.UserID, joint, true, "2026-11-10", "-85", "dining.delivery")
	if r := f.check(t, a); r.AlertsOpened != 1 {
		t.Errorf("80: %+v", r)
	}
	open := f.tasks.open(a)
	task, ok := open[k80]
	if !ok || task.Visibility != scope.Household || task.Due == nil || !task.Due.Equal(at("2026-11-30")) ||
		task.Title != "Бюджет «ru:dining»: потрачено 80 %" {
		t.Fatalf("task %+v", open)
	}
	// The spouse's run never opens the household envelope's alert a second time.
	f.check(t, b)
	if len(f.tasks.open(b)) != 0 {
		t.Errorf("B got %v", f.tasks.open(b))
	}
	f.fin.book(a.UserID, joint, true, "2026-11-12", "-20", "dining")
	f.fin.book(a.UserID, aOwn, false, "2026-11-12", "-60", "leisure")
	r := f.check(t, a)
	open = f.tasks.open(a)
	if _, ok := open[k100]; !ok || len(open) != 2 || r.AlertsClosed != 1 {
		t.Errorf("100: %+v %+v", r, open)
	}
	if _, ok := open[alertKey(sourceAllowance, a.UserID, p, 100)]; !ok {
		t.Errorf("allowance alert %v", open)
	}
	// B sees the household envelope's two alerts, never A's private allowance alert.
	if na, nb := f.count(t, a, `SELECT count(*) FROM events WHERE kind = 'budget.alert'`),
		f.count(t, b, `SELECT count(*) FROM events WHERE kind = 'budget.alert'`); na != 3 || nb != 2 {
		t.Errorf("alert events: A %d, B %d", na, nb)
	}
	// A new period closes the old alerts.
	f.clock.Set(at("2026-12-02"))
	f.check(t, a)
	if open = f.tasks.open(a); len(open) != 0 {
		t.Errorf("left open %v", open)
	}
}

// Changing the period rule, or the spouse deleting a household envelope, closes the alert to-dos the
// old periods or the gone envelope left open.
func TestAlertsCloseAfterRuleChangeAndDelete(t *testing.T) {
	f := newFixture(t, at("2026-11-21"))
	a, b := f.hh.A, f.hh.B
	joint := f.fin.account(a.UserID, true, "checking", "1000")
	env, err := f.svc.CreateEnvelope(bg, a, EnvelopeInput{CategoryKey: "dining", Amount: dec("100"), Source: SourceShared, Shared: true})
	if err != nil {
		t.Fatal(err)
	}
	f.fin.book(b.UserID, joint, true, "2026-11-10", "-85", "dining")
	f.check(t, a)
	old := alertKey(sourceEnvelope, env.ID, Rule{Mode: ModeMonth}.PeriodAt(at("2026-11-21")), 80)
	if _, ok := f.tasks.open(a)[old]; !ok {
		t.Fatalf("no alert %v", f.tasks.open(a))
	}
	if _, err := f.svc.SaveSettings(bg, b, SettingsInput{Mode: ModeDay, AnchorDay: 15}); err != nil {
		t.Fatal(err)
	}
	f.clock.Set(at("2027-01-20"))
	f.fin.book(b.UserID, joint, true, "2027-01-16", "-90", "dining")
	r := f.check(t, a)
	open := f.tasks.open(a)
	cur := alertKey(sourceEnvelope, env.ID, Rule{Mode: ModeDay, AnchorDay: 15}.PeriodAt(at("2027-01-20")), 80)
	if _, ok := open[cur]; !ok || len(open) != 1 || r.AlertsClosed != 1 {
		t.Errorf("after the rule change %+v %v", r, open)
	}
	// B deletes the envelope; A's next run closes A's alert of it.
	if err := f.svc.DeleteEnvelope(bg, b, env.ID); err != nil {
		t.Fatal(err)
	}
	f.check(t, a)
	if open = f.tasks.open(a); len(open) != 0 {
		t.Errorf("left open %v", open)
	}
	if n := f.count(t, a, `SELECT count(*) FROM budget_alert_keys`); n != 0 {
		t.Errorf("recorded keys %d", n)
	}
}

func TestPotsFollowAccountOrMoves(t *testing.T) {
	f := newFixture(t, at("2026-11-21"))
	a, b := f.hh.A, f.hh.B
	savings := f.fin.account(a.UserID, false, "savings", "600")
	jointSavings := f.fin.account(a.UserID, true, "savings", "1000")
	td := at("2027-06-30")
	if _, err := f.svc.CreatePot(bg, a, PotInput{Name: "Urlaub", Target: dec("2000"), AccountID: &savings, Shared: true}); !errors.Is(err, ErrInvalid) {
		t.Errorf("household pot on private account %v", err)
	}
	pot, err := f.svc.CreatePot(bg, a, PotInput{Name: " Urlaub ", Target: dec("2000"), TargetDate: &td, AccountID: &savings})
	if err != nil || pot.Name != "Urlaub" || pot.Progress != 30 || !pot.MonthlyNeed.Equal(dec("175")) || pot.AccountName == "" {
		t.Fatalf("pot %+v %v", pot, err)
	}
	f.fin.setBalance(savings, "800")
	if p := f.overview(t, a).Pots[0]; p.Progress != 40 || !p.Saved.Equal(dec("800")) {
		t.Errorf("follows balance %+v", p)
	}
	if _, err := f.svc.AddMove(bg, a, pot.ID, MoveInput{Amount: dec("10")}); !errors.Is(err, ErrInvalid) {
		t.Errorf("move on linked pot %v", err)
	}
	if _, err := f.svc.CreatePot(bg, a, PotInput{Name: "Again", Target: dec("1"), AccountID: &savings}); !errors.Is(err, ErrConflict) {
		t.Errorf("second pot on one account %v", err)
	}
	// A household virtual pot: both put money in, each removes only their own moves.
	xmas, err := f.svc.CreatePot(bg, a, PotInput{Name: "Weihnachten", Target: dec("500"), Shared: true})
	if err != nil {
		t.Fatal(err)
	}
	ma, err := f.svc.AddMove(bg, a, xmas.ID, MoveInput{Amount: dec("100"), Note: "Nov"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AddMove(bg, b, xmas.ID, MoveInput{Amount: dec("50")}); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.DeleteMove(bg, b, xmas.ID, ma.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("B removed A's move %v", err)
	}
	ob := f.overview(t, b)
	if len(ob.Pots) != 1 || !ob.Pots[0].Saved.Equal(dec("150")) || ob.Pots[0].Progress != 30 || len(ob.Pots[0].Moves) != 2 {
		t.Fatalf("B's pots %+v", ob.Pots)
	}
	// Co-owned: B links the shared savings account and archives nothing.
	up, err := f.svc.UpdatePot(bg, b, xmas.ID, PotUpdate{Name: "Weihnachten", Target: dec("500"), AccountID: &jointSavings})
	if err != nil || !up.Saved.Equal(dec("1000")) || !up.Done {
		t.Errorf("B links %+v %v", up, err)
	}
	if err := f.svc.DeletePot(bg, b, pot.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("B deleted A's private pot %v", err)
	}
	if err := f.svc.DeletePot(bg, b, xmas.ID); err != nil {
		t.Fatal(err)
	}
	if n := f.count(t, a, `SELECT count(*) FROM budget_pot_moves`); n != 0 {
		t.Errorf("moves kept %d", n)
	}
}

func TestPlannedSpendForForecast(t *testing.T) {
	f := newFixture(t, at("2026-11-21"))
	a, b := f.hh.A, f.hh.B
	joint := f.fin.account(a.UserID, true, "checking", "1000")
	savings := f.fin.account(a.UserID, false, "savings", "0")
	f.fin.book(a.UserID, joint, true, "2026-11-05", "-300", "groceries")
	if _, err := f.svc.CreateEnvelope(bg, a, EnvelopeInput{CategoryKey: "groceries", Amount: dec("400"), Source: SourceShared, Shared: true}); err != nil {
		t.Fatal(err)
	}
	m := dec("100")
	if _, err := f.svc.CreatePot(bg, a, PotInput{Name: "Auto", Target: dec("5000"), Monthly: &m, AccountID: &savings}); err != nil {
		t.Fatal(err)
	}
	items, err := f.svc.PlannedSpend(bg, a, at("2026-11-21"), at("2027-01-10"))
	if err != nil {
		t.Fatal(err)
	}
	var thisPeriod, envTotal, potOut, potIn = dec("0"), dec("0"), dec("0"), dec("0")
	for _, it := range items {
		switch it.Kind {
		case budgetport.KindEnvelope:
			envTotal = envTotal.Add(it.Amount)
			if it.Date.Before(at("2026-12-01")) {
				thisPeriod = thisPeriod.Add(it.Amount)
			}
			if it.AccountID == nil || *it.AccountID != joint || !it.Shared || it.Label != "ru:groceries" {
				t.Errorf("envelope item %+v", it)
			}
		case budgetport.KindPot:
			if it.AccountID == nil {
				potOut = potOut.Add(it.Amount)
			} else {
				potIn = potIn.Add(it.Amount)
			}
			if !it.Date.Equal(at("2026-12-01")) && !it.Date.Equal(at("2027-01-01")) {
				t.Errorf("pot day %s", it.Date)
			}
		}
	}
	// What is left this month (100) plus December's 400 and January's first ten days' share.
	if !thisPeriod.Equal(dec("-100")) || envTotal.GreaterThan(dec("-500")) {
		t.Errorf("envelope %s / %s", thisPeriod, envTotal)
	}
	if !potOut.Equal(dec("-200")) || !potIn.Equal(dec("200")) {
		t.Errorf("pot %s %s", potOut, potIn)
	}
	// B sees the household envelope's plan, not A's private pot.
	items, err = f.svc.PlannedSpend(bg, b, at("2026-11-21"), at("2026-12-31"))
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		if it.Kind == budgetport.KindPot {
			t.Errorf("B plans A's pot %+v", it)
		}
	}
	if len(items) == 0 {
		t.Error("B plans nothing")
	}
}

func TestEventHandlerQueuesMembers(t *testing.T) {
	f := newFixture(t, at("2026-11-21"))
	h := f.mod.EventHandler()
	a := f.hh.A
	for _, e := range []events.Event{
		{Kind: "finance.transaction_imported", OwnerID: a.UserID, HouseholdID: a.HouseholdID, Visibility: scope.Private},
		{Kind: "document.created", OwnerID: a.UserID, HouseholdID: a.HouseholdID, Visibility: scope.Household},
	} {
		if err := h.HandleEvent(bg, e); err != nil {
			t.Fatal(err)
		}
	}
	if cs := f.jobs.checks(); len(cs) != 1 || cs[0].UserID != a.UserID {
		t.Errorf("private %+v", cs)
	}
	if err := h.HandleEvent(bg, events.Event{Kind: "finance.transaction_categorized", OwnerID: a.UserID, HouseholdID: a.HouseholdID,
		Visibility: scope.Household}); err != nil {
		t.Fatal(err)
	}
	if cs := f.jobs.checks(); len(cs) != 3 {
		t.Errorf("household %+v", cs)
	}
}

func TestHTTP(t *testing.T) {
	f := newFixture(t, at("2026-11-21"))
	mux := http.NewServeMux()
	Mount(mux, httpx.Chain{}, NewServer(f.svc), discard)
	do := func(s scope.Scope, method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req = req.WithContext(scope.With(req.Context(), s))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	a, b := f.hh.A, f.hh.B
	if rec := do(a, "PUT", "/api/budget/settings", `{"period_mode":"day","anchor_day":27}`); rec.Code != 200 ||
		!strings.Contains(rec.Body.String(), `"anchor_day":27`) {
		t.Fatalf("settings %d %s", rec.Code, rec.Body)
	}
	if rec := do(a, "PUT", "/api/budget/settings", `{"period_mode":"payday","anchor_day":1,"payday_person":"partner"}`); rec.Code != 200 ||
		!strings.Contains(rec.Body.String(), `"payday_person":"partner"`) {
		t.Fatalf("payday %d %s", rec.Code, rec.Body)
	}
	if rec := do(b, "GET", "/api/budget/overview", ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"payday_person":"me"`) {
		t.Fatalf("B overview %d %s", rec.Code, rec.Body)
	}
	if rec := do(a, "POST", "/api/budget/envelopes", `{"category_key":"groceries","amount":"400","rollover":false,"source":"shared","is_shared":true}`); rec.Code != 201 {
		t.Fatalf("envelope %d %s", rec.Code, rec.Body)
	}
	if rec := do(a, "POST", "/api/budget/envelopes", `{"category_key":"Groceries","amount":"400","rollover":false,"source":"shared","is_shared":true}`); rec.Code != 400 {
		t.Errorf("bad key %d", rec.Code)
	}
	rec := do(a, "POST", "/api/budget/pots", `{"name":"Urlaub","target":"1000","is_shared":false}`)
	if rec.Code != 201 {
		t.Fatalf("pot %d %s", rec.Code, rec.Body)
	}
	var id string
	if i := strings.Index(rec.Body.String(), `"id":"`); i >= 0 {
		id = rec.Body.String()[i+6 : i+42]
	}
	if rec := do(a, "POST", "/api/budget/pots/"+id+"/moves", `{"amount":"250","note":"Start"}`); rec.Code != 201 {
		t.Fatalf("move %d %s", rec.Code, rec.Body)
	}
	if rec := do(b, "POST", "/api/budget/pots/"+id+"/moves", `{"amount":"250"}`); rec.Code != 404 {
		t.Errorf("B moved into A's private pot %d", rec.Code)
	}
	if rec := do(a, "PUT", "/api/budget/allowance", `{"amount":"150","account_ids":[],"share_total":true}`); rec.Code != 200 {
		t.Fatalf("allowance %d %s", rec.Code, rec.Body)
	}
	rec = do(b, "GET", "/api/budget/overview", "")
	if body := rec.Body.String(); !strings.Contains(body, `"partner_allowance":{"amount":"150.00"`) || strings.Contains(body, `"allowance":{`) {
		t.Errorf("B sees %s", body)
	}
	rec = do(a, "GET", "/api/budget/overview?date=2026-10-30", "")
	if body := rec.Body.String(); rec.Code != 200 || !strings.Contains(body, `"saved":"250.00"`) || !strings.Contains(body, `"progress":25`) {
		t.Errorf("A overview %s", body)
	}
	if rec := do(a, "DELETE", "/api/budget/allowance", ""); rec.Code != 204 {
		t.Errorf("delete allowance %d", rec.Code)
	}
	if rec := do(a, "POST", "/api/budget/check", ""); rec.Code != 202 {
		t.Errorf("check %d", rec.Code)
	}
}
