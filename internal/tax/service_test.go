package tax

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/jobstest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// fakeSources answers like a provider under RLS: records of the caller, plus shared ones.
type fakeSources struct {
	mu      sync.Mutex
	wages   []WageSummary
	capital []BrokerYear
}

func visibleTo(s scope.Scope, owner uuid.UUID, v scope.Visibility) bool {
	return owner == s.UserID || v == scope.Household
}

func (f *fakeSources) AnnualWages(_ context.Context, s scope.Scope, _ int) ([]WageSummary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []WageSummary
	for _, w := range f.wages {
		if visibleTo(s, w.UserID, w.Visibility) {
			out = append(out, w)
		}
	}
	return out, nil
}

func (f *fakeSources) CapitalIncome(_ context.Context, s scope.Scope, _ int) ([]BrokerYear, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []BrokerYear
	for _, b := range f.capital {
		if visibleTo(s, b.UserID, b.Visibility) {
			out = append(out, b)
		}
	}
	return out, nil
}

type fixture struct {
	db    *dbtest.DB
	hh    dbtest.Household
	src   *fakeSources
	clock *clock.Fake
	jobs  *recordingInserter
	pub   *events.Outbox
	svc   *Service
}

func newFixture(t testing.TB) *fixture {
	t.Helper()
	d := dbtest.New(t)
	f := &fixture{db: d, hh: seedCouple(t, d), src: &fakeSources{}, clock: clock.NewFake(today), jobs: &recordingInserter{}}
	catalog, err := events.NewCatalog(KindSpecs()...)
	if err != nil {
		t.Fatal(err)
	}
	f.pub = events.NewOutbox(catalog, f.jobs, f.clock)
	f.svc = withModules(NewService(d, f.pub, Sources{Wages: f.src, Capital: f.src}, f.clock, discard))
	return f
}

