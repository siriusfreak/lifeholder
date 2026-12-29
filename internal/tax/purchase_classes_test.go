package tax

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The Werbungskosten purchase classes steuerberatung (BMF 21.12.2007) and telekommunikation_20
// (R 9.1 Abs. 5 LStR): the rules over several lines, their R013 suggestions and notes.

func telecomBill(owner uuid.UUID, on time.Time, amount string) Purchase {
	return regPurchase(owner, scope.Private, "Vodafone GmbH", on,
		lineSpec{desc: "Kabel Internet", amount: amount, cat: LineWKOther, sub: subTelecom, conf: "0.85"})
}

func adviceBill(owner uuid.UUID, merchant string, on time.Time, amount string) Purchase {
	return regPurchase(owner, scope.Private, merchant, on,
		lineSpec{desc: "Steuer", amount: amount, cat: LineWKOther, sub: subSteuerberatung})
}

func d25(m time.Month, d int) time.Time { return time.Date(2025, m, d, 0, 0, 0, 0, time.UTC) }

func lineCalcs(t *testing.T, ps []Purchase) map[uuid.UUID]LineCalc {
	t.Helper()
	out := map[uuid.UUID]LineCalc{}
	for _, rl := range registerLines(ps, ownerID, mustParams(t, 2025)) {
		out[rl.L.ID] = rl.C
	}
	return out
}

func wantDeductible(t *testing.T, c LineCalc, want string) {
	t.Helper()
	if !c.Deductible.Equal(dec(want)) {
		t.Errorf("deductible %s, want %s (share %s, cut %s)", c.Deductible, want, c.Share, c.CapCut)
	}
}

func TestTelecomFlatRate(t *testing.T) {
	small := telecomBill(ownerID, d25(3, 2), "50")
	big := telecomBill(ownerID, d25(4, 2), "150")
	c := lineCalcs(t, []Purchase{small, big})
	cs, cb := c[small.Lines[0].ID], c[big.Lines[0].ID]
	wantDeductible(t, cs, "10")
	wantDeductible(t, cb, "20")
	if !cs.FlatTelecom || !cs.ShareDefault || !cs.Share.Equal(dec("0.2")) || !cb.CapCut.Equal(dec("10")) {
		t.Errorf("small %+v big %+v", cs, cb)
	}
	if cs.Category != CatWKOther || categoryKz[cs.Category] != "380" {
		t.Errorf("category %s", cs.Category)
	}

	// Two contracts in the same month share one 20 € cap; another month has its own.
	mobile := regPurchase(ownerID, scope.Private, "Telekom Deutschland GmbH", d25(3, 20),
		lineSpec{desc: "MagentaMobil", amount: "60", cat: LineWKOther, sub: subTelecom})
	dsl := telecomBill(ownerID, d25(3, 5), "60")
	april := telecomBill(ownerID, d25(4, 5), "60")
	c = lineCalcs(t, []Purchase{mobile, dsl, april})
	wantDeductible(t, c[dsl.Lines[0].ID], "12")   // paid first: its full 20 %
	wantDeductible(t, c[mobile.Lines[0].ID], "8") // the rest of March's 20 €
	wantDeductible(t, c[april.Lines[0].ID], "12")
	if !c[mobile.Lines[0].ID].CapCut.Equal(dec("4")) {
		t.Errorf("cut %s", c[mobile.Lines[0].ID].CapCut)
	}

	// An accepted bill keeps its part: accepting the later one never moves the earlier item.
	acc := mobile
	acc.Lines = []PurchaseLine{mobile.Lines[0]}
	acc.Lines[0].Decision, acc.Lines[0].DecidedAt = DecisionAccepted, ptr(d25(4, 1))
	c = lineCalcs(t, []Purchase{acc, dsl})
	wantDeductible(t, c[acc.Lines[0].ID], "12")
	wantDeductible(t, c[dsl.Lines[0].ID], "8")

	// A rejected or refunded bill takes nothing from the cap.
	rej := dsl
	rej.Lines = []PurchaseLine{dsl.Lines[0]}
	rej.Lines[0].Decision = DecisionRejected
	c = lineCalcs(t, []Purchase{mobile, rej})
	wantDeductible(t, c[mobile.Lines[0].ID], "12")

	// A higher share is the person's itemised claim: not capped.
	own := big
	own.Lines = []PurchaseLine{big.Lines[0]}
	own.Lines[0].WorkShare = ptr(dec("0.5"))
	c = lineCalcs(t, []Purchase{own})
	if cc := c[own.Lines[0].ID]; !cc.TelecomItemised || cc.FlatTelecom || !cc.Deductible.Equal(dec("75")) {
		t.Errorf("itemised %+v", cc)
	}

	// A year of 150 € bills: 12 × 20 € = 240 €.
	var year []Purchase
	for m := time.January; m <= time.December; m++ {
		year = append(year, telecomBill(ownerID, d25(m, 10), "150"))
	}
	sum := decimal.Zero
	for _, cc := range lineCalcs(t, year) {
		sum = sum.Add(cc.Deductible)
	}
	if !sum.Equal(dec("240")) {
		t.Errorf("year %s, want 240", sum)
	}

	// Each spouse has a cap of their own.
	sp := telecomBill(spouseID, d25(3, 6), "60")
	c = lineCalcs(t, []Purchase{dsl, sp})
	wantDeductible(t, c[dsl.Lines[0].ID], "12")
	wantDeductible(t, c[sp.Lines[0].ID], "12")
}

