package pension

import (
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
)

const sampleInfo = `Deutsche Rentenversicherung Bund
10704 Berlin
Versicherungsnummer 15 220387 M 004
Berlin, 05.05.2026
Renteninformation 2026
Sehr geehrte Frau Muster,
mit dieser Renteninformation erhalten Sie einen Überblick über Ihre bisher erworbenen Anwartschaften.
Rente wegen voller Erwerbsminderung
Wären Sie heute wegen gesundheitlicher Einschränkungen voll erwerbsgemindert, bekämen Sie von uns eine
monatliche Rente von 963,41 Euro.
Höhe Ihrer künftigen Regelaltersrente
Ihre Regelaltersgrenze erreichen Sie am 01.04.2054.
Ihre bereits erreichte Rentenanwartschaft entspräche einer monatlichen Rente von 498,17 Euro.
Sollten bis zum Erreichen der Regelaltersgrenze Beiträge wie im Durchschnitt der letzten fünf Kalenderjahre
gezahlt werden, bekämen Sie von uns ohne Berücksichtigung künftiger Rentenanpassungen eine monatliche Rente
von 1.874,90 Euro.
Beitragszahlungen der letzten fünf Kalenderjahre
Jahr   Ihre Beiträge   Beiträge Arbeitgeber
2021   4.210,40 €   4.210,40 €
2022   4.655,10 €   4.655,10 €
2023   5.120,00 €   5.120,00 €
2024   5.480,75 €   5.480,75 €
2025   5.902,30 €   5.902,30 €
`

const sampleVerlauf = `Deutsche Rentenversicherung
Versicherungsverlauf
Zeitraum                 Art der Zeit
01.10.2006 - 30.09.2010  Hochschulausbildung Georgien
01.04.2013 - 31.12.2018  Pflichtbeitragszeit Beschäftigung 240.000 EUR
01.04.2019 - 31.12.2025  Pflichtbeitragszeit Beschäftigung 520.000,00 EUR
01.06.2022 - 31.07.2022  Arbeitsunfähigkeit Krankengeld
`

func dt(s string) time.Time {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return t
}

func dec(s string) decimal.Decimal { return decimal.RequireFromString(s) }

func eq(t *testing.T, name string, got *decimal.Decimal, want string) {
	t.Helper()
	if got == nil || !got.Equal(dec(want)) {
		t.Errorf("%s = %v, want %s", name, got, want)
	}
}

func TestParseRenteninformation(t *testing.T) {
	p := Parse("Renteninformation 2026", sampleInfo)
	if p.Kind != KindInfo {
		t.Errorf("kind %s", p.Kind)
	}
	eq(t, "entitlement", p.Entitlement, "498.17")
	eq(t, "projected", p.Projected, "1874.90")
	eq(t, "disability", p.Disability, "963.41")
	if p.RetirementOn == nil || !p.RetirementOn.Equal(dt("2054-04-01")) {
		t.Errorf("retirement %v", p.RetirementOn)
	}
	if p.BirthHint == nil || !p.BirthHint.Equal(dt("1987-03-22")) {
		t.Errorf("birth %v", p.BirthHint)
	}
	if p.IssuedOn == nil || !p.IssuedOn.Equal(dt("2026-05-05")) {
		t.Errorf("issued %v", p.IssuedOn)
	}
	if len(p.Contributions) != 5 || p.Contributions[4].Year != 2025 || !p.Contributions[4].Employee.Equal(dec("5902.30")) ||
		!p.Contributions[0].Employer.Equal(dec("4210.40")) {
		t.Errorf("contributions %+v", p.Contributions)
	}
	if !p.Plausible() {
		t.Error("not plausible")
	}
	// A wrong reading (projection below the entitlement) waits for review.
	bad := p
	low := dec("100")
	bad.Projected = &low
	if bad.Plausible() {
		t.Error("implausible accepted")
	}
}

