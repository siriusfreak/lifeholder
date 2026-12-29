package payroll

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/payroll/port"
	"github.com/siriusfreak/lifeholder/internal/platform/payrollsys"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// payrollFixtures are the payslip and certificate texts of this package's tests: the named
// fixtures and the variants the tests build from them (the database tests' texts are checked
// again at the end of every test that stores them, newFixture).
func payrollFixtures() map[string]string {
	jobticket := "2300    Jobticket geldw. Vorteil             58,00  L  L  J"
	return map[string]string{
		"datevPayslip": datevPayslip,
		"transcribed":  transcribed,
		"oneOff": strings.Replace(datevPayslip, jobticket, jobticket+"\n2400    Urlaubsgeld                       1.500,00  L  L  J\n"+
			"2410    Prämie Q3                           750,00  L  L  J", 1),
		"bavEmployer": strings.Replace(datevPayslip, "3100    Entgeltumwandlung bAV               200,00- L  L  J\n",
			"3100    Entgeltumwandlung bAV               200,00- L  L  J\n3110    AG-Zuschuss bAV §1a BetrAVG          30,00  F  F  J\n"+
				"3120    Direktversicherung Allianz AG       10,00  F  F  J\n", 1),
		"vacation": strings.Replace(datevPayslip, "Pers.-Nr. 00123   Geb.-Datum 01.01.1990   Eintritt 01. April 2021",
			"Pers.-Nr. 00123   Geb.-Datum 01.01.1990   Eintritt 01. April 2021\nUrlaubsanspruch 30,0   Url.Tg.gen. 12,5   Resturlaub 17,5", 1),
		"espp":         strings.Replace(datevPayslip, jobticket, jobticket+"\n2400    GWV ESPP Rabatt                  1.250,00  S  E  J", 1),
		"datevMarch":   datevMarch,
		"datevJuly":    datevJuly,
		"datevRSU":     datevRSU,
		"datevMarchEN": datevMarchEN,
		"rsuSV":        rsuSV,
		"rsuSVRate":    strings.Replace(rsuSV, "KV-Zusatzbeitrag 84,28", "KV-Zusatzbeitrag 2,90 %", 1),
		"firmenzahler": strings.Replace(datevRSU, "9996 Gesamtbeitrag zur KV 942,64-",
			"9997 Zuschuss zur KV 452,20\n9996 Gesamtbeitrag zur KV 975,40-\n9998 AG-Zuschuss PV 104,63\n9995 Gesamtbeitrag zur PV 236,90-", 1),
		"jointKVPV": strings.Replace(datevRSU, "9996 Gesamtbeitrag zur KV 942,64-", "9996 Gesamtbeitrag KV/PV 1.234,51-", 1),
		"jointKVPVSubsidy": strings.Replace(datevRSU, "9996 Gesamtbeitrag zur KV 942,64-",
			"9995 Zuschuss KV/PV 590,00\n9996 Gesamtbeitrag KV/PV 1.234,51-", 1),
		"headlessFirmenzahler": headlessFirmenzahler,
		"negativePayout":       strings.Replace(datevRSU, "Auszahlungsbetrag 1.480,00", "Auszahlungsbetrag 2.000,00-", 1),
		"correction": strings.Replace(datevMarch, "Abrechnung der Brutto/Netto-Bezüge für März 2025",
			"Korrekturabrechnung der Brutto/Netto-Bezüge für März 2025", 1),
		"supplement": strings.Replace(datevMarch, "Abrechnung der Brutto/Netto-Bezüge für März 2025",
			"Sonderabrechnung der Brutto/Netto-Bezüge für März 2025", 1),
		"sellToCover": strings.Replace(datevRSU, "9979 Reisekostenerstattung 180,00",
			"8841 Sell to Cover 17.000,00\n8842 RSU Gebühren 12,50-\n8843 GWV RSU 42.000,00-", 1),
		"steuerdeckung":       strings.Replace(datevRSU, "9979 Reisekostenerstattung 180,00", "8841 Verkauf zur Steuerdeckung 17.000,00", 1),
		"equityFreeNegative":  strings.Replace(datevRSU, "232 Aktienfreibetrag F F J 2.000,00", "232 Aktienfreibetrag F F J 2.000,00-", 1),
		"prose":               strings.Join(lines(datevMarch), " "),
		"certificate":         certificate,
		"fullCertificate":     fullCertificate,
		"lstb":                lstb("", "01.02.", "31.12.", "120.000,00", "30.000,00", "18.12.2025"),
		"lstbCorrected":       lstb("Korrigierte ", "01.02.", "31.12.", "121.000,00", "30.200,00", "10.02.2026"),
		"lstbPartYear":        lstb("", "01.07.", "30.11.", "47.000,00", "9.000,00", "05.12.2025"),
		"lstbEN":              lstbEN,
		"meldebescheinigung":  meldebescheinigung,
		"certificateUnparsed": "Lohnsteuerbescheinigung für 2025\n4. Lohnsteuer 1,00",
	}
}