func TestSteuerberatungShare(t *testing.T) {
	wiso := adviceBill(ownerID, "Buhl Data Service GmbH", d25(2, 1), "39.99")
	c := lineCalcs(t, []Purchase{wiso})
	if cc := c[wiso.Lines[0].ID]; !cc.Share.Equal(decimal.NewFromInt(1)) || !cc.AdviceYear.Equal(dec("39.99")) {
		t.Errorf("up to 100 € in full: %+v", cc)
	}
	wantDeductible(t, c[wiso.Lines[0].ID], "39.99")

	// Two bills of the year above 100 € together: both at 50 %, although each is below 100 €.
	lohi := adviceBill(ownerID, "Lohnsteuerhilfeverein Muster e.V.", d25(5, 1), "90")
	c = lineCalcs(t, []Purchase{wiso, lohi})
	wantDeductible(t, c[wiso.Lines[0].ID], "20.00")
	wantDeductible(t, c[lohi.Lines[0].ID], "45")
	if !c[lohi.Lines[0].ID].AdviceYear.Equal(dec("129.99")) {
		t.Errorf("year total %s", c[lohi.Lines[0].ID].AdviceYear)
	}

	// A share the person set stays (an invoice that breaks the work part down).
	set := lohi
	set.Lines = []PurchaseLine{lohi.Lines[0]}
	set.Lines[0].WorkShare = ptr(dec("0.7"))
	c = lineCalcs(t, []Purchase{wiso, set})
	wantDeductible(t, c[set.Lines[0].ID], "63")
	wantDeductible(t, c[wiso.Lines[0].ID], "20.00")

	// The legacy spelling is the same class; another year has its own total.
	legacy := adviceBill(ownerID, "Taxfix SE", d25(6, 1), "70")
	legacy.Lines[0].Class.Subcategory = subTaxAdviceLegacy
	next := adviceBill(ownerID, "Taxfix SE", time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC), "60")
	c = lineCalcs(t, []Purchase{wiso, legacy, next})
	wantDeductible(t, c[legacy.Lines[0].ID], "35.00")
	wantDeductible(t, c[next.Lines[0].ID], "60")
}

// classLineCalc (the accept path) says the same as registerLines (the rules).
func TestClassLineCalcMatchesRegister(t *testing.T) {
	dsl := telecomBill(ownerID, d25(3, 5), "60")
	mobile := telecomBill(ownerID, d25(3, 20), "60")
	ps := []Purchase{dsl, mobile}
	single := calcLine(mobile, mobile.Lines[0], false, mustParams(t, 2025))
	wantDeductible(t, single, "12")
	got := classLineCalc(append([]Purchase(nil), ps...), mobile, mobile.Lines[0], single, ownerID)
	wantDeductible(t, got, "8")
	// A line patched in memory (a new share) is what counts, not the stored one.
	l := mobile.Lines[0]
	l.WorkShare = ptr(dec("0.5"))
	patched := calcLine(mobile, l, false, mustParams(t, 2025))
	got = classLineCalc(append([]Purchase(nil), ps...), mobile, l, patched, ownerID)
	wantDeductible(t, got, "30")
}