func (f *fixture) eventKinds(t *testing.T, s scope.Scope, kind string) int {
	t.Helper()
	var n int
	if err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT count(*) FROM events WHERE kind = $1`, kind).Scan(&n)
	}); err != nil {
		t.Fatal(err)
	}
	return n
}

func rules(fs []Finding) []string {
	var out []string
	for _, f := range fs {
		out = append(out, f.RuleID+"/"+string(f.Visibility))
	}
	slices.Sort(out)
	return out
}

func TestEvaluateEndToEnd(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	monitor := uuid.New()
	f.src.wages = []WageSummary{employee(a.UserID, "60000", scope.Private), employee(b.UserID, "30000", scope.Household)}
	seedPurchase(t, f.db, a, purchaseSpec{vis: scope.Household, merchant: "Amazon", paid: time.Date(2025, 3, 2, 0, 0, 0, 0, time.UTC),
		members: []PurchaseMember{{SubjectKind: memberTransaction, SubjectID: monitor, Role: rolePayment}},
		lines:   []lineSpec{{desc: "Monitor", amount: "279", cat: LineArbeitsmittel, sub: "peripheral"}}})

	res, err := f.svc.Evaluate(ctx, a, 2025, "user")
	if err != nil {
		t.Fatal(err)
	}
	if res.Created == 0 || res.Suggested != 1 || res.Resolved != 0 {
		t.Fatalf("first run %+v", res)
	}
	if got := f.eventKinds(t, a, KindFindingCreated); got != res.Created {
		t.Errorf("finding_created events %d, created %d", got, res.Created)
	}

	// The monitor became a suggested household item with the transaction as evidence.
	items, err := f.svc.Items(ctx, b, 2025)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Status != ItemSuggested || items[0].Origin != "rule:R013" ||
		len(items[0].Evidence) != 1 || items[0].Evidence[0].ToID != monitor || items[0].Visibility != scope.Household {
		t.Fatalf("items %+v", items)
	}

	// A's findings derived from her private payslips are private: B never sees them.
	fa, loc, err := f.svc.Findings(ctx, a, 2025, false)
	if err != nil || loc != LocaleRU {
		t.Fatal(err, loc)
	}
	fb, _, err := f.svc.Findings(ctx, b, 2025, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range fb {
		if x.Visibility != scope.Household {
			t.Errorf("B sees a private finding %s", x.RuleID)
		}
	}
	if !slices.Contains(rules(fa), "R070/private") || slices.Contains(rules(fb), "R070/private") {
		t.Errorf("A %v / B %v", rules(fa), rules(fb))
	}

	// Idempotent: nothing new on a second run.
	res2, err := f.svc.Evaluate(ctx, a, 2025, "user")
	if err != nil {
		t.Fatal(err)
	}
	if res2.Created != 0 || res2.Suggested != 0 || res2.Updated != res.Created || res2.Resolved != 0 {
		t.Errorf("second run %+v (first %+v)", res2, res)
	}

	// A dismissal survives re-evaluation; a finding whose cause is gone is resolved.
	var r070 Finding
	for _, x := range fa {
		if x.RuleID == "R070" {
			r070 = x
		}
	}
	if _, _, err := f.svc.SetFindingStatus(ctx, a, r070.ID, FindingDismissed); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Evaluate(ctx, a, 2025, "user"); err != nil {
		t.Fatal(err)
	}
	status := func(id uuid.UUID) FindingStatus {
		all, _, err := f.svc.Findings(ctx, a, 2025, true)
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range all {
			if x.ID == id {
				return x.Status
			}
		}
		return ""
	}
	if st := status(r070.ID); st != FindingDismissed {
		t.Errorf("dismissal lost: %s", st)
	}
	// A's payslips become shared: R070 is now a household finding, the private one is resolved.
	f.src.mu.Lock()
	f.src.wages[0].Visibility = scope.Household
	f.src.mu.Unlock()
	if _, err := f.svc.Evaluate(ctx, a, 2025, "user"); err != nil {
		t.Fatal(err)
	}
	if st := status(r070.ID); st != FindingResolved {
		t.Errorf("private R070 after sharing: %s", st)
	}
	if fb, _, _ = f.svc.Findings(ctx, b, 2025, false); !slices.Contains(rules(fb), "R070/household") {
		t.Errorf("B misses the shared R070: %v", rules(fb))
	}

	// B's own evaluation does not resolve A's findings.
	if _, err := f.svc.Evaluate(ctx, b, 2025, "user"); err != nil {
		t.Fatal(err)
	}
	after, _, _ := f.svc.Findings(ctx, a, 2025, false)
	if len(after) == 0 {
		t.Error("A's open findings were resolved by B's evaluation")
	}

	// Overview and sheet reflect the confirmed monitor once confirmed (by B: co-owned). A
	// peripheral's default 100 % needs the «≥ 90 % for work» confirmation on its line first.
	if _, err := f.svc.UpdateItem(ctx, b, items[0].ID, ItemPatch{Status: ptr(ItemConfirmed)}); !errors.Is(err, ErrLineConfirmWorkUse) {
		t.Fatalf("confirm without the work-use confirmation: %v", err)
	}
	if _, err := f.svc.UpdatePurchaseLine(ctx, b, *items[0].PurchaseLineID, LinePatch{WorkShare: ptr(dec("1"))}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.UpdateItem(ctx, b, items[0].ID, ItemPatch{Status: ptr(ItemConfirmed)}); err != nil {
		t.Fatal(err)
	}
	ov, err := f.svc.Overview(ctx, a, 2025)
	if err != nil {
		t.Fatal(err)
	}
	if ov.Result.Joint == nil || len(ov.Persons) != 2 || !ov.Shared() {
		t.Errorf("overview joint %v persons %d shared %v", ov.Result.Joint, len(ov.Persons), ov.Shared())
	}
	sh, _, err := f.svc.Sheet(ctx, a, 2025)
	if err != nil {
		t.Fatal(err)
	}
	if l := line(t, sh, FormN, &a.UserID, "arbeitsmittel"); l.Value != "279.00" {
		t.Errorf("arbeitsmittel %q", l.Value)
	}
}

func TestEmptyYearAndUnsupported(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	years, err := f.svc.ListYears(ctx, f.hh.A)
	if err != nil || len(years) != 2 || years[0].Year != 2026 || years[0].ID != uuid.Nil {
		t.Fatalf("years %+v %v", years, err)
	}
	ov, err := f.svc.Overview(ctx, f.hh.A, 2026)
	if err != nil {
		t.Fatal(err)
	}
	if ov.Year.ID != uuid.Nil || len(ov.Persons) != 2 || ov.Persons[0].Role != RoleOwner {
		t.Errorf("default overview %+v", ov.Year)
	}
	if _, err := f.svc.Overview(ctx, f.hh.A, 2019); !errors.Is(err, ErrUnsupported) {
		t.Errorf("2019: %v", err)
	}
	// Nothing was written by reading.
	years, _ = f.svc.ListYears(ctx, f.hh.A)
	if years[0].ID != uuid.Nil {
		t.Error("a read created the year")
	}
}

func TestCoOwnedYearPersonsItems(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	y, err := f.svc.UpdateYear(ctx, a, 2025, YearPatch{WithAdvisor: ptr(true)})
	if err != nil || !y.WithAdvisor || y.Visibility != scope.Household {
		t.Fatalf("year %+v %v", y, err)
	}
	// The spouse edits the shared year and the owner's person settings.
	if y, err = f.svc.UpdateYear(ctx, b, 2025, YearPatch{Assessment: ptr(ChoiceJoint)}); err != nil || y.Assessment != ChoiceJoint || !y.WithAdvisor {
		t.Fatalf("B update %+v %v", y, err)
	}
	p, err := f.svc.UpdatePerson(ctx, b, 2025, a.UserID, PersonPatch{TaxClass: ptr("III"), State: ptr("BY"),
		Church: ptr(ChurchRk), CommuteKm: ptr(dec("14"))})
	if err != nil || p.TaxClass != "III" || p.State != "BY" || !p.CommuteKm.Equal(dec("14")) {
		t.Fatalf("person %+v %v", p, err)
	}
	if p, err = f.svc.UpdatePerson(ctx, a, 2025, a.UserID, PersonPatch{TaxClass: ptr("")}); err != nil || p.TaxClass != "" || p.State != "BY" {
		t.Fatalf("clear class %+v %v", p, err)
	}
	if p.CommuteMode != CommuteAuto {
		t.Errorf("default commute mode %q", p.CommuteMode)
	}
	if p, err = f.svc.UpdatePerson(ctx, a, 2025, a.UserID, PersonPatch{CommuteMode: ptr(CommutePauschale)}); err != nil ||
		p.CommuteMode != CommutePauschale || !p.CommuteKm.Equal(dec("14")) {
		t.Fatalf("commute mode %+v %v", p, err)
	}
	for _, bad := range []PersonPatch{{TaxClass: ptr("VII")}, {State: ptr("XX")}, {Church: ptr(Church("x"))}, {CommuteKm: ptr(dec("-1"))},
		{CommuteMode: ptr(CommuteMode("bike"))}} {
		if _, err := f.svc.UpdatePerson(ctx, a, 2025, a.UserID, bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("%+v: %v", bad, err)
		}
	}
	if _, err := f.svc.UpdatePerson(ctx, a, 2025, uuid.New(), PersonPatch{}); !errors.Is(err, ErrNotAMember) {
		t.Errorf("stranger: %v", err)
	}
	// A spouse who never logged in has no display name: findings must still name someone.
	if err := f.db.AsSystem(ctx, "test: spouse without a name", func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE users SET display_name = '' WHERE id = $1`, b.UserID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if p, err := f.svc.UpdatePerson(ctx, a, 2025, b.UserID, PersonPatch{}); err != nil || p.DisplayName != b.UserID.String() {
		t.Errorf("unnamed spouse = %q %v, want the email's local part", p.DisplayName, err)
	}

	it, err := f.svc.CreateItem(ctx, a, 2025, NewItem{PersonUserID: &a.UserID, Category: CatArbeitsmittel,
		Description: "Monitor", Amount: dec("279")})
	if err != nil || it.Status != ItemConfirmed || it.Visibility != scope.Household {
		t.Fatalf("item %+v %v", it, err)
	}
	if it, err = f.svc.UpdateItem(ctx, b, it.ID, ItemPatch{DeductibleShare: ptr(dec("0.5"))}); err != nil || !it.Deductible().Equal(dec("139.5")) {
		t.Fatalf("B edits %+v %v", it, err)
	}
	if _, err := f.svc.UpdateItem(ctx, b, it.ID, ItemPatch{Visibility: ptr(scope.Private)}); !errors.Is(err, ErrForbidden) {
		t.Errorf("B makes A's item private: %v", err)
	}
	private, err := f.svc.CreateItem(ctx, a, 2025, NewItem{Category: CatSpende, Description: "Spende", Amount: dec("50"), Visibility: scope.Private})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.UpdateItem(ctx, b, private.ID, ItemPatch{Status: ptr(ItemRejected)}); !errors.Is(err, ErrNotFound) {
		t.Errorf("B edits A's private item: %v", err)
	}
	for _, bad := range []NewItem{
		{Category: CatArbeitsmittel, Description: "x", Amount: dec("1")},                                // needs a person
		{Category: "nope", Description: "x", Amount: dec("1")},                                          // category
		{Category: CatSpende, Description: " ", Amount: dec("1")},                                       // description
		{Category: CatSpende, Description: "x", Amount: dec("1"), LabourAmount: ptr(dec("1"))},          // labour only §35a
		{Category: CatHandwerker, Description: "x", Amount: dec("100"), LabourAmount: ptr(dec("200"))},  // labour ≤ amount
		{PersonUserID: ptr(uuid.New()), Category: CatArbeitsmittel, Description: "x", Amount: dec("1")}, // stranger
	} {
		if _, err := f.svc.CreateItem(ctx, a, 2025, bad); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	if got := f.eventKinds(t, b, KindYearUpdated); got < 3 {
		t.Errorf("year_updated events %d", got)
	}
}

func TestDeadlineAnnouncedOnce(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.clock.Set(time.Date(2027, 6, 15, 9, 0, 0, 0, time.UTC)) // 2026 filing deadline 02.08.2027 is 48 days away
	for range 2 {
		if _, err := f.svc.Evaluate(ctx, f.hh.A, 2026, "system"); err != nil {
			t.Fatal(err)
		}
	}
	var payloads []string
	if err := f.db.InScope(ctx, f.hh.B, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT payload::text FROM events WHERE kind = $1`, KindDeadlineUpcoming)
		if err != nil {
			return err
		}
		payloads, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if len(payloads) != 1 {
		t.Fatalf("deadline events %v", payloads)
	}
	var p map[string]any
	if err := json.Unmarshal([]byte(payloads[0]), &p); err != nil || p["deadline_kind"] != "filing" || p["due"] != "2027-08-02" {
		t.Errorf("payload %v %v", p, err)
	}
}

func TestPrivateLossDeadlineStaysPrivate(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	broker := func(name, income, losses, gains, kapest string) BrokerYear {
		return BrokerYear{UserID: a.UserID, Broker: name, Income: dec(income), StockLosses: dec(losses), StockGains: dec(gains),
			KapESt: dec(kapest), Visibility: scope.Private, Evidence: []EvidenceKey{{Kind: "broker_event", ID: uuid.New()}}}
	}
	f.src.capital = []BrokerYear{broker("TR", "-1140", "1140", "0", "0"), broker("IBKR", "3000", "0", "3000", "500")}
	for range 2 {
		if _, err := f.svc.Evaluate(ctx, a, 2026, "system"); err != nil {
			t.Fatal(err)
		}
	}
	type ev struct{ vis, payload string }
	deadlineEvents := func(s scope.Scope) []ev {
		t.Helper()
		var out []ev
		if err := f.db.InScope(ctx, s, func(tx pgx.Tx) error {
			rows, err := tx.Query(ctx, `SELECT visibility, payload::text FROM events WHERE kind = $1
				AND payload->>'deadline_kind' = $2`, KindDeadlineUpcoming, string(DeadlineLossCertif))
			if err != nil {
				return err
			}
			out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (ev, error) {
				var e ev
				return e, r.Scan(&e.vis, &e.payload)
			})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return out
	}
	mine := deadlineEvents(a)
	if len(mine) != 1 || mine[0].vis != "private" || !strings.Contains(mine[0].payload, string(DeadlineLossCertif)) {
		t.Fatalf("owner's deadline events = %+v, want one private Verlustbescheinigung", mine)
	}
	if theirs := deadlineEvents(b); len(theirs) != 0 {
		t.Errorf("spouse sees deadline events %+v", theirs)
	}
	years, err := f.svc.ListYears(ctx, b)
	if err != nil {
		t.Fatal(err)
	}
	for _, y := range years {
		if slices.Contains(y.Announced, string(DeadlineLossCertif)) {
			t.Errorf("household year %d lists the private deadline: %v", y.Year, y.Announced)
		}
	}
}

func TestAttachEvidenceAction(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.hh.A
	it, err := f.svc.CreateItem(ctx, a, 2025, NewItem{Category: CatHandwerker, Description: "Maler", Amount: dec("620")})
	if err != nil {
		t.Fatal(err)
	}
	act := NewAttachEvidence(f.pub)
	if _, err := actions.NewRegistry(act); err != nil {
		t.Fatalf("schema: %v", err)
	}
	doc := uuid.New()
	params, _ := json.Marshal(AttachEvidenceParams{ItemID: it.ID, SubjectKind: "document", SubjectID: doc, Role: "invoice"})
	runIt := func(fn func(actions.Run) error) {
		t.Helper()
		if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
			return fn(actions.Run{ProposalID: uuid.New(), Scope: a, Params: params, Tx: tx})
		}); err != nil {
			t.Fatal(err)
		}
	}
	var first, second json.RawMessage
	runIt(func(r actions.Run) error { var err error; first, err = act.Execute(ctx, r); return err })
	runIt(func(r actions.Run) error { var err error; second, err = act.Execute(ctx, r); return err })
	var r1, r2 attachResult
	_ = json.Unmarshal(first, &r1)
	_ = json.Unmarshal(second, &r2)
	if !r1.Created || r2.Created || r1.LinkID != r2.LinkID {
		t.Fatalf("results %+v %+v", r1, r2)
	}
	items, _ := f.svc.Items(ctx, f.hh.B, 2025)
	if len(items) != 1 || len(items[0].Evidence) != 1 || items[0].Evidence[0].ToID != doc {
		t.Fatalf("B sees evidence %+v", items)
	}
	runIt(func(r actions.Run) error { return act.Revert(ctx, r, second) }) // not created by this run: kept
	runIt(func(r actions.Run) error { return act.Revert(ctx, r, first) })
	items, _ = f.svc.Items(ctx, a, 2025)
	if len(items[0].Evidence) != 0 {
		t.Errorf("revert left %+v", items[0].Evidence)
	}
	badParams, _ := json.Marshal(AttachEvidenceParams{ItemID: uuid.New(), SubjectKind: "document", SubjectID: doc, Role: "invoice"})
	err = f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		_, err := act.Execute(ctx, actions.Run{ProposalID: uuid.New(), Scope: a, Params: badParams, Tx: tx})
		return err
	})
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown item: %v", err)
	}
}

func TestResolvers(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	shared, _ := f.svc.CreateItem(ctx, f.hh.A, 2025, NewItem{Category: CatSpende, Description: "Ärzte ohne Grenzen", Amount: dec("150")})
	private, _ := f.svc.CreateItem(ctx, f.hh.A, 2025, NewItem{Category: CatSpende, Description: "geheim", Amount: dec("10"), Visibility: scope.Private})
	if _, err := f.svc.Evaluate(ctx, f.hh.A, 2025, "user"); err != nil {
		t.Fatal(err)
	}
	fs, _, _ := f.svc.Findings(ctx, f.hh.A, 2025, false)
	var ids []uuid.UUID
	for _, x := range fs {
		ids = append(ids, x.ID)
	}
	err := f.db.InScope(ctx, f.hh.B, func(tx pgx.Tx) error {
		refs, err := ItemResolver{}.Resolve(ctx, tx, []uuid.UUID{shared.ID, private.ID})
		if err != nil {
			return err
		}
		if len(refs) != 1 || refs[0].Title != "Spenden: Ärzte ohne Grenzen" || refs[0].URL == "" {
			t.Errorf("item refs %+v", refs)
		}
		frefs, err := FindingResolver{}.Resolve(ctx, tx, ids)
		if err != nil {
			return err
		}
		for _, r := range frefs {
			if r.Visibility != scope.Household {
				t.Errorf("B resolved a private finding %+v", r)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestIsolation(t *testing.T) {
	d := dbtest.New(t)
	// Distinct years, as a household held one year per number until the contract release.
	var nextYear atomic.Int32
	nextYear.Store(2020)
	newYear := func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
		var id uuid.UUID
		// A year is written with its unit (T10); a unit without members of the year's visibility.
		err := tx.QueryRow(ctx, `WITH u AS (INSERT INTO tax_units (owner_id, household_id, visibility, jurisdiction, kind)
				VALUES ($1, $2, $3, 'DE', 'de:single') RETURNING id)
			INSERT INTO tax_years (owner_id, household_id, visibility, year, jurisdiction, tax_unit_id)
			SELECT $1, $2, $3, $4, 'DE', u.id FROM u RETURNING id`,
			s.UserID, s.HouseholdID, string(v), nextYear.Add(1)).Scan(&id)
		return id, err
	}
	read := func(table string) dbtest.ReadFunc {
		return func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
			var n int
			err := tx.QueryRow(ctx, "SELECT count(*) FROM "+table+" WHERE id = $1", id).Scan(&n)
			return n == 1, err
		}
	}
	child := func(insert string) dbtest.InsertFunc {
		return func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			y, err := newYear(ctx, tx, s, v)
			if err != nil {
				return uuid.Nil, err
			}
			var id uuid.UUID
			err = tx.QueryRow(ctx, insert, s.UserID, s.HouseholdID, string(v), y).Scan(&id)
			return id, err
		}
	}
	tests := []struct {
		table  string
		insert dbtest.InsertFunc
	}{
		{"tax_years", newYear},
		{"tax_persons", child(`INSERT INTO tax_persons (owner_id, household_id, visibility, tax_year_id, user_id)
			VALUES ($1, $2, $3, $4, $1) RETURNING id`)},
		{"tax_items", child(`INSERT INTO tax_items (owner_id, household_id, visibility, tax_year_id, category, description, amount, origin)
			VALUES ($1, $2, $3, $4, 'sa.spende', 'x', 1, 'manual') RETURNING id`)},
		{"tax_findings", child(`INSERT INTO tax_findings (owner_id, household_id, visibility, tax_year_id, rule_id, rule_version, key, severity, form)
			VALUES ($1, $2, $3, $4, 'de:R070', 'v', 'k', 'info', 'main') RETURNING id`)},
	}
	for _, tc := range tests {
		t.Run(tc.table, func(t *testing.T) {
			dbtest.AssertIsolation(t, d, tc.insert, read(tc.table))
		})
	}
}

// The co-owner UPDATE policies allow the spouse to edit shared rows but neither to take them over
// nor to touch private ones; findings are never deleted by the app role.
func TestCoOwnerPolicies(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	y, err := f.svc.UpdateYear(ctx, f.hh.A, 2025, YearPatch{})
	if err != nil {
		t.Fatal(err)
	}
	exec := func(s scope.Scope, sql string, args ...any) error {
		return f.db.InScope(ctx, s, func(tx pgx.Tx) error { _, err := tx.Exec(ctx, sql, args...); return err })
	}
	if err := exec(f.hh.B, `UPDATE tax_years SET owner_id = $2 WHERE id = $1`, y.ID, f.hh.B.UserID); err == nil {
		t.Error("B took over the year")
	}
	if err := exec(f.hh.B, `UPDATE tax_years SET visibility = 'private' WHERE id = $1`, y.ID); err == nil {
		t.Error("B changed the visibility of A's year")
	}
	stranger := seedCouple(t, f.db).A
	var n int64
	_ = f.db.InScope(ctx, stranger, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE tax_years SET status = 'final' WHERE id = $1`, y.ID)
		n = tag.RowsAffected()
		return err
	})
	if n != 0 {
		t.Error("another household updated the year")
	}
	if err := exec(f.hh.A, `DELETE FROM tax_findings WHERE tax_year_id = $1`, y.ID); err == nil {
		t.Error("app role may delete findings")
	}
}

