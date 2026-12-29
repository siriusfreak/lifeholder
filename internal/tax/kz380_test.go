package tax

import (
	"testing"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// §9.82: the weitere Werbungskosten (Kz 380) a rule suggests — the Rechtsschutz work share (R036),
// the Kontoführungspauschale (R062), shared telecom bills — and the 2025 Kennzahlen of the sheet.

func wkItem(origin, key, desc, amount string, st ItemStatus) Item {
	return Item{ID: uuid.New(), Category: CatWKOther, Description: desc, Amount: dec(amount), DeductibleShare: dec("1"),
		Status: st, PersonUserID: uid(ownerID), Visibility: scope.Household, Origin: origin, OriginKey: key, Kz: kzWKOther}
}

// The commute alone is 1,140 € (190 days × 20 km × 0.30 €), below the 1,230 € lump sum of 2025:
// confirmed Kz 380 items lift it above.
func kz380Snapshot(items ...Item) Snapshot {
	s := withWages(snapshot(2025), employee(ownerID, "60000", scope.Household))
	s.Persons[1].Employed = false
	s.Facts.Workdays = []WorkdaySummary{{UserID: ownerID, OfficeDays: 190, CommuteKm: dec("20"), Visibility: scope.Household}}
	s.Items = items
	return s
}

func TestKz380ConfirmedItemsCount(t *testing.T) {
	rs := wkItem("rule:R036", "insurance:"+uuid.NewString()+":wk", "Rechtsschutz — beruflicher Anteil", "120", ItemConfirmed)
	konto := wkItem("rule:R062", KontofuehrungKey(ownerID), "Kontoführungspauschale", "16", ItemConfirmed)
	pendingRS := wkItem("rule:R036", "insurance:"+uuid.NewString()+":wk", "Rechtsschutz 2 — beruflicher Anteil", "50", ItemSuggested)

	base := NewRuleContext(kz380Snapshot())
	c := NewRuleContext(kz380Snapshot(rs, konto, pendingRS))
	// 190 days × 20 km × 0.30 € = 1,140 €; with the confirmed items 1,276 € > 1,230 €.
	if got := c.Result.Persons[0].WKActual.Sub(base.Result.Persons[0].WKActual); !got.Equal(dec("136")) {
		t.Fatalf("Kz 380 items add %s to the Werbungskosten, want 136", got)
	}
	if c.Result.Persons[0].LumpSum || !base.Result.Persons[0].LumpSum {
		t.Errorf("lump sum: before %v, after %v", base.Result.Persons[0].LumpSum, c.Result.Persons[0].LumpSum)
	}
	// R012 itemises with the new total.
	if ds := ruleLumpSum(c); len(ds) == 0 || ds[0].Variant != "itemised" || ds[0].Params["actual_eur"] != "1276.00" {
		t.Errorf("R012 %+v", ds)
	}
	// The sheet: Kz 380 with both confirmed items as sources, the suggestion pending only.
	sh := BuildSheet(c, nil)
	l := line(t, sh, FormN, uid(ownerID), "weitere_wk")
	if l.Value != "136.00" || len(l.Sources) != 2 || l.Kz != "380" || !l.KzVerified {
		t.Errorf("Kz 380 line %+v", l)
	}
	// tax_summary: the same number, and the pending item with its id and tool.
	wk := toolWK(c, sh)
	if len(wk) != 1 || wk[0].WeitereWK != "136.00" || wk[0].Actual != "1276.00" || wk[0].LumpSum || wk[0].BeatsLump != "yes" {
		t.Fatalf("summary %+v", wk)
	}
	if p := wk[0].PendingItems; len(p) != 1 || p[0].ID != pendingRS.ID.String() || p[0].Rule != "de:R036" || p[0].Kz != "380" ||
		p[0].DecideWith != ToolPlanItems || p[0].Amount != "50.00" || wk[0].Pending != "50.00" {
		t.Errorf("pending %+v", wk[0])
	}
}

func TestR062WithPendingSuggestions(t *testing.T) {
	rs := wkItem("rule:R036", "insurance:"+uuid.NewString()+":wk", "Rechtsschutz — beruflicher Anteil", "120", ItemSuggested)
	runRuleCases(t, ruleKontofuehrung, []ruleCase{
		{"below the lump sum, above with the pending R036 work share", func() Snapshot { return kz380Snapshot(rs) },
			[]string{"if_accepted"}, func(t *testing.T, ds []Draft) {
				d := ds[0]
				if len(d.Suggest) != 1 || d.Suggest[0].Kz != "380" || !d.Suggest[0].Amount.Equal(dec("16")) || d.Effect == nil ||
					!d.Effect.IsPositive() {
					t.Errorf("%+v", d)
				}
			}},
		{"its own suggestion does not lift itself over the lump sum", func() Snapshot {
			return kz380Snapshot(wkItem("rule:R062", KontofuehrungKey(ownerID), "Kontoführungspauschale", "16", ItemSuggested),
				wkItem("rule:R036", "insurance:x:wk", "Rechtsschutz", "70", ItemSuggested))
		}, nil, nil}, // 1,140 + 70 + 16 = 1,226 ≤ 1,230; counting the 16 € twice would make it 1,242
		{"nothing pending, below: nothing", func() Snapshot { return kz380Snapshot() }, nil, nil},
		{"confirmed items above: plain", func() Snapshot {
			return kz380Snapshot(wkItem("rule:R036", "insurance:y:wk", "Rechtsschutz", "120", ItemConfirmed))
		}, []string{""}, nil},
	})
}

func TestTelecomSharedBillPerson(t *testing.T) {
	bill := func(vis scope.Visibility) Purchase {
		return regPurchase(ownerID, vis, "Vodafone GmbH", d25(3, 5),
			lineSpec{desc: "Kabel Internet", amount: "40", cat: LineWKOther, sub: subTelecom, conf: "0.85"})
	}
	base := func(vis scope.Visibility, ownerWages, spouseWages bool) func() Snapshot {
		return func() Snapshot {
			s := snapshot(2025)
			if ownerWages {
				s.Facts.Wages = append(s.Facts.Wages, employee(ownerID, "50000", scope.Household))
			}
			if spouseWages {
				s.Facts.Wages = append(s.Facts.Wages, employee(spouseID, "40000", scope.Household))
			}
			s.Viewer = ownerID
			s.Facts.Purchases = []Purchase{bill(vis)}
			return s
		}
	}
	variants := func(ds []Draft) map[string]Draft {
		out := map[string]Draft{}
		for _, d := range ds {
			out[d.Variant] = d
		}
		return out
	}
	cases := []struct {
		name       string
		s          func() Snapshot
		want       string
		severity   Severity
		noNoteWant bool
	}{
		{"both employed: who uses it?", base(scope.Household, true, true), "telekommunikation_person", SevHint, false},
		{"owner without wages: move to the spouse", base(scope.Household, false, true), "telekommunikation_no_wages", SevWarn, false},
		{"only the owner employed: owner by default, no question", base(scope.Household, true, false), "", "", true},
		{"a private bill is the owner's own contract", base(scope.Private, true, true), "", "", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			vs := variants(ruleWorkExpenses(NewRuleContext(c.s())))
			_, person := vs["telekommunikation_person"]
			_, noWages := vs["telekommunikation_no_wages"]
			if c.noNoteWant {
				if person || noWages {
					t.Errorf("unexpected note %v", vs)
				}
				return
			}
			d, ok := vs[c.want]
			if !ok || d.Severity != c.severity || d.Params["other"] != "Oleg" || d.Params["count"] != "1" ||
				d.Key != "telecom_person:"+ownerID.String() {
				t.Errorf("note %+v in %v", d, vs)
			}
		})
	}
}