func TestR013PurchaseClasses(t *testing.T) {
	base := func(ps ...Purchase) func() Snapshot {
		return func() Snapshot {
			s := withWages(snapshot(2025), employee(ownerID, "60000", scope.Household))
			s.Viewer = ownerID
			s.Facts.Purchases = ps
			return s
		}
	}
	mar := telecomBill(ownerID, d25(3, 5), "60")
	mar2 := regPurchase(ownerID, scope.Private, "Telekom Deutschland GmbH", d25(3, 20),
		lineSpec{desc: "MagentaMobil", amount: "60", cat: LineWKOther, sub: subTelecom})
	wiso := adviceBill(ownerID, "Buhl Data Service GmbH", d25(2, 1), "39.99")
	lohi := adviceBill(ownerID, "Lohnsteuerhilfeverein Muster e.V.", d25(5, 1), "90")
	sumSuggest := func(want string) func(t *testing.T, ds []Draft) {
		return func(t *testing.T, ds []Draft) {
			total := decimal.Zero
			for _, it := range ds[0].Suggest {
				total = total.Add(it.Amount)
				if it.Category != CatWKOther || it.Kz != "380" {
					t.Errorf("item %+v", it)
				}
			}
			if !total.Equal(dec(want)) || ds[0].Params["amount_eur"] != want {
				t.Errorf("suggested %s (%s), want %s", total, ds[0].Params["amount_eur"], want)
			}
		}
	}
	runRuleCases(t, ruleWorkExpenses, []ruleCase{
		{"telecom: two contracts of a month within 20 €", base(mar, mar2), []string{"", "telekommunikation"}, func(t *testing.T, ds []Draft) {
			sumSuggest("20.00")(t, ds)
			n := ds[1]
			if n.Params["cut_eur"] != "4.00" || n.Params["months"] != "1" || n.Params["max_eur"] != "20.00" || n.Suggest != nil ||
				n.Severity != SevInfo || n.Key != "telecom:"+ownerID.String() {
				t.Errorf("note %+v", n)
			}
		}},
		{"tax advice above 100 €: split", base(wiso, lohi), []string{"", "steuerberatung_split"}, func(t *testing.T, ds []Draft) {
			sumSuggest("65.00")(t, ds)
			if p := ds[1].Params; p["share"] != "50" || p["total_eur"] != "129.99" || p["limit_eur"] != "100.00" {
				t.Errorf("params %v", p)
			}
		}},
		{"tax advice up to 100 €: in full", base(wiso), []string{"", "steuerberatung_full"}, sumSuggest("39.99")},
		{"accepted lines: no notes", func() Snapshot {
			p := telecomBill(ownerID, d25(3, 5), "60")
			p.Lines[0].Decision = DecisionAccepted
			return base(p)()
		}, nil, nil},
		{"a bill of a Werbungskosten subscription is in_subscription, not counted again", func() Snapshot {
			p := telecomBill(ownerID, d25(3, 5), "60")
			p.Lines[0].Class = LineClass{Category: LineNone, Subcategory: "none", Classifier: ruleSubscription, Confidence: conf("1")}
			return base(p)()
		}, nil, nil},
		{"another telecom subscription marked for Werbungskosten shares the cap", func() Snapshot {
			s := base(mar)()
			s.Facts.Subscriptions = []SubscriptionTax{{ID: uuid.New(), UserID: ownerID, Name: "Mobilfunk Beispiel",
				Kind: "werbungskosten", Category: "telecom", Paid: dec("600"), Charges: 12, Deductible: dec("120"), Share: dec("0.2"),
				Visibility: scope.Private}}
			return s
		}, []string{"", "telekommunikation", "telekommunikation_subscription"}, nil},
		{"a telecom subscription the bills leave room for: no warning", func() Snapshot {
			s := base(mar)()
			s.Facts.Subscriptions = []SubscriptionTax{{ID: uuid.New(), UserID: ownerID, Name: "Mobilfunk Beispiel",
				Kind: "werbungskosten", Category: "telecom", Paid: dec("120"), Charges: 12, Deductible: dec("24"), Share: dec("0.2"),
				Visibility: scope.Private}}
			return s
		}, []string{"", "telekommunikation"}, nil},
		{"employer reimbursement of internet is detected", func() Snapshot {
			s := base(mar)()
			s.Facts.Medical.CreditsLoaded = true
			s.Facts.Medical.Credits = []Outflow{
				{ID: uuid.New(), OwnerID: ownerID, BookingDate: d25(4, 30), Amount: dec("20"), Name: "Beispiel GmbH",
					Purpose: "Erstattung Internetkosten April", CategoryKey: "income.reimbursement"},
				{ID: uuid.New(), OwnerID: ownerID, BookingDate: d25(4, 30), Amount: dec("5"), Name: "Vodafone GmbH",
					Purpose: "Gutschrift Erstattung Internet"}, // the provider's own credit note: a refund
				{ID: uuid.New(), OwnerID: ownerID, BookingDate: d25(4, 30), Amount: dec("2000"), Name: "Beispiel GmbH",
					Purpose: "Gehalt April", CategoryKey: "income.salary"},
			}
			return s
		}, []string{"", "telekommunikation", "telecom_reimbursed"}, func(t *testing.T, ds []Draft) {
			r := ds[2]
			if r.Params["amount_eur"] != "20.00" || r.Params["count"] != "1" || r.Severity != SevWarn || !r.Private {
				t.Errorf("reimbursed %+v", r)
			}
		}},
	})
}