func TestParseVerlaufAndAuskunft(t *testing.T) {
	p := Parse("Scan 2026-03-02", sampleVerlauf)
	if p.Kind != KindVerlauf || len(p.Periods) != 4 {
		t.Fatalf("verlauf %s %+v", p.Kind, p.Periods)
	}
	want := []string{PeriodSchool, PeriodContribution, PeriodContribution, PeriodIllness}
	for i, k := range want {
		if p.Periods[i].Kind != k {
			t.Errorf("period %d kind %s want %s (%s)", i, p.Periods[i].Kind, k, p.Periods[i].Label)
		}
	}
	if p.Periods[0].Country != "GE" {
		t.Errorf("country %q", p.Periods[0].Country)
	}
	eq(t, "earnings", p.Periods[1].Earnings, "240000")
	eq(t, "earnings2", p.Periods[2].Earnings, "520000")
	if !p.Plausible() {
		t.Error("verlauf not plausible")
	}

	a := Parse("", "Rentenauskunft\nSumme aller Entgeltpunkte: 31,2345\nIhre Regelaltersrente beginnt am 01.04.2031.\n")
	if a.Kind != KindAuskunft {
		t.Errorf("kind %s", a.Kind)
	}
	eq(t, "ep", a.Entgeltpunkte, "31.2345")
	if a.RetirementOn == nil || !a.RetirementOn.Equal(dt("2031-04-01")) {
		t.Errorf("retirement %v", a.RetirementOn)
	}
	if empty := Parse("Renteninformation", "kaum lesbar"); empty.Plausible() {
		t.Error("an unreadable letter is plausible")
	}
}

func TestRegularStart(t *testing.T) {
	for _, c := range []struct{ birth, want string }{
		{"1987-03-22", "2054-04-01"},
		{"1987-03-01", "2054-03-01"}, // 67 completed on 28.02.2054
		{"1964-01-01", "2031-01-01"},
		{"1960-03-15", "2026-08-01"}, // 66 + 4 months (§235)
		{"1958-06-10", "2024-07-01"}, // 66
		{"1947-05-20", "2012-07-01"}, // 65 + 1 month
	} {
		if got := regularStart(dt(c.birth)); !got.Equal(dt(c.want)) {
			t.Errorf("born %s: start %s want %s", c.birth, got.Format(time.DateOnly), c.want)
		}
	}
	if ageOn(dt("1999-11-22"), dt("2026-11-21")) != 27 || ageOn(dt("1999-11-23"), dt("2026-11-21")) != 26 {
		t.Error("age")
	}
}

func TestRegime(t *testing.T) {
	for code, want := range map[string]Regime{"PL": RegimeEU, "CH": RegimeEU, "NO": RegimeEU, "GB": RegimeUK, "US": RegimeAgreement,
		"XK": RegimeAgreement, "MD": RegimeAgreement, "CN": RegimePosting, "RU": RegimeNone, "UA": RegimeNone, "KZ": RegimeNone} {
		if got := RegimeOf(code); got != want {
			t.Errorf("%s: %s want %s", code, got, want)
		}
	}
}

func months(from, to string) map[time.Time]decimal.Decimal {
	out := map[time.Time]decimal.Decimal{}
	for m := dt(from); !m.After(dt(to)); m = m.AddDate(0, 1, 0) {
		out[m] = dec("500")
	}
	return out
}

func TestCheckGaps(t *testing.T) {
	v := Parse("", sampleVerlauf).Periods
	pm := months("2025-01-01", "2026-10-01")
	pm[dt("2019-02-01")] = dec("400")
	in := GapInput{Verlauf: v, Cutoff: dt("2025-12-01"), PayrollMonths: pm,
		Contributions: []Contribution{{Year: 2024, Employee: dec("5480.75")}, {Year: 2025, Employee: dec("5902.30")}},
		CertificateRV: map[int]decimal.Decimal{2024: dec("5485.75"), 2025: dec("5100")}, Countries: []string{"PL", "GE"}}
	g := CheckGaps(in)
	kinds := map[string]int{}
	for _, f := range g.Findings {
		kinds[f.Kind]++
	}
	// 2010-10 … 2013-03 between study and work, 2019-01 … 2019-03; payslip 2019-02 not in the Verlauf; 2025
	// contributions off by 802.30 €; Poland not reported (Georgia has no agreement: nothing to report).
	if kinds[FindingVerlaufGap] != 2 || kinds[FindingPayrollMissing] != 1 || kinds[FindingContribution] != 1 ||
		kinds[FindingForeign] != 1 {
		t.Fatalf("findings %+v", g.Findings)
	}
	for _, f := range g.Findings {
		switch f.Kind {
		case FindingVerlaufGap:
			if f.From.Equal(dt("2019-01-01")) && (f.Months != 3 || !f.To.Equal(dt("2019-03-01"))) {
				t.Errorf("gap %+v", f)
			}
		case FindingPayrollMissing:
			if !f.From.Equal(dt("2019-02-01")) || f.Months != 1 {
				t.Errorf("missing %+v", f)
			}
		case FindingContribution:
			if f.Year != 2025 {
				t.Errorf("mismatch %+v", f)
			}
		case FindingForeign:
			if f.Country != "PL" || f.Regime != RegimeEU {
				t.Errorf("foreign %+v", f)
			}
		}
	}
	sig := g.Signature()
	if sig == "" || CheckGaps(in).Signature() != sig {
		t.Error("signature not stable")
	}
	// 2013-04 … 2018-12 (69) + 2019-02 + 2019-04 … 2026-10 (91): contributions known to lifeholder.
	if g.ContributionMonths != 69+1+91 || g.WaitingMonths != g.ContributionMonths {
		t.Errorf("months %d / %d", g.ContributionMonths, g.WaitingMonths)
	}
	in.Reported = true
	in.CertificateRV[2025] = dec("5908")
	if got := CheckGaps(in); len(got.Findings) != 3 || got.Signature() == sig {
		t.Errorf("after report %+v", got.Findings)
	}
	// Without a Verlauf only the yearly totals and countries are checked.
	g = CheckGaps(GapInput{Cutoff: dt("2025-12-01"), PayrollMonths: months("2024-01-01", "2024-12-01"),
		Countries: []string{"US"}})
	if g.HasVerlauf || len(g.Findings) != 1 || g.ContributionMonths != 12 {
		t.Errorf("no verlauf %+v", g)
	}
	if (GapResult{}).Signature() != "" {
		t.Error("empty signature")
	}
}