func TestSheetKennzahlenColumns(t *testing.T) {
	s := withWages(snapshot(2025), employee(ownerID, "60000", scope.Household), employee(spouseID, "40000", scope.Household))
	s.Year.Assessment = ChoiceJoint
	s.Facts.Capital = []BrokerYear{
		{UserID: spouseID, Broker: "Bank", Income: dec("500"), StockGains: dec("300"), StockLosses: dec("50"),
			ForeignTax: dec("15"), Visibility: scope.Household},
		{UserID: spouseID, Broker: "Foreign", Foreign: true, Income: dec("200"), StockGains: dec("120"), ForeignTax: dec("30"),
			Visibility: scope.Household},
	}
	sh := BuildSheet(NewRuleContext(s), nil)
	for _, c := range []struct {
		form   Form
		person uuid.UUID
		field  string
		kz     string
		ver    bool
		value  string
	}{
		{FormVorsorge, ownerID, "rv_an", "300", true, ""},
		{FormVorsorge, spouseID, "rv_an", "400", true, ""},
		{FormVorsorge, spouseID, "kv_an", "420", true, ""},
		{FormVorsorge, spouseID, "av_an", "470", true, ""},
		{FormN, spouseID, "brutto", "110", true, ""}, // Anlage N: each spouse files their own
		{FormN, spouseID, "weitere_wk", "380", true, ""},
		{FormKAP, spouseID, "ertraege_inland", "410", true, "500.00"},
		{FormKAP, spouseID, "aktiengewinne_inland", "412", true, "300.00"},
		{FormKAP, spouseID, "aktienverluste", "416", true, "50.00"},
		{FormKAP, spouseID, "ertraege_ausland", "434", false, "200.00"},
		{FormKAP, spouseID, "aktiengewinne_ausland", "432", true, "120.00"},
		{FormKAP, spouseID, "auslaendische_steuer_angerechnet", "483", false, "15.00"},
		{FormKAP, spouseID, "auslaendische_steuer", "484", true, "30.00"},
		{FormKAP, spouseID, "sparer_genutzt", "417", true, ""},
	} {
		l := line(t, sh, c.form, &c.person, c.field)
		if l.Kz != c.kz || l.KzVerified != c.ver || (c.value != "" && l.Value != c.value) {
			t.Errorf("%s/%s: kz %q verified %v value %q", c.form, c.field, l.Kz, l.KzVerified, l.Value)
		}
	}

	// Separate assessment: every spouse fills column A of their own Anlage.
	s.Year.Assessment = ChoiceSeparate
	sh = BuildSheet(NewRuleContext(s), nil)
	if l := line(t, sh, FormVorsorge, &spouseID, "rv_an"); l.Kz != "300" {
		t.Errorf("separate: %+v", l)
	}
	// 2026: the forms are not out, nothing verified.
	s26 := withWages(snapshot(2026), employee(ownerID, "60000", scope.Household))
	for _, l := range BuildSheet(NewRuleContext(s26), nil).Lines {
		if l.KzVerified && l.Field != "arbeitszimmer" {
			t.Errorf("2026 %s/%s verified", l.Form, l.Field)
		}
	}
}
