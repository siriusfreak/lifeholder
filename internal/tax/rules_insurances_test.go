package tax

import (
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// insView is a household policy of the owner with a year of bookings.
func insView(typ, name, amount string) InsuranceView {
	in := Insurance{ID: uuid.New(), OwnerID: ownerID, Visibility: scope.Household, Insurer: name, InsurerNorm: normMerchant(name),
		Name: name, Type: typ, Status: InsuranceDetected, Origin: "transaction"}
	y := insYear(amount)
	y.InsuranceID = in.ID
	return InsuranceView{Insurance: in, Year: y,
		Bookings: []InsuranceBooking{{OwnerID: ownerID, InsuranceID: in.ID, SubjectKind: memberTransaction, SubjectID: uuid.New(),
			Year: 2025, Portion: dec("1"), AmountEUR: dec(amount)}}}
}

// lowBasis is a household whose Basis does not reach the cap (no statutory KV on the wages).
func lowBasis() Snapshot {
	s := snapshot(2025)
	w := employee(ownerID, "60000", scope.Household)
	w.KVEmployee, w.PVEmployee = decimal.Zero, decimal.Zero
	return withWages(s, w)
}

func TestR036Insurances(t *testing.T) {
	absorbed := func() Snapshot {
		s := withWages(snapshot(2025), employee(ownerID, "60000", scope.Household), employee(spouseID, "40000", scope.Household))
		s.Facts.Insurances = []InsuranceView{insView(InsHaftpflicht, "Muster Haftpflicht", "64.80")}
		return s
	}
	runRuleCases(t, ruleInsurances, []ruleCase{
		{"absorbed: effect exactly 0, still an item for Kz 502", absorbed, []string{"absorbed_suggested"}, func(t *testing.T, ds []Draft) {
			d := ds[0]
			if d.Effect == nil || !d.Effect.IsZero() || len(d.Suggest) != 1 {
				t.Fatalf("%+v", d)
			}
			it := d.Suggest[0]
			if it.Category != CatVersicherung || it.Kz != "502" || !it.Amount.Equal(dec("64.80")) || it.InsuranceID == nil ||
				!it.Sync || it.OriginKey != "insurance:"+it.InsuranceID.String()+":main" || it.Evidence[0].Role != rolePayment {
				t.Fatalf("%+v", it)
			}
		}},
		{"low basis: a positive effect", func() Snapshot {
			s := lowBasis()
			s.Facts.Insurances = []InsuranceView{insView(InsHaftpflicht, "Muster Haftpflicht", "300")}
			return s
		}, []string{"suggested"}, func(t *testing.T, ds []Draft) {
			if ds[0].Effect == nil || !ds[0].Effect.IsPositive() {
				t.Fatalf("effect %v", ds[0].Effect)
			}
		}},
		{"rechtsschutz with a share → Werbungskosten", func() Snapshot {
			s := absorbed()
			v := insView(InsRechtsschutz, "Kappa Rechtsschutz", "294.00")
			v.RechtsschutzWorkShare = ptr(dec("0.4"))
			s.Facts.Insurances = []InsuranceView{v}
			return s
		}, []string{"werbungskosten"}, func(t *testing.T, ds []Draft) {
			if ds[0].Form != FormN || ds[0].Suggest[0].Category != CatWKOther || !ds[0].Suggest[0].Amount.Equal(dec("117.60")) {
				t.Fatalf("%+v", ds[0])
			}
		}},
		{"none, payroll, unknown, dismissed and kfz without split: nothing", func() Snapshot {
			s := absorbed()
			d := insView(InsHaftpflicht, "Allianz", "50")
			d.Status = InsuranceDismissed
			s.Facts.Insurances = []InsuranceView{insView(InsHausrat, "Allianz", "120"), insView(InsGKVStatutory, "BARMER", "98"),
				insView(InsUnknown, "Muster Versicherung", "10"), d, insView(InsKfz, "HUK-COBURG", "488")}
			return s
		}, nil, nil},
		{"private policy → private finding and item", func() Snapshot {
			s := absorbed()
			s.Facts.Insurances[0].Visibility = scope.Private
			return s
		}, []string{"absorbed_suggested"}, func(t *testing.T, ds []Draft) {
			if !ds[0].Private || !ds[0].Suggest[0].Private {
				t.Fatalf("%+v", ds[0])
			}
		}},
		{"a confirmed item: effect is what removing it would cost", func() Snapshot {
			s := lowBasis()
			v := insView(InsHaftpflicht, "Muster Haftpflicht", "300")
			s.Facts.Insurances = []InsuranceView{v}
			s.Items = []Item{{ID: uuid.New(), Category: CatVersicherung, Amount: dec("300"), DeductibleShare: dec("1"),
				Status: ItemConfirmed, PersonUserID: uid(ownerID), OriginKey: insuranceKey(v.ID, partMain), InsuranceID: uid(v.ID)}}
			return s
		}, []string{""}, func(t *testing.T, ds []Draft) {
			if ds[0].Severity != SevInfo || ds[0].Effect == nil || !ds[0].Effect.IsPositive() {
				t.Fatalf("%+v", ds[0])
			}
		}},
	})
}

func TestR037VorsorgeCap(t *testing.T) {
	runRuleCases(t, ruleVorsorgeCap, []ruleCase{
		{"absorbed", func() Snapshot {
			s := withWages(snapshot(2025), employee(ownerID, "60000", scope.Household), employee(spouseID, "40000", scope.Household))
			s.Facts.Insurances = []InsuranceView{insView(InsHaftpflicht, "Muster Versicherung", "64.80")}
			return s
		}, []string{"absorbed"}, func(t *testing.T, ds []Draft) {
			if ds[0].Effect == nil || !ds[0].Effect.IsZero() || ds[0].Params["cap_eur"] != "3800.00" {
				t.Fatalf("%+v", ds[0])
			}
		}},
		{"headroom", func() Snapshot {
			s := lowBasis()
			s.Facts.Insurances = []InsuranceView{insView(InsHaftpflicht, "Muster Versicherung", "64.80")}
			return s
		}, []string{"headroom"}, nil},
		{"no insurances", func() Snapshot { return snapshot(2025) }, nil, nil},
		{"a private policy makes the finding private (review fix)", func() Snapshot {
			s := withWages(snapshot(2025), employee(ownerID, "60000", scope.Household), employee(spouseID, "40000", scope.Household))
			v := insView(InsHaftpflicht, "Muster Versicherung", "64.80")
			v.Visibility = scope.Private
			s.Facts.Insurances = []InsuranceView{v}
			return s
		}, []string{"absorbed"}, func(t *testing.T, ds []Draft) {
			if !ds[0].Private {
				t.Fatalf("%+v", ds[0])
			}
		}},
	})
}

func TestR038Questions(t *testing.T) {
	runRuleCases(t, ruleInsuranceQuestions, []ruleCase{
		{"kfz split, rechtsschutz split, unknown type", func() Snapshot {
			s := withWages(snapshot(2025), employee(ownerID, "60000", scope.Household))
			s.Facts.Insurances = []InsuranceView{insView(InsKfz, "HUK-COBURG", "488"), insView(InsRechtsschutz, "Kappa Rechtsschutz", "294.00"),
				insView(InsUnknown, "Muster Versicherung", "64.80")}
			return s
		}, []string{"kfz_split", "rechtsschutz_split", "unknown_type"}, func(t *testing.T, ds []Draft) {
			if ds[0].Severity != SevAction || ds[0].Params["estimate_eur"] != "292.80" {
				t.Fatalf("%+v", ds[0])
			}
		}},
		{"a Kasse debit without KV on the LStB asks about voluntary GKV", func() Snapshot {
			s := snapshot(2025)
			s.Facts.Insurances = []InsuranceView{insView(InsGKVStatutory, "BARMER", "98")}
			return s
		}, []string{"gkv_voluntary"}, nil},
		{"a Kasse with KV on the LStB: nothing to ask", func() Snapshot {
			s := withWages(snapshot(2025), employee(ownerID, "60000", scope.Household))
			s.Facts.Insurances = []InsuranceView{insView(InsGKVStatutory, "BARMER", "98")}
			return s
		}, nil, nil},
	})
}

func TestR039Warnings(t *testing.T) {
	runRuleCases(t, ruleInsuranceWarnings, []ruleCase{
		{"vorsorge mark on Hausrat and on a GKV, certificate mismatch, dismissed with bookings", func() Snapshot {
			s := withWages(snapshot(2025), employee(ownerID, "60000", scope.Household))
			h, g := insView(InsHausrat, "Allianz Hausrat", "120"), insView(InsGKVStatutory, "BARMER", "98")
			h.SubscriptionID, g.SubscriptionID = uid(uuid.New()), uid(uuid.New())
			m := insView(InsHaftpflicht, "Muster Versicherung", "1100")
			m.Year.CertifiedEUR = ptr(dec("1234"))
			d := insView(InsHaftpflicht, "Allianz", "50")
			d.Status = InsuranceDismissed
			s.Facts.Insurances = []InsuranceView{h, g, m, d}
			s.Facts.Subscriptions = []SubscriptionTax{{ID: *h.SubscriptionID, UserID: ownerID, Name: "Hausrat", Kind: "vorsorge"},
				{ID: *g.SubscriptionID, UserID: ownerID, Name: "BARMER", Kind: "vorsorge"}}
			return s
		}, []string{"marked_not_deductible", "gkv_marked", "mismatch", "dismissed_bookings"}, nil},
		{"a confirmed item of a non-deductible policy", func() Snapshot {
			s := snapshot(2025)
			h := insView(InsGeraete, "AppleCare", "99")
			s.Facts.Insurances = []InsuranceView{h}
			s.Items = []Item{{ID: uuid.New(), Category: CatVersicherung, Amount: dec("99"), Status: ItemConfirmed, InsuranceID: uid(h.ID)}}
			return s
		}, []string{"not_deductible"}, nil},
		{"private-account debits on a household policy (review fix)", func() Snapshot {
			s := snapshot(2025)
			s.Viewer = ownerID
			v := insView(InsHaftpflicht, "HUK", "84")
			v.Bookings[0].EvidenceOnly, v.Bookings[0].Visibility = true, scope.Private
			s.Facts.Insurances = []InsuranceView{v}
			return s
		}, []string{"private_bookings"}, func(t *testing.T, ds []Draft) {
			if !ds[0].Private || ds[0].Params["count"] != "1" {
				t.Fatalf("%+v", ds[0])
			}
		}},
		{"PKV employee whose certificate shows no line 24 (review fix)", func() Snapshot {
			w := employee(ownerID, "90000", scope.Household)
			w.KVEmployee, w.PVEmployee = decimal.Zero, decimal.Zero
			s := withWages(snapshot(2025), w)
			s.Items = []Item{{ID: uuid.New(), Category: CatPKVBasis, Amount: dec("6000"), DeductibleShare: decimal.NewFromInt(1),
				Status: ItemConfirmed, PersonUserID: uid(ownerID), Visibility: scope.Private}}
			return s
		}, []string{"subsidy_missing"}, func(t *testing.T, ds []Draft) {
			if !ds[0].Private || ds[0].Params["estimate_eur"] == "" {
				t.Fatalf("%+v", ds[0])
			}
		}},
	})
}

func TestR033Riester(t *testing.T) {
	runRuleCases(t, ruleRiester, []ruleCase{
		{"riester → info on Anlage AV without effect", func() Snapshot {
			s := snapshot(2025)
			s.Facts.Insurances = []InsuranceView{insView(InsRiester, "Allianz Riester", "600")}
			return s
		}, []string{""}, func(t *testing.T, ds []Draft) {
			if ds[0].Form != FormAV || ds[0].Effect != nil || ds[0].Severity != SevInfo {
				t.Fatalf("%+v", ds[0])
			}
		}},
	})
}

func TestSheetInsuranceLines(t *testing.T) {
	s := withWages(snapshot(2025), employee(ownerID, "60000", scope.Household))
	add := func(cat Category, kz, amount string) {
		s.Items = append(s.Items, Item{ID: uuid.New(), Category: cat, Kz: kz, Amount: dec(amount), DeductibleShare: dec("1"),
			Status: ItemConfirmed, PersonUserID: uid(ownerID)})
	}
	add(CatVersicherung, "502", "64.80")
	add(CatVersicherung, "502", "268.40")
	add(CatKVZusatz, "338", "240")
	add(CatBU, "501", "600")
	s.Facts.Insurances = []InsuranceView{insView(InsRiester, "Allianz Riester", "600")}
	sh := BuildSheet(NewRuleContext(s), nil)
	got := map[string]SheetLine{}
	for _, l := range sh.Lines {
		got[string(l.Form)+"/"+l.Field] = l
	}
	if l := got["Vorsorgeaufwand/weitere_vers"]; l.Value != "333.20" || l.Kz != "502" || l.Person != nil {
		t.Errorf("502: %+v", l)
	}
	if l := got["Vorsorgeaufwand/kv_zusatz"]; l.Value != "240.00" || l.Kz != "338" || l.Person == nil {
		t.Errorf("338: %+v", l)
	}
	if l := got["Vorsorgeaufwand/bu"]; l.Value != "600.00" {
		t.Errorf("501: %+v", l)
	}
	if l := got["AV/riester"]; l.Value != "Allianz Riester" {
		t.Errorf("AV: %+v", l)
	}
}

// sheetValue is the value of a household (person nil) or person sheet line, "" when absent.
func sheetValue(sh Sheet, field string, person *uuid.UUID) string {
	for _, l := range sh.Lines {
		if l.Field == field && (person == nil && l.Person == nil || person != nil && l.Person != nil && *l.Person == *person) {
			return l.Value
		}
	}
	return ""
}

// R036 names a Kz the sheet fills: a confirmed policy is in Kz 502 with the amount the finding
// shows; a suggested one is not on the sheet yet, and its finding says so instead of «can be
// entered» as if it were.
func TestR036AgreesWithSheet(t *testing.T) {
	render := func(d Draft, loc Locale) string {
		title, detail := RenderFinding(Finding{RuleID: "R036", Variant: d.Variant, Params: d.Params}, loc)
		return title + " " + detail
	}
	for _, tc := range []struct {
		name      string
		snap      func() Snapshot
		confirmed bool
		variant   string
		sheet     string
	}{
		{"absorbed, suggested", lowCapAbsorbed, false, "absorbed_suggested", "0.00"},
		{"absorbed, confirmed", lowCapAbsorbed, true, "absorbed", "64.80"},
		{"headroom, suggested", func() Snapshot { s := lowBasis(); return withPolicy(s) }, false, "suggested", "0.00"},
		{"headroom, confirmed", func() Snapshot { s := lowBasis(); return withPolicy(s) }, true, "", "64.80"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := tc.snap()
			v := s.Facts.Insurances[0]
			st := ItemSuggested
			if tc.confirmed {
				st = ItemConfirmed
			}
			s.Items = []Item{{ID: uuid.New(), Category: CatVersicherung, Kz: "502", Amount: dec("64.80"), DeductibleShare: dec("1"),
				Status: st, PersonUserID: uid(ownerID), OriginKey: insuranceKey(v.ID, partMain), InsuranceID: uid(v.ID),
				Origin: "rule:R036"}}
			c := NewRuleContext(s)
			ds := ruleInsurances(c)
			if len(ds) != 1 || ds[0].Variant != tc.variant || ds[0].Params["kz"] != "502" || ds[0].Params["amount_eur"] != "64.80" {
				t.Fatalf("R036 %+v, want variant %q", ds, tc.variant)
			}
			if got := sheetValue(BuildSheet(c, nil), "weitere_vers", nil); got != tc.sheet {
				t.Fatalf("Kz 502 on the sheet = %q, want %q", got, tc.sheet)
			}
			ru, en := render(ds[0], LocaleRU), render(ds[0], LocaleEN)
			if strings.Contains(ru+en, "{") {
				t.Fatalf("unfilled placeholder: %s / %s", ru, en)
			}
			notOnSheet := strings.Contains(ru, "в листе (Kz 502) этой суммы нет") || strings.Contains(ru, "появится после подтверждения")
			if notOnSheet == tc.confirmed || strings.Contains(en, "confirm") == tc.confirmed {
				t.Errorf("text does not match the sheet (confirmed=%v): %s / %s", tc.confirmed, ru, en)
			}
		})
	}
}