// sameJSON compares two values by their JSON (decimals by value: 0.95 and 0.950 are one).
func sameJSON(t *testing.T, a, b any) bool {
	t.Helper()
	ja, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	jb, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	return bytes.Equal(ja, jb)
}

// checkSlipFigures: every German column of the reading is its figure (absent when not printed),
// tax class and Faktor are its attrs, and the totals are the sums of their columns.
func checkSlipFigures(t *testing.T, name string, p PayslipData, g payrollsys.Payslip) {
	t.Helper()
	keys := 0
	for _, f := range slipFigureFields(&p) {
		got, ok := g.Figures[f.key]
		switch {
		case *f.v == nil && ok:
			t.Errorf("%s: %s = %s, the column is empty", name, f.key, got)
		case *f.v != nil && (!ok || !got.Equal(**f.v)):
			t.Errorf("%s: %s = %s (present %v), column %s", name, f.key, got, ok, *f.v)
		}
		if ok {
			keys++
		}
	}
	if len(g.Figures) != keys {
		t.Errorf("%s: figures %v carry keys of no column", name, g.Figures)
	}
	wantAttrs := map[string]string{}
	if p.TaxClass != 0 {
		wantAttrs[attrTaxClass] = string(rune('0' + p.TaxClass))
	}
	if p.Faktor != nil {
		wantAttrs[attrFaktor] = p.Faktor.StringFixed(3)
	}
	if len(g.Attrs) != len(wantAttrs) || !reflect.DeepEqual(nilIfEmpty(g.Attrs), nilIfEmpty(wantAttrs)) {
		t.Errorf("%s: attrs %v, want %v", name, g.Attrs, wantAttrs)
	}
	sum := func(ds ...*decimal.Decimal) *decimal.Decimal {
		var s *decimal.Decimal
		for _, d := range ds {
			if d != nil {
				v := d.Add(val(s))
				s = &v
			}
		}
		return s
	}
	if w := sum(p.Lohnsteuer, p.Soli, p.Kirchensteuer); !sameDec(w, g.WithheldTax) {
		t.Errorf("%s: withheld tax %v, want %v", name, g.WithheldTax, w)
	}
	if s := sum(p.KV, p.PV, p.RV, p.AV); !sameDec(s, g.SocialContrib) {
		t.Errorf("%s: social contributions %v, want %v", name, g.SocialContrib, s)
	}
}

func nilIfEmpty(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	return m
}

func sameDec(a, b *decimal.Decimal) bool {
	return a == nil && b == nil || a != nil && b != nil && a.Equal(*b)
}

// checkCertificateFigures: line 4 and every printed line with a column is its figure.
func checkCertificateFigures(t *testing.T, name string, c CertificateData, g payrollsys.Certificate) {
	t.Helper()
	if got, ok := g.Figures[certLine("4")]; !ok || !got.Equal(c.Lohnsteuer) {
		t.Errorf("%s: line 4 = %s, column %s", name, got, c.Lohnsteuer)
	}
	keys := 1
	for _, f := range certFigureFields(&c) {
		got, ok := g.Figures[f.key]
		switch {
		case *f.v == nil && ok:
			t.Errorf("%s: %s = %s, the column is empty", name, f.key, got)
		case *f.v != nil && (!ok || !got.Equal(**f.v)):
			t.Errorf("%s: %s = %s (present %v), column %s", name, f.key, got, ok, *f.v)
		}
		if ok {
			keys++
		}
	}
	if len(g.Figures) != keys {
		t.Errorf("%s: figures %v carry keys of no column", name, g.Figures)
	}
	if !g.Gross.Equal(c.Gross) || g.Year != c.Year || g.Employer != c.Employer {
		t.Errorf("%s: generic %s %d %q, columns %s %d %q", name, g.Gross, g.Year, g.Employer, c.Gross, c.Year, c.Employer)
	}
}

