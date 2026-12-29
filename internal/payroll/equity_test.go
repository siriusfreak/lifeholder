package payroll

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/internal/payroll/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestEquityVestsPure(t *testing.T) {
	owner := uuid.New()
	mk := func(employer string, month time.Month, year int, gross, net, payout string, benefits ...Benefit) Payslip {
		p := slip(employer, year, month, payout)
		p.OwnerID, p.Gross, p.Net, p.Benefits = owner, d(gross), d(net), benefits
		return p
	}
	var slips []Payslip
	for i := range 14 {
		m := time.Month(i%12 + 1)
		slips = append(slips, mk("ACME GmbH", m, 2025+i/12, "6500", "4300", "4000",
			Benefit{Label: "Sachbezug ST+SV frei F F J", Amount: d("50")}))
	}
	// May: the DATEV parse has the RSU line, the LLM copy of the same payslip does not.
	slips = append(slips,
		mk("Abrechnung der Brutto/Netto-Bezüge für Mai 2026", time.May, 2026, "30350", "16200", "1250",
			Benefit{Label: "GWV RSU Zuteilung S E J", Amount: d("23800")}, Benefit{Label: "Sachbezug ST+SV frei F F J", Amount: d("50")}),
		mk("ACME GmbH", time.May, 2026, "30350", "16200", "1250"),
		// December 2025: the Lohnsteuerbescheinigung and another annual document misread as payslips
		// (the year's gross, net 0, no payout): never a vest (review: 130k € of invented basis).
		mk("ACME GmbH", time.December, 2025, "78000", "0", ""),
		mk("ACME GmbH", time.December, 2025, "52000", "0", ""),
		// August 2026: an ESPP purchase line (the benefit is the discount only).
		mk("ACME GmbH", time.August, 2026, "7400", "4800", "4400", Benefit{Label: "Aktien ESPP", Amount: d("900")}),
		// A bonus month pays most of it out: not a vest.
		mk("ACME GmbH", time.June, 2026, "21000", "12000", "11500"),
	)
	got := equityVests(slips)
	if len(got) != 2 {
		t.Fatalf("vests = %+v", got)
	}
	may, aug := got[0], got[1]
	if may.Inferred || !may.Amount.Equal(d("23800")) || may.Label != "GWV RSU Zuteilung" || may.Employer != "ACME GmbH" ||
		may.Kind != "rsu" || len(may.PayslipIDs) != 2 {
		t.Errorf("may = %+v", may)
	}
	if aug.Kind != "purchase" || !aug.Amount.Equal(d("900")) {
		t.Errorf("august = %+v", aug)
	}
	if _, ok := inferredVest(mk("X", time.December, 2025, "78000", "0", ""), d("6500")); ok {
		t.Error("net-0 document inferred as a vest")
	}

	// A month with salary and an unnamed vest: the part above the usual gross.
	big := mk("ACME GmbH", time.August, 2026, "32000", "17000", "9000")
	if v, ok := inferredVest(big, d("6500")); !ok || !v.Equal(d("25500")) {
		t.Errorf("inferred = %s %v", v, ok)
	}
}

// A payslip read by the wage-basis parser keeps the share lines as Payslip.Equity, not as
// benefits: that amount is the vest (once for the month's copies), not the inferred gross excess.
func TestEquityVestsFromParsedEquity(t *testing.T) {
	owner := uuid.New()
	var slips []Payslip
	for m := time.January; m <= time.April; m++ {
		p := slip("ACME GmbH", 2026, m, "4000")
		p.OwnerID, p.Gross, p.Net = owner, d("6500"), d("4300")
		slips = append(slips, p)
	}
	for range 2 {
		p := slip("ACME GmbH", 2026, time.May, "1250")
		eq := d("23800")
		p.OwnerID, p.Gross, p.Net, p.Equity = owner, d("30350"), d("16200"), &eq
		slips = append(slips, p)
	}
	got := equityVests(slips)
	if len(got) != 1 || got[0].Inferred || !got[0].Amount.Equal(d("23800")) || got[0].Kind != "" ||
		len(got[0].PayslipIDs) != 2 {
		t.Fatalf("vests = %+v", got)
	}
}