// A Rürup policy is Altersvorsorge (§10 Abs. 3 EStG, Kz 303), not a sonstige policy: its finding
// never cites the sonstige Höchstbetrag, and it names Kz 303 as filled only once the sheet's
// `ruerup` line holds the confirmed item.
func TestR036RuerupAgreesWithSheet(t *testing.T) {
	for _, confirmed := range []bool{false, true} {
		s := withWages(snapshot(2025), employee(ownerID, "60000", scope.Household))
		v := insView(InsRuerup, "Example Basisrente", "1200")
		s.Facts.Insurances = []InsuranceView{v}
		st := ItemSuggested
		if confirmed {
			st = ItemConfirmed
		}
		s.Items = []Item{{ID: uuid.New(), Category: CatRuerup, Kz: "303", Amount: dec("1200"), DeductibleShare: dec("1"),
			Status: st, PersonUserID: uid(ownerID), OriginKey: insuranceKey(v.ID, partMain), InsuranceID: uid(v.ID),
			Origin: "rule:R036"}}
		c := NewRuleContext(s)
		ds := ruleInsurances(c)
		want := "altersvorsorge_suggested"
		sheet := "0.00"
		if confirmed {
			want, sheet = "altersvorsorge", "1200.00"
		}
		if len(ds) != 1 || ds[0].Variant != want || ds[0].Params["kz"] != "303" {
			t.Fatalf("confirmed=%v: R036 %+v, want variant %q", confirmed, ds, want)
		}
		if got := sheetValue(BuildSheet(c, nil), "ruerup", uid(ownerID)); got != sheet {
			t.Fatalf("confirmed=%v: Kz 303 on the sheet = %q, want %q", confirmed, got, sheet)
		}
		var law []string
		for _, ci := range ds[0].Cites {
			law = append(law, ci.Label)
		}
		if j := strings.Join(law, " "); !strings.Contains(j, "§10 Abs. 3") || strings.Contains(j, "§10 Abs. 4") {
			t.Errorf("confirmed=%v: cites %q", confirmed, j)
		}
		for _, loc := range []Locale{LocaleRU, LocaleEN} {
			title, detail := RenderFinding(Finding{RuleID: "R036", Variant: ds[0].Variant, Params: ds[0].Params}, loc)
			txt := title + " " + detail
			if strings.Contains(txt, "{") || !strings.Contains(txt, "§10 Abs. 3") || strings.Contains(txt, "KV/PV") ||
				strings.Contains(txt, "health") {
				t.Errorf("confirmed=%v %s: %s", confirmed, loc, txt)
			}
			pending := strings.Contains(txt, "после подтверждения") || strings.Contains(txt, "once the item is confirmed")
			if pending == confirmed {
				t.Errorf("text does not match the sheet (confirmed=%v): %s", confirmed, txt)
			}
		}
	}
}