func TestTelecomReimbursementWords(t *testing.T) {
	for purpose, want := range map[string]bool{
		"Auslagenersatz Handy 03/2025":          true,
		"Internetpauschale Homeoffice":          true,
		"Expense reimbursement phone bill":      true,
		"Erstattung Fahrtkosten":                false,
		"Rückzahlung Internet von Freund":       false,
		"Telefon":                               false,
		"Spesen Dienstreise, WLAN Hotel":        true,
		"Gutschrift Mobilfunkvertrag Kündigung": false,
	} {
		o := Outflow{Amount: dec("10"), Name: "Beispiel GmbH", Purpose: purpose}
		if got := telecomReimbursement(o); got != want {
			t.Errorf("%q: %v, want %v", purpose, got, want)
		}
	}
	if telecomReimbursement(Outflow{Amount: dec("10"), Purpose: "Erstattung Internet", StoryOf: uuid.New()}) {
		t.Error("a credit netted by a finance story is already in the bill's refund")
	}
}

// A bare phone/internet booking becomes a purchase whose line is telekommunikation_20, also from
// a provider the merchant table does not know (finance's housing.internet).
func TestTelecomBankOnlyPurchase(t *testing.T) {
	o := outflow("Stadtwerke Netz", "-39.90", d25(3, 3))
	o.CategoryKey = "housing.internet"
	d := only(t, groupPurchases(groupInput{Owner: ownerID, Outflows: []Outflow{o}}))
	r := classifyDeterministic(d.Lines[0].Rule)
	if !r.Final || r.Class.Category != LineWKOther || r.Class.Subcategory != subTelecom || r.Class.Classifier != ruleTelecom {
		t.Fatalf("class %+v", r)
	}
	// With its subscription marked for Werbungskosten the bill is R014's.
	sub := SubscriptionTax{ID: uuid.New(), UserID: ownerID, Name: "Internet", Kind: "werbungskosten", Category: "telecom",
		Evidence: []EvidenceKey{{Kind: "transaction", ID: o.ID}}}
	d = only(t, groupPurchases(groupInput{Owner: ownerID, Outflows: []Outflow{o}, Subs: []SubscriptionTax{sub}}))
	if r := classifyDeterministic(d.Lines[0].Rule); r.Class.Category != LineNone || r.Class.Classifier != ruleSubscription {
		t.Fatalf("subscription bill %+v", r)
	}
}

func TestAnswerClassPurchaseClasses(t *testing.T) {
	it := classifyItem{line: PurchaseLine{AmountEUR: ptr(dec("40"))}}
	for _, c := range []struct{ cat, sub, wantCat, wantSub string }{
		{"wk.arbeitsmittel", subTelecom, "wk.other", subTelecom},
		{"wk.other", subTaxAdviceLegacy, "wk.other", subSteuerberatung},
		{"wk.fortbildung", subSteuerberatung, "wk.other", subSteuerberatung},
		{"none", subTelecom, "none", subTelecom},
	} {
		got, _ := answerClass(classifyAnswer{Category: c.cat, Subcategory: c.sub, Confidence: 0.8, Reason: "unclear"}, it, "m")
		if string(got.Category) != c.wantCat || got.Subcategory != c.wantSub {
			t.Errorf("%s/%s → %s/%s", c.cat, c.sub, got.Category, got.Subcategory)
		}
	}
	if !strings.Contains(string(classifySchema([]string{"L1"})), `"telekommunikation_20"`) {
		t.Error("schema enum lacks telekommunikation_20")
	}
	if !subcategoryRe.MatchString(subTelecom) {
		t.Error("the API rejects telekommunikation_20")
	}
}

func TestWKClassParams(t *testing.T) {
	for _, y := range []int{2025, 2026} {
		p, ok := WKClassParamsFor(y)
		if !ok || !p.TelecomMonthlyCap.Value.Equal(dec("20")) || !p.TelecomFlatShare.Value.Equal(dec("0.2")) ||
			!p.AdviceSimplifyLimit.Value.Equal(dec("100")) || !p.AdviceMixedShare.Value.Equal(dec("0.5")) || p.Year != y {
			t.Errorf("%d: %+v", y, p)
		}
		for _, np := range p.List() {
			if np.Source.Label == "" || np.Source.URL == "" {
				t.Errorf("%d %s: no source", y, np.Key)
			}
		}
	}
	if wkClassParamsNear(2031).Year != 2026 || wkClassParamsNear(2019).Year != 2025 {
		t.Error("nearest year")
	}
}