// Every payroll fixture, re-parsed through the pack's parser: its figures equal its columns, and
// the generic reading converts back to exactly the module's reading (ADR 0007 §2).
func TestFixturesFiguresEqualColumns(t *testing.T) {
	var slips, certs, none int
	for name, text := range payrollFixtures() {
		pr, kind := detect(text, "payslip")
		switch kind {
		case KindNone:
			none++
			if Detect(text, "payslip") != KindNone {
				t.Errorf("%s: detect disagrees with Detect", name)
			}
		case KindPayslip:
			want, err := ParsePayslip(text)
			g, gerr := pr.ParsePayslip(text)
			if !errors.Is(gerr, ErrUnparsed) && err != nil || err == nil && gerr != nil {
				t.Errorf("%s: parser error %v, ParsePayslip %v", name, gerr, err)
				continue
			}
			if err != nil {
				continue
			}
			slips++
			checkSlipFigures(t, name, want, g)
			if back := slipDataOf(g); !sameJSON(t, back, want) {
				t.Errorf("%s: round trip\n got %+v\nwant %+v", name, back, want)
			}
			if got, err := parsePayslipWith(pr, text); err != nil || !sameJSON(t, got, want) {
				t.Errorf("%s: parsePayslipWith = %+v %v", name, got, err)
			}
		case KindCertificate:
			want, err := ParseCertificate(text)
			g, gerr := pr.ParseCertificate(text)
			if (err == nil) != (gerr == nil) {
				t.Errorf("%s: parser error %v, ParseCertificate %v", name, gerr, err)
				continue
			}
			if err != nil {
				continue
			}
			certs++
			checkCertificateFigures(t, name, want, g)
			if back := certDataOf(g); !sameJSON(t, back, want) {
				t.Errorf("%s: round trip\n got %+v\nwant %+v", name, back, want)
			}
		}
	}
	if slips < 20 || certs < 6 || none < 1 {
		t.Errorf("fixtures read: %d payslips, %d certificates, %d none", slips, certs, none)
	}
}

// fullPayslip sets every field of PayslipData, so a field added later without a place in the
// generic shape fails the round trip.
func fullPayslip(t *testing.T) PayslipData {
	t.Helper()
	dp := func(s string) *decimal.Decimal { v := d(s); return &v }
	issued := time.Date(2026, 4, 25, 0, 0, 0, 0, time.UTC)
	p := PayslipData{Employer: "Muster Werke GmbH", Period: time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC), Currency: "EUR",
		Gross: d("51550"), TaxGross: dp("49500"), Lohnsteuer: dp("18500.10"), Soli: dp("924.11"), Kirchensteuer: dp("12.12"),
		KV: dp("500.13"), PV: dp("120.14"), RV: dp("785.15"), AV: dp("109.16"), Net: d("31222.70"), Payout: dp("1480.17"),
		TaxClass: 3, Faktor: dp("0.95"), BAV: dp("200.18"), BAVEmployer: dp("30.19"), OneOff: dp("40000"),
		Benefits: []Benefit{{Code: "2300", Label: "Jobticket geldw. Vorteil", Amount: d("58")}}, Kind: PayslipCorrection,
		IssuedOn: &issued, Equity: dp("42000"), EquityKind: port.EquityRSU, EquitySold: dp("17000"), EquityFree: dp("2000"),
		YTDTaxGross: dp("78000"), YTDLohnsteuer: dp("23600"), VacationTaken: dp("12.5")}
	v := reflect.ValueOf(p)
	for i := range v.NumField() {
		if v.Field(i).IsZero() {
			t.Fatalf("fullPayslip leaves %s unset", v.Type().Field(i).Name)
		}
	}
	return p
}

