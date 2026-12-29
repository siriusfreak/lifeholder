package pension

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	payport "github.com/siriusfreak/lifeholder/internal/payroll/port"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// A: Renteninformation 2026 among her documents, payslips with RV for 2025–2026, an LStB 2025 whose
// line 23a disagrees with the DRV's 2025 figure, a Riester policy and an Entgeltumwandlung; she worked
// in Poland before. B (the spouse) has nothing.
func seedA(f *fixture, a scope.Scope) uuid.UUID {
	docID := uuid.New()
	issued := dt("2026-05-05")
	f.docs.by[a.UserID] = []Document{{ID: docID, Title: "Renteninformation 2026", Date: &issued, CreatedAt: issued, Text: sampleInfo}}
	var kv []payport.KVContribution
	for m := dt("2025-01-01"); !m.After(dt("2026-10-01")); m = m.AddDate(0, 1, 0) {
		kv = append(kv, payport.KVContribution{Period: m, Employer: "Muster GmbH", Figures: figs(keyRV, "785.85", keyBAV, "200")})
	}
	f.pay.kv[a.UserID] = kv
	f.pay.wages[a.UserID] = []payport.WageSummary{{PersonID: a.UserID, Year: 2025, Certificate: true, Figures: figs(keyRV, "9430.20")},
		{PersonID: uuid.New(), Year: 2025, Certificate: true, Figures: figs(keyRV, "1")}}
	for m := dt("2025-12-01"); !m.After(dt("2026-10-01")); m = m.AddDate(0, 1, 0) {
		f.pay.salary[a.UserID] = append(f.pay.salary[a.UserID], payport.SalaryMatch{PayslipID: uuid.New(), PersonID: a.UserID,
			Period: m, Status: payport.SalaryMatched, Expected: ptr(dec("4500"))})
	}
	f.reg.by[a.UserID] = []RegisterProduct{{Ref: uuid.NewString(), Kind: ProductRiester, Name: "Riester-Rente", Provider: "Allianz",
		Yearly: ptr(dec("1200"))}}
	return docID
}

