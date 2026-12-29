package tax

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

func ud(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }

// recipient is a confirmed parent abroad who need not work (exemption keeps Erwerbsobliegenheit out
// unless a test sets a birth year), without own income, assets checked.
func recipient(country string) UnterhaltRecipient {
	return UnterhaltRecipient{ID: uuid.New(), Label: "Mutter", Status: RecipientConfirmed, Relation: RelParent,
		Country: country, BirthYear: 1948, AssetsOK: ptr(true)}
}

func pay(r UnterhaltRecipient, date time.Time, amount string) UnterhaltPayment {
	id := uuid.New()
	return UnterhaltPayment{ID: uuid.New(), RecipientID: r.ID, TransactionID: &id, BookingDate: date, AmountEUR: dec(amount),
		Channel: ChannelBank, Source: "detected"}
}

func upays(r UnterhaltRecipient, year int, from, to time.Month, amount string) []UnterhaltPayment {
	var out []UnterhaltPayment
	for m := from; m <= to; m++ {
		out = append(out, pay(r, ud(year, m, 1), amount))
	}
	return out
}

func unterhaltIn(year int, rs []UnterhaltRecipient, ps []UnterhaltPayment, years ...UnterhaltYear) UnterhaltInput {
	up, _ := UnterhaltParamsFor(year)
	p, _ := ParamsFor(year)
	in := UnterhaltInput{Year: year, Params: up, ANP: p.ArbeitnehmerPauschbetrag.Value, Recipients: rs, Payments: ps,
		Years: map[uuid.UUID]UnterhaltYear{}}
	for _, y := range years {
		in.Years[y.RecipientID] = y
	}
	return in
}