func fullCertificateData(t *testing.T) CertificateData {
	t.Helper()
	dp := func(s string) *decimal.Decimal { v := d(s); return &v }
	from, to, issued := time.Date(2025, 2, 1, 0, 0, 0, 0, time.UTC), time.Date(2025, 12, 31, 0, 0, 0, 0, time.UTC),
		time.Date(2026, 2, 10, 0, 0, 0, 0, time.UTC)
	c := CertificateData{Employer: "Muster Werke GmbH", Year: 2025, PeriodFrom: &from, PeriodTo: &to, Gross: d("120000"),
		Lohnsteuer: d("30000.04"), Soli: dp("1650.05"), Kirchensteuer: dp("2400.06"), KirchensteuerSpouse: dp("100.07"),
		WageReplacement: dp("150.15"), KirchensteuerOneOff: dp("13.13"), KirchensteuerOneOffSpouse: dp("14.14"),
		CommuteTaxFree: dp("17.17"), CommuteFlatTaxed: dp("18.18"), RVEmployer: dp("7000.22"), RVEmployerProf: dp("22.02"),
		RVEmployee: dp("7000.23"), RVEmployeeProf: dp("23.02"), KVEmployerFree: dp("4000.24"), PKVEmployerFree: dp("24.02"),
		PVEmployerFree: dp("900.24"), KVEmployee: dp("8000.25"), PVEmployee: dp("2000.26"), AVEmployee: dp("1000.27"),
		PKVReported: dp("28.28"), EmployerTaxNo: "1127012345678", UnpaidPeriods: "01.01.-31.01.", IssuedOn: &issued,
		Corrected: true}
	v := reflect.ValueOf(c)
	for i := range v.NumField() {
		if v.Field(i).IsZero() {
			t.Fatalf("fullCertificateData leaves %s unset", v.Type().Field(i).Name)
		}
	}
	return c
}

func TestGenericRoundTripKeepsEveryField(t *testing.T) {
	p := fullPayslip(t)
	g := slipOf(p)
	checkSlipFigures(t, "full", p, g)
	if back := slipDataOf(g); !sameJSON(t, back, p) {
		t.Errorf("payslip round trip\n got %+v\nwant %+v", back, p)
	}
	if !g.WithheldTax.Equal(d("19436.33")) || !g.SocialContrib.Equal(d("1514.58")) {
		t.Errorf("totals %s %s", g.WithheldTax, g.SocialContrib)
	}
	c := fullCertificateData(t)
	gc := certOf(c)
	checkCertificateFigures(t, "full", c, gc)
	if back := certDataOf(gc); !sameJSON(t, back, c) {
		t.Errorf("certificate round trip\n got %+v\nwant %+v", back, c)
	}
	// Lines 4 to 7; 23a, 23b and 25 to 27.
	if !gc.WithheldTax.Equal(d("34150.22")) || !gc.SocialContrib.Equal(d("18024.03")) {
		t.Errorf("certificate totals %s %s", gc.WithheldTax, gc.SocialContrib)
	}
	// Nothing printed: no figures, no attrs, no totals.
	empty := slipOf(PayslipData{Period: p.Period, Currency: "EUR", Gross: d("500"), Net: d("500"), Kind: PayslipRegular})
	if empty.Figures != nil || empty.Attrs != nil || empty.WithheldTax != nil || empty.SocialContrib != nil {
		t.Errorf("empty payslip: %+v", empty)
	}
}

// The stored JSON holds the columns' values: amounts at cents, the Faktor at three places, as the
// SQL functions print them; the tax class only in its stored range.
func TestStoredFiguresAtColumnPrecision(t *testing.T) {
	p := fullPayslip(t)
	lst := d("1700.005")
	p.Lohnsteuer, p.Soli, p.Kirchensteuer = &lst, nil, nil
	figures, attrs, withheld, social := storedSlipFigures(p)
	var fs map[string]json.Number
	if err := json.Unmarshal([]byte(figures), &fs); err != nil {
		t.Fatal(err)
	}
	if fs[figLohnsteuer] != "1700.01" || fs[figKV] != "500.13" || len(fs) != 8 {
		t.Errorf("figures %s", figures)
	}
	if attrs != `{"de:faktor":"0.950","de:tax_class":"3"}` {
		t.Errorf("attrs %s", attrs)
	}
	if !withheld.Equal(d("1700.01")) || !social.Equal(d("1514.58")) {
		t.Errorf("totals %s %s", withheld, social)
	}
	p.TaxClass, p.Faktor = 7, nil
	if _, attrs, _, _ := storedSlipFigures(p); attrs != "{}" {
		t.Errorf("tax class 7: attrs %s", attrs)
	}
	for _, f := range []string{"0", "-0.5", "1.001", "12"} {
		p.TaxClass, p.Faktor = 0, new(d(f))
		if _, attrs, _, _ := storedSlipFigures(p); attrs != "{}" {
			t.Errorf("Faktor %s: attrs %s", f, attrs)
		}
	}
	if f, a, w, s := storedSlipFigures(PayslipData{Gross: d("1"), Net: d("1")}); f != "{}" || a != "{}" || w != nil || s != nil {
		t.Errorf("empty: %s %s %v %v", f, a, w, s)
	}
	c := fullCertificateData(t)
	fs = nil
	if err := json.Unmarshal([]byte(storedCertificateFigures(c)), &fs); err != nil {
		t.Fatal(err)
	}
	if fs[certLine("4")] != "30000.04" || fs[certLine("22a")] != "7000.22" || len(fs) != 20 {
		t.Errorf("certificate figures %v", fs)
	}
}

