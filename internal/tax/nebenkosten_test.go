package tax

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// A Berlin Betriebskostenabrechnung 2025 with the §35a Bescheinigung in the BMF Anlage 2 layout
// (Gesamtbetrag, nicht zu berücksichtigen, Arbeitskosten, Anteil des Mieters).
const nkCertified = `Hausverwaltung Muster GmbH, Musterstraße 1, 10115 Berlin
Betriebskostenabrechnung 2025
Abrechnungszeitraum: 01.01.2025 - 31.12.2025
Wohnfläche: 72,50 m²   Anteil 72,50/1.200,00
Kostenart              Gesamtkosten   Verteilerschlüssel   Ihr Anteil
Grundsteuer            4.800,00 €     Wohnfläche           290,00 €
Wasserversorgung       3.100,00 €     Personen             181,20 €
Müllabfuhr             2.200,00 €     Wohnfläche           132,90 €
Straßenreinigung         640,00 €     Wohnfläche            38,66 €
Hausmeister            6.000,00 €     Wohnfläche           362,50 €
Treppenhausreinigung   2.400,00 €     Wohnfläche           145,00 €
Gartenpflege           1.200,00 €     Wohnfläche            72,50 €
Winterdienst             800,00 €     Wohnfläche            48,33 €
Schornsteinfeger         300,00 €     Wohnfläche            18,13 €
Allgemeinstrom           900,00 €     Wohnfläche            54,38 €
Gebäudeversicherung    2.100,00 €     Wohnfläche           126,88 €
Summe Betriebskosten                                     1.470,48 €
Ihre Vorauszahlungen                                     1.320,00 €
Nachzahlung                                                150,48 €

Bescheinigung nach § 35a EStG (Anlage 2 zum BMF-Schreiben vom 09.11.2016)
Haushaltsnahe Dienstleistungen (§ 35a Abs. 2 EStG)   Gesamtbetrag   nicht zu berücksichtigen   Arbeitskosten   Anteil Mieter
Hausmeister            6.000,00   600,00   5.400,00   326,25
Treppenhausreinigung   2.400,00     0,00   2.400,00   145,00
Gartenpflege           1.200,00   240,00     960,00    58,00
Winterdienst             800,00     0,00     800,00    48,33
Handwerkerleistungen (§ 35a Abs. 3 EStG)
Schornsteinfeger         300,00    90,00     210,00    12,69
Die Beträge wurden unbar gezahlt.`

func nkCostTable() string {
	head, _, _ := strings.Cut(nkCertified, "Bescheinigung nach")
	return head
}

func nkd(s string) *time.Time {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return &t
}

func sumLabour(ls []NKLine, c NKClass) decimal.Decimal {
	s := decimal.Zero
	for _, l := range ls {
		if l.Class == c && l.Labour != nil {
			s = s.Add(*l.Labour)
		}
	}
	return s
}

func sumUnknown(ls []NKLine, c NKClass) decimal.Decimal {
	s := decimal.Zero
	for _, l := range ls {
		if l.Class == c && l.Labour == nil {
			s = s.Add(l.Amount)
		}
	}
	return s
}

func TestNKAmounts(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"hausmeister 6.000,00 € 362,50 €", []string{"6000", "362.5"}},
		{"mwst 19,00 % 12,34", []string{"12.34"}},
		{"wohnflaeche 72,50 m² 1.200,00", []string{"1200"}},
		{"anteil 12,345 und 7,00", []string{"7"}},
		{"guthaben -45,00 eur", []string{"-45"}},
		{"vom 01.01.2025 bis 31.12.2025", nil},
		{"1234,56", []string{"1234.56"}},
	}
	for _, c := range cases {
		got := nkAmounts(c.in)
		if len(got) != len(c.want) {
			t.Errorf("%q: got %v, want %v", c.in, got, c.want)
			continue
		}
		for i := range got {
			if !got[i].Equal(dec(c.want[i])) {
				t.Errorf("%q[%d]: got %s, want %s", c.in, i, got[i], c.want[i])
			}
		}
	}
}

// BMF 09.11.2016 Anlage 1: which Betriebskosten are haushaltsnah, Handwerker or neither.
func TestNKClassify(t *testing.T) {
	cases := []struct {
		line  string
		kind  string
		class NKClass
	}{
		{"Hausmeister", "hausmeister", NKHaushaltsnah},
		{"Hauswart / Objektbetreuung", "hausmeister", NKHaushaltsnah},
		{"Treppenhausreinigung", "reinigung", NKHaushaltsnah},
		{"Gebäudereinigung", "reinigung", NKHaushaltsnah},
		{"Mülltonnenreinigung", "reinigung", NKHaushaltsnah},
		{"Gartenpflege", "gartenpflege", NKHaushaltsnah},
		{"Winterdienst / Schneeräumung", "winterdienst", NKHaushaltsnah},
		{"Schornsteinfeger / Immissionsmessung", "schornsteinfeger", NKHandwerker},
		{"Wartung Heizungsanlage", "wartung", NKHandwerker},
		{"Aufzug Wartung", "wartung", NKHandwerker},
		{"Rauchwarnmelder Wartung", "rauchwarnmelder", NKHandwerker},
		{"Legionellenprüfung", "wartung", NKHandwerker},
		{"Dichtheitsprüfung", "wartung", NKHandwerker},
		{"Rohrreinigung", "reparatur", NKHandwerker},
		{"Straßenreinigung", "", ""},
		{"Müllabfuhr", "", ""},
		{"Wasserversorgung", "", ""},
		{"Allgemeinstrom", "", ""},
		{"Aufzugsstrom", "", ""},
		{"Ablesung und Abrechnung (Messdienst)", "", ""},
		{"Rauchwarnmelder Miete", "", ""},
		{"Gebäudeversicherung", "", ""},
		{"Grundsteuer", "", ""},
		{"Kabelfernsehen", "", ""},
	}
	for _, c := range cases {
		k, ok := nkClassify(strings.Join(strings.Fields(fold(c.line)), " "))
		if c.kind == "" {
			if ok {
				t.Errorf("%q: classified as %s, want not eligible", c.line, k.kind)
			}
			continue
		}
		if !ok || k.kind != c.kind || k.class != c.class {
			t.Errorf("%q: got %s/%s ok=%v, want %s/%s", c.line, k.kind, k.class, ok, c.kind, c.class)
		}
	}
}