// The worked examples of the BMF letters of 15.10.2025 (Ausland: Beispiele 3–13; Allgemein:
// Beispiel 1), 2025 values, and their 2026 counterparts with the Grundfreibetrag 12,348 €.
func TestComputeUnterhaltBMFExamples(t *testing.T) {
	type want struct{ hoechst, reduction, cap, deductible, final string }
	cases := []struct {
		name string
		in   func() UnterhaltInput
		want want
	}{
		{"Beispiel 5: Juni–Dezember 800 €, Ländergruppe 1 → 7/12", func() UnterhaltInput {
			m := recipient("FR")
			return unterhaltIn(2025, []UnterhaltRecipient{m}, upays(m, 2025, time.June, time.December, "800"))
		}, want{"7056", "0", "7056", "5600", "5600"}},
		{"Beispiel 8: Ländergruppe 2, Februar 1.200 + November 2.000 → 11/12 von 9.072", func() UnterhaltInput {
			v := recipient("PL")
			v.Exemption = ExemptIllness
			v.BirthYear = 0
			return unterhaltIn(2025, []UnterhaltRecipient{v},
				[]UnterhaltPayment{pay(v, ud(2025, 2, 10), "1200"), pay(v, ud(2025, 11, 10), "2000")})
		}, want{"8316", "0", "8316", "3200", "3200"}},
		{"Beispiel 9: einmalig Juli 7.000 → 6/12", func() UnterhaltInput {
			m := recipient("AT")
			return unterhaltIn(2025, []UnterhaltRecipient{m}, []UnterhaltPayment{pay(m, ud(2025, 7, 15), "7000")})
		}, want{"6048", "0", "6048", "6048", "6048"}},
		{"Beispiel 10: Februar, Juni, August, November je 3.000 → 11/12", func() UnterhaltInput {
			m := recipient("AT")
			return unterhaltIn(2025, []UnterhaltRecipient{m}, []UnterhaltPayment{pay(m, ud(2025, 2, 1), "3000"),
				pay(m, ud(2025, 6, 1), "3000"), pay(m, ud(2025, 8, 1), "3000"), pay(m, ud(2025, 11, 1), "3000")})
		}, want{"11088", "0", "11088", "11088", "11088"}},
		{"Beispiel 11: Ländergruppe 3 (TR), Wertstellung 23.12. → 1/12 von 6.048", func() UnterhaltInput {
			m := recipient("TR")
			return unterhaltIn(2025, []UnterhaltRecipient{m}, []UnterhaltPayment{pay(m, ud(2025, 12, 23), "3000")})
		}, want{"504", "0", "504", "504", "504"}},
		{"Beispiel 12: Eltern, Ländergruppe 2, April + September je 750, Bezüge 1.000 / Rente 1.440", func() UnterhaltInput {
			v, m := recipient("PL"), recipient("PL")
			v.HouseholdGroup, m.HouseholdGroup = "eltern", "eltern"
			return unterhaltIn(2025, []UnterhaltRecipient{v, m},
				[]UnterhaltPayment{pay(v, ud(2025, 4, 3), "750"), pay(m, ud(2025, 9, 6), "750")},
				UnterhaltYear{RecipientID: v.ID, IncomeEUR: dec("1000"), IncomeKind: IncomeBusiness},
				UnterhaltYear{RecipientID: m.ID, IncomeEUR: dec("1440"), IncomeKind: IncomePension})
		}, want{"13608", "916", "12692", "1500", "1500"}},
		{"Beispiel 3: vier Töchter je 3.600 → 12.096 / 4", func() UnterhaltInput {
			v := recipient("FR")
			return unterhaltIn(2025, []UnterhaltRecipient{v}, upays(v, 2025, time.January, time.December, "300"),
				UnterhaltYear{RecipientID: v.ID, CoPayersEUR: dec("10800")})
		}, want{"12096", "0", "3024", "3024", "3024"}},
		{"Beispiel 4: Tochter D in Frankreich zählt als Bezug (3.600 − 180 − 624)", func() UnterhaltInput {
			v := recipient("FR")
			return unterhaltIn(2025, []UnterhaltRecipient{v}, upays(v, 2025, time.January, time.December, "300"),
				UnterhaltYear{RecipientID: v.ID, CoPayersEUR: dec("7200"), IncomeEUR: dec("3600"), IncomeKind: IncomeOther})
		}, want{"12096", "2796", "3100", "3100", "3100"}},
		{"2026: Beispiel 5 mit Grundfreibetrag 12.348 → 7/12 = 7.203", func() UnterhaltInput {
			m := recipient("FR")
			return unterhaltIn(2026, []UnterhaltRecipient{m}, upays(m, 2026, time.June, time.December, "1200"))
		}, want{"7203", "0", "7203", "7203", "7203"}},
		{"2026: Ukraine (Ländergruppe 4) ganzjährig → 3.087", func() UnterhaltInput {
			m := recipient("UA")
			return unterhaltIn(2026, []UnterhaltRecipient{m}, upays(m, 2026, time.January, time.December, "500"))
		}, want{"3087", "0", "3087", "3087", "3087"}},
		{"2026: Kasachstan (Ländergruppe 3) ganzjährig, Rente 2.400 → 6.174 − (2.118 − 312)", func() UnterhaltInput {
			m := recipient("KZ")
			return unterhaltIn(2026, []UnterhaltRecipient{m}, upays(m, 2026, time.January, time.December, "600"),
				UnterhaltYear{RecipientID: m.ID, IncomeEUR: dec("2400"), IncomeKind: IncomePension})
		}, want{"6174", "1806", "4368", "4368", "4368"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := ComputeUnterhalt(tc.in())
			if len(res.Groups) != 1 {
				t.Fatalf("groups = %d", len(res.Groups))
			}
			g := res.Groups[0]
			for _, c := range []struct {
				name      string
				got, want decimal.Decimal
			}{{"hoechst", g.Hoechst, dec(tc.want.hoechst)}, {"reduction", g.Reduction, dec(tc.want.reduction)},
				{"cap", g.Cap, dec(tc.want.cap)}, {"deductible", g.Deductible, dec(tc.want.deductible)},
				{"final", g.Final, dec(tc.want.final)}} {
				if !c.got.Equal(c.want) {
					t.Errorf("%s = %s, want %s", c.name, c.got, c.want)
				}
			}
		})
	}
}

// Beispiel 13 (Ausland): 8,400 € to a household of four (wife, child with Kindergeld, parents-in-law);
// the parents-in-law's 4,200 € are capped by the Opfergrenze: 16,450 € net, 32 % − 5 (wife) − 5
// (child) = 22 % → 3,619 €.
func TestUnterhaltOpfergrenzeBeispiel13(t *testing.T) {
	sv, sm := recipient("TR"), recipient("TR")
	sv.Relation, sm.Relation = RelParentInLaw, RelParentInLaw
	sv.HouseholdGroup, sm.HouseholdGroup = "schwiegereltern", "schwiegereltern"
	sv.HouseholdSize = 4
	in := unterhaltIn(2025, []UnterhaltRecipient{sv, sm}, upays(sv, 2025, time.January, time.December, "700"))
	in.NetIncome, in.Married, in.Children = ptr(dec("16450")), true, 1
	res := ComputeUnterhalt(in)
	g := res.Groups[0]
	if !g.PaidEligible.Equal(dec("4200")) || !g.Deductible.Equal(dec("4200")) {
		t.Fatalf("paid eligible %s deductible %s, want 4200", g.PaidEligible, g.Deductible)
	}
	if !res.OpferPct.Equal(dec("22")) || !res.OpferCap.Equal(dec("3619")) || !res.OpferCapped {
		t.Fatalf("opfer %s%% cap %v capped %v", res.OpferPct, res.OpferCap, res.OpferCapped)
	}
	if !res.Total.Equal(dec("3619")) || !g.Final.Equal(dec("3619")) {
		t.Fatalf("total %s final %s, want 3619", res.Total, g.Final)
	}
}