func TestCheckReadsStatementsAndOpensTodos(t *testing.T) {
	f := newFixture(t, dt("2026-11-21"))
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	docID := seedA(f, a)
	if _, err := f.svc.SaveProfile(ctx, a, Profile{TargetMode: "share", TargetShare: dec("0.8"), FutureMode: FutureAuto,
		ForeignCountries: []string{"pl", "GE", "PL"}, InfoReminder: true}); err != nil {
		t.Fatal(err)
	}
	res, err := f.svc.Check(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	if res.Added != 1 || res.Products != 2 || !res.KontenTask || res.InfoTask {
		t.Fatalf("first run %+v", res)
	}
	ov, err := f.svc.Overview(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	if len(ov.Statements) != 1 || ov.Statements[0].DocumentID == nil || *ov.Statements[0].DocumentID != docID ||
		ov.Statements[0].Status != StatusParsed || len(ov.Statements[0].Contributions) != 5 {
		t.Fatalf("statements %+v", ov.Statements)
	}
	if ov.Profile.ForeignCountries[0] != "PL" || len(ov.Profile.ForeignCountries) != 2 {
		t.Errorf("countries %v", ov.Profile.ForeignCountries)
	}
	// 2025: DRV 5 902.30 € vs LStB 9 430.20 € (the spouse's summary is ignored); Poland not reported.
	if len(ov.Gaps.Findings) != 2 || ov.Info.Status != InfoOK || ov.Info.Age == nil || *ov.Info.Age != 39 {
		t.Errorf("gaps %+v info %+v", ov.Gaps.Findings, ov.Info)
	}
	p := ov.Projection
	if p.Gross == nil || p.EPPerYearFrom != FuturePayroll || p.Target == nil || !p.Target.Equal(dec("3600")) ||
		len(p.Products) != 2 || p.Gap == nil {
		t.Errorf("projection %+v", p)
	}
	task, ok, closed := f.tasks.get(a, kontenKey(1))
	if !ok || closed || !strings.Contains(task.Notes, "V0100") || !strings.Contains(task.Notes, "2025") ||
		task.Visibility != scope.Private {
		t.Fatalf("konten task %+v %v %v", task, ok, closed)
	}

	// A second run changes nothing and opens nothing.
	res, err = f.svc.Check(ctx, a)
	if err != nil || res.Added+res.Updated+res.Removed+res.Products != 0 || res.KontenTask {
		t.Fatalf("second run %+v %v", res, err)
	}
	// The person reports the foreign periods: the set changes → episode 2; the old to-do is closed.
	prof := ov.Profile
	prof.ForeignReported = true
	if _, err := f.svc.SaveProfile(ctx, a, prof); err != nil {
		t.Fatal(err)
	}
	if res, err = f.svc.Check(ctx, a); err != nil || !res.KontenTask {
		t.Fatalf("after report %+v %v", res, err)
	}
	if _, _, closed := f.tasks.get(a, kontenKey(1)); !closed {
		t.Error("episode 1 open")
	}
	// The LStB is corrected: no findings → episode 2 closed, nothing new.
	f.pay.wages[a.UserID][0].Figures = figs(keyRV, "5902.30")
	if res, err = f.svc.Check(ctx, a); err != nil || res.KontenTask || res.Findings != 0 {
		t.Fatalf("resolved %+v %v", res, err)
	}
	if _, _, closed := f.tasks.get(a, kontenKey(2)); !closed {
		t.Error("episode 2 open")
	}

	// The spouse sees nothing of it, and her run makes nothing.
	ovB, err := f.svc.Overview(ctx, b)
	if err != nil || len(ovB.Statements)+len(ovB.Products) != 0 || ovB.Profile.Saved {
		t.Fatalf("spouse %+v %v", ovB, err)
	}
	if _, err := f.svc.Check(ctx, b); err != nil || f.tasks.count(b) != 0 {
		t.Fatalf("spouse run %v tasks %d", err, f.tasks.count(b))
	}
	if len(f.events(t, b)) != 0 || len(f.events(t, a)) == 0 {
		t.Error("events leak or missing")
	}

	// A correction survives a re-parse; the deleted document drops the statement.
	st := ov.Statements[0]
	if _, err := f.svc.UpdateStatement(ctx, a, st.ID, StatementPatch{SetPoints: true, Entgeltpunkte: ptr(dec("15.5"))}); err != nil {
		t.Fatal(err)
	}
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE pension_statements SET parser_version = 0 WHERE id = $1`, st.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Check(ctx, a); err != nil {
		t.Fatal(err)
	}
	ov, _ = f.svc.Overview(ctx, a)
	if !ov.Statements[0].Edited || !ov.Statements[0].Entgeltpunkte.Equal(dec("15.5")) {
		t.Errorf("edit lost %+v", ov.Statements[0])
	}
	f.docs.by[a.UserID] = nil
	if res, err = f.svc.Check(ctx, a); err != nil || res.Removed != 1 {
		t.Fatalf("removed %+v %v", res, err)
	}
	// No statement left: the first-time to-do (she pays RV contributions).
	if _, ok, _ := f.tasks.get(a, infoKey(nil)); !ok {
		t.Error("no first-time task")
	}
}

func TestInfoDueTaskClosesWithNewStatement(t *testing.T) {
	f := newFixture(t, dt("2026-11-21"))
	ctx := context.Background()
	a := f.hh.A
	old, err := f.svc.AddStatement(ctx, a, StatementValues{Kind: KindInfo, IssuedOn: dt("2025-06-01"), Entitlement: ptr(dec("500"))})
	if err != nil {
		t.Fatal(err)
	}
	if res, err := f.svc.Check(ctx, a); err != nil || !res.InfoTask {
		t.Fatalf("overdue %+v %v", res, err)
	}
	due := old.IssuedOn.AddDate(0, 12, 0)
	if task, ok, _ := f.tasks.get(a, infoKey(&due)); !ok || !strings.Contains(task.Title, "Renteninformation") {
		t.Fatalf("info task %+v", task)
	}
	if _, err := f.svc.AddStatement(ctx, a, StatementValues{Kind: KindInfo, IssuedOn: dt("2026-11-01"),
		Entitlement: ptr(dec("560"))}); err != nil {
		t.Fatal(err)
	}
	if res, err := f.svc.Check(ctx, a); err != nil || res.InfoTask {
		t.Fatalf("after new %+v %v", res, err)
	}
	if _, _, closed := f.tasks.get(a, infoKey(&due)); !closed {
		t.Error("info task not closed")
	}
	ov, _ := f.svc.Overview(ctx, a)
	// 500 € at 39.32 € (Rentenwert of June 2025) = 12.7162 EP; 560 € at 42.52 € (November 2026) = 13.1703 EP.
	if d, ok := ov.EPDelta[ov.Statements[1].ID]; !ok || !d.Equal(dec("0.4541")) {
		t.Errorf("delta %v (%v)", d, ov.EPDelta)
	}
	// The reminder off: nothing is opened.
	f.clock.Set(dt("2028-03-01"))
	prof := DefaultProfile()
	prof.InfoReminder = false
	if _, err := f.svc.SaveProfile(ctx, a, prof); err != nil {
		t.Fatal(err)
	}
	if res, err := f.svc.Check(ctx, a); err != nil || res.InfoTask {
		t.Fatalf("reminder off %+v %v", res, err)
	}
}

func TestUseCasesValidateAndProducts(t *testing.T) {
	f := newFixture(t, dt("2026-11-21"))
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	bad := []Profile{
		{TargetMode: "x", TargetShare: dec("0.8"), FutureMode: FutureAuto},
		{TargetMode: "share", TargetShare: dec("0"), FutureMode: FutureAuto},
		{TargetMode: "share", TargetShare: dec("0.8"), FutureMode: "magic"},
		{TargetMode: "share", TargetShare: dec("0.8"), FutureMode: FutureAuto, ForeignCountries: []string{"DE"}},
		{TargetMode: "share", TargetShare: dec("0.8"), FutureMode: FutureAuto, BirthDate: ptr(dt("1900-01-01"))},
	}
	for i, p := range bad {
		if _, err := f.svc.SaveProfile(ctx, a, p); !errors.Is(err, ErrInvalid) {
			t.Errorf("profile %d accepted: %v", i, err)
		}
	}
	if _, err := f.svc.AddStatement(ctx, a, StatementValues{Kind: "x", IssuedOn: dt("2026-01-01")}); !errors.Is(err, ErrInvalid) {
		t.Error("bad kind accepted")
	}
	st, err := f.svc.AddStatement(ctx, a, StatementValues{Kind: KindInfo, IssuedOn: dt("2026-01-01"), Entitlement: ptr(dec("1"))})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.UpdateStatement(ctx, a, st.ID, StatementPatch{Dismissed: ptr(true)}); !errors.Is(err, ErrInvalid) {
		t.Error("a manual statement was dismissed")
	}
	if _, err := f.svc.UpdateStatement(ctx, b, st.ID, StatementPatch{}); !errors.Is(err, ErrNotFound) {
		t.Errorf("spouse edits: %v", err)
	}
	if err := f.svc.DeleteStatement(ctx, b, st.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("spouse deletes: %v", err)
	}
	if err := f.svc.DeleteStatement(ctx, a, st.ID); err != nil {
		t.Fatal(err)
	}
	p, err := f.svc.AddProduct(ctx, a, ProductValues{Kind: ProductRuerup, Name: "Basisrente", ExpectedMonthly: ptr(dec("80"))})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AddProduct(ctx, a, ProductValues{Kind: ProductRuerup, Name: " "}); !errors.Is(err, ErrInvalid) {
		t.Error("nameless product accepted")
	}
	if p, err = f.svc.UpdateProduct(ctx, a, p.ID, ProductPatch{SetExpected: true, SetCapital: true, Cap: ptr(dec("5000"))}); err != nil ||
		p.ExpectedMonthly != nil || !p.Capital.Equal(dec("5000")) {
		t.Fatalf("patch %+v %v", p, err)
	}
	// A register product is dismissed, not deleted, and stays dismissed across runs.
	ref := uuid.NewString()
	f.reg.by[a.UserID] = []RegisterProduct{{Ref: ref, Kind: ProductBAV, Name: "Direktversicherung", Provider: "Muster Leben"}}
	if _, err := f.svc.Check(ctx, a); err != nil {
		t.Fatal(err)
	}
	ov, _ := f.svc.Overview(ctx, a)
	var reg Product
	for _, x := range ov.Products {
		if x.Source == SourceRegister {
			reg = x
		}
	}
	if err := f.svc.DeleteProduct(ctx, a, reg.ID); err != nil {
		t.Fatal(err)
	}
	f.reg.by[a.UserID][0].Provider = "Muster Lebensversicherung AG"
	if _, err := f.svc.Check(ctx, a); err != nil {
		t.Fatal(err)
	}
	ov, _ = f.svc.Overview(ctx, a)
	for _, x := range ov.Products {
		if x.ID == reg.ID && (x.Status != StatusDismissed || x.Provider != "Muster Lebensversicherung AG") {
			t.Errorf("register product %+v", x)
		}
	}
	// Gone from the register: the dismissal is the person's, so the row stays (dismissed) and cannot
	// come back active should the source reappear.
	f.reg.by[a.UserID] = nil
	if _, err := f.svc.Check(ctx, a); err != nil {
		t.Fatal(err)
	}
	ov, _ = f.svc.Overview(ctx, a)
	if len(ov.Products) != 2 || !slices.ContainsFunc(ov.Products, func(x Product) bool {
		return x.ID == reg.ID && x.Status == StatusDismissed
	}) {
		t.Errorf("products %+v", ov.Products)
	}
	f.reg.by[a.UserID] = []RegisterProduct{{Ref: ref, Kind: ProductBAV, Name: "Direktversicherung", Provider: "Muster Leben"}}
	if _, err := f.svc.Check(ctx, a); err != nil {
		t.Fatal(err)
	}
	ov, _ = f.svc.Overview(ctx, a)
	if len(ov.Products) != 2 || !slices.ContainsFunc(ov.Products, func(x Product) bool {
		return x.ID == reg.ID && x.Status == StatusDismissed
	}) {
		t.Errorf("reappeared %+v", ov.Products)
	}
	if err := f.svc.DeleteProduct(ctx, a, p.ID); err != nil {
		t.Fatal(err)
	}
	if n := len(f.jobs.checks()); n == 0 {
		t.Error("no run queued after changes")
	}
	months, err := f.svc.PensionContributionMonths(ctx, a)
	if err != nil || months.Contribution != 0 {
		t.Errorf("months %+v %v", months, err)
	}
}

// Every pension table is private only: the spouse and a stranger read nothing, and a household row
// is refused.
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
			return n > 0, err
		}
	}
	t.Run("pension_profiles", func(t *testing.T) {
		dbtest.AssertIsolation(t, d, insert(`INSERT INTO pension_profiles (owner_id, household_id, visibility)
			VALUES ($1, $2, $3) RETURNING id`), read("pension_profiles"), dbtest.PrivateOnly())
	})
	t.Run("pension_statements", func(t *testing.T) {
		dbtest.AssertIsolation(t, d, insert(`INSERT INTO pension_statements (owner_id, household_id, visibility, kind, issued_on, status)
			VALUES ($1, $2, $3, 'renteninformation', '2026-06-01', 'manual') RETURNING id`), read("pension_statements"), dbtest.PrivateOnly())
	})
	t.Run("pension_periods", func(t *testing.T) {
		dbtest.AssertIsolation(t, d, insert(`WITH s AS (INSERT INTO pension_statements (owner_id, household_id, kind, issued_on, status)
				VALUES ($1, $2, 'versicherungsverlauf', '2026-06-01', 'manual') RETURNING id)
			INSERT INTO pension_periods (owner_id, household_id, visibility, statement_id, from_on, to_on, kind)
			SELECT $1, $2, $3, s.id, '2020-01-01', '2020-12-31', 'contribution' FROM s RETURNING id`), read("pension_periods"),
			dbtest.PrivateOnly())
	})
	t.Run("pension_products", func(t *testing.T) {
		dbtest.AssertIsolation(t, d, insert(`INSERT INTO pension_products (owner_id, household_id, visibility, kind, name, source)
			VALUES ($1, $2, $3, 'riester', 'R', 'manual') RETURNING id`), read("pension_products"), dbtest.PrivateOnly())
	})
}

func TestHTTP(t *testing.T) {
	f := newFixture(t, dt("2026-11-21"))
	seedA(f, f.hh.A)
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
	a := f.hh.A
	if rec := do(a, "PUT", "/api/pension/profile", `{"birth_date":"1987-03-22","target_mode":"amount","target_share":"0.8",
		"target_amount":"3000","future_mode":"auto","foreign_countries":["PL"],"foreign_reported":false,"info_reminder":true}`); rec.Code != 200 {
		t.Fatalf("profile %d %s", rec.Code, rec.Body)
	}
	if _, err := f.svc.Check(context.Background(), a); err != nil {
		t.Fatal(err)
	}
	rec := do(a, "POST", "/api/pension/statements", `{"kind":"renteninformation","issued_on":"2024-06-01","entitlement":"400.00"}`)
	if rec.Code != 201 {
		t.Fatalf("statement %d %s", rec.Code, rec.Body)
	}
	rec = do(a, "POST", "/api/pension/products", `{"kind":"private","name":"ETF-Sparplan","capital":"12000","monthly_contribution":"150"}`)
	if rec.Code != 201 {
		t.Fatalf("product %d %s", rec.Code, rec.Body)
	}
	rec = do(a, "GET", "/api/pension/overview", "")
	body := rec.Body.String()
	for _, want := range []string{`"entitlement":"498.17"`, `"kind":"contribution_mismatch"`, `"regime":"eu"`, `"target":"3000.00"`,
		`"retirement_on":"2054-04-01"`, `"rentenwert":"42.52"`, `"ETF-Sparplan"`, `"ep_delta":`} {
		if !strings.Contains(body, want) {
			t.Errorf("overview lacks %s: %s", want, body)
		}
	}
	if rec := do(f.hh.B, "GET", "/api/pension/overview", ""); strings.Contains(rec.Body.String(), "498.17") ||
		strings.Contains(rec.Body.String(), "ETF") {
		t.Errorf("spouse sees %s", rec.Body)
	}
	if rec := do(a, "PATCH", "/api/pension/statements/"+uuid.NewString(), `{"projected":""}`); rec.Code != 404 {
		t.Errorf("missing statement %d", rec.Code)
	}
	if rec := do(a, "PUT", "/api/pension/profile", `{"target_mode":"share","target_share":"abc","future_mode":"auto",
		"foreign_countries":[],"foreign_reported":false,"info_reminder":true}`); rec.Code != 400 {
		t.Errorf("bad share %d", rec.Code)
	}
	if rec := do(a, "POST", "/api/pension/check", ""); rec.Code != 202 {
		t.Errorf("check %d", rec.Code)
	}
}

func productsOf(t *testing.T, f *fixture, s scope.Scope) []Product {
	t.Helper()
	ov, err := f.svc.Overview(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	return ov.Products
}

// A detected bAV the person filled in (Standmitteilung) or dismissed outlives its source; one without
// anything of the person's goes when its source does.
func TestProductsKeepPersonsValuesWhenSourceEnds(t *testing.T) {
	f := newFixture(t, dt("2026-11-21"))
	ctx := context.Background()
	a := f.hh.A
	var kv []payport.KVContribution
	for m := dt("2026-01-01"); !m.After(dt("2026-10-01")); m = m.AddDate(0, 1, 0) {
		kv = append(kv, payport.KVContribution{Period: m, Employer: "Muster GmbH", Figures: figs(keyRV, "785.85", keyBAV, "200")},
			payport.KVContribution{Period: m, Employer: "Zweit AG", Figures: figs(keyBAV, "50")},
			payport.KVContribution{Period: m, Employer: "Dritt KG", Figures: figs(keyBAV, "30")})
	}
	f.pay.kv[a.UserID] = kv
	if _, err := f.svc.Check(ctx, a); err != nil {
		t.Fatal(err)
	}
	ps := productsOf(t, f, a)
	if len(ps) != 3 {
		t.Fatalf("products %+v", ps)
	}
	for _, p := range ps {
		switch p.Provider {
		case "Muster GmbH":
			if _, err := f.svc.UpdateProduct(ctx, a, p.ID, ProductPatch{SetExpected: true, ExpectedMonthly: ptr(dec("150")),
				SetCapital: true, Cap: ptr(dec("12000"))}); err != nil {
				t.Fatal(err)
			}
		case "Zweit AG":
			if _, err := f.svc.UpdateProduct(ctx, a, p.ID, ProductPatch{Dismissed: ptr(true)}); err != nil {
				t.Fatal(err)
			}
		}
	}
	// A year later no payslip carries any Entgeltumwandlung (job change / beitragsfrei).
	f.clock.Set(dt("2027-12-01"))
	if _, err := f.svc.Check(ctx, a); err != nil {
		t.Fatal(err)
	}
	ps = productsOf(t, f, a)
	if len(ps) != 2 {
		t.Fatalf("after source loss %+v", ps)
	}
	for _, p := range ps {
		switch p.Provider {
		case "Muster GmbH":
			if p.ExpectedMonthly == nil || !p.ExpectedMonthly.Equal(dec("150")) || p.Capital == nil ||
				!p.Capital.Equal(dec("12000")) || p.MonthlyContribution != nil || p.Status != "active" {
				t.Errorf("filled-in bAV %+v", p)
			}
		case "Zweit AG":
			if p.Status != StatusDismissed {
				t.Errorf("dismissed bAV came back %+v", p)
			}
		default:
			t.Errorf("unexpected %+v", p)
		}
	}
	ov, _ := f.svc.Overview(ctx, a)
	if !ov.Projection.ProductsTotal.Equal(dec("150")) {
		t.Errorf("projection lost the bAV: %s", ov.Projection.ProductsTotal)
	}
	// A second run is quiet.
	if res, err := f.svc.Check(ctx, a); err != nil || res.Products != 0 {
		t.Fatalf("second run %+v %v", res, err)
	}
}

// The register's Direktversicherung and the payslips' Entgeltumwandlung are one contract.
func TestRegisterBAVSupersedesPayrollConversion(t *testing.T) {
	f := newFixture(t, dt("2026-11-21"))
	ctx := context.Background()
	a := f.hh.A
	var kv []payport.KVContribution
	for m := dt("2026-01-01"); !m.After(dt("2026-10-01")); m = m.AddDate(0, 1, 0) {
		kv = append(kv, payport.KVContribution{Period: m, Employer: "Muster GmbH", Figures: figs(keyRV, "785.85", keyBAV, "200")})
	}
	f.pay.kv[a.UserID] = kv
	f.reg.by[a.UserID] = []RegisterProduct{{Ref: uuid.NewString(), Kind: ProductBAV, Name: "Direktversicherung",
		Provider: "Muster Leben", Yearly: ptr(dec("2400"))}}
	if _, err := f.svc.Check(ctx, a); err != nil {
		t.Fatal(err)
	}
	ps := productsOf(t, f, a)
	if len(ps) != 1 || ps[0].Source != SourceRegister {
		t.Fatalf("expected the register bAV only: %+v", ps)
	}
	// The person says the register row is not it: the payroll conversion shows up.
	if _, err := f.svc.UpdateProduct(ctx, a, ps[0].ID, ProductPatch{Dismissed: ptr(true)}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Check(ctx, a); err != nil {
		t.Fatal(err)
	}
	ps = productsOf(t, f, a)
	if len(ps) != 2 {
		t.Fatalf("after dismissal %+v", ps)
	}
	ov, _ := f.svc.Overview(ctx, a)
	if len(ov.Projection.Products) != 1 || ov.Projection.Products[0].Product.Source != SourcePayroll {
		t.Errorf("projection %+v", ov.Projection.Products)
	}
}

// Line 23a is compared only for a fully certified year.
func TestContributionCheckNeedsEveryCertificate(t *testing.T) {
	f := newFixture(t, dt("2026-11-21"))
	ctx := context.Background()
	a := f.hh.A
	seedA(f, a)
	has := func() bool {
		ov, err := f.svc.Overview(ctx, a)
		if err != nil {
			t.Fatal(err)
		}
		return slices.ContainsFunc(ov.Gaps.Findings, func(x Finding) bool { return x.Kind == FindingContribution })
	}
	if _, err := f.svc.Check(ctx, a); err != nil {
		t.Fatal(err)
	}
	// DRV 2025: 5 902.30 €. Employer A certified 3 500 €, employer B only payslips so far.
	f.pay.wages[a.UserID] = []payport.WageSummary{
		{PersonID: a.UserID, Employer: "A", Year: 2025, Certificate: true, Figures: figs(keyRV, "3500")},
		{PersonID: a.UserID, Employer: "B", Year: 2025, PayslipMonths: 5, Months: 5, Figures: figs(keyRV, "2402.30")}}
	if has() {
		t.Error("payslip-only employer raised a mismatch")
	}
	// B's certificate is in but one month is still payslip-only / under review.
	f.pay.wages[a.UserID][1].Certificate = true
	if has() {
		t.Error("partly certified employer raised a mismatch")
	}
	f.pay.wages[a.UserID][1].PayslipMonths, f.pay.wages[a.UserID][1].NeedsReview = 0, 1
	if has() {
		t.Error("certificate under review raised a mismatch")
	}
	f.pay.wages[a.UserID][1].NeedsReview = 0
	if has() {
		t.Error("matching sum raised a mismatch")
	}
	f.pay.wages[a.UserID][1].Figures = figs(keyRV, "1500")
	if !has() {
		t.Error("real mismatch missed")
	}
}
