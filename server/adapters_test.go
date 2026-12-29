package server

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	calport "github.com/siriusfreak/lifeholder/internal/calendar/port"
	"github.com/siriusfreak/lifeholder/internal/documents"
	payport "github.com/siriusfreak/lifeholder/internal/payroll/port"
	subport "github.com/siriusfreak/lifeholder/internal/subscriptions/port"
	"github.com/siriusfreak/lifeholder/internal/tax"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

type fakeSubTax struct{ out []subport.TaxSubscription }

func (f fakeSubTax) TaxSubscriptions(context.Context, scope.Scope, int) ([]subport.TaxSubscription, error) {
	return f.out, nil
}

func TestTaxSubscriptions(t *testing.T) {
	owner, sub, tx := uuid.New(), uuid.New(), uuid.New()
	a := taxSubscriptions{subs: fakeSubTax{out: []subport.TaxSubscription{{ID: sub, OwnerID: owner, Name: "Telekom",
		Kind: subport.TaxWerbungskosten, Share: decimal.RequireFromString("0.2"), Paid: decimal.RequireFromString("480"),
		Deductible: decimal.RequireFromString("96"), Charges: 12, TransactionIDs: []uuid.UUID{tx}, Visibility: scope.Household}}}}
	got, err := a.TaxSubscriptions(context.Background(), scope.Scope{UserID: owner}, 2026)
	if err != nil || len(got) != 1 {
		t.Fatalf("%+v %v", got, err)
	}
	g := got[0]
	if g.UserID != owner || g.Kind != "werbungskosten" || !g.Deductible.Equal(decimal.RequireFromString("96")) ||
		len(g.Evidence) != 1 || g.Evidence[0] != (tax.EvidenceKey{Kind: "transaction", ID: tx}) || g.Visibility != scope.Household {
		t.Fatalf("%+v", g)
	}
}

func TestTaxDocType(t *testing.T) {
	tests := []struct {
		name string
		in   documents.TaxDocument
		want string
	}{
		{"wage certificate", documents.TaxDocument{Title: "Lohnsteuerbescheinigung 2025", DocType: "payslip"}, "lstb"},
		{"service charges", documents.TaxDocument{Title: "Nebenkostenabrechnung 2025", TaxCategory: "haushaltsnahe_DL_35a"}, "nk_abrechnung"},
		{"donation receipt", documents.TaxDocument{Title: "Zuwendungsbestätigung", TaxCategory: "Sonderausgaben", DocType: "receipt"}, "spende"},
		{"donation word only in Vorsorge", documents.TaxDocument{Title: "Spende", TaxCategory: "Vorsorge", DocType: "receipt"}, "receipt"},
		{"craftsman invoice", documents.TaxDocument{Title: "Rechnung Malerbetrieb", TaxCategory: "Handwerkerleistung_35a", DocType: "invoice"}, "invoice_service"},
		{"other", documents.TaxDocument{Title: "Bescheid", TaxCategory: "Werbungskosten", DocType: "tax_notice"}, "tax_notice"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := taxDocType(tc.in); got != tc.want {
				t.Errorf("taxDocType = %q, want %q", got, tc.want)
			}
		})
	}
}

type fakeWorkdays struct{ st calport.WorkdayStats }

func (f fakeWorkdays) WorkdayStats(context.Context, scope.Scope, int) (calport.WorkdayStats, error) {
	return f.st, nil
}

func TestTaxWorkdays(t *testing.T) {
	s := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	got, err := taxWorkdays{days: fakeWorkdays{st: calport.WorkdayStats{OfficeDays: 100}}}.Workdays(context.Background(), s, 2025)
	if err != nil || len(got) != 0 {
		t.Fatalf("unconfigured calendar = %+v, %v; want nothing", got, err)
	}
	st := calport.WorkdayStats{Configured: true, OfficeDays: 100, HomeOfficeDays: 120, DistanceKm: decimal.NewFromInt(23),
		CommuteKm: decimal.NewFromInt(2300)}
	got, err = taxWorkdays{days: fakeWorkdays{st: st}}.Workdays(context.Background(), s, 2025)
	if err != nil || len(got) != 1 {
		t.Fatalf("got %+v, %v", got, err)
	}
	if w := got[0]; w.UserID != s.UserID || w.OfficeDays != 100 || w.HomeofficeDays != 120 || !w.CommuteKm.Equal(decimal.NewFromInt(23)) ||
		w.Visibility != scope.Private {
		t.Errorf("summary = %+v (CommuteKm is the one-way distance)", w)
	}
}

type fakeWages struct{ in []payport.WageSummary }

func (f fakeWages) AnnualWageSummary(context.Context, scope.Scope, int) ([]payport.WageSummary, error) {
	return f.in, nil
}

func TestTaxWages(t *testing.T) {
	doc, slip := uuid.New(), uuid.New()
	in := payport.WageSummary{PersonID: uuid.New(), Employer: "ACME", Gross: decimal.NewFromInt(60000), TaxClass: 4,
		Kirchensteuer: decimal.NewFromInt(300), KirchensteuerOneOff: decimal.NewFromInt(45), Certificate: true, DocumentIDs: []uuid.UUID{doc}, PayslipIDs: []uuid.UUID{slip},
		Visibility: scope.Household}
	got, err := taxWages{wages: fakeWages{in: []payport.WageSummary{in}}}.AnnualWages(context.Background(), scope.Scope{}, 2025)
	if err != nil || len(got) != 1 {
		t.Fatalf("got %+v, %v", got, err)
	}
	w := got[0]
	if w.UserID != in.PersonID || w.TaxClass != "IV" || !w.KiSt.Equal(decimal.NewFromInt(345)) || !w.Certificate || w.Visibility != scope.Household ||
		len(w.Evidence) != 2 || w.Evidence[0] != (tax.EvidenceKey{Kind: "document", ID: doc}) || w.Evidence[1] != (tax.EvidenceKey{Kind: "payslip", ID: slip}) {
		t.Errorf("wage = %+v (KiSt is lines 6+7 and 13+14)", w)
	}
	for c, want := range map[int]string{0: "", 1: "I", 6: "VI", 7: ""} {
		if got := romanTaxClass(c); got != want {
			t.Errorf("romanTaxClass(%d) = %q, want %q", c, got, want)
		}
	}
}