// Allgemeine Hinweise Beispiel 1: single, son without Kindergeld, KV/PV 1,200 € → 13,296 € cap;
// net 15,000 € → 30 % = 4,500 €.
func TestUnterhaltAllgemeinBeispiel1(t *testing.T) {
	b := recipient("DE")
	b.Relation = RelChild
	in := unterhaltIn(2025, []UnterhaltRecipient{b}, upays(b, 2025, time.January, time.December, "600"),
		UnterhaltYear{RecipientID: b.ID, KVPVEUR: dec("1200")})
	in.NetIncome = ptr(dec("15000"))
	res := ComputeUnterhalt(in)
	g := res.Groups[0]
	if !g.Hoechst.Equal(dec("13296")) {
		t.Fatalf("hoechst %s, want 13296", g.Hoechst)
	}
	if !res.OpferCap.Equal(dec("4500")) || !res.Total.Equal(dec("4500")) {
		t.Fatalf("cap %v total %s, want 4500", res.OpferCap, res.Total)
	}
}

func TestOpfergrenze(t *testing.T) {
	up, _ := UnterhaltParamsFor(2025)
	cases := []struct {
		net      string
		married  bool
		children int
		pct, cap string
	}{
		{"16450", true, 1, "22", "3619"},
		{"15000", false, 0, "30", "4500"},
		{"60000", true, 0, "45", "27000"}, // 50 % at most, then − 5
		{"60000", true, 6, "25", "15000"}, // cuts at most 25 points
		{"499", false, 0, "0", "0"},
	}
	for _, c := range cases {
		pct, cap := Opfergrenze(up, dec(c.net), c.married, c.children)
		if !pct.Equal(dec(c.pct)) || !cap.Equal(dec(c.cap)) {
			t.Errorf("%s married=%v children=%d: %s %% %s, want %s %% %s", c.net, c.married, c.children, pct, cap, c.pct, c.cap)
		}
	}
}

func TestRegelaltersgrenzeMonth(t *testing.T) {
	cases := []struct{ born, year, want int }{
		{1946, 2025, 1},  // 65 long ago
		{1958, 2025, 1},  // 66 in Dec 2024 → from January 2025
		{1959, 2025, 13}, // 66 + 2 months: March 2026
		{1959, 2026, 3},
		{1960, 2026, 13}, // 66 + 4 months: May 2027
		{1964, 2031, 13}, // 67 in December 2031
		{1964, 2032, 1},
		{0, 2025, 13},
	}
	for _, c := range cases {
		if got := RegelaltersgrenzeMonth(c.born, c.year); got != c.want {
			t.Errorf("born %d in %d: %d, want %d", c.born, c.year, got, c.want)
		}
	}
}

