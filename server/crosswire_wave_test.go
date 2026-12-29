package server

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/emergency"
	"github.com/siriusfreak/lifeholder/internal/permits"
	"github.com/siriusfreak/lifeholder/internal/rent"
	"github.com/siriusfreak/lifeholder/packs/de/pension"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// TestCasesHoldDunningLetters: a Mahnung can be put on a case («Дела») through the refs registry
// main wires. The item is private even in a household case — the spouse sees the case, never the
// letter — and the spouse cannot add the owner's letter at all.
func TestCasesHoldDunningLetters(t *testing.T) {
	e := newE2E(t)
	if err := e.app.start(e.ctx); err != nil {
		t.Fatal(err)
	}
	alice := client{t: t, base: e.srv.URL, token: e.idp.token(t, "sub-anna", "anna@example.test")}
	bob := client{t: t, base: e.srv.URL, token: e.idp.token(t, "sub-boris", "boris@example.test")}
	alice.json("GET", "/api/identity/me", nil, "", 200, nil)
	bob.json("GET", "/api/identity/me", nil, "", 200, nil)

	var letter struct {
		ID string `json:"id"`
	}
	alice.json("POST", "/api/dunning", strings.NewReader(`{"stage":"inkasso","creditor":"Telekom","collector":"EOS",
		"principal":"49.90","letter_date":"2026-11-02"}`), "application/json", 201, &letter)
	type item struct {
		Kind       string `json:"kind"`
		SubjectID  string `json:"subject_id"`
		Visibility string `json:"visibility"`
		Title      string `json:"title"`
		URL        string `json:"url"`
	}
	type detail struct {
		ID       string `json:"id"`
		Timeline []item `json:"timeline"`
	}
	var c detail
	alice.json("POST", "/api/cases", strings.NewReader(`{"title":"Streit Telekom","kind":"dispute","visibility":"household"}`),
		"application/json", 201, &c)
	alice.json("POST", "/api/cases/"+c.ID+"/items", strings.NewReader(`{"kind":"dunning_letter","subject_id":"`+letter.ID+`"}`),
		"application/json", 200, &c)
	var got *item
	for i := range c.Timeline {
		if c.Timeline[i].SubjectID == letter.ID {
			got = &c.Timeline[i]
		}
	}
	if got == nil || got.Kind != "dunning_letter" || got.Visibility != "private" || got.URL != "/dunning" ||
		!strings.Contains(got.Title, "Inkasso EOS (Telekom)") || !strings.Contains(got.Title, "2026-11-02") {
		t.Fatalf("A's timeline %+v", c.Timeline)
	}
	var holding struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	alice.json("GET", "/api/cases/for-subject?kind=dunning_letter&id="+letter.ID, nil, "", 200, &holding)
	if len(holding.Items) != 1 || holding.Items[0].ID != c.ID {
		t.Errorf("cases holding the letter %+v", holding)
	}

	var cb detail
	bob.json("GET", "/api/cases/"+c.ID, nil, "", 200, &cb)
	for _, it := range cb.Timeline {
		if it.SubjectID == letter.ID || strings.Contains(it.Title, "EOS") {
			t.Errorf("B sees A's letter on the shared case: %+v", it)
		}
	}
	if resp, _ := bob.do("POST", "/api/cases/"+c.ID+"/items", strings.NewReader(`{"kind":"dunning_letter","subject_id":"`+
		letter.ID+`"}`), "application/json"); resp.StatusCode != 404 {
		t.Errorf("B adds A's letter = %d, want 404", resp.StatusCode)
	}
}