// Summarize maps every certificate line and payslip figure onto the wage summary's field: each line
// carries its own value, so a line on the wrong field shows.
func TestSummarizeLineMapping(t *testing.T) {
	c := fullCertificateData(t)
	c.PeriodFrom, c.PeriodTo = ptrTime(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)), ptrTime(time.Date(2025, 6, 30, 0, 0, 0, 0, time.UTC))
	cert := Certificate{CertificateData: c, ID: uuid.New(), OwnerID: ownerA, DocumentID: uuid.New(), Parser: ParserDATEV,
		Visibility: scope.Household, Status: SlipCanonical}
	p := fullPayslip(t)
	p.Period, p.Kind, p.Employer = time.Date(2025, 9, 1, 0, 0, 0, 0, time.UTC), PayslipRegular, c.Employer
	slip := Payslip{PayslipData: p, ID: uuid.New(), OwnerID: ownerA, DocumentID: uuid.New(), Parser: ParserDATEV,
		Visibility: scope.Household, Status: SlipCanonical}
	noTax := p
	noTax.Period, noTax.TaxGross = time.Date(2025, 10, 1, 0, 0, 0, 0, time.UTC), nil
	slip2 := Payslip{PayslipData: noTax, ID: uuid.New(), OwnerID: ownerA, DocumentID: uuid.New(), Parser: ParserDATEV,
		Visibility: scope.Household, Status: SlipCanonical}
	ws := summarize(2025, []Payslip{slip, slip2}, []Certificate{cert})
	if len(ws) != 1 {
		t.Fatalf("summaries %d", len(ws))
	}
	w := ws[0]
	for _, tc := range []struct {
		field string
		got   decimal.Decimal
		want  string
	}{
		{"Gross", w.Gross, "120000+49500+51550"},
		{"Lohnsteuer", w.Lohnsteuer, "30000.04+18500.10*2"},
		{"Soli", w.Soli, "1650.05+924.11*2"},
		{"Kirchensteuer", w.Kirchensteuer, "2400.06+100.07+12.12*2"},
		{"KirchensteuerOneOff", w.KirchensteuerOneOff, "13.13+14.14"},
		{"RVEmployer", w.RVEmployer, "7000.22"},
		{"RVEmployerProf", w.RVEmployerProf, "22.02"},
		{"RVEmployee", w.RVEmployee, "7000.23+785.15*2"},
		{"RVEmployeeProf", w.RVEmployeeProf, "23.02"},
		{"KVEmployee", w.KVEmployee, "8000.25+500.13*2"},
		{"PVEmployee", w.PVEmployee, "2000.26+120.14*2"},
		{"AVEmployee", w.AVEmployee, "1000.27+109.16*2"},
		{"KVEmployerFree", w.KVEmployerFree, "4000.24"},
		{"PKVEmployerFree", w.PKVEmployerFree, "24.02"},
		{"PVEmployerFree", w.PVEmployerFree, "900.24"},
		{"PKVReported", w.PKVReported, "28.28"},
		{"TaxFreeCommute", w.TaxFreeCommute, "17.17"},
		{"FlatTaxedCommute", w.FlatTaxedCommute, "18.18"},
		{"RVEmployerEstimate", w.RVEmployerEstimate, "785.15*2"},
		{"BAVInGross", w.BAVInGross, "200.18"},
		{"BAV", w.BAV, "200.18*2"},
	} {
		if want := expr(t, tc.want); !tc.got.Equal(want) {
			t.Errorf("%s = %s, want %s (%s)", tc.field, tc.got, want, tc.want)
		}
	}
	if w.RVByMonth[9].String() != "785.15" || w.PayslipMonths != 2 || !w.Certificate {
		t.Errorf("months: rv %v, %d payslip months, certificate %v", w.RVByMonth, w.PayslipMonths, w.Certificate)
	}

	// The generic totals of the same sources.
	f := dePayroll.Summarize(2025, []payrollsys.Payslip{slipOf(p)}, []payrollsys.Certificate{certOf(c)})
	if !f.TaxableGross.Equal(d("169500")) || !f.Gross.Equal(d("171550")) || !f.Payout.Equal(d("1480.17")) ||
		!f.WithheldTax.Equal(d("34150.22").Add(d("19436.33"))) || !f.SocialContrib.Equal(d("18024.03").Add(d("1514.58"))) {
		t.Errorf("generic totals %+v", f)
	}
}

