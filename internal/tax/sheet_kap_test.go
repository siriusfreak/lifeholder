package tax

import (
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// TestSheetKennzahlenAnlageKAP2025 pins the Anlage KAP 2025 Kennzahlen (Person A / Person B) to
// the Vordruck 2025AnlKAP051–053 (sheet_kz.go) and what is marked verified.
func TestSheetKennzahlenAnlageKAP2025(t *testing.T) {
	want := map[string]struct {
		a, b string
		ver  bool
	}{
		"guenstiger": {"201", "401", true}, "ueberpruefung": {"202", "402", true},
		"ertraege_inland": {"210", "410", true}, "aktiengewinne_inland": {"212", "412", true},
		"aktienverluste": {"216", "416", true}, "sparer_genutzt": {"217", "417", true},
		"ertraege_ausland": {"234", "434", false}, "aktiengewinne_ausland": {"232", "432", true},
		"aktienverluste_ausland": {"236", "436", true},
		"kapest":                 {"280", "480", true}, "soli_kap": {"281", "481", true}, "kist_kap": {"282", "482", true},
		"auslaendische_steuer_angerechnet": {"283", "483", false}, "auslaendische_steuer": {"284", "484", true},
	}
	got := map[string]string{}
	for _, f := range fieldsByYear[2025] {
		if f.form == FormKAP {
			got[f.key] = f.kz
		}
	}
	for k, w := range want {
		if got[k] != w.a {
			t.Errorf("Anlage KAP 2025 %s: Kz %q, want %q", k, got[k], w.a)
		}
		info, ok := kz2025[FormKAP][k]
		if !ok || info.b != w.b || info.ver != w.ver {
			t.Errorf("Anlage KAP 2025 %s: kz2025 %+v (present %v), want %s verified %v", k, info, ok, w.b, w.ver)
		}
	}
	for k := range got {
		if _, ok := want[k]; !ok {
			t.Errorf("Anlage KAP 2025 %s (Kz %s): not pinned here", k, got[k])
		}
	}
}

func lineValue(sh Sheet, form Form, person uuid.UUID, field string) (decimal.Decimal, bool) {
	for _, l := range sh.Lines {
		if l.Form == form && l.Field == field && samePerson(l.Person, &person) {
			d, err := decimal.NewFromString(l.Value)
			return d, err == nil
		}
	}
	return decimal.Zero, false
}

// TestSheetKAPConsistency: every «darin enthalten» line stays inside its parent line, and the
// withheld taxes are three lines with their own Kennzahlen.
func TestSheetKAPConsistency(t *testing.T) {
	s := withWages(snapshot(2025), employee(ownerID, "60000", scope.Household), employee(spouseID, "40000", scope.Household))
	s.Year.Assessment = ChoiceJoint
	s.Facts.Capital = []BrokerYear{
		// Share gains 900 net, other losses 700 set off against them: Zeile 7 = 200.
		{UserID: ownerID, Broker: "Bank", Income: dec("200"), StockGains: dec("900"), KapESt: dec("0"),
			Visibility: scope.Household},
		{UserID: ownerID, Broker: "Bank 2", Income: dec("1500"), StockGains: dec("400"), KapESt: dec("125"),
			Soli: dec("6.87"), KiSt: dec("0"), AllowanceUsed: dec("1000"), Visibility: scope.Household},
		// Foreign: dividends 100, share gains 50 and losses 400 (Income keeps the share loss out).
		{UserID: spouseID, Broker: "Foreign", Foreign: true, Income: dec("100"), StockGains: dec("50"),
			StockLossesGross: dec("400"), StockNet: dec("-350"), StockLosses: dec("350"), Visibility: scope.Household},
	}
	sh := BuildSheet(NewRuleContext(s), nil)

	z7, _ := lineValue(sh, FormKAP, ownerID, "ertraege_inland")
	z8, _ := lineValue(sh, FormKAP, ownerID, "aktiengewinne_inland")
	if !z7.Equal(dec("1700")) || !z8.Equal(dec("600")) || z8.GreaterThan(z7) {
		t.Errorf("Zeile 7 %s, Zeile 8 %s: want 1700 / 600 (200 + 400)", z7, z8)
	}
	z19, _ := lineValue(sh, FormKAP, spouseID, "ertraege_ausland")
	z20, _ := lineValue(sh, FormKAP, spouseID, "aktiengewinne_ausland")
	z23, _ := lineValue(sh, FormKAP, spouseID, "aktienverluste_ausland")
	if !z19.Equal(dec("-250")) || !z20.Equal(dec("50")) || !z23.Equal(dec("400")) {
		t.Errorf("Zeilen 19/20/23: %s / %s / %s, want -250 / 50 / 400", z19, z20, z23)
	}
	if z20.Sub(z23).GreaterThan(z19) {
		t.Errorf("Zeile 19 %s does not contain the share result %s", z19, z20.Sub(z23))
	}

	kz := map[string]string{}
	for _, f := range []string{"kapest", "soli_kap", "kist_kap"} {
		l := line(t, sh, FormKAP, &ownerID, f)
		kz[f] = l.Kz
	}
	if kz["kapest"] != "280" || kz["soli_kap"] != "281" || kz["kist_kap"] != "282" {
		t.Errorf("withheld tax Kennzahlen %v", kz)
	}
	if v, _ := lineValue(sh, FormKAP, ownerID, "kapest"); !v.Equal(dec("125")) {
		t.Errorf("Kz 280 %s, want 125", v)
	}
	if v, _ := lineValue(sh, FormKAP, ownerID, "soli_kap"); !v.Equal(dec("6.87")) {
		t.Errorf("Kz 281 %s, want 6.87", v)
	}
}

// TestSplitWithheld: a total-only withholding becomes KapESt, Soli and KiSt by the statutory rates.
func TestSplitWithheld(t *testing.T) {
	persons := []Person{{UserID: ownerID, Church: ChurchNone}, {UserID: spouseID, Church: ChurchRk, State: "BY"}}
	in := []BrokerYear{
		{UserID: ownerID, Broker: "CSV", WithheldCombined: dec("105.50")},
		{UserID: spouseID, Broker: "CSV", WithheldCombined: dec("113.50")},
		{UserID: ownerID, Broker: "Bank", KapESt: dec("10"), Soli: dec("0.55")},
	}
	out := SplitWithheld(persons, in)
	for i, w := range []struct{ kap, soli, kist string }{{"100.00", "5.50", "0"}, {"100.00", "5.50", "8.00"}, {"10", "0.55", "0"}} {
		b := out[i]
		if !b.KapESt.Equal(dec(w.kap)) || !b.Soli.Equal(dec(w.soli)) || !b.KiSt.Equal(dec(w.kist)) || !b.WithheldCombined.IsZero() {
			t.Errorf("%d: %s / %s / %s (combined %s), want %s / %s / %s", i, b.KapESt, b.Soli, b.KiSt, b.WithheldCombined, w.kap, w.soli, w.kist)
		}
		if b.WithheldDerived != (i < 2) {
			t.Errorf("%d: derived %v", i, b.WithheldDerived)
		}
	}
	// The parts add up to the total whatever the rounding.
	k, s, c := splitCombined(dec("122.73"), decimal.Zero)
	if !k.Add(s).Add(c).Equal(dec("122.73")) || !s.Equal(dec("6.40")) {
		t.Errorf("122.73 split %s / %s / %s", k, s, c)
	}
	if again := SplitWithheld(persons, out); !again[1].KapESt.Equal(out[1].KapESt) {
		t.Errorf("not idempotent: %s", again[1].KapESt)
	}
	if in[0].KapESt.IsPositive() {
		t.Error("input changed")
	}
}

// TestCapitalRefundRequiresReview: the estimate refunds withholding only where the sheet asks the
// Finanzamt to re-assess it (Anlage KAP Zeile 5, Kz 202/402) or the Günstigerprüfung is requested.
func TestCapitalRefundRequiresReview(t *testing.T) {
	s := withWages(snapshot(2025), employee(ownerID, "60000", scope.Household), employee(spouseID, "40000", scope.Household))
	s.Year.Assessment = ChoiceJoint
	// No Freistellungsauftrag at the spouse's broker: 400 taxed although the Pauschbetrag covers
	// it; the owner's 1,000 above the own Pauschbetrag taxed exactly, but the joint pool (§20
	// Abs. 9 S. 2) covers 600 of it: both get money back only through Zeile 5.
	spouseBroker := BrokerYear{UserID: spouseID, Broker: "Broker", Income: dec("400"), KapESt: dec("100"), Soli: dec("5.50"),
		Evidence: []EvidenceKey{{Kind: "broker_event", ID: uuid.New()}}, Visibility: scope.Household}
	ownerBank := BrokerYear{UserID: ownerID, Broker: "Bank", Income: dec("2000"), KapESt: dec("250"), Soli: dec("13.75"),
		AllowanceUsed: dec("1000"), Visibility: scope.Household}
	s.Facts.Capital = []BrokerYear{spouseBroker, ownerBank}

	check := func(name string, s Snapshot, want map[uuid.UUID]string) {
		t.Helper()
		rc := NewRuleContext(s)
		v := rc.Result.Chosen(rc.Choice())
		sh := BuildSheet(rc, nil)
		for _, pt := range v.PerPerson {
			kz, ok := "", false
			for _, l := range sh.Lines {
				if l.Form == FormKAP && l.Field == "ueberpruefung" && samePerson(l.Person, &pt.UserID) {
					kz, ok = l.Kz, l.Value == "ja" && l.KzVerified
				}
			}
			if kz != want[pt.UserID] || ok != (want[pt.UserID] != "") || pt.CapitalReview != ok {
				t.Errorf("%s %s: Zeile 5 Kz %q (%v), review %v, want %q", name, pt.UserID, kz, ok, pt.CapitalReview, want[pt.UserID])
			}
			// Every refund the estimate counts is requested on the sheet.
			if pt.CapitalWithheld.GreaterThan(pt.CapitalTax) && !ok {
				t.Errorf("%s %s: refund %s counted without Zeile 5", name, pt.UserID, pt.CapitalWithheld.Sub(pt.CapitalTax))
			}
		}
	}
	check("joint", s, map[uuid.UUID]string{spouseID: "402", ownerID: "202"})

	// Only the owner's bank, assessed separately (no pool), the Freistellungsauftrag used and the
	// rest taxed exactly: nothing to re-assess.
	s.Year.Assessment = ChoiceSeparate
	s.Facts.Capital = []BrokerYear{ownerBank}
	check("exact", s, map[uuid.UUID]string{})

	// A sub-euro difference is rounding, not a refund: no request and none counted.
	ownerBank.KapESt, ownerBank.Soli = dec("250.40"), dec("13.77")
	s.Facts.Capital = []BrokerYear{ownerBank}
	check("rounding", s, map[uuid.UUID]string{})
	rc := NewRuleContext(s)
	for _, pt := range rc.Result.Chosen(rc.Choice()).PerPerson {
		if pt.UserID == ownerID && !pt.CapitalTax.Equal(dec("264.17")) {
			t.Errorf("rounding: capital tax %s, want the withholding 264.17", pt.CapitalTax)
		}
	}
}

// A split withholding cites, on each line, the rate it was split by: Kz 280 the KapESt rate
// (§43a EStG), Kz 281 the Soli (§4 SolZG), Kz 282 the Kirchensteuer (§51a EStG, Landes-KiStG).
func TestSheetKAPDerivedCites(t *testing.T) {
	s := withWages(snapshot(2025), employee(ownerID, "60000", scope.Household))
	s.Persons[0].Church, s.Persons[0].State = ChurchRk, "BE"
	s.Facts.Capital = SplitWithheld(s.Persons, []BrokerYear{{UserID: ownerID, Broker: "CSV", Income: dec("2000"),
		WithheldCombined: dec("268.75"), Visibility: scope.Household}})
	sh := BuildSheet(NewRuleContext(s), nil)
	law := func(field string) []string {
		var out []string
		for _, c := range line(t, sh, FormKAP, &ownerID, field).Sources {
			if c.Kind == "law" {
				out = append(out, c.Label)
			}
		}
		return out
	}
	has := func(labels []string, part string) bool {
		return slices.ContainsFunc(labels, func(l string) bool { return strings.Contains(l, part) })
	}
	for field, w := range map[string]struct{ want, not []string }{
		"kapest":   {[]string{"§43a Abs. 1"}, []string{"SolZG", "§51a"}},
		"soli_kap": {[]string{"§4 SolZG"}, []string{"§43a", "§51a"}},
		"kist_kap": {[]string{"§51a EStG", "Kirchensteuergesetze"}, []string{"SolZG", "§43a"}},
	} {
		got := law(field)
		for _, p := range w.want {
			if !has(got, p) {
				t.Errorf("%s cites %v, want %q", field, got, p)
			}
		}
		for _, p := range w.not {
			if has(got, p) {
				t.Errorf("%s cites %v, not %q", field, got, p)
			}
		}
	}
}
