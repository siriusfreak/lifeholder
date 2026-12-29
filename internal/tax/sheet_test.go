package tax

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func sheetSnapshot() Snapshot {
	s := withWages(snapshot(2025), employee(ownerID, "60000", scope.Household))
	s.Persons[1].Employed = false
	s.Persons[0].Church, s.Persons[0].CommuteKm = ChurchEv, dec("14")
	s.Facts.Wages[0].KiSt = dec("700")
	s.Facts.Workdays = []WorkdaySummary{{UserID: ownerID, OfficeDays: 72, HomeofficeDays: 148, Visibility: scope.Household}}
	s.Facts.Capital = []BrokerYear{
		{UserID: ownerID, Broker: "TR", Income: dec("1480"), KapESt: dec("120"), AllowanceUsed: dec("1000"), Visibility: scope.Household},
		{UserID: ownerID, Broker: "IBKR", Foreign: true, Income: dec("200"), FundIncome: dec("300"), Visibility: scope.Household,
			Evidence: []EvidenceKey{{Kind: "broker_event", ID: uuid.New()}}},
	}
	s.Items = []Item{
		{ID: uuid.New(), Category: CatArbeitsmittel, Description: "Monitor", Amount: dec("279"), DeductibleShare: dec("1"),
			Status: ItemConfirmed, PersonUserID: &ownerID, Visibility: scope.Household},
		{ID: uuid.New(), Category: CatArbeitsmittel, Description: "Headset", Amount: dec("99"), DeductibleShare: dec("0.5"),
			Status: ItemSuggested, PersonUserID: &ownerID, Visibility: scope.Household},
		{ID: uuid.New(), Category: CatSpende, Description: "=HYPERLINK(\"x\")", Amount: dec("150"), DeductibleShare: dec("1"),
			Status: ItemConfirmed, Visibility: scope.Household},
		{ID: uuid.New(), Category: CatHandwerker, Description: "Maler", Amount: dec("620"), DeductibleShare: dec("1"),
			LabourAmount: ptr(dec("400")), Status: ItemConfirmed, Visibility: scope.Household},
	}
	return s
}

func line(t *testing.T, sh Sheet, form Form, person *uuid.UUID, field string) SheetLine {
	t.Helper()
	for _, l := range sh.Lines {
		if l.Form == form && l.Field == field && samePerson(l.Person, person) {
			return l
		}
	}
	t.Fatalf("no line %s/%s", form, field)
	return SheetLine{}
}

func TestSheetMapping(t *testing.T) {
	sh := BuildSheet(NewRuleContext(sheetSnapshot()), map[FormKey]int{{Form: FormN, Person: ownerID}: 2, {Form: FormKAP}: 1})
	me := &ownerID
	cases := []struct {
		form   Form
		person *uuid.UUID
		field  string
		kz     string
		value  string
		cites  int
	}{
		{FormMain, nil, "veranlagungsart", "", "Zusammenveranlagung", 1},
		{FormMain, me, "religion", "", "EV", 0},
		{FormN, me, "brutto", "110", "60000.00", 1},
		{FormN, me, "lohnsteuer", "140", "9000.00", 1},
		{FormN, me, "kist", "142", "700.00", 1},
		{FormN, me, "arbeitstage", "110", "72", 1},
		{FormN, me, "entfernung_km", "111", "14", 1},
		{FormN, me, "homeoffice_tage", "335", "148", 2},
		{FormN, me, "arbeitsmittel", "320", "279.00", 1}, // the suggested headset does not count; Kz as on its items
		{FormVorsorge, me, "rv_an", "300", "5580.00", 1},
		{FormKAP, me, "ertraege_inland", "210", "1480.00", 1},
		{FormKAP, me, "ertraege_ausland", "234", "200.00", 1},
		{FormKAP, me, "kapest", "280", "120.00", 1},
		{FormKAPINV, me, "fonds_ertraege", "", "300.00", 1},
		{FormSonder, nil, "kirchensteuer", "", "700.00", 2},
		{FormSonder, nil, "spenden", "", "150.00", 1},
		{FormHaushaltsnah, nil, "handwerker", "", "400.00", 1}, // labour share only
	}
	for _, c := range cases {
		l := line(t, sh, c.form, c.person, c.field)
		// §9.82: every 2025 Kennzahl here is checked against the Vordruck, except Zeile 19 (see sheet_kz.go).
		wantVer := c.kz != "" && c.field != "ertraege_ausland"
		if l.Kz != c.kz || l.Value != c.value || len(l.Sources) != c.cites || l.KzVerified != wantVer {
			t.Errorf("%s/%s: kz %q value %q cites %d", c.form, c.field, l.Kz, l.Value, len(l.Sources))
		}
	}
	// The spouse is not employed and has no data: no Anlage N for them.
	for _, l := range sh.Lines {
		if l.Form == FormN && l.Person != nil && *l.Person == spouseID {
			t.Fatalf("Anlage N for a person without employment: %+v", l)
		}
	}
	progress := map[FormKey]SheetForm{}
	for _, f := range sh.Forms {
		k := FormKey{Form: f.Form}
		if f.Person != nil {
			k.Person = *f.Person
		}
		progress[k] = f
	}
	n := progress[FormKey{FormN, ownerID}]
	if n.Total != 3 || n.Filled != 2 || n.Pending != 3 { // Soli is 0; 1 suggestion + 2 findings
		t.Errorf("N progress %+v", n)
	}
	if kap := progress[FormKey{FormKAP, ownerID}]; kap.Pending != 1 || kap.Total != 1 || kap.Filled != 1 {
		t.Errorf("KAP progress %+v", kap)
	}
	if _, ok := progress[FormKey{Form: FormHaushaltsnah}]; !ok {
		t.Error("Haushaltsnahe form missing although there are items")
	}
}