// TestEmergencyOverPermits runs the binder's permits source over the real permits module under RLS:
// the spouse is offered only a document the owner shared, a PIN letter or a proposal is never
// offered, and nothing reaches a binder until it is marked (opt-in).
func TestEmergencyOverPermits(t *testing.T) {
	db := dbtest.New(t)
	hh := db.SeedHousehold(t)
	ctx := context.Background()
	A, B := hh.A, hh.B
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	pm, err := permits.New(permits.Deps{DB: db, Publisher: emNopPublisher{}, Jobs: cwNopJobs{}, Logger: logger})
	if err != nil {
		t.Fatal(err)
	}
	ps := pm.Service()
	h, err := ps.AddHolder(ctx, A, permits.HolderInput{Name: "Anna"})
	if err != nil {
		t.Fatal(err)
	}
	day := func(y int, m time.Month, d int) *time.Time { t := time.Date(y, m, d, 0, 0, 0, 0, time.UTC); return &t }
	add := func(kind permits.Kind, title string) permits.DocumentView {
		v, err := ps.AddDocument(ctx, A, permits.DocumentInput{HolderID: h.ID, Kind: kind, Title: title, NumberTail: "4711",
			IssuedOn: day(2024, 3, 1), ExpiresOn: day(2034, 2, 28), Notes: "liegt im Tresor"})
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		return v
	}
	pass := add(permits.KindPassport, "")
	blue := add(permits.KindBlueCard, "Blaue Karte Anna")
	add(permits.KindPINLetter, "PIN-Brief")
	if _, err := ps.SetVisibility(ctx, A, blue.ID, scope.Household); err != nil {
		t.Fatal(err)
	}
	src := emergencyPermits{p: ps}
	ca, err := src.Candidates(ctx, A)
	if err != nil {
		t.Fatal(err)
	}
	keys := map[string]emergency.Candidate{}
	for _, c := range ca {
		keys[c.SourceKey] = c
		for _, f := range c.Fields {
			if strings.Contains(f.Value, "Tresor") {
				t.Errorf("a note in %+v", f)
			}
		}
	}
	pk := emergency.SourceKey(emergency.PrefixPermit, pass.ID.String())
	bk := emergency.SourceKey(emergency.PrefixPermit, blue.ID.String())
	if len(ca) != 2 || keys[pk].Title != "Reisepass — Anna" || keys[bk].Title != "Blaue Karte Anna" || !keys[bk].Shared {
		t.Fatalf("A's candidates %+v", ca)
	}
	cb, err := src.Candidates(ctx, B)
	if err != nil || len(cb) != 1 || cb[0].SourceKey != bk {
		t.Fatalf("B's candidates %+v %v", cb, err)
	}

	m, err := emergency.New(emergency.Deps{DB: db, Publisher: emNopPublisher{}, Jobs: &jobs.Deferred{}, Tasks: emNopTasks{},
		Sources: []emergency.Source{src}, Logger: logger})
	if err != nil {
		t.Fatal(err)
	}
	svc := m.Service()
	if b, err := svc.Binder(ctx, B, "de", emergency.WhoseAll); err != nil || b.Count != 0 {
		t.Fatalf("B's binder before anything is marked: %+v %v", b.Count, err)
	}
	if _, err := svc.AddItem(ctx, A, emergency.ItemInput{SourceKey: bk, Location: "Ordner Ausweise"}); err != nil {
		t.Fatal(err)
	}
	b, err := svc.Binder(ctx, B, "de", emergency.WhoseAll)
	if err != nil || b.Count != 1 {
		t.Fatalf("B's binder after A marked the shared card: %+v %v", b.Count, err)
	}
	// The spouse cannot mark the owner's private passport.
	if _, err := svc.AddItem(ctx, B, emergency.ItemInput{SourceKey: pk}); err == nil {
		t.Error("B marked A's private passport")
	}
}

// cwNopJobs accepts and drops jobs (the permits run is not under test here).
type cwNopJobs struct{}

func (cwNopJobs) InsertTx(context.Context, pgx.Tx, river.JobArgs, *river.InsertOpts) (*rivertype.JobInsertResult, error) {
	return &rivertype.JobInsertResult{}, nil
}

func (cwNopJobs) InsertManyTx(context.Context, pgx.Tx, []river.InsertManyParams) ([]*rivertype.JobInsertResult, error) {
	return nil, nil
}

type fakePensionOverview struct{ o pension.Overview }

func (f fakePensionOverview) Overview(context.Context, scope.Scope) (pension.Overview, error) {
	return f.o, nil
}

type fakeRentOverview struct{ o rent.Overview }

func (f fakeRentOverview) Overview(context.Context, scope.Scope) (rent.Overview, error) {
	return f.o, nil
}