// Worked example: the certified statement. The tenant's labour shares are the last column:
// haushaltsnah 326,25 + 145,00 + 58,00 + 48,33 = 577,58 €, Handwerker 12,69 €; 20 % = 115,52 € +
// 2,54 € = 118,05 € credit (§35a Abs. 2 and 3: under the 4 000 € / 1 200 € caps).
func TestParseStatementCertified(t *testing.T) {
	p := ParseStatement(nkCertified, nil)
	if !p.HasCertificate {
		t.Fatal("certificate not found")
	}
	if p.PeriodFrom == nil || p.PeriodFrom.Format(time.DateOnly) != "2025-01-01" || p.PeriodTo.Format(time.DateOnly) != "2025-12-31" {
		t.Fatalf("period: %v–%v", p.PeriodFrom, p.PeriodTo)
	}
	if p.Balance == nil || !p.Balance.Equal(dec("150.48")) {
		t.Errorf("balance: %v", p.Balance)
	}
	if p.Advances == nil || !p.Advances.Equal(dec("1320")) {
		t.Errorf("advances: %v", p.Advances)
	}
	if len(p.Lines) != 5 {
		t.Fatalf("lines: %+v", p.Lines)
	}
	if got := sumLabour(p.Lines, NKHaushaltsnah); !got.Equal(dec("577.58")) {
		t.Errorf("haushaltsnah labour = %s, want 577.58", got)
	}
	if got := sumLabour(p.Lines, NKHandwerker); !got.Equal(dec("12.69")) {
		t.Errorf("handwerker labour = %s, want 12.69", got)
	}
	for _, l := range p.Lines {
		if l.Source != NKFromCertificate || l.Labour == nil {
			t.Errorf("line %+v: want a certificate line with labour", l)
		}
	}
	credit := sumLabour(p.Lines, NKHaushaltsnah).Add(sumLabour(p.Lines, NKHandwerker)).Mul(dec("0.20")).Round(2)
	if !credit.Equal(dec("118.05")) {
		t.Errorf("credit = %s, want 118.05", credit)
	}
}

// Without the Bescheinigung: the eligible cost lines (tenant's share) with the labour unknown;
// estimating it is not allowed (BMF 09.11.2016 Rn. 40).
func TestParseStatementWithoutCertificate(t *testing.T) {
	p := ParseStatement(nkCostTable(), nil)
	if p.HasCertificate {
		t.Fatal("no certificate expected")
	}
	if got := sumUnknown(p.Lines, NKHaushaltsnah); !got.Equal(dec("628.33")) { // 362,50 + 145,00 + 72,50 + 48,33
		t.Errorf("haushaltsnah cost = %s, want 628.33", got)
	}
	if got := sumUnknown(p.Lines, NKHandwerker); !got.Equal(dec("18.13")) {
		t.Errorf("handwerker cost = %s, want 18.13", got)
	}
	st := NKStatement{NKParsed: p}
	if !st.NeedsCertificate() {
		t.Error("NeedsCertificate = false")
	}
}

func TestParseStatementVariants(t *testing.T) {
	t.Run("sums only and Guthaben", func(t *testing.T) {
		text := "Nebenkostenabrechnung für den Zeitraum 01.07.2024 bis 30.06.2025\nGuthaben 45,10 €\n" +
			"Aufwendungen nach § 35a EStG\nSumme haushaltsnahe Dienstleistungen (§ 35a Abs. 2 EStG): 210,40 €\n" +
			"Summe Handwerkerleistungen (§ 35a Abs. 3 EStG): 33,00 €"
		p := ParseStatement(text, nil)
		if !p.HasCertificate || len(p.Lines) != 2 {
			t.Fatalf("lines: %+v", p.Lines)
		}
		if !sumLabour(p.Lines, NKHaushaltsnah).Equal(dec("210.4")) || !sumLabour(p.Lines, NKHandwerker).Equal(dec("33")) {
			t.Errorf("sums: %+v", p.Lines)
		}
		if p.Balance == nil || !p.Balance.Equal(dec("-45.1")) {
			t.Errorf("balance: %v", p.Balance)
		}
		if p.PeriodFrom.Format(time.DateOnly) != "2024-07-01" || p.PeriodTo.Format(time.DateOnly) != "2025-06-30" {
			t.Errorf("period: %v–%v", p.PeriodFrom, p.PeriodTo)
		}
	})
	t.Run("labour stated in the cost table", func(t *testing.T) {
		p := ParseStatement("Abrechnungsjahr 2025\nHausmeister 600,00 € davon Lohnanteil 480,00 €", nil)
		if len(p.Lines) != 1 || p.Lines[0].Labour == nil || !p.Lines[0].Labour.Equal(dec("480")) || !p.Lines[0].Amount.Equal(dec("600")) {
			t.Fatalf("lines: %+v", p.Lines)
		}
		if p.PeriodFrom.Format(time.DateOnly) != "2025-01-01" {
			t.Errorf("period from the year: %v", p.PeriodFrom)
		}
	})
	t.Run("e-invoice labour flags", func(t *testing.T) {
		yes, no := true, false
		items := []NKItem{
			{Desc: "Wartung Gastherme Arbeitszeit", Amount: ptr(dec("100")), Labour: &yes, Net: true, VATRate: ptr(dec("19"))},
			{Desc: "Dichtung", Amount: ptr(dec("20")), Labour: &no, Net: true, VATRate: ptr(dec("19"))},
		}
		p := ParseStatement("", items)
		if len(p.Lines) != 1 || p.Lines[0].Source != NKFromEInvoice || !p.Lines[0].Labour.Equal(dec("119")) {
			t.Fatalf("lines: %+v", p.Lines)
		}
	})
	t.Run("extraction items without text", func(t *testing.T) {
		items := []NKItem{{Desc: "Hausmeister", Amount: ptr(dec("362.50"))}, {Desc: "Grundsteuer", Amount: ptr(dec("290"))}}
		p := ParseStatement("", items)
		if len(p.Lines) != 1 || p.Lines[0].Labour != nil || p.Lines[0].Kind != "hausmeister" {
			t.Fatalf("lines: %+v", p.Lines)
		}
	})
}