func TestProject(t *testing.T) {
	p := Parse("Renteninformation 2026", sampleInfo)
	st := &Statement{Kind: KindInfo, IssuedOn: dt("2026-05-05"), Entitlement: p.Entitlement, Projected: p.Projected,
		RetirementOn: p.RetirementOn, Status: StatusParsed}
	prof := DefaultProfile()
	// Statement-based future points: (1874.90 − 498.17) / 40.79 / (339 / 12).
	out := Project(ProjectionInput{Today: dt("2026-11-21"), Profile: prof, Latest: st})
	eq(t, "ep now", out.EPNow, "12.213")
	if out.EPPerYearFrom != FutureStatement || !out.EPPerYear.Equal(dec("1.1947")) {
		t.Errorf("ep/year %s %s", out.EPPerYear, out.EPPerYearFrom)
	}
	if !out.YearsLeft.Equal(dec("28.25")) || out.RetirementFrom != "statement" {
		t.Errorf("years %s from %s", out.YearsLeft, out.RetirementFrom)
	}
	// (12.213 + 1.1947 × 28.25) × 42.52 today's Rentenwert.
	eq(t, "ep at retirement", out.EPAtRetirement, "45.9633")
	eq(t, "gross", out.Gross, "1954.36")
	eq(t, "net", out.Net, "1701.27")
	if out.Target != nil || out.Gap != nil {
		t.Error("no target without pay")
	}

	// Payroll-based: 12 × 785.85 € RV (base 8 450 € a month = BBG) → 101 400 / 51 944.
	rv := make([]decimal.Decimal, 12)
	for i := range rv {
		rv[i] = dec("785.85")
	}
	capital := dec("10000")
	prof.TargetMode, prof.TargetShare = "share", dec("0.8")
	out = Project(ProjectionInput{Today: dt("2026-11-21"), Profile: prof, Latest: st, PayrollRV: rv,
		NetPay: []decimal.Decimal{dec("4000"), dec("4200"), dec("4100")},
		Products: []Product{{Kind: ProductBAV, ExpectedMonthly: ptr(dec("150")), Status: "active"},
			{Kind: ProductRiester, Capital: &capital, MonthlyContribution: ptr(dec("100")), Status: "active"},
			{Kind: ProductOther, Status: "dismissed", ExpectedMonthly: ptr(dec("999"))}}})
	if out.EPPerYearFrom != FuturePayroll || !out.EPPerYear.Equal(dec("1.9521")) {
		t.Errorf("payroll ep %s %s", out.EPPerYear, out.EPPerYearFrom)
	}
	if len(out.Products) != 2 || !out.Products[1].Estimated || out.Products[1].Monthly == nil {
		t.Fatalf("products %+v", out.Products)
	}
	eq(t, "target", out.Target, "3280")
	if out.Gap == nil || !out.Gap.Equal(out.Target.Sub(*out.Total)) {
		t.Errorf("gap %v total %v", out.Gap, out.Total)
	}

	// Manual future points and a fixed target amount; a profile retirement date wins.
	prof.FutureMode, prof.FutureEP = FutureManual, ptr(dec("1"))
	prof.TargetMode, prof.TargetAmount = "amount", ptr(dec("3000"))
	prof.RetirementOn = ptr(dt("2055-01-01"))
	out = Project(ProjectionInput{Today: dt("2026-11-21"), Profile: prof, Latest: st})
	if out.EPPerYearFrom != FutureManual || out.RetirementFrom != "profile" || out.TargetFrom != "amount" {
		t.Errorf("manual %+v", out)
	}
	// Future points known, the points earned so far not (no statement read): no statutory
	// figure, no total and no gap rather than counting the earned points as 0.
	prof = DefaultProfile()
	prof.TargetMode, prof.TargetAmount = "amount", ptr(dec("3000"))
	prof.BirthDate = ptr(dt("1987-03-22"))
	out = Project(ProjectionInput{Today: dt("2026-11-21"), Profile: prof, PayrollRV: rv,
		Products: []Product{{Kind: ProductBAV, ExpectedMonthly: ptr(dec("150")), Status: "active"}}})
	if !out.EPNowUnknown || !out.EPPerYear.IsPositive() {
		t.Fatalf("unknown ep now: %+v", out)
	}
	if out.EPAtRetirement != nil || out.Gross != nil || out.Net != nil || out.Total != nil || out.Gap != nil {
		t.Errorf("figures computed without the earned points: %+v", out)
	}
	if out.Target == nil || !out.ProductsTotal.Equal(dec("150")) {
		t.Errorf("target and products stay known: %+v", out)
	}
	// No Entgeltpunkte known at all (fewer than six payslips, no statement) or future
	// contributions switched off, but products: the statutory pension is unknown, not 0, so
	// there is no total of products alone and no gap against it.
	bav := []Product{{Kind: ProductBAV, ExpectedMonthly: ptr(dec("150")), Status: "active"}}
	for name, in := range map[string]ProjectionInput{
		"few payslips": {Today: dt("2026-11-21"), Profile: prof, PayrollRV: rv[:3], Products: bav},
		"future none": {Today: dt("2026-11-21"), Profile: func() Profile {
			p := prof
			p.FutureMode = FutureNone
			return p
		}(), PayrollRV: rv, Products: bav},
	} {
		out = Project(in)
		if !out.EPNowUnknown || out.EPPerYear.IsPositive() {
			t.Fatalf("%s: unknown ep now: %+v", name, out)
		}
		if out.Total != nil || out.Gap != nil || out.Net != nil {
			t.Errorf("%s: products counted as the whole pension: %+v", name, out)
		}
	}
	// A statement with Entgeltpunkte and products: known, total includes both.
	out = Project(ProjectionInput{Today: dt("2026-11-21"), Profile: prof, Products: bav,
		Latest: &Statement{IssuedOn: dt("2026-06-01"), Entgeltpunkte: ptr(dec("10"))}})
	if out.EPNowUnknown || out.Total == nil || out.Gap == nil {
		t.Errorf("known statement: %+v", out)
	}
	// Nothing known: no figures, no crash.
	out = Project(ProjectionInput{Today: dt("2026-11-21"), Profile: DefaultProfile()})
	if out.Gross != nil || out.Total != nil {
		t.Errorf("empty %+v", out)
	}
}