// lowCapAbsorbed is a couple whose statutory KV/PV fills the Höchstbetrag, with one Haftpflicht.
func lowCapAbsorbed() Snapshot {
	s := withWages(snapshot(2025), employee(ownerID, "60000", scope.Household), employee(spouseID, "40000", scope.Household))
	return withPolicy(s)
}

func withPolicy(s Snapshot) Snapshot {
	s.Facts.Insurances = []InsuranceView{insView(InsHaftpflicht, "Example Haftpflicht", "64.80")}
	return s
}

// R037's «other» sum is the payslips' Arbeitslosenversicherung plus Zusatz-KV plus the confirmed
// policies: the text names each part, so a sum equal to the AV alone is never labelled as the
// policies; the suggested policy shows as not counted.
func TestR037NamesWhatOtherHolds(t *testing.T) {
	for _, confirmed := range []bool{false, true} {
		s := lowCapAbsorbed()
		if confirmed {
			v := s.Facts.Insurances[0]
			s.Items = []Item{{ID: uuid.New(), Category: CatVersicherung, Kz: "502", Amount: dec("64.80"), DeductibleShare: dec("1"),
				Status: ItemConfirmed, PersonUserID: uid(ownerID), OriginKey: insuranceKey(v.ID, partMain), InsuranceID: uid(v.ID)}}
		}
		ds := ruleVorsorgeCap(NewRuleContext(s))
		if len(ds) != 1 || ds[0].Variant != "absorbed" {
			t.Fatalf("R037 %+v", ds)
		}
		p := ds[0].Params
		// AV 1.3 % of 60,000 and 40,000.
		wantPolicies, wantPending, wantOther := "0.00", "64.80", "1300.00"
		if confirmed {
			wantPolicies, wantPending, wantOther = "64.80", "0.00", "1364.80"
		}
		if p["av_eur"] != "1300.00" || p["zusatz_eur"] != "0.00" || p["policies_eur"] != wantPolicies ||
			p["pending_eur"] != wantPending || p["other_eur"] != wantOther {
			t.Fatalf("confirmed=%v: params %v", confirmed, p)
		}
		for _, loc := range []Locale{LocaleRU, LocaleEN} {
			for _, variant := range []string{"absorbed", "headroom"} {
				title, detail := RenderFinding(Finding{RuleID: "R037", Variant: variant, Params: p}, loc)
				if strings.Contains(title+detail, "{") || !strings.Contains(detail, FormatEUR(dec("1300"), loc)) ||
					!strings.Contains(detail, FormatEUR(dec(wantPolicies), loc)) {
					t.Errorf("%s %s: %s / %s", variant, loc, title, detail)
				}
			}
		}
	}
}