// BMF 09.11.2016 Rn. 47/48: «abrechnung» puts everything in the statement's year; «vorauszahlung»
// spreads recurring services over the period's years by month (cents, the remainder to the last
// year) and keeps one-off work in the statement's year.
func TestNKAllocation(t *testing.T) {
	lab := func(s string) *decimal.Decimal { return ptr(dec(s)) }
	st := NKStatement{IssuedOn: nkd("2026-03-15"), NKParsed: NKParsed{PeriodFrom: nkd("2024-08-01"), PeriodTo: nkd("2025-07-31"),
		Lines: []NKLine{
			{Kind: "hausmeister", Class: NKHaushaltsnah, Amount: dec("100"), Labour: lab("100"), Recurring: true},
			{Kind: "reparatur", Class: NKHandwerker, Amount: dec("50"), Labour: lab("50")},
			{Kind: "gartenpflege", Class: NKHaushaltsnah, Amount: dec("30"), Recurring: true},
		}}, Allocation: NKAllocAbrechnung}
	if ys := st.Years(); len(ys) != 1 || ys[0] != 2026 {
		t.Fatalf("abrechnung years = %v", ys)
	}
	sh := st.Share(2026)
	if !sh.Labour[NKHaushaltsnah].Equal(dec("100")) || !sh.Labour[NKHandwerker].Equal(dec("50")) || !sh.Unknown[NKHaushaltsnah].Equal(dec("30")) {
		t.Errorf("abrechnung 2026: %+v", sh)
	}

	st.Allocation = NKAllocVorauszahlung
	if ys := st.Years(); len(ys) != 3 || ys[0] != 2024 || ys[2] != 2026 {
		t.Fatalf("vorauszahlung years = %v", ys)
	}
	// Aug–Dec 2024 = 5 of 12 months: 100 × 5/12 = 41,67; 2025 the rest 58,33.
	cases := []struct {
		year             int
		hh, hw, unknownH string
	}{
		{2024, "41.67", "0", "12.5"},
		{2025, "58.33", "0", "17.5"},
		{2026, "0", "50", "0"},
	}
	total := decimal.Zero
	for _, c := range cases {
		sh := st.Share(c.year)
		if !sh.Labour[NKHaushaltsnah].Equal(dec(c.hh)) || !sh.Labour[NKHandwerker].Equal(dec(c.hw)) || !sh.Unknown[NKHaushaltsnah].Equal(dec(c.unknownH)) {
			t.Errorf("%d: %+v", c.year, sh)
		}
		total = total.Add(sh.Labour[NKHaushaltsnah])
	}
	if !total.Equal(dec("100")) {
		t.Errorf("split does not add up: %s", total)
	}
	// Unknown period: everything in the statement's year.
	st.PeriodFrom, st.PeriodTo = nil, nil
	if ys := st.Years(); len(ys) != 1 || ys[0] != 2026 {
		t.Errorf("no period: %v", ys)
	}
}

// §556 Abs. 3 BGB worked examples.
func TestNK556Deadlines(t *testing.T) {
	p, _ := NebenkostenParamsFor(2026)
	cases := []struct {
		name                  string
		st                    NKStatement
		abrechnungDue, objDue string
		lateness              NKLateness
	}{
		{"calendar year, on time", NKStatement{IssuedOn: nkd("2026-03-15"), ReceivedOn: nkd("2026-03-18"),
			NKParsed: NKParsed{PeriodTo: nkd("2025-12-31")}}, "2026-12-31", "2027-03-15", NKOnTime},
		{"issued after the deadline", NKStatement{IssuedOn: nkd("2026-01-10"),
			NKParsed: NKParsed{PeriodTo: nkd("2024-12-31")}}, "2025-12-31", "2027-01-10", NKLate},
		{"reached lifeholder late, issued in time", NKStatement{IssuedOn: nkd("2025-12-20"), ReceivedOn: nkd("2026-01-05"),
			NKParsed: NKParsed{PeriodTo: nkd("2024-12-31")}}, "2025-12-31", "2026-12-20", NKMaybeLate},
		{"Zugang entered: in time", NKStatement{IssuedOn: nkd("2025-12-20"), ReceivedOn: nkd("2026-01-05"),
			ReceivedManual: nkd("2025-12-29"), NKParsed: NKParsed{PeriodTo: nkd("2024-12-31")}}, "2025-12-31", "2026-12-29", NKOnTime},
		{"mid-month period end: the end of the twelfth month", NKStatement{IssuedOn: nkd("2025-06-20"),
			NKParsed: NKParsed{PeriodTo: nkd("2024-06-15")}}, "2025-06-30", "2026-06-20", NKOnTime},
		{"Zugang 29.02.: 28.02. next year (§188 Abs. 3 BGB)", NKStatement{ReceivedManual: nkd("2024-02-29"),
			NKParsed: NKParsed{PeriodTo: nkd("2023-12-31")}}, "2024-12-31", "2025-02-28", NKOnTime},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.st.AbrechnungDue(p); got == nil || got.Format(time.DateOnly) != c.abrechnungDue {
				t.Errorf("AbrechnungDue = %v, want %s", got, c.abrechnungDue)
			}
			if got := c.st.ObjectionDue(p); got == nil || got.Format(time.DateOnly) != c.objDue {
				t.Errorf("ObjectionDue = %v, want %s", got, c.objDue)
			}
			if got := c.st.Lateness(p); got != c.lateness {
				t.Errorf("Lateness = %q, want %q", got, c.lateness)
			}
		})
	}
	if _, ok := NebenkostenParamsFor(2031); ok {
		t.Error("2031 is not in the table")
	}
}

// nkSnapshot is the 2026 household with wages and one statement of the owner.
func nkSnapshot(st NKStatement) Snapshot {
	s := withWages(snapshot(2026), employee(ownerID, "60000", scope.Household), employee(spouseID, "45000", scope.Household))
	s.Viewer = ownerID
	s.Facts.Nebenkosten = []NKStatement{st}
	return s
}

func certifiedStatement(vis scope.Visibility) NKStatement {
	return NKStatement{ID: uuid.New(), OwnerID: ownerID, Visibility: vis, DocumentID: uuid.New(), Title: "Betriebskostenabrechnung 2025",
		IssuedOn: nkd("2026-03-15"), ReceivedOn: nkd("2026-03-18"), NKParsed: ParseStatement(nkCertified, nil),
		Allocation: NKAllocAbrechnung}
}