type fakeEquity struct{ vests []payport.EquityVest }

func (f fakeEquity) EquityVests(context.Context, scope.Scope, time.Time, time.Time) ([]payport.EquityVest, error) {
	return f.vests, nil
}

func TestTaxWagesRSUVests(t *testing.T) {
	person, slip := uuid.New(), uuid.New()
	ws := []payport.WageSummary{{PersonID: person, Employer: "Beispiel Tech GmbH", Gross: decimal.NewFromInt(90000), Visibility: scope.Private},
		{PersonID: person, Employer: "Früher AG", Gross: decimal.NewFromInt(10000), Visibility: scope.Private}}
	month := func(y int, m time.Month) time.Time { return time.Date(y, m, 1, 0, 0, 0, 0, time.UTC) }
	vests := []payport.EquityVest{
		{PersonID: person, PayslipID: slip, Employer: "beispiel tech gmbh", Period: month(2026, 3), Amount: decimal.NewFromInt(20000), Kind: payport.EquityRSU},
		{PersonID: person, Employer: "Beispiel Tech GmbH", Period: month(2025, 9), Amount: decimal.NewFromInt(5000), Kind: payport.EquityRSU},
		{PersonID: person, Employer: "Beispiel Tech GmbH", Period: month(2026, 6), Amount: decimal.NewFromInt(300), Kind: payport.EquityPurchase},
		{PersonID: person, Employer: "Andere GmbH", Period: month(2025, 3), Amount: decimal.NewFromInt(100), Kind: payport.EquityRSU},
	}
	got, err := taxWages{wages: fakeWages{in: ws}, equity: fakeEquity{vests: vests}}.AnnualWages(context.Background(), scope.Scope{}, 2026)
	if err != nil || len(got) != 2 {
		t.Fatalf("got %+v, %v", got, err)
	}
	if v := got[0].RSUVests; len(v) != 1 || v[0].PayslipID != slip || !v[0].Amount.Equal(decimal.NewFromInt(20000)) || got[0].PriorYearVests != 1 {
		t.Errorf("vests = %+v, prior %d (ESPP left out, another employer's prior vest not counted)", v, got[0].PriorYearVests)
	}
	if pv := got[0].PriorVests; len(pv) != 1 || !pv[0].Equal(month(2025, 9)) {
		t.Errorf("prior vest months = %v (the employer's only)", pv)
	}
	if len(got[1].RSUVests) != 0 || got[1].PriorYearVests != 0 {
		t.Errorf("other employment = %+v", got[1])
	}
}

func TestRejectedUploadMapping(t *testing.T) {
	for _, err := range []error{documents.ErrEmpty, documents.ErrUnsupportedType, documents.ErrTooLarge} {
		if !rejectedUpload(err) {
			t.Errorf("%v not treated as rejected", err)
		}
	}
	if rejectedUpload(errors.New("db down")) || rejectedUpload(nil) {
		t.Error("transient error treated as rejected")
	}
}

type fakeWagesByYear map[int][]payport.WageSummary

func (f fakeWagesByYear) AnnualWageSummary(_ context.Context, _ scope.Scope, year int) ([]payport.WageSummary, error) {
	return f[year], nil
}

// R137 needs the employment's first month in the data (this year and the two before).
func TestTaxWagesEmployedSince(t *testing.T) {
	person := uuid.New()
	slips := func(employer string, months ...int) payport.WageSummary {
		return payport.WageSummary{PersonID: person, Employer: employer, Gross: decimal.NewFromInt(50000),
			Basis: []payport.WageBasis{{Kind: payport.BasisPayslips, Months: months}}}
	}
	cert := payport.WageSummary{PersonID: person, Employer: "beispiel tech gmbh ", Gross: decimal.NewFromInt(50000),
		Basis: []payport.WageBasis{{Kind: payport.BasisCertificate, From: 2, To: 12}}}
	wages := fakeWagesByYear{
		2024: {slips("Früher AG", 1, 2, 3)},
		2025: {slips("Früher AG", 1), cert},
		2026: {slips("Beispiel Tech GmbH", 1, 2, 3, 4), slips("Früher AG", 1)},
	}
	vests := []payport.EquityVest{{PersonID: person, Employer: "Beispiel Tech GmbH", Period: time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC),
		Amount: decimal.NewFromInt(20000), Kind: payport.EquityRSU}}
	got, err := taxWages{wages: wages, equity: fakeEquity{vests: vests}}.AnnualWages(context.Background(), scope.Scope{}, 2026)
	if err != nil || len(got) != 2 {
		t.Fatalf("got %+v, %v", got, err)
	}
	if want := time.Date(2025, 2, 1, 0, 0, 0, 0, time.UTC); !got[0].EmployedSince.Equal(want) {
		t.Errorf("employed since %v, want %v (the 2025 certificate's first month)", got[0].EmployedSince, want)
	}
	if !got[1].EmployedSince.IsZero() {
		t.Errorf("an employment without vests gets none: %v", got[1].EmployedSince)
	}
}