// TestEmergencyPensionAndRentSources: the pension source offers the DRV (dated by the newest
// confirmed letter, not one set aside as maybe the spouse's) and the products not dismissed; the rent
// source offers running tenancies with the rent in force today and only the IBAN's tail.
func TestEmergencyPensionAndRentSources(t *testing.T) {
	ctx := context.Background()
	A := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	d := func(y int, m time.Month, dd int) time.Time { return time.Date(y, m, dd, 0, 0, 0, 0, time.UTC) }
	dec := func(s string) *decimal.Decimal { v := decimal.RequireFromString(s); return &v }
	bav := uuid.New()
	pens := emergencyPensionModule{p: fakePensionOverview{o: pension.Overview{
		Statements: []pension.Statement{{ID: uuid.New(), IssuedOn: d(2025, 6, 1), Status: pension.StatusParsed},
			{ID: uuid.New(), IssuedOn: d(2026, 7, 1), Status: pension.StatusReview}},
		Products: []pension.Product{{ID: bav, Kind: pension.ProductBAV, Name: "Direktversicherung", Provider: "Allianz",
			ExpectedMonthly: dec("212.40"), Status: pension.StatusParsed},
			{ID: uuid.New(), Kind: pension.ProductRiester, Name: "Riester alt", Status: pension.StatusDismissed}},
	}}}
	cs, err := pens.Candidates(ctx, A)
	if err != nil || len(cs) != 2 {
		t.Fatalf("pension candidates %+v %v", cs, err)
	}
	field := func(c emergency.Candidate, k string) string {
		for _, f := range c.Fields {
			if f.Key == k {
				return f.Value
			}
		}
		return ""
	}
	if cs[0].SourceKey != "pension:drv" || field(cs[0], "doc_date") != "2025-06-01" {
		t.Errorf("DRV %+v", cs[0])
	}
	if cs[1].SourceKey != "pension:product-"+bav.String() || field(cs[1], "amount") != "212.40 EUR" ||
		field(cs[1], "category") != "bav" || cs[1].OwnerID != A.UserID {
		t.Errorf("bAV %+v", cs[1])
	}

	lease := uuid.New()
	today := d(2026, 11, 21)
	rs := emergencyRent{now: func() time.Time { return today }, loc: time.UTC, r: fakeRentOverview{o: rent.Overview{
		Leases: []rent.LeaseView{{Lease: rent.Lease{ID: lease, OwnerID: A.UserID, Visibility: scope.Household,
			Status: rent.LeaseActive, Landlord: "Deutsche Wohnen", LandlordIBAN: "DE89 3704 0044 0532 0130 00",
			PropertyAddress: "Musterstr. 1, Berlin", StartOn: &[]time.Time{d(2024, 6, 1)}[0],
			Steps: []rent.Step{{From: d(2024, 6, 1), Net: dec("900"), Status: rent.StepConfirmed},
				{From: d(2026, 1, 1), Net: dec("980"), Status: rent.StepConfirmed},
				{From: d(2027, 1, 1), Net: dec("1050"), Status: rent.StepConfirmed},
				{From: d(2026, 6, 1), Net: dec("1200"), Status: rent.StepProposed}}}},
			{Lease: rent.Lease{ID: uuid.New(), OwnerID: A.UserID, Status: rent.LeaseProposed, Landlord: "Vonovia"}}},
	}}}
	cr, err := rs.Candidates(ctx, A)
	if err != nil || len(cr) != 1 {
		t.Fatalf("rent candidates %+v %v", cr, err)
	}
	c := cr[0]
	if c.SourceKey != emergency.SourceKey(emergency.PrefixRent, lease.String()) || c.Section != emergency.SectionHousing ||
		c.Title != "Musterstr. 1, Berlin" || !c.Shared || field(c, "amount") != "980.00 EUR" ||
		field(c, "iban_tail") != "…3000" || field(c, "start") != "2024-06-01" {
		t.Errorf("tenancy %+v", c)
	}
	for _, f := range c.Fields {
		if strings.Contains(f.Value, "0532") {
			t.Errorf("full IBAN in %+v", f)
		}
	}
}