func TestR080Credit(t *testing.T) {
	st := certifiedStatement(scope.Household)
	ds := run(ruleNKCredit, nkSnapshot(st))
	if len(ds) != 1 {
		t.Fatalf("drafts: %+v", ds)
	}
	d := ds[0]
	// 20 % of 590,27 € labour = 118,05 € less ESt (no Soli / KiSt at these incomes).
	if d.Effect == nil || !d.Effect.Equal(dec("118")) || d.Params["credit_eur"] != "118.00" || d.Private {
		t.Errorf("draft: effect %v params %v private %v", d.Effect, d.Params, d.Private)
	}
	if len(d.Suggest) != 2 {
		t.Fatalf("suggest: %+v", d.Suggest)
	}
	for _, it := range d.Suggest {
		if it.Labour == nil || !it.Labour.Equal(it.Amount) || !it.Sync || it.Private || it.Evidence[0].ID != st.DocumentID {
			t.Errorf("item: %+v", it)
		}
	}
	if d.Suggest[0].Category != CatHaushaltsnah || !d.Suggest[0].Amount.Equal(dec("577.58")) ||
		d.Suggest[1].Category != CatHandwerker || !d.Suggest[1].Amount.Equal(dec("12.69")) {
		t.Errorf("items: %+v", d.Suggest)
	}

	// The 2025 return: nothing under «abrechnung»; under «vorauszahlung» the recurring services.
	s25 := nkSnapshot(st)
	p25, _ := ParamsFor(2025)
	s25.Params, s25.Year.Year = p25, 2025
	if ds := run(ruleNKCredit, s25); len(ds) != 0 {
		t.Errorf("2025 under abrechnung: %+v", ds)
	}
	st.Allocation = NKAllocVorauszahlung
	s25.Facts.Nebenkosten = []NKStatement{st}
	ds = run(ruleNKCredit, s25)
	if len(ds) != 1 || ds[0].Variant != "vorauszahlung" || ds[0].Params["haushaltsnah_eur"] != "577.58" {
		t.Errorf("2025 under vorauszahlung: %+v", ds)
	}

	// A private statement: private finding and items; the spouse's evaluation drafts nothing.
	priv := certifiedStatement(scope.Private)
	ds = run(ruleNKCredit, nkSnapshot(priv))
	if len(ds) != 1 || !ds[0].Private || !ds[0].Suggest[0].Private {
		t.Errorf("private: %+v", ds)
	}
	sp := nkSnapshot(certifiedStatement(scope.Household))
	sp.Viewer = spouseID
	if ds := run(ruleNKCredit, sp); len(ds) != 0 {
		t.Errorf("spouse drafts from the owner's statement: %+v", ds)
	}

	// Both items confirmed: no finding any more.
	s := nkSnapshot(st)
	st.Allocation = NKAllocAbrechnung
	s.Facts.Nebenkosten = []NKStatement{st}
	for _, c := range []NKClass{NKHaushaltsnah, NKHandwerker} {
		s.Items = append(s.Items, Item{ID: uuid.New(), Category: nkCategory(c), Status: ItemConfirmed, Origin: "rule:R080",
			OriginKey: nkItemKey(st.DocumentID, c), Amount: dec("1"), LabourAmount: ptr(dec("1")), Visibility: scope.Household})
	}
	if ds := run(ruleNKCredit, s); len(ds) != 0 {
		t.Errorf("confirmed: %+v", ds)
	}
}

func TestR081Certificate(t *testing.T) {
	st := NKStatement{ID: uuid.New(), OwnerID: ownerID, Visibility: scope.Private, DocumentID: uuid.New(),
		IssuedOn: nkd("2026-03-15"), NKParsed: ParseStatement(nkCostTable(), nil), Allocation: NKAllocAbrechnung}
	ds := run(ruleNKCertificate, nkSnapshot(st))
	if len(ds) != 1 || ds[0].Variant != "no_certificate" || !ds[0].Private {
		t.Fatalf("drafts: %+v", ds)
	}
	// Upper bound: 20 % of 646,46 € = 129,29 €.
	if ds[0].Effect == nil || !ds[0].Effect.Equal(dec("129")) || ds[0].Params["amount_eur"] != "646.46" {
		t.Errorf("effect %v params %v", ds[0].Effect, ds[0].Params)
	}
	if !strings.Contains(ds[0].Params["lines"], "Hausmeister") {
		t.Errorf("lines: %q", ds[0].Params["lines"])
	}
	// The letter names the lines and asks for the Anlage 2 split, in German.
	l := nkLetter(st, LocaleEN)
	for _, want := range []string{"§ 35a EStG", "Anlage 2", "VI R 24/20", "Hausmeister (362,50 €)", "unbar"} {
		if !strings.Contains(l.Body, want) {
			t.Errorf("letter misses %q:\n%s", want, l.Body)
		}
	}
	if !strings.Contains(l.Explanation, "Bescheinigung") || strings.Contains(nkLetter(st, LocaleRU).Explanation, "A letter") {
		t.Errorf("explanation: %q", l.Explanation)
	}
}