func ptrTime(t time.Time) *time.Time { return &t }

// expr sums "a+b*2" terms.
func expr(t *testing.T, s string) decimal.Decimal {
	t.Helper()
	sum := decimal.Zero
	for _, term := range strings.Split(s, "+") {
		v, n, ok := strings.Cut(term, "*")
		x := d(v)
		if ok {
			x = x.Mul(d(n))
		}
		sum = sum.Add(x)
	}
	return sum
}

// The German pack's declarations hold (payrollsys.Validate), every key its mappings write or sum
// has a spec and every spec is written or summed.
func TestDEPackDeclarations(t *testing.T) {
	if err := payrollsys.Validate(dePayroll); err != nil {
		t.Fatal(err)
	}
	if dePayroll.Jurisdiction() != "DE" || len(dePayroll.Parsers()) != 1 || dePayroll.Parsers()[0].ID() != "datev" ||
		dePayroll.Parsers()[0].Version() != ParserVersion {
		t.Errorf("pack %s, parsers %v", dePayroll.Jurisdiction(), dePayroll.Parsers())
	}
	specs := dePayroll.FigureSpecs()
	places := map[string][]string{}
	g := slipOf(fullPayslip(t))
	for k := range g.Figures {
		places[k] = append(places[k], payrollsys.InPayslip)
	}
	gc := certOf(fullCertificateData(t))
	for k := range gc.Figures {
		places[k] = append(places[k], payrollsys.InCertificate)
	}
	noTax := g
	noTax.TaxableGross = nil
	for k := range dePayroll.Summarize(2026, []payrollsys.Payslip{g, noTax}, []payrollsys.Certificate{gc}).Values {
		places[k] = append(places[k], payrollsys.InSummary)
	}
	for k, in := range places {
		s, ok := payrollsys.Spec(specs, k)
		if !ok {
			t.Errorf("%s has no spec", k)
			continue
		}
		slices.Sort(in)
		want := slices.Sorted(slices.Values(s.In))
		if !slices.Equal(in, want) {
			t.Errorf("%s appears in %v, its spec says %v", k, in, want)
		}
	}
	for _, s := range specs {
		if _, ok := places[s.Key]; !ok {
			t.Errorf("spec %s: no mapping writes or sums it", s.Key)
		}
	}
	for k := range g.Attrs {
		if !payrollsys.ValidKey(k) || payrollsys.Namespace(k) != "de" {
			t.Errorf("attr key %s", k)
		}
	}
	// The returned specs are a copy.
	specs[0].Key = "changed"
	if dePayroll.FigureSpecs()[0].Key == "changed" {
		t.Error("FigureSpecs shares its slice")
	}
}

// LLMSchemas are the fallback's schemas; Plausible is checkPayslip's codes.
func TestDEPackSchemasAndPlausible(t *testing.T) {
	ps, cs := dePayroll.LLMSchemas("ru")
	if !bytes.Equal(ps, payslipSchema) || !bytes.Equal(cs, certificateSchema) {
		t.Error("schemas differ from the extraction's")
	}
	p, err := ParsePayslip(datevMarch)
	if err != nil {
		t.Fatal(err)
	}
	if codes := dePayroll.Plausible(slipOf(p)); codes != nil {
		t.Errorf("plausible payslip: %v", codes)
	}
	p.Net = p.Gross.Add(d("100"))
	lst := p.Gross
	p.Lohnsteuer = &lst
	got := dePayroll.Plausible(slipOf(p))
	if want := strings.Split(checkPayslip(p), ","); !slices.Equal(got, want) || len(got) < 2 {
		t.Errorf("codes %v, want %v", got, want)
	}
}