func TestEvaluateJobs(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	y, err := f.svc.UpdateYear(ctx, f.hh.A, 2025, YearPatch{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.UpdateYear(ctx, f.hh.A, 2026, YearPatch{Status: ptr(StatusFiled)}); err != nil {
		t.Fatal(err)
	}
	ins := &recordingInserter{}
	if _, err := jobstest.Run(t, f.db, NewEvaluateAllWorker(f.db, ins), PeriodicEvaluateArgs(), nil); err != nil {
		t.Fatal(err)
	}
	var got []EvaluateArgs
	for _, a := range ins.args {
		got = append(got, a.(EvaluateArgs))
	}
	if len(got) != 2 || got[0].YearID != y.ID || got[1].YearID != y.ID || got[0].Rules != RulesVersion {
		t.Fatalf("fan-out %+v", got)
	}
	if _, err := jobstest.Run(t, f.db, NewEvaluateWorker(f.db, f.svc), got[1], nil); err != nil {
		t.Fatal(err)
	}
	fs, _, _ := f.svc.Findings(ctx, scope.Scope{UserID: got[1].UserID, HouseholdID: got[1].HouseholdID}, 2025, false)
	if len(fs) == 0 {
		t.Error("the job produced no findings")
	}
	// A year the member cannot see is skipped without error.
	if _, err := jobstest.Run(t, f.db, NewEvaluateWorker(f.db, f.svc), EvaluateArgs{ScopedArgs: got[0].ScopedArgs, YearID: uuid.New()}, nil); err != nil {
		t.Errorf("unknown year: %v", err)
	}
}