func TestComputeUnterhaltStates(t *testing.T) {
	full := func(r UnterhaltRecipient) UnterhaltInput {
		return unterhaltIn(2025, []UnterhaltRecipient{r}, upays(r, 2025, time.January, time.December, "500"))
	}
	cases := []struct {
		name   string
		mod    func(*UnterhaltRecipient)
		state  string
		reason string
		final  string
	}{
		{"sibling is not unterhaltsberechtigt", func(r *UnterhaltRecipient) { r.Relation = RelSibling }, RecipBlocked, "relation", "0"},
		{"Kindergeld blocks", func(r *UnterhaltRecipient) { r.Relation, r.Kindergeld = RelChild, true }, RecipBlocked, "kindergeld", "0"},
		{"assets above 15,500 €", func(r *UnterhaltRecipient) { r.AssetsOK = ptr(false) }, RecipBlocked, "assets", "0"},
		{"working age without a reason", func(r *UnterhaltRecipient) { r.BirthYear = 1970 }, RecipBlocked, "erwerb", "0"},
		{"working age with a disability", func(r *UnterhaltRecipient) { r.BirthYear, r.Exemption = 1970, ExemptDisability },
			RecipEligible, "", "6000"},
		{"relation not answered", func(r *UnterhaltRecipient) { r.Relation = RelUnknown }, RecipPending, "relation", "0"},
		{"assets not answered", func(r *UnterhaltRecipient) { r.AssetsOK = nil }, RecipPending, "assets", "0"},
		{"country not in the table", func(r *UnterhaltRecipient) { r.Country = "PS" }, RecipPending, "country", "0"},
		{"country chosen by hand", func(r *UnterhaltRecipient) { r.Country, r.Laendergruppe = "PS", 3 }, RecipEligible, "", "6000"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := recipient("TR")
			c.mod(&r)
			res := ComputeUnterhalt(full(r))
			g := res.Groups[0]
			if p := g.Persons[0]; p.State != c.state || p.Reason != c.reason {
				t.Fatalf("state %s/%s, want %s/%s", p.State, p.Reason, c.state, c.reason)
			}
			if !g.Final.Equal(dec(c.final)) {
				t.Fatalf("final %s, want %s", g.Final, c.final)
			}
		})
	}
	// Assume counts a pending person as eligible (the potential amount of a hint).
	r := recipient("TR")
	r.Relation = RelUnknown
	in := full(r)
	in.Assume = true
	if g := ComputeUnterhalt(in).Groups[0]; !g.Final.Equal(dec("6000")) || !g.Pending {
		t.Fatalf("assumed final %s pending %v", g.Final, g.Pending)
	}
	// Erwerbsobliegenheit until the Regelaltersgrenze: born 1959 counts from March 2026.
	r = recipient("TR")
	r.BirthYear = 1959
	in = unterhaltIn(2026, []UnterhaltRecipient{r}, upays(r, 2026, time.January, time.December, "1000"))
	g := ComputeUnterhalt(in).Groups[0]
	if p := g.Persons[0]; p.FromMonth != 3 || p.Months != 10 || !g.Hoechst.Equal(dec("5145")) || !g.Final.Equal(dec("5145")) {
		t.Fatalf("from %d months %d hoechst %s final %s", p.FromMonth, p.Months, g.Hoechst, g.Final)
	}
}

// From VZ 2025 cash and e-wallet payments do not count (§33a Abs. 1 S. 12; BMF Rn. 19); an excluded
// payment is the owner's own decision and is not reported as cash.
func TestUnterhaltCashNotCounted(t *testing.T) {
	m := recipient("TR")
	cash := pay(m, ud(2025, 3, 1), "2000")
	cash.Channel, cash.TransactionID, cash.Source = ChannelCash, nil, "manual"
	wallet := pay(m, ud(2025, 5, 1), "300")
	wallet.Channel = ChannelEWallet
	off := pay(m, ud(2025, 6, 1), "999")
	off.Excluded = true
	in := unterhaltIn(2025, []UnterhaltRecipient{m}, []UnterhaltPayment{cash, wallet, off, pay(m, ud(2025, 10, 1), "1000")})
	g := ComputeUnterhalt(in).Groups[0]
	if !g.Paid.Equal(dec("1000")) || !g.Excluded.Equal(dec("2300")) || !g.ExcludedCash {
		t.Fatalf("paid %s excluded %s cash %v", g.Paid, g.Excluded, g.ExcludedCash)
	}
	// Months from October (the first counted transfer), Ländergruppe 3: 6,048 × 3/12 = 1,512.
	if p := g.Persons[0]; p.FromMonth != 10 || !g.Hoechst.Equal(dec("1512")) || !g.Final.Equal(dec("1000")) {
		t.Fatalf("from %d hoechst %s final %s", p.FromMonth, g.Hoechst, g.Final)
	}
}

// The parameters agree with the tariff's Grundfreibetrag and params_extra.go, and the Ländergruppen
// of the BMF letter of 02.12.2025 hold for the countries the roadmap names.
func TestUnterhaltParams(t *testing.T) {
	for _, y := range []int{2025, 2026} {
		up, ok := UnterhaltParamsFor(y)
		p, _ := ParamsFor(y)
		x, _ := ExtraParamsFor(y)
		if !ok || !up.Hoechstbetrag.Value.Equal(decimal.NewFromInt(p.Tariff.Grundfreibetrag)) ||
			!up.Hoechstbetrag.Value.Equal(x.UnterhaltHoechstbetrag.Value) {
			t.Fatalf("%d: Höchstbetrag %s, Grundfreibetrag %d", y, up.Hoechstbetrag.Value, p.Tariff.Grundfreibetrag)
		}
		for c, g := range map[string]int{"RU": 3, "KZ": 3, "UA": 4, "BY": 3, "TR": 3, "PL": 2, "RO": 2, "ES": 1, "CY": 1,
			"SA": 1, "US": 1, "DE": 1, "UZ": 4, "KG": 4, "GE": 3, "AM": 3, "XX": 0} {
			if got := up.Laendergruppe(c); got != g {
				t.Errorf("%d %s: group %d, want %d", y, c, got, g)
			}
		}
	}
	if _, ok := UnterhaltParamsFor(2024); ok {
		t.Fatal("2024 has no parameters")
	}
	seen := map[string]int{}
	for c, g := range laendergruppen2025 {
		if len(c) != 2 || g < 1 || g > 4 {
			t.Fatalf("bad entry %q → %d", c, g)
		}
		seen[c]++
	}
}

