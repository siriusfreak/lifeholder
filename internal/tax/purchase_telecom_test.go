package tax

import (
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The months a phone or internet bill covers (R 9.1 Abs. 5 LStR: at most 20 € a month), the cap
// they share with a subscription marked for Werbungskosten (R014), the gross amount of a bill with
// net item lines, and the merchant rows reviewed against the register.

func TestTelecomPeriod(t *testing.T) {
	paid := d25(5, 16)
	for _, c := range []struct {
		desc string
		from string
		n    int
		ok   bool
	}{
		{"Internet Grundpreis 01.06.25 - 30.06.25", "2025-06", 1, true},
		{"Tarif XL, 01.05.25 - 24.05.25 (anteilig)", "2025-05", 1, true},
		{"Tarif XL, 25.05.25 - 31.05.25", "2025-05", 1, true},
		{"Grundgebühr 01.01.2025 bis 31.03.2025", "2025-01", 3, true},
		{"Quartal 01.10. - 31.12.2025", "2025-10", 3, true},
		{"Fax-Option 04/2025-03/2026 (1 Jahr)", "2025-04", 12, true},
		{"Jahresgebühr Telefonie", "2025-05", 12, true},
		{"Vierteljährliche Rechnung", "2025-05", 3, true},
		{"Paket 6 Monate", "2025-05", 6, true},
		{"Glasfaser (monatlich, Monate 1 bis 6 reduziert)", "2025-05", 1, false},
		{"Mobilfunk, 24 Monate Mindestlaufzeit", "2025-05", 1, false},
		{"Kabel Internet", "2025-05", 1, false},
		{"Datenpaket 99 Monate", "2025-05", maxTelecomMonths, true},
		{"Zeitraum 31.02.25 - 30.06.25", "2025-05", 1, false}, // no such day
	} {
		from, n, ok := telecomPeriod(c.desc, paid)
		if from.Format("2006-01") != c.from || n != c.n || ok != c.ok {
			t.Errorf("%q: %s %d %v, want %s %d %v", c.desc, from.Format("2006-01"), n, ok, c.from, c.n, c.ok)
		}
	}
}

func telecomLine(owner uuid.UUID, merchant, desc string, on time.Time, amount string) Purchase {
	return regPurchase(owner, scope.Private, merchant, on,
		lineSpec{desc: desc, amount: amount, cat: LineWKOther, sub: subTelecom, conf: "0.85"})
}

// A quarterly or annual bill is capped at 20 € for each month it covers, not as one month.
func TestTelecomMultiMonthBill(t *testing.T) {
	q := telecomLine(ownerID, "Beispiel Telecom GmbH", "Grundgebühr 01.01.2025 - 31.03.2025", d25(1, 10), "300")
	y := telecomLine(ownerID, "Beispiel Telecom GmbH", "Jahrespaket Internet", d25(2, 1), "1500")
	small := telecomLine(ownerID, "Beispiel Telecom GmbH", "Option 04/2025-03/2026", d25(5, 16), "12.00")
	single := calcLine(q, q.Lines[0], false, mustParams(t, 2025))
	wantDeductible(t, single, "60") // 20 % of 300, within 3 × 20 €
	c := lineCalcs(t, []Purchase{q})
	wantDeductible(t, c[q.Lines[0].ID], "60")
	if got := c[q.Lines[0].ID]; len(got.CapDraws) != 3 || got.CapDraws[2].Month != "2025-03" || !got.CapDraws[0].Got.Equal(dec("20")) {
		t.Errorf("draws %+v", got.CapDraws)
	}
	wantDeductible(t, lineCalcs(t, []Purchase{small})[small.Lines[0].ID], "2.40")
	c = lineCalcs(t, []Purchase{y, small})
	wantDeductible(t, c[y.Lines[0].ID], "240") // 300 € flat, capped at 12 × 20 €
	// The annual bill (paid first) took every month from February to January; the option bill
	// covering April to March keeps only its February and March parts.
	wantDeductible(t, c[small.Lines[0].ID], "0.40")
	if !c[y.Lines[0].ID].CapCut.Equal(dec("60")) {
		t.Errorf("cut %s", c[y.Lines[0].ID].CapCut)
	}

	// A monthly contract in a month the quarterly bill covers shares that month's cap: the
	// quarterly bill (paid first) took February's 20 €, so the monthly bill of February gets
	// nothing; April is outside the quarter.
	feb := telecomBill(ownerID, d25(2, 5), "60")
	apr := telecomBill(ownerID, d25(4, 5), "60")
	c = lineCalcs(t, []Purchase{q, feb, apr})
	wantDeductible(t, c[q.Lines[0].ID], "60")
	wantDeductible(t, c[feb.Lines[0].ID], "0")
	wantDeductible(t, c[apr.Lines[0].ID], "12")

	// A smaller quarterly bill leaves room: 90 € → 6 € a month, February's bill gets 14 €.
	q2 := telecomLine(ownerID, "Beispiel Telecom GmbH", "Grundgebühr 01.01.2025 - 31.03.2025", d25(1, 10), "90")
	c = lineCalcs(t, []Purchase{q2, feb})
	wantDeductible(t, c[q2.Lines[0].ID], "18")
	wantDeductible(t, c[feb.Lines[0].ID], "12")
	feb2 := telecomBill(ownerID, d25(2, 6), "100")
	c = lineCalcs(t, []Purchase{q2, feb, feb2})
	wantDeductible(t, c[feb2.Lines[0].ID], "2") // 20 − 6 − 12
}

// R014: a subscription marked for Werbungskosten and another contract in Purchases together get
// at most 20 € a month.
func TestTelecomSubscriptionSharesCap(t *testing.T) {
	sub := uuid.New()
	charges := func() []SubscriptionCharge {
		var out []SubscriptionCharge
		for m := time.January; m <= time.December; m++ {
			out = append(out, SubscriptionCharge{On: d25(m, 3), Amount: dec("50")})
		}
		return out
	}
	base := func(ps ...Purchase) func() Snapshot {
		return func() Snapshot {
			s := withWages(snapshot(2025), employee(ownerID, "60000", scope.Household))
			s.Viewer = ownerID
			s.Facts.Purchases = ps
			s.Facts.Subscriptions = []SubscriptionTax{{ID: sub, UserID: ownerID, Name: "Mobilfunk Beispiel",
				Kind: "werbungskosten", Category: "telecom", Share: dec("0.2"), Paid: dec("600"), Deductible: dec("120"),
				Charges: 12, PeriodMonths: 1, Monthly: dec("50"), ChargeList: charges(), Visibility: scope.Private}}
			return s
		}
	}
	amount := func(want string) func(t *testing.T, ds []Draft) {
		return func(t *testing.T, ds []Draft) {
			if got := ds[0].Suggest[0].Amount; !got.Equal(dec(want)) {
				t.Fatalf("R014 amount %s, want %s", got, want)
			}
		}
	}
	march := telecomBill(ownerID, d25(3, 10), "150") // 30 € flat → March's 20 € cap
	april := telecomBill(ownerID, d25(4, 10), "40")  // 8 € → 12 € left in April
	runRuleCases(t, ruleSubscriptions, []ruleCase{
		{"alone: 12 × 10 €", base(), []string{"werbungskosten"}, amount("120")},
		{"March taken by the bill, April shared", base(march, april), []string{"werbungskosten"}, amount("110")},
		{"the spouse's bill does not share the cap", base(telecomBill(spouseID, d25(3, 10), "150")), []string{"werbungskosten"},
			amount("120")},
	})
	runRuleCases(t, ruleWorkExpenses, []ruleCase{
		{"the shared cap is explained", base(march), []string{"", "telekommunikation", "telekommunikation_subscription"}, nil},
	})
	// A quarterly charge spreads over its months like a purchase bill.
	x := SubscriptionTax{Share: dec("0.2"), PeriodMonths: 3, ChargeList: []SubscriptionCharge{{On: d25(1, 5), Amount: dec("150")}}}
	if got := telecomFlatWithin(x, 2025, map[string]decimal.Decimal{"2025-02": dec("15")}); !got.Equal(dec("25")) {
		t.Errorf("quarterly with February used: %s, want 10 + 5 + 10", got)
	}
}

func TestDifferenceClass(t *testing.T) {
	tel := LineClass{Category: LineWKOther, Subcategory: subTelecom}
	adv := LineClass{Category: LineWKOther, Subcategory: subTaxAdviceLegacy}
	adv2 := LineClass{Category: LineWKOther, Subcategory: subSteuerberatung}
	none := LineClass{Category: LineNone, Subcategory: "none"}
	pc := LineClass{Category: LineArbeitsmittel, Subcategory: "computer"}
	for _, c := range []struct {
		name   string
		items  []LineClass
		amount *decimal.Decimal
		want   string
	}{
		{"VAT of a telecom bill with net items", []LineClass{tel, tel}, ptr(dec("7.98")), subTelecom},
		{"tax advice, both spellings", []LineClass{adv, adv2}, ptr(dec("1")), subSteuerberatung},
		{"a discount stays none", []LineClass{tel}, ptr(dec("-6.95")), ""},
		{"a device on the bill: mixed", []LineClass{tel, none}, ptr(dec("3")), ""},
		{"an Arbeitsmittel's VAT belongs to its cost", []LineClass{pc}, ptr(dec("100")), ""},
		{"no items", nil, ptr(dec("3")), ""},
		{"no amount", []LineClass{tel}, nil, ""},
	} {
		got, ok := differenceClass(c.items, c.amount)
		if ok != (c.want != "") || (ok && (got.Subcategory != c.want || got.Category != LineWKOther || got.Classifier != ruleDifference)) {
			t.Errorf("%s: %+v %v", c.name, got, ok)
		}
	}
	// The gross bill counts: net 42.00 + VAT 7.98, 20 % of each.
	p := regPurchase(ownerID, scope.Private, "Beispiel Telecom GmbH", d25(6, 20),
		lineSpec{desc: "Grundpreis 01.06.25 - 30.06.25", amount: "42.00", cat: LineWKOther, sub: subTelecom},
		lineSpec{desc: differenceDescription, amount: "7.98", cat: LineWKOther, sub: subTelecom})
	p.Lines[1].LineNo = differenceLineNo
	sum := decimal.Zero
	for _, c := range lineCalcs(t, []Purchase{p}) {
		sum = sum.Add(c.Deductible)
	}
	if !sum.Equal(dec("10.00")) { // each line's 20 % rounded to cents
		t.Errorf("gross bill %s, want 10.00", sum)
	}
}

// The VAT line of a quarterly bill covers the quarter like its items, not the month it was paid:
// a monthly bill of the paid month keeps its share of that month's cap.
func TestTelecomDifferenceLinePeriod(t *testing.T) {
	q := regPurchase(ownerID, scope.Private, "Beispiel Telecom GmbH", d25(3, 10),
		lineSpec{desc: "Grundgebühr 01.01.2025 - 31.03.2025 (netto)", amount: "150", cat: LineWKOther, sub: subTelecom},
		lineSpec{desc: differenceDescription, amount: "28.50", cat: LineWKOther, sub: subTelecom})
	q.Lines[1].LineNo = differenceLineNo
	mar := telecomBill(ownerID, d25(3, 12), "70")
	c := lineCalcs(t, []Purchase{q, mar})
	d := c[q.Lines[1].ID]
	if got := d.TelecomMonths(); len(got) != 3 || got[0] != "2025-01" {
		t.Fatalf("difference line months %v, want the quarter", got)
	}
	wantDeductible(t, d, "5.70")
	// March: 10 € of the items, 1.90 € of the VAT, 8.10 € left of the monthly bill's 14 €.
	wantDeductible(t, c[mar.Lines[0].ID], "8.10")
}

func TestMerchantRowsReview(t *testing.T) {
	for _, c := range []struct {
		merchant, desc string
		cat            LineCategory
		sub            string
		final          bool
	}{
		{"Beispiel Holding GmbH Beispiel-Apotheke via Wolt Enterprises Deutschland GmbH", "Bestellung", LineKrankheit, "medical", true},
		{"Restaurant Beispiel via Wolt Enterprises Deutschland GmbH", "Bestellung", LineNone, "none", true},
		{"Beispiel Apotheke", "Rezept", LineKrankheit, "medical", true},
		{"Claude", "Pro plan", LineArbeitsmittel, "software_cloud", true},
		{"claude.ai", "Max plan", LineArbeitsmittel, "software_cloud", true},
		{"Claude Beispielmann", "Miete", "", "", false}, // a person's name: not the merchant table's
		{"IONOS SE", "Root-Server", LineArbeitsmittel, "software_cloud", true},
		{"OVHcloud", "Dedicated Server", LineArbeitsmittel, "software_cloud", true},
		{"Flink SE", "Einkauf", LineNone, "none", true},
		{"FLIX SE", "Ticket", LineNone, "none", true},
		{"Nederlandse Spoorwegen", "Ticket", LineNone, "none", true},
		{"Patreon Membership", "Monthly", LineNone, "none", true},
		{"Google YouTubePremium", "Abo", LineNone, "none", true},
		{"FitX", "Beitrag", LineNone, "none", true},
		{"Netflix", "Abo", LineNone, "none", true},
		{"Telekom Deutschland GmbH", "Zuhause, Grundpreis 01.06.25 - 30.06.25", LineWKOther, subTelecom, true},
	} {
		r := classifyDeterministic(ruleInput{MerchantNorm: normMerchant(c.merchant), Desc: c.desc, LineNo: 1})
		if r.Final != c.final || (c.final && (r.Class.Category != c.cat || r.Class.Subcategory != c.sub)) {
			t.Errorf("%s: %+v", c.merchant, r)
		}
	}
	// A pharmacy order through a delivery app is uncertain: listed, never suggested.
	p := regPurchase(ownerID, scope.Private, "Beispiel-Apotheke via Wolt", d25(3, 3),
		lineSpec{desc: "Bestellung", amount: "12", cat: LineKrankheit, sub: "medical", conf: "0.45"})
	p.Lines[0].Class.Classifier = ruleMerchant
	lc := calcLine(p, p.Lines[0], false, mustParams(t, 2025))
	if !lc.Has(LineFlagLowConfidence) || lc.Suggestable(false) {
		t.Errorf("pharmacy via delivery %+v", lc.Flags)
	}
}

// The class rules over many lines stay O(n log n): a register of n phone, internet and tax advice
// bills (two contracts a month, a quarterly one, accepted and pending) at growing n.
func BenchmarkApplyClassRules(b *testing.B) {
	for _, n := range []int{250, 1000, 4000} {
		ps := benchRegister(n)
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			for range b.N {
				registerLines(ps, ownerID, paramsNear(2025))
			}
		})
	}
}

func benchRegister(n int) []Purchase {
	ps := make([]Purchase, 0, n)
	for i := range n {
		on := time.Date(2024+i%3, time.Month(1+i%12), 1+i%28, 0, 0, 0, 0, time.UTC)
		var p Purchase
		switch i % 4 {
		case 0, 1:
			p = telecomBill(ownerID, on, "60")
		case 2:
			p = telecomLine(ownerID, "Beispiel Telecom GmbH", "Vierteljährliche Rechnung", on, "150")
		default:
			p = adviceBill(ownerID, "Beispiel Steuer", on, "30")
		}
		if i%2 == 0 {
			at := on.AddDate(0, 1, 0)
			p.Lines[0].Decision, p.Lines[0].DecidedAt = DecisionAccepted, &at
		}
		ps = append(ps, p)
	}
	return ps
}