func TestR082R083Deadlines(t *testing.T) {
	late := NKStatement{ID: uuid.New(), OwnerID: ownerID, Visibility: scope.Household, DocumentID: uuid.New(),
		IssuedOn: nkd("2026-01-10"), NKParsed: NKParsed{PeriodFrom: nkd("2024-01-01"), PeriodTo: nkd("2024-12-31"),
			Balance: ptr(dec("150.48"))}}
	ds := run(ruleNKLate, nkSnapshot(late))
	// The Nachzahlung is rent, not tax: no Effect (it would count into the tax potential).
	if len(ds) != 1 || ds[0].Variant != "late" || ds[0].Severity != SevAction || ds[0].Effect != nil ||
		ds[0].Params["date"] != "2025-12-31" || ds[0].Params["amount_eur"] != "150.48" {
		t.Fatalf("R082: %+v", ds)
	}
	// R083 for the same statement: the window is open until 10.01.2027, plain variant (the
	// Nachzahlung is not owed anyway).
	ds = run(ruleNKObjection, nkSnapshot(late))
	if len(ds) != 1 || ds[0].Variant != "" || ds[0].Deadline.Format(time.DateOnly) != "2027-01-10" {
		t.Fatalf("R083: %+v", ds)
	}
	onTime := late
	onTime.IssuedOn, onTime.PeriodFrom, onTime.PeriodTo = nkd("2026-03-15"), nkd("2025-01-01"), nkd("2025-12-31")
	if ds := run(ruleNKLate, nkSnapshot(onTime)); len(ds) != 0 {
		t.Errorf("on time: %+v", ds)
	}
	ds = run(ruleNKObjection, nkSnapshot(onTime))
	if len(ds) != 1 || ds[0].Variant != "nachzahlung" || ds[0].Severity != SevHint || ds[0].Params["deadline"] != "2027-03-15" {
		t.Errorf("R083 nachzahlung: %+v", ds)
	}
	// Window closed (statement of 2025 received 01.10.2025, today 20.11.2026) and other year.
	old := onTime
	old.IssuedOn = nkd("2025-10-01")
	if ds := run(ruleNKObjection, nkSnapshot(old)); len(ds) != 0 {
		t.Errorf("closed / other year: %+v", ds)
	}
	// Only a possibly late one (issued close to the deadline, uploaded after it): a warning.
	maybe := late
	maybe.IssuedOn, maybe.ReceivedOn = nkd("2025-12-22"), nkd("2026-01-05")
	maybe.IssuedOn = nkd("2025-12-22")
	s := nkSnapshot(maybe)
	p25, _ := ParamsFor(2025)
	s.Params, s.Year.Year = p25, 2025
	if ds := run(ruleNKLate, s); len(ds) != 1 || ds[0].Variant != "late_check" || ds[0].Severity != SevWarn || ds[0].Effect != nil {
		t.Errorf("late_check: %+v", ds)
	}
	// A Guthaben is never «late».
	credit := late
	credit.Balance = ptr(dec("-20"))
	if ds := run(ruleNKLate, nkSnapshot(credit)); len(ds) != 0 {
		t.Errorf("guthaben: %+v", ds)
	}
}

// T13: §35a Abs. 5 Satz 3 EStG, BMF 09.11.2016 Rn. 50 — cash never counts.
func TestR084Cash(t *testing.T) {
	invoice, cashInvoice, transferInvoice := uuid.New(), uuid.New(), uuid.New()
	s := nkSnapshot(NKStatement{})
	s.Facts.Nebenkosten = nil
	item := Item{ID: uuid.New(), Category: CatHandwerker, Description: "Malerarbeiten Flur", Amount: dec("800"),
		LabourAmount: ptr(dec("600")), Status: ItemConfirmed, Origin: "manual", Visibility: scope.Household,
		Evidence: []EvidenceLink{{Kind: memberDocument, ToID: invoice}}}
	s.Items = []Item{item}
	s.Facts.Documents = []TaxDocument{
		{ID: invoice, UserID: ownerID, DocType: "invoice_service", Title: "Rechnung Maler Schulz", Visibility: scope.Household},
		{ID: cashInvoice, UserID: ownerID, DocType: "invoice_service", Title: "Rechnung Fensterputz", Visibility: scope.Private},
		{ID: transferInvoice, UserID: ownerID, DocType: "invoice_service", Title: "Rechnung Elektro", Visibility: scope.Private},
	}
	s.Facts.PaymentHints = map[uuid.UUID]string{invoice: "cash", cashInvoice: "cash", transferInvoice: "transfer"}
	ds := run(ruleCash35a, s)
	if len(ds) != 2 {
		t.Fatalf("drafts: %+v", ds)
	}
	// 20 % of 600 € labour = 120 € the confirmed item would have saved.
	if ds[0].Variant != "item" || ds[0].Effect == nil || !ds[0].Effect.Equal(dec("120")) || ds[0].Private {
		t.Errorf("item: %+v", ds[0])
	}
	if ds[1].Variant != "document" || ds[1].Key != cashInvoice.String() || !ds[1].Private {
		t.Errorf("document: %+v", ds[1])
	}
	// The spouse's own run does not report the owner's unlinked invoice.
	s.Viewer = spouseID
	s.Items = nil
	if ds := run(ruleCash35a, s); len(ds) != 0 {
		t.Errorf("spouse: %+v", ds)
	}
}

// R042 is superseded by a parsed statement; R040 does not ask for a bank payment of a statement item.
func TestNKSupersedesR042AndR040(t *testing.T) {
	st := certifiedStatement(scope.Household)
	s := nkSnapshot(st)
	s.Facts.Documents = []TaxDocument{{ID: st.DocumentID, DocType: "nk_abrechnung", Title: "BK 2025", Visibility: scope.Household},
		{ID: uuid.New(), DocType: "nk_abrechnung", Title: "BK 2024 (nicht gelesen)", Visibility: scope.Household}}
	ds := run(ruleNebenkosten, s)
	if len(ds) != 1 || ds[0].Params["title"] != "BK 2024 (nicht gelesen)" {
		t.Errorf("R042: %+v", ds)
	}
	s.Items = []Item{{ID: uuid.New(), Category: CatHaushaltsnah, Status: ItemSuggested, Origin: "rule:R080",
		Amount: dec("577.58"), LabourAmount: ptr(dec("577.58")), Evidence: []EvidenceLink{{Kind: memberDocument, ToID: st.DocumentID}}}}
	for _, d := range run(rule35aPayment, s) {
		if d.Key == s.Items[0].ID.String() {
			t.Errorf("R040 on a statement item: %+v", d)
		}
	}
}