func TestInfoState(t *testing.T) {
	today := dt("2026-11-21")
	young := dt("2001-01-10")
	if s := infoState(today, &young, nil, nil, true); s.Status != InfoNotYet || !s.EligibleOn.Equal(dt("2028-01-09")) {
		t.Errorf("young %+v", s)
	}
	birth := dt("1987-03-22")
	if s := infoState(today, &birth, nil, nil, true); s.Status != InfoDue || s.NextDue != nil {
		t.Errorf("first %+v", s)
	}
	if s := infoState(today, &birth, nil, nil, false); s.Status != InfoUnknown {
		t.Errorf("nothing known %+v", s)
	}
	sts := []Statement{{Kind: KindInfo, IssuedOn: dt("2025-05-05"), Status: StatusParsed},
		{Kind: KindVerlauf, IssuedOn: dt("2026-10-01"), Status: StatusParsed}}
	if s := infoState(today, &birth, nil, sts, true); s.Status != InfoDue || !s.NextDue.Equal(dt("2026-05-05")) {
		t.Errorf("overdue %+v", s)
	}
	sts[0].IssuedOn = dt("2025-11-01")
	if s := infoState(today, &birth, nil, sts, true); s.Status != InfoOK {
		t.Errorf("within grace %+v", s)
	}
	old := dt("1968-02-01")
	// From 55 the letter still comes every year (every third one a Rentenauskunft, §109 Abs. 1 S. 2).
	if s := infoState(today, &old, nil, sts, true); s.Kind != KindAuskunft || s.IntervalMonths != 12 || s.Status != InfoOK {
		t.Errorf("55+ %+v", s)
	}
	b70 := dt("1970-03-01")
	late := []Statement{{Kind: KindInfo, IssuedOn: dt("2025-06-01"), Status: StatusParsed}}
	if s := infoState(today, &b70, nil, late, true); s.Status != InfoDue || !s.NextDue.Equal(dt("2026-06-01")) ||
		s.Kind != KindAuskunft {
		t.Errorf("55+ overdue %+v", s)
	}
	late = append(late, Statement{Kind: KindAuskunft, IssuedOn: dt("2025-04-01"), Status: StatusParsed})
	if s := infoState(today, &b70, nil, late, true); s.Kind != KindInfo {
		t.Errorf("Auskunft within three years %+v", s)
	}
	// Letters stop at the Regelaltersgrenze (born 1959-07-10: 66 y 2 m, start 1.10.2025) or at the
	// person's own pension start (§109 Abs. 1 S. 4).
	b59 := dt("1959-07-10")
	if s := infoState(today, &b59, nil, late, true); s.Status != InfoEnded {
		t.Errorf("past Regelaltersgrenze %+v", s)
	}
	early := dt("2026-09-01")
	if s := infoState(today, &b70, &early, late, true); s.Status != InfoEnded {
		t.Errorf("pension started %+v", s)
	}
	if reportedUntil(dt("2026-02-10")) != dt("2024-12-01") || reportedUntil(dt("2026-03-01")) != dt("2025-12-01") {
		t.Error("reported until")
	}
	if !strings.HasPrefix(infoKey(nil), "pension.info:") {
		t.Error("key")
	}
}