func TestSheetWithoutData(t *testing.T) {
	sh := BuildSheet(NewRuleContext(snapshot(2026)), nil)
	for _, l := range sh.Lines {
		if l.Form == FormKAP || l.Form == FormKAPINV || l.Form == FormHaushaltsnah {
			t.Errorf("form %s without data", l.Form)
		}
	}
	// Both spouses are employed by default: Anlage N lines exist, with zero values.
	if l := line(t, sh, FormN, &spouseID, "brutto"); l.Value != "0.00" {
		t.Errorf("brutto %q", l.Value)
	}
}

func TestExports(t *testing.T) {
	s := sheetSnapshot()
	sh := BuildSheet(NewRuleContext(s), nil)
	var csvBuf bytes.Buffer
	if err := WriteSheetCSV(&csvBuf, sh, s.Persons); err != nil {
		t.Fatal(err)
	}
	out := csvBuf.String()
	if !strings.HasPrefix(out, "\ufeffAnlage;Person;Kz") {
		t.Errorf("header %q", out[:40])
	}
	if !strings.Contains(out, "Anlage N;Vera;110;ja;Bruttoarbeitslohn (LStB Zeile 3);60000,00;EUR;payslip:") {
		t.Errorf("brutto row missing:\n%s", out)
	}
	// Labels from counterparties cannot become spreadsheet formulas.
	if strings.Contains(out, ";=HYPERLINK") || strings.Contains(out, "|=HYPERLINK") {
		t.Errorf("formula not neutralised:\n%s", out)
	}

	s.Persons[0].DisplayName = "<script>alert(1)</script>"
	var html bytes.Buffer
	if err := WriteSheetHTML(&html, sh, s.Persons); err != nil {
		t.Fatal(err)
	}
	page := html.String()
	if strings.Contains(page, "<script>") || !strings.Contains(page, "&lt;script&gt;") {
		t.Error("person name not escaped")
	}
	for _, want := range []string{"Zusammenveranlagung", "Anlage KAP-INV", "§6 Nr. 2 StBerG", "234<span class=\"u\">*</span>"} {
		if !strings.Contains(page, want) {
			t.Errorf("page lacks %q", want)
		}
	}
}

type fakeWages struct {
	out []WageSummary
	err error
}

func (f fakeWages) AnnualWages(context.Context, scope.Scope, int) ([]WageSummary, error) {
	return f.out, f.err
}

type fakeDocs struct{ out []TaxDocument }

func (f fakeDocs) TaxDocuments(context.Context, scope.Scope, int) ([]TaxDocument, error) {
	return f.out, nil
}

func TestGatherTolerantOfMissingSources(t *testing.T) {
	sc := scope.Scope{UserID: ownerID, HouseholdID: uuid.New()}
	cases := []struct {
		name  string
		src   Sources
		state map[SourceName]SourceState
	}{
		{"nothing connected", Sources{}, map[SourceName]SourceState{SrcWages: SourceNotConnected, SrcWorkdays: SourceNotConnected,
			SrcCapital: SourceNotConnected, SrcDocuments: SourceNotConnected,
			SrcSubscriptions: SourceNotConnected}},
		{"failing and empty", Sources{Wages: fakeWages{err: errors.New("payroll down")}, Documents: fakeDocs{}},
			map[SourceName]SourceState{SrcWages: SourceFailed, SrcDocuments: SourceEmpty}},
		{"data", Sources{Wages: fakeWages{out: []WageSummary{employee(ownerID, "1", scope.Household)}}},
			map[SourceName]SourceState{SrcWages: SourceOK}},
	}
	for _, c := range cases {
		f := c.src.Gather(context.Background(), sc, 2025, discard)
		if len(f.Status) != 5 {
			t.Fatalf("%s: %d statuses", c.name, len(f.Status))
		}
		for _, st := range f.Status {
			if want, ok := c.state[st.Name]; ok && st.State != want {
				t.Errorf("%s: %s = %s, want %s", c.name, st.Name, st.State, want)
			}
		}
		// The whole pipeline works on whatever came back.
		snap := snapshot(2025)
		snap.Facts = f
		ctx := NewRuleContext(snap)
		_ = Evaluate(ctx)
		_ = BuildSheet(ctx, nil)
	}
}