// The parser keeps the kind of the month's share lines with Payslip.Equity: an ESPP purchase stays a
// purchase (the discount is the whole benefit), an RSU line decides a mixed month.
func TestParsedEquityKind(t *testing.T) {
	for _, tc := range []struct{ lines, kind, amount string }{
		{"2400    GWV ESPP Rabatt                  1.250,00  S  E  J", port.EquityPurchase, "1250"},
		{"2400    GWV RSU Zuteilung                     12.000,00  S  E  J", port.EquityRSU, "12000"},
		{"2400    GWV ESPP Rabatt                  1.250,00  S  E  J\n2401    GWV RSU Zuteilung                     12.000,00  S  E  J", port.EquityRSU, "13250"},
		{"2400    Mitarbeiterbeteiligung           2.000,00  S  E  J", "", "2000"},
	} {
		text := strings.Replace(datevPayslip, "2300    Jobticket geldw. Vorteil             58,00  L  L  J",
			"2300    Jobticket geldw. Vorteil             58,00  L  L  J\n"+tc.lines, 1)
		p, err := ParsePayslip(text)
		if err != nil {
			t.Fatal(err)
		}
		if p.Equity == nil || !p.Equity.Equal(d(tc.amount)) || p.EquityKind != tc.kind {
			t.Errorf("%q: equity %v kind %q", tc.lines, p.Equity, p.EquityKind)
		}
	}
}

// A replaced payslip and one under review feed no vest: the correction's share line counts once.
func TestEquityVestsSkipReplacedAndReview(t *testing.T) {
	owner := uuid.New()
	mk := func(eq string, st SlipStatus, review string) Payslip {
		p := slip("ACME GmbH", 2026, time.May, "1250")
		e := d(eq)
		p.OwnerID, p.Gross, p.Net, p.Equity, p.EquityKind, p.Status, p.Review = owner, d("30000"), d("9000"), &e,
			port.EquityPurchase, st, review
		return p
	}
	got := equityVests([]Payslip{mk("20000", SlipReplaced, ""), mk("21000", SlipCanonical, "")})
	if len(got) != 1 || !got[0].Amount.Equal(d("21000")) || got[0].Kind != port.EquityPurchase {
		t.Fatalf("vests = %+v", got)
	}
	if got := equityVests([]Payslip{mk("21000", SlipCanonical, ReviewNetZero)}); len(got) != 0 {
		t.Fatalf("vests under review = %+v", got)
	}
}

func TestEquityVestsStored(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	text := strings.Replace(datevPayslip, "2300    Jobticket geldw. Vorteil             58,00  L  L  J",
		"2300    Jobticket geldw. Vorteil             58,00  L  L  J\n2400    GWV RSU Zuteilung                     12.000,00  S  E  J", 1)
	text = strings.Replace(text, "Jobticket geldw. Vorteil                     58,00-",
		"Jobticket geldw. Vorteil                     58,00-\n8841 Sell to Cover                          5.000,00", 1)
	doc := addDocument(t, f.db, A, scope.Private, "payslip", text)
	res, err := f.svc.ParseDocument(ctx, A, doc)
	if err != nil {
		t.Fatal(err)
	}
	from, to := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 10, 31, 0, 0, 0, 0, time.UTC)
	vs, err := f.svc.EquityVests(ctx, A, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if len(vs) != 1 || vs[0].PayslipID != res.RecordID || vs[0].DocumentID != doc || !vs[0].Amount.Equal(d("12000")) ||
		vs[0].PersonID != A.UserID || vs[0].Visibility != scope.Private || vs[0].Kind != port.EquityRSU ||
		vs[0].SoldToCover == nil || !vs[0].SoldToCover.Equal(d("5000")) {
		t.Fatalf("vests = %+v", vs)
	}
	// Outside the range, or for the spouse (private payslip): nothing.
	if vs, _ := f.svc.EquityVests(ctx, A, from, time.Date(2026, 9, 30, 0, 0, 0, 0, time.UTC)); len(vs) != 0 {
		t.Errorf("range = %+v", vs)
	}
	if vs, _ := f.svc.EquityVests(ctx, B, from, to); len(vs) != 0 {
		t.Errorf("spouse = %+v", vs)
	}
	if _, err := f.svc.EquityVests(ctx, A, to, from); err == nil {
		t.Error("inverted range accepted")
	}
}