func TestNKTasks(t *testing.T) {
	st := NKStatement{ID: uuid.New(), OwnerID: ownerID, Visibility: scope.Private, DocumentID: uuid.New(),
		IssuedOn: nkd("2026-01-10"), NKParsed: NKParsed{PeriodFrom: nkd("2024-01-01"), PeriodTo: nkd("2024-12-31"),
			Balance: ptr(dec("150.48")), Lines: []NKLine{{Kind: "hausmeister", Class: NKHaushaltsnah, Amount: dec("10")}}}}
	ts := nkTasks(st, LocaleRU, today)
	keys := map[string]bool{}
	for _, tk := range ts {
		if !strings.HasPrefix(tk.DedupeKey, tasksport.FollowDocumentPrefix) {
			t.Errorf("to-do %q does not follow its document", tk.DedupeKey)
		}
		keys[strings.SplitN(strings.TrimPrefix(tk.DedupeKey, tasksport.FollowDocumentPrefix), ":", 2)[0]] = true
		if tk.Visibility != scope.Private || tk.SourceID != st.DocumentID || tk.Title == "" || strings.Contains(tk.Title+tk.Notes, "{") {
			t.Errorf("task: %+v", tk)
		}
	}
	for _, k := range []string{"tax.nk.objection", "tax.nk.late", "tax.nk.certificate"} {
		if !keys[k] {
			t.Errorf("missing %s in %+v", k, ts)
		}
	}
	for _, tk := range ts {
		if strings.Contains(tk.DedupeKey, "tax.nk.objection") && (tk.Due == nil || tk.Due.Format(time.DateOnly) != "2026-12-11") {
			t.Errorf("objection to-do due %v, want 30 days before 10.01.2027", tk.Due)
		}
	}
	// An archive statement (Zugang more than two years ago) makes no to-dos.
	st.IssuedOn = nkd("2023-01-10")
	if ts := nkTasks(st, LocaleEN, today); len(ts) != 0 {
		t.Errorf("archive: %+v", ts)
	}
}

// Review fixes (§9.34): the cost table is never a Bescheinigung, even with a §35a column or a
// «(haushaltsnahe Dienstleistung)» row; a known service keeps its own class (BMF Anlage 1).
func TestParseStatementCostTableIsNoCertificate(t *testing.T) {
	t.Run("§35a column in the cost table", func(t *testing.T) {
		text := "Betriebskostenabrechnung 2025\nAbrechnungszeitraum: 01.01.2025 - 31.12.2025\n" +
			"Kostenart | Gesamtkosten | Ihr Anteil | davon haushaltsnahe Dienstleistungen §35a\n" +
			"Hausmeister 6.000,00 362,50 326,25\nGartenpflege 1.200,00 72,50\nWartung Heizung 600,00 36,00\n" +
			"Schornsteinfeger 300,00 12,69\nNachzahlung 150,48"
		p := ParseStatement(text, nil)
		if p.HasCertificate {
			t.Fatalf("cost table taken as a Bescheinigung: %+v", p.Lines)
		}
		for _, l := range p.Lines {
			if l.Labour != nil || l.Source != NKFromStatement {
				t.Errorf("line with labour from the cost table: %+v", l)
			}
		}
		if got := sumUnknown(p.Lines, NKHandwerker); !got.Equal(dec("48.69")) { // Wartung 36,00 + Schornsteinfeger 12,69
			t.Errorf("handwerker = %s (%+v)", got, p.Lines)
		}
	})
	t.Run("a cost row naming its class", func(t *testing.T) {
		text := "Abrechnungsjahr 2025\nHausmeister (haushaltsnahe Dienstleistung) 6.000,00 362,50\nGartenpflege 1.200,00 72,50"
		p := ParseStatement(text, nil)
		if p.HasCertificate || len(p.Lines) != 2 || sumLabour(p.Lines, NKHaushaltsnah).IsPositive() {
			t.Fatalf("lines: %+v", p.Lines)
		}
	})
	t.Run("Schornsteinfeger under the haushaltsnah heading", func(t *testing.T) {
		text := "Bescheinigung nach § 35a EStG\nHaushaltsnahe Dienstleistungen (§ 35a Abs. 2 EStG)\n" +
			"Hausmeister 6.000,00 600,00 5.400,00 326,25\nSchornsteinfeger 300,00 90,00 210,00 12,69"
		p := ParseStatement(text, nil)
		if !sumLabour(p.Lines, NKHandwerker).Equal(dec("12.69")) || !sumLabour(p.Lines, NKHaushaltsnah).Equal(dec("326.25")) {
			t.Errorf("classes: %+v", p.Lines)
		}
	})
}

// Every certified row counts, the Gehweg cleaning too (BMF 01.09.2021, BFH VI R 4/18), and a total
// the section names is reconciled with the rows.
func TestParseStatementCertifiedRowsAndTotals(t *testing.T) {
	cert := "Bescheinigung nach § 35a EStG\nHaushaltsnahe Dienstleistungen (§ 35a Abs. 2 EStG)\n" +
		"Hausmeister 326,25\nStraßenreinigung (Gehweg) 12,00\nSchädlingsbekämpfung 30,00\n"
	t.Run("rows add up to the total", func(t *testing.T) {
		p := ParseStatement(cert+"Summe haushaltsnahe Dienstleistungen 368,25", nil)
		if !p.HasCertificate || len(p.Lines) != 3 || !sumLabour(p.Lines, NKHaushaltsnah).Equal(dec("368.25")) {
			t.Fatalf("lines: %+v", p.Lines)
		}
	})
	t.Run("a certified service the parser does not know", func(t *testing.T) {
		p := ParseStatement("Bescheinigung nach § 35a EStG\nHaushaltsnahe Dienstleistungen\nHausmeister 326,25\n"+
			"Summe haushaltsnahe Dienstleistungen 368,25", nil)
		if !sumLabour(p.Lines, NKHaushaltsnah).Equal(dec("368.25")) || len(p.Lines) != 2 || p.Lines[1].Kind != "other" {
			t.Fatalf("lines: %+v", p.Lines)
		}
	})
	t.Run("rows above the landlord's total: the total stands", func(t *testing.T) {
		p := ParseStatement(cert+"Summe haushaltsnahe Dienstleistungen 300,00", nil)
		if len(p.Lines) != 1 || !sumLabour(p.Lines, NKHaushaltsnah).Equal(dec("300")) {
			t.Fatalf("lines: %+v", p.Lines)
		}
	})
	t.Run("the section's grand total is no class total", func(t *testing.T) {
		p := ParseStatement(cert+"Handwerkerleistungen (§ 35a Abs. 3 EStG)\nSchornsteinfeger 12,69\nGesamt 380,94", nil)
		if !sumLabour(p.Lines, NKHaushaltsnah).Equal(dec("368.25")) || !sumLabour(p.Lines, NKHandwerker).Equal(dec("12.69")) {
			t.Fatalf("lines: %+v", p.Lines)
		}
	})
	t.Run("excluded rows stay out of the section", func(t *testing.T) {
		p := ParseStatement(cert+"Versicherung 40,00", nil)
		if !sumLabour(p.Lines, NKHaushaltsnah).Equal(dec("368.25")) {
			t.Fatalf("lines: %+v", p.Lines)
		}
	})
}