func TestMarkOtherPerson(t *testing.T) {
	own, spouse := dt("1988-04-02"), dt("1990-11-30")
	sts := []Statement{
		{Kind: KindInfo, IssuedOn: dt("2024-06-01"), Status: StatusParsed, BirthHint: &own},
		{Kind: KindInfo, IssuedOn: dt("2025-06-01"), Status: StatusParsed, BirthHint: &own},
		{Kind: KindInfo, IssuedOn: dt("2025-07-01"), Status: StatusParsed, BirthHint: &spouse},
		{Kind: KindInfo, IssuedOn: dt("2025-08-01"), Status: StatusParsed, BirthHint: &spouse, Edited: true},
		{Kind: KindInfo, IssuedOn: dt("2025-09-01"), Status: StatusManual},
	}
	markOtherPerson(nil, sts)
	if sts[0].otherPerson || sts[1].otherPerson || !sts[2].otherPerson || sts[2].Status != StatusReview || sts[2].counts() ||
		sts[3].otherPerson || sts[4].otherPerson {
		t.Errorf("majority %+v", sts)
	}
	// The profile's birth date wins over the majority.
	for i := range sts {
		sts[i].otherPerson, sts[i].Status = false, StatusParsed
	}
	markOtherPerson(&spouse, sts)
	if !sts[0].otherPerson || !sts[1].otherPerson || sts[2].otherPerson {
		t.Errorf("profile %+v", sts)
	}
	// Nothing to compare with: nothing flagged.
	one := []Statement{{Kind: KindInfo, IssuedOn: dt("2025-06-01"), Status: StatusParsed}}
	markOtherPerson(nil, one)
	if one[0].otherPerson {
		t.Error("no hint")
	}
}

func TestInfoTaskTextCitation(t *testing.T) {
	for _, loc := range []string{"en", "ru"} {
		for _, short := range []bool{true, false} {
			title, notes := infoTaskText(loc, KindInfo, dt("2026-01-01"), true, short)
			if strings.Contains(notes, "(§109 SGB VI)") || !strings.Contains(notes, "§109 Abs. 1 SGB VI") {
				t.Errorf("%s short=%v citation: %s", loc, short, notes)
			}
			if short != strings.Contains(title, "Versicherungsverlauf") {
				t.Errorf("%s short=%v title %q", loc, short, title)
			}
		}
	}
}

func ptr[T any](v T) *T { return &v }