// Review regressions of the calculation.
func TestComputeUnterhaltRegressions(t *testing.T) {
	net := dec("60000")
	t.Run("KV/PV of two persons never exceeds what was paid", func(t *testing.T) {
		v, m := recipient("FR"), recipient("FR")
		v.HouseholdGroup, m.HouseholdGroup = "eltern", "eltern"
		in := unterhaltIn(2025, []UnterhaltRecipient{v, m}, []UnterhaltPayment{pay(v, ud(2025, 1, 10), "1500")},
			UnterhaltYear{RecipientID: v.ID, KVPVEUR: dec("1000")}, UnterhaltYear{RecipientID: m.ID, KVPVEUR: dec("1000")})
		in.NetIncome = &net
		g := ComputeUnterhalt(in).Groups[0]
		if !g.PaidEligible.Equal(dec("1500")) || !g.Final.Equal(dec("1500")) {
			t.Fatalf("paid eligible %s final %s, want 1500 (paid 1500)", g.PaidEligible, g.Final)
		}
	})
	t.Run("an earlier transfer covers the months after the Regelaltersgrenze", func(t *testing.T) {
		// Born 1959: Regelaltersgrenze in March 2026. January 3,000 covers January–June, of which
		// March–June (4/6 = 2,000) count; July 3,000 counts fully (BMF Ausland Rn. 26, 28).
		r := recipient("TR")
		r.BirthYear = 1959
		in := unterhaltIn(2026, []UnterhaltRecipient{r},
			[]UnterhaltPayment{pay(r, ud(2026, 1, 10), "3000"), pay(r, ud(2026, 7, 10), "3000")})
		in.NetIncome = &net
		g := ComputeUnterhalt(in).Groups[0]
		if p := g.Persons[0]; p.FromMonth != 3 || p.Months != 10 || !g.Hoechst.Equal(dec("5145")) || !g.Final.Equal(dec("5000")) {
			t.Fatalf("from %d months %d hoechst %s final %s", p.FromMonth, p.Months, g.Hoechst, g.Final)
		}
	})
	t.Run("own incomes are pooled only within a couple", func(t *testing.T) {
		// Mother without income and grandmother with a 3,000 € pension in one household: the
		// grandmother's income is reduced on its own (3,000 − 102 − 180 − 624 = 2,094).
		mo, gm := recipient("FR"), recipient("FR")
		gm.Relation = RelGrandparent
		mo.HouseholdGroup, gm.HouseholdGroup = "haus", "haus"
		in := unterhaltIn(2025, []UnterhaltRecipient{mo, gm}, upays(mo, 2025, time.January, time.December, "2000"),
			UnterhaltYear{RecipientID: gm.ID, IncomeEUR: dec("3000"), IncomeKind: IncomePension})
		in.NetIncome = &net
		if g := ComputeUnterhalt(in).Groups[0]; !g.Reduction.Equal(dec("2094")) {
			t.Fatalf("reduction %s, want 2094", g.Reduction)
		}
	})
	t.Run("unknown net income blocks the amount (Opfergrenze is mandatory)", func(t *testing.T) {
		r := recipient("TR")
		in := unterhaltIn(2025, []UnterhaltRecipient{r}, upays(r, 2025, time.January, time.December, "1000"))
		res := ComputeUnterhalt(in)
		if g := res.Groups[0]; !res.NetMissing || !g.NetMissing || !g.Pending {
			t.Fatalf("net missing %v / group %+v", res.NetMissing, g)
		}
		in.NetIncome = &net
		if g := ComputeUnterhalt(in).Groups[0]; g.Pending || !g.Final.Equal(dec("6048")) {
			t.Fatalf("with a net income: %+v", g)
		}
	})
}