func TestNKBalanceSign(t *testing.T) {
	cases := map[string]string{
		"Ergebnis Nachzahlung (+) / Guthaben (-): -85,40 €": "-85.4",
		"Ergebnis Nachzahlung (+) / Guthaben (-): 85,40 €":  "85.4",
		"Nachzahlung: -12,00": "-12",
		"Nachzahlung 150,48":  "150.48",
		"Guthaben 45,10 €":    "-45.1",
	}
	for in, want := range cases {
		b, _ := nkBalance([]string{strings.Join(strings.Fields(fold(in)), " ")})
		if b == nil || !b.Equal(dec(want)) {
			t.Errorf("%q: balance %v, want %s", in, b, want)
		}
	}
}

// An upload long after the deadline is no hint of a late Zugang when the statement was issued in
// time (or, without an issue date, when it is an archive upload).
func TestNKLatenessArchive(t *testing.T) {
	p, _ := NebenkostenParamsFor(2026)
	issuedInTime := NKStatement{IssuedOn: nkd("2025-03-10"), ReceivedOn: nkd("2026-11-01"),
		NKParsed: NKParsed{PeriodTo: nkd("2024-12-31"), Balance: ptr(dec("100"))}}
	if l := issuedInTime.Lateness(p); l != NKOnTime {
		t.Errorf("issued in time: %q", l)
	}
	if ts := nkTasks(issuedInTime, LocaleRU, today); slices.ContainsFunc(ts, func(t tasksport.NewTask) bool {
		return strings.Contains(t.DedupeKey, "tax.nk.late")
	}) {
		t.Errorf("late to-do for an archive upload: %+v", ts)
	}
	archive := NKStatement{ReceivedOn: nkd("2026-11-01"), NKParsed: NKParsed{PeriodTo: nkd("2024-12-31")}}
	if l := archive.Lateness(p); l != NKOnTime {
		t.Errorf("archive without an issue date: %q", l)
	}
	soon := NKStatement{ReceivedOn: nkd("2026-01-20"), NKParsed: NKParsed{PeriodTo: nkd("2024-12-31")}}
	if l := soon.Lateness(p); l != NKMaybeLate {
		t.Errorf("uploaded soon after the deadline: %q", l)
	}
}

// R080 adds nothing when a §35a item not drafted by R080 already stands on the statement (a manual
// item from the R042 days): the same labour is never claimed twice.
func TestR080LinkedElsewhere(t *testing.T) {
	st := certifiedStatement(scope.Household)
	s := nkSnapshot(st)
	s.Items = []Item{{ID: uuid.New(), Category: CatHaushaltsnah, Description: "Nebenkosten 2025", Status: ItemConfirmed,
		Origin: "manual", Amount: dec("577.58"), LabourAmount: ptr(dec("577.58")), Visibility: scope.Household,
		Evidence: []EvidenceLink{{Kind: memberDocument, ToID: st.DocumentID}}}}
	if ds := run(ruleNKCredit, s); len(ds) != 0 {
		t.Errorf("R080 with a manual item on the statement: %+v", ds)
	}
	s.Items[0].Status = ItemRejected
	if ds := run(ruleNKCredit, s); len(ds) != 1 {
		t.Errorf("R080 after rejecting the manual item: %+v", ds)
	}
	// A register purchase backed by the statement: R040 leaves it to R080.
	c := &RuleContext{Facts: Facts{Nebenkosten: []NKStatement{st}}}
	p := &Purchase{Members: []PurchaseMember{{SubjectKind: memberDocument, SubjectID: st.DocumentID}}}
	if !c.nkCoversPurchase(p) || c.nkCoversPurchase(&Purchase{}) {
		t.Error("nkCoversPurchase")
	}
}

// The R080 title credit is the capped saving, not 20 % of the labour.
func TestR080CreditCapped(t *testing.T) {
	st := certifiedStatement(scope.Household)
	s := nkSnapshot(st)
	// The household's own renovation already uses the 1 200 € Handwerker cap (6 000 € labour).
	s.Items = []Item{{ID: uuid.New(), Category: CatHandwerker, Description: "Bad", Status: ItemConfirmed, Origin: "manual",
		Amount: dec("9000"), LabourAmount: ptr(dec("6000")), Visibility: scope.Household}}
	ds := run(ruleNKCredit, s)
	// Only 20 % of the 577,58 € haushaltsnah labour is left: 115 €, not 118 €.
	if len(ds) != 1 || ds[0].Effect == nil || ds[0].Params["credit_eur"] != money(*ds[0].Effect) ||
		ds[0].Effect.LessThan(dec("115")) || ds[0].Effect.GreaterThan(dec("116")) {
		t.Errorf("draft: %+v", ds)
	}
}

// §35a Abs. 5 Satz 3 EStG names Abs. 2 and 3 only: a household Minijob (Abs. 1) may be paid in cash.
func TestR084MinijobCash(t *testing.T) {
	doc := uuid.New()
	s := nkSnapshot(NKStatement{})
	s.Facts.Nebenkosten = nil
	s.Items = []Item{{ID: uuid.New(), Category: CatMinijob, Description: "Haushaltshilfe", Amount: dec("2400"),
		LabourAmount: ptr(dec("2400")), Status: ItemConfirmed, Origin: "manual", Visibility: scope.Household,
		Evidence: []EvidenceLink{{Kind: memberDocument, ToID: doc}}}}
	s.Facts.Documents = []TaxDocument{{ID: doc, UserID: ownerID, DocType: "invoice_service", Title: "Quittung", Visibility: scope.Household}}
	s.Facts.PaymentHints = map[uuid.UUID]string{doc: "cash"}
	if ds := run(ruleCash35a, s); len(ds) != 0 {
		t.Errorf("minijob in cash flagged: %+v", ds)
	}
}

// A confirmed R080 item and a confirmed register §35a item on a purchase backed by the same
// statement document are the same labour: it counts once (review: Haushaltsnah 1 155.16 € before).
func TestR080RegisterDuplicateCountsOnce(t *testing.T) {
	st := certifiedStatement(scope.Private)
	s := nkSnapshot(st)
	lineID := uuid.New()
	early := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)
	s.Facts.Purchases = []Purchase{{ID: uuid.New(), OwnerID: ownerID, Visibility: scope.Private,
		Members: []PurchaseMember{{SubjectKind: memberDocument, SubjectID: st.DocumentID}},
		Lines:   []PurchaseLine{{ID: lineID, OwnerID: ownerID, Visibility: scope.Private}}}}
	nk := Item{ID: uuid.New(), OwnerID: ownerID, Visibility: scope.Private, Status: ItemConfirmed, Category: CatHaushaltsnah,
		Origin: "rule:R080", OriginKey: nkItemKey(st.DocumentID, NKHaushaltsnah), Amount: dec("577.58"),
		LabourAmount: ptr(dec("577.58")), DeductibleShare: dec("1"), CreatedAt: early}
	reg := Item{ID: uuid.New(), OwnerID: ownerID, Visibility: scope.Private, Status: ItemConfirmed, Category: CatHaushaltsnah,
		Origin: "rule:R040", PurchaseLineID: &lineID, DedupeKey: "transaction:" + uuid.NewString() + "#1",
		Amount: dec("577.58"), LabourAmount: ptr(dec("577.58")), DeductibleShare: dec("1"), CreatedAt: early.Add(time.Hour)}
	s.Items = []Item{nk, reg}
	if d := s.duplicateItems(); len(d) != 1 || d[reg.ID] != nk.ID {
		t.Fatalf("dups %v", d)
	}
	if in := s.Input(); !in.Haushaltsnah.Equal(dec("577.58")) {
		t.Errorf("Haushaltsnah %s, want 577.58 once", in.Haushaltsnah)
	}
	// Both classes of one statement are one source: never duplicates of each other.
	hw := nk
	hw.ID, hw.Category, hw.OriginKey = uuid.New(), CatHandwerker, nkItemKey(st.DocumentID, NKHandwerker)
	s.Items = []Item{nk, hw}
	if d := s.duplicateItems(); len(d) != 0 {
		t.Errorf("R080 classes as duplicates: %v", d)
	}
}

// A transcribed §35a table (synthetic): descriptions lose the cell delimiters, a row naming only its
// class and a row without a description are the class's subtotal, and nothing is counted twice.
func TestParseStatementMarkdownTable(t *testing.T) {
	text := "Bescheinigung nach § 35a EStG\n" +
		"| Leistung | Gesamtbetrag | Anteil Mieter |\n" +
		"|---|---|---|\n" +
		"| Haushaltsnahe Dienstleistungen | | |\n" +
		"| Hausmeister | 1.000,00 | 100,00 | |\n" +
		"| Gartenpflege | 500,00 | 50,00 | |\n" +
		"| Haushaltsnahe Dienstleistungen | | 150,00 | |\n" +
		"| | | 150,00 | |\n" +
		"| Handwerkerleistungen | | |\n" +
		"| Wartungen | 200,00 | 20,00 | |\n" +
		"| | | 20,00 | |\n"
	p := ParseStatement(text, nil)
	if !p.HasCertificate {
		t.Fatal("certificate not found")
	}
	if len(p.Lines) != 3 {
		t.Fatalf("lines: %+v", p.Lines)
	}
	if got := sumLabour(p.Lines, NKHaushaltsnah); !got.Equal(dec("150")) {
		t.Errorf("haushaltsnah = %s, want 150 (%+v)", got, p.Lines)
	}
	if got := sumLabour(p.Lines, NKHandwerker); !got.Equal(dec("20")) {
		t.Errorf("handwerker = %s, want 20 (%+v)", got, p.Lines)
	}
	for _, l := range p.Lines {
		if l.Desc == "" || strings.Contains(l.Desc, "|") {
			t.Errorf("description %q", l.Desc)
		}
	}
	if p.Lines[0].Desc != "Hausmeister" {
		t.Errorf("first line %q, want Hausmeister", p.Lines[0].Desc)
	}

	t.Run("a class total alone", func(t *testing.T) {
		p := ParseStatement("Bescheinigung nach § 35a EStG\n| Haushaltsnahe Dienstleistungen (§ 35a Abs. 2 EStG) | 80,00 |\n", nil)
		if len(p.Lines) != 1 || !sumLabour(p.Lines, NKHaushaltsnah).Equal(dec("80")) {
			t.Fatalf("lines: %+v", p.Lines)
		}
	})
	t.Run("rows below the class total keep the rest", func(t *testing.T) {
		p := ParseStatement("Bescheinigung nach § 35a EStG\n| Haushaltsnahe Dienstleistungen | | |\n"+
			"| Hausmeister | 100,00 |\n| Haushaltsnahe Dienstleistungen | 130,00 |\n", nil)
		if !sumLabour(p.Lines, NKHaushaltsnah).Equal(dec("130")) || len(p.Lines) != 2 {
			t.Fatalf("lines: %+v", p.Lines)
		}
	})
	t.Run("a named other service still counts", func(t *testing.T) {
		p := ParseStatement("Bescheinigung nach § 35a EStG\nHaushaltsnahe Dienstleistungen\n"+
			"| Schädlingsbekämpfung | 30,00 |\n| | 30,00 |\n", nil)
		if len(p.Lines) != 1 || p.Lines[0].Desc != "Schädlingsbekämpfung" || !sumLabour(p.Lines, NKHaushaltsnah).Equal(dec("30")) {
			t.Fatalf("lines: %+v", p.Lines)
		}
	})
}

func TestNKDesc(t *testing.T) {
	for in, want := range map[string]string{
		"| Wartungen | 12,69 € | |":             "Wartungen",
		"| | 150,00 |":                          "",
		"Hausmeister 326,25":                    "Hausmeister",
		"| Gartenpflege | Wohnfläche | 72,50 |": "Gartenpflege · Wohnfläche",
	} {
		if got := nkDesc(in); got != want {
			t.Errorf("nkDesc(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParseStatementBareSubtotalOnly(t *testing.T) {
	p := ParseStatement("Bescheinigung nach § 35a EStG\n| Handwerkerleistungen | | |\n| | | 42,00 |\n", nil)
	if len(p.Lines) != 1 || p.Lines[0].Desc != "Summe Handwerkerleistungen" || !sumLabour(p.Lines, NKHandwerker).Equal(dec("42")) {
		t.Fatalf("lines: %+v", p.Lines)
	}
}
