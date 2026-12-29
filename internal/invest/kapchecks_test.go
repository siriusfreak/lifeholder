package invest

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/invest/port"
	payrollport "github.com/siriusfreak/lifeholder/internal/payroll/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

var (
	stockCH = &Instrument{ID: uuid.New(), ISIN: "CH0038863350", Name: "Nestlé", Kind: InstrumentStock}
	stockDK = &Instrument{ID: uuid.New(), ISIN: "DK0062498333", Name: "Novo Nordisk", Kind: InstrumentStock}
)

func TestWithholdingReclaims(t *testing.T) {
	evs := []Event{
		ev(KindBuy, stockCH, "2025-01-10", "10", "-1000", ""),
		ev(KindBuy, stockU, "2025-01-10", "10", "-1000", ""),
		ev(KindBuy, stockDK, "2025-01-10", "10", "-1000", ""),
		// Nestlé: 35 % Verrechnungssteuer, 20 % of it is refundable.
		ev(KindDividend, stockCH, "2026-04-20", "", "600", ""),
		ev(KindWithholding, stockCH, "2026-04-20", "", "-210", ""),
		ev(KindDividend, stockCH, "2026-10-20", "", "400", ""),
		ev(KindWithholding, stockCH, "2026-10-20", "", "-140", ""),
		// Apple with a W-8BEN: 15 %, nothing to reclaim.
		ev(KindDividend, stockU, "2026-05-15", "", "100", ""),
		ev(KindWithholding, stockU, "2026-05-15", "", "-15", ""),
		// Novo: 27 %, 12 % refundable.
		ev(KindDividend, stockDK, "2026-03-28", "", "250", ""),
		ev(KindWithholding, stockDK, "2026-03-28", "", "-67.5", ""),
	}
	l := Replay(foreign, evs, PriceBook{}, day("2026-11-20"))
	rs := l.WithholdingReclaims(2026)
	if len(rs) != 2 {
		t.Fatalf("reclaims = %+v", rs)
	}
	ch, dk := rs[0], rs[1]
	if ch.ISIN != stockCH.ISIN || ch.Country != "CH" || ch.Payments != 2 || ch.Form != "Formular 86" ||
		ch.Deadline == nil || !ch.Deadline.Equal(day("2029-12-31")) {
		t.Errorf("CH = %+v", ch)
	}
	eqDec(t, "CH reclaimable", ch.Reclaimable, "200")
	eqDec(t, "CH rate", ch.Rate, "0.35")
	if dk.Country != "DK" || dk.Deadline != nil || dk.Authority != "Skattestyrelsen" {
		t.Errorf("DK = %+v", dk)
	}
	eqDec(t, "DK reclaimable", dk.Reclaimable, "30")
	// Creditable stays capped at 15 % per security.
	eqDec(t, "creditable", l.Year(2026).ForeignTaxCreditable, "202.5") // 150 + 15 + 37.5
	if w := l.Year(2026).Warnings(); !slices.Contains(w, "wht_reclaim:"+stockCH.ISIN) || slices.Contains(w, "wht_reclaim:"+stockU.ISIN) {
		t.Errorf("warnings = %v", w)
	}
}

func TestWithholdingReclaimsFranceADR(t *testing.T) {
	fr := &Instrument{ID: uuid.New(), ISIN: "FR0000120271", Name: "TotalEnergies", Kind: InstrumentStock}
	adr := &Instrument{ID: uuid.New(), ISIN: "US8740391003", Name: "Taiwan Semiconductor Mfg Co Ltd ADR", Kind: InstrumentStock}
	evs := []Event{
		ev(KindBuy, fr, "2025-01-10", "10", "-1000", ""),
		ev(KindBuy, adr, "2025-01-10", "10", "-1000", ""),
		// 25 % withheld; a non-resident owes 12.8 %, so 12.2 % comes back (not 10 %).
		ev(KindDividend, fr, "2026-04-20", "", "1000", ""),
		ev(KindWithholding, fr, "2026-04-20", "", "-250", ""),
		// 21 % Taiwanese tax on a US ISIN: no IRS form fits.
		ev(KindDividend, adr, "2026-04-20", "", "100", ""),
		ev(KindWithholding, adr, "2026-04-20", "", "-21", ""),
	}
	l := Replay(foreign, evs, PriceBook{}, day("2026-11-20"))
	rs := l.WithholdingReclaims(2026)
	if len(rs) != 1 || rs[0].Country != "FR" {
		t.Fatalf("reclaims = %+v", rs)
	}
	eqDec(t, "FR reclaimable", rs[0].Reclaimable, "122")
	eqDec(t, "FR treaty", rs[0].TreatyRate, "0.15")

	// Two accounts of one broker: one entry per security, the excess over the sum.
	half := rs[0]
	half.Payments, half.Gross, half.Withheld, half.Reclaimable = 1, d("4"), d("1"), d("0.49")
	m := mergeReclaims([]port.WithholdingReclaim{half}, []port.WithholdingReclaim{half})
	if len(m) != 1 || m[0].Payments != 2 {
		t.Fatalf("merged = %+v", m)
	}
	eqDec(t, "merged reclaimable", m[0].Reclaimable, "0.98")
}

func vpPrices(inst uuid.UUID) PriceBook {
	pb := PriceBook{}
	pb.Add(inst, PriceMark{AsOf: day("2024-12-31"), PriceEUR: d("100")})
	pb.Add(inst, PriceMark{AsOf: day("2025-12-31"), PriceEUR: d("110")})
	pb.Add(inst, PriceMark{AsOf: day("2026-11-18"), PriceEUR: d("120")})
	return pb
}

func TestVorabpauschaleChecksDomestic(t *testing.T) {
	base := []Event{ev(KindBuy, etfW, "2024-06-03", "10", "-950", "")}
	// 2025: 100 × 2.53 % × 0.7 = 1.771 per unit (growth 10 is larger), 10 units: 17.71 € on 2.1.2026.
	ok := append(slices.Clone(base), ev(KindVorabpauschale, etfW, "2026-01-02", "", "-17.70", ""))
	l := Replay(domestic, ok, vpPrices(etfW.ID), day("2026-11-20"))
	cs := l.VorabpauschaleChecks(2026, day("2026-11-20"))
	if len(cs) != 2 || cs[0].Status != port.VPOK || cs[0].ForYear != 2025 || cs[0].Reported == nil || !cs[0].BasiszinsVerified {
		t.Fatalf("checks = %+v", cs)
	}
	eqDec(t, "computed", cs[0].Computed, "17.71")
	eqDec(t, "taxable", cs[0].Taxable, "12.4") // 30 % Teilfreistellung
	// The running year: 2026 with the latest price 120 as the year end, 3.20 %: 2.24 per unit.
	if f := cs[1]; f.Status != port.VPForecast || f.ForYear != 2026 {
		t.Errorf("forecast = %+v", f)
	} else {
		eqDec(t, "forecast", f.Computed, "24.64") // 110 × 0.032 × 0.7 = 2.464 × 10
	}

	bad := append(slices.Clone(base), ev(KindVorabpauschale, etfW, "2026-01-02", "", "-30", ""))
	l = Replay(domestic, bad, vpPrices(etfW.ID), day("2026-11-20"))
	cs = l.VorabpauschaleChecks(2026, day("2026-11-20"))
	if cs[0].Status != port.VPMismatch || !slices.Contains(l.Year(2026).Warnings(), "vp_mismatch:"+etfW.ISIN+":2025") {
		t.Errorf("mismatch = %+v %v", cs, l.Year(2026).Warnings())
	}

	missing := append(slices.Clone(base), ev(KindDividend, stockX, "2026-03-01", "", "10", ""))
	l = Replay(domestic, missing, vpPrices(etfW.ID), day("2026-11-20"))
	cs = l.VorabpauschaleChecks(2026, day("2026-11-20"))
	if cs[0].Status != port.VPNotReported || !slices.Contains(l.Year(2026).Warnings(), "vp_not_reported:"+etfW.ISIN+":2025") {
		t.Errorf("not reported = %+v", cs)
	}
	// Early January: a dividend booked before the broker's Vorabpauschale is no proof it is missing.
	jan := append(slices.Clone(base), ev(KindDividend, stockX, "2026-01-02", "", "10", ""))
	l = Replay(domestic, jan, vpPrices(etfW.ID), day("2026-01-05"))
	if cs := l.VorabpauschaleChecks(2026, day("2026-01-05")); slices.ContainsFunc(cs, func(c port.VorabpauschaleCheck) bool {
		return c.Status == port.VPNotReported
	}) || slices.Contains(l.Year(2026).Warnings(), "vp_not_reported:"+etfW.ISIN+":2025") {
		t.Errorf("january = %+v", cs)
	}
	l = Replay(domestic, missing, vpPrices(etfW.ID), day("2026-11-20"))
	// The domestic broker's line is still only what it reported.
	if len(l.Year(2026).Lines().Funds) != 0 {
		t.Errorf("funds = %+v", l.Year(2026).Lines().Funds)
	}
}

func TestVorabpauschaleChecksForeign(t *testing.T) {
	evs := []Event{ev(KindBuy, etfW, "2024-06-03", "10", "-950", "")}
	l := Replay(foreign, evs, vpPrices(etfW.ID), day("2026-11-20"))
	cs := l.VorabpauschaleChecks(2026, day("2026-11-20"))
	if len(cs) != 2 || cs[0].Status != port.VPSelfDeclare || cs[0].Reported != nil || cs[1].Status != port.VPForecast {
		t.Fatalf("checks = %+v", cs)
	}
	eqDec(t, "declared", cs[0].Computed, "17.71")
	eqDec(t, "tax", cs[0].Tax, "3.27") // 12.40 × 26.375 %
	// A past year has no forecast.
	if cs := l.VorabpauschaleChecks(2025, day("2026-11-20")); len(cs) != 0 {
		t.Errorf("2025 = %+v", cs)
	}
}

func TestLossCertificates(t *testing.T) {
	a, b := uuid.New(), uuid.New()
	tr := port.AccountIncome{AccountID: uuid.New(), OwnerID: a, Label: "TR", Domestic: true, Visibility: scope.Household,
		Lines: port.Lines{StockGains: d("100"), StockLosses: d("600"), Dividends: d("50")}}
	ibkr := port.AccountIncome{AccountID: uuid.New(), OwnerID: a, Label: "IBKR", Visibility: scope.Private,
		Lines: port.Lines{StockGains: d("300")}}
	spouse := port.AccountIncome{AccountID: uuid.New(), OwnerID: b, Label: "Depot B", Domestic: true, Visibility: scope.Household,
		Lines: port.Lines{StockGains: d("400"), Interest: d("20")}}
	hs := lossCertificates(2026, []port.AccountIncome{tr, ibkr, spouse}, day("2026-11-20"))
	if len(hs) != 1 || hs[0].AccountID != tr.AccountID || hs[0].Pot != "stock" || hs[0].DeadlinePassed ||
		!hs[0].Deadline.Equal(day("2026-12-15")) || hs[0].Visibility != scope.Private {
		t.Fatalf("hints = %+v", hs)
	}
	eqDec(t, "loss", hs[0].Loss, "500")
	eqDec(t, "offsettable", hs[0].Offsettable, "500")
	eqDec(t, "effect", hs[0].TaxEffect, "131.88")
	if hs := lossCertificates(2026, []port.AccountIncome{tr, ibkr}, day("2026-12-20")); len(hs) != 1 || !hs[0].DeadlinePassed {
		t.Errorf("after the deadline = %+v", hs)
	}
	// Nothing to offset against: no hint.
	if hs := lossCertificates(2026, []port.AccountIncome{tr}, day("2026-11-20")); len(hs) != 0 {
		t.Errorf("alone = %+v", hs)
	}
	// A general loss (bond) offsets any income elsewhere.
	bond := port.AccountIncome{AccountID: uuid.New(), OwnerID: a, Label: "Bank", Domestic: true, Visibility: scope.Household,
		Lines: port.Lines{OtherLosses: d("80")}}
	hs = lossCertificates(2026, []port.AccountIncome{bond, spouse}, day("2026-11-20"))
	if len(hs) != 1 || hs[0].Pot != "general" || hs[0].Visibility != scope.Household {
		t.Fatalf("general = %+v", hs)
	}
	eqDec(t, "general offsettable", hs[0].Offsettable, "80")

	// Two loss pots share one gain pool: 5 000 of gains offset 5 000 of losses, not 10 000.
	lossA := port.AccountIncome{AccountID: uuid.New(), OwnerID: a, Label: "A", Domestic: true, Visibility: scope.Household,
		Lines: port.Lines{StockLosses: d("5000")}}
	lossB := port.AccountIncome{AccountID: uuid.New(), OwnerID: a, Label: "B", Domestic: true, Visibility: scope.Household,
		Lines: port.Lines{StockLosses: d("5000")}}
	gain := port.AccountIncome{AccountID: uuid.New(), OwnerID: a, Label: "C", Visibility: scope.Household,
		Lines: port.Lines{StockGains: d("5000")}}
	hs = lossCertificates(2026, []port.AccountIncome{lossA, lossB, gain}, day("2026-11-20"))
	total := decimal.Zero
	for _, h := range hs {
		total = total.Add(h.Offsettable)
	}
	if len(hs) != 1 || hs[0].AccountID != lossA.AccountID {
		t.Errorf("shared pool = %+v", hs)
	}
	eqDec(t, "shared pool", total, "5000")
	// A share pot first takes share gains, a general pot then only the income left.
	gen := port.AccountIncome{AccountID: uuid.New(), OwnerID: a, Label: "D", Domestic: true, Visibility: scope.Household,
		Lines: port.Lines{OtherLosses: d("1000")}}
	mixed := port.AccountIncome{AccountID: uuid.New(), OwnerID: a, Label: "E", Visibility: scope.Household,
		Lines: port.Lines{StockGains: d("3000"), Dividends: d("500")}}
	hs = lossCertificates(2026, []port.AccountIncome{gen, lossA, mixed}, day("2026-11-20"))
	if len(hs) != 2 {
		t.Fatalf("mixed = %+v", hs)
	}
	eqDec(t, "stock first", hs[0].Offsettable, "3000")
	eqDec(t, "general rest", hs[1].Offsettable, "500")
}

func TestAdviseWarningsPrivacy(t *testing.T) {
	a := uuid.New()
	shared := Account{ID: uuid.New(), OwnerID: a, Domestic: true, Visibility: scope.Household}
	private := Account{ID: uuid.New(), OwnerID: a, Visibility: scope.Private}
	rep := IncomeReport{Year: 2026, Accounts: []AccountReport{
		{Account: shared, Income: port.AccountIncome{AccountID: shared.ID, OwnerID: a, Domestic: true, Visibility: scope.Household,
			Lines: port.Lines{StockLosses: d("500")}}},
		{Account: private, Income: port.AccountIncome{AccountID: private.ID, OwnerID: a, Visibility: scope.Private,
			Lines: port.Lines{StockGains: d("800")}}},
	}}
	advise(&rep, day("2026-11-20"))
	if len(rep.LossCertificates) != 1 || rep.LossCertificates[0].Visibility != scope.Private {
		t.Fatalf("hints = %+v", rep.LossCertificates)
	}
	// The shared account's code would reveal the private gains: not set.
	if slices.Contains(rep.Accounts[0].Income.Warnings, "verlustbescheinigung:2026") {
		t.Errorf("warnings = %v", rep.Accounts[0].Income.Warnings)
	}
}

func TestExemptionPlan(t *testing.T) {
	a, b := uuid.New(), uuid.New()
	tr := port.AccountIncome{AccountID: uuid.New(), OwnerID: a, Label: "TR", Domestic: true, Visibility: scope.Household,
		ExemptionOrder: d("1000"), ExemptionUsed: d("300")}
	bank := port.AccountIncome{AccountID: uuid.New(), OwnerID: b, Label: "Bank", Domestic: true, Visibility: scope.Household,
		ExemptionOrder: d("1000"), ExemptionUsed: d("1000"), Withheld: port.Withheld{Total: d("100")}}
	ibkr := port.AccountIncome{AccountID: uuid.New(), OwnerID: a, Label: "IBKR", Visibility: scope.Private}
	now := day("2026-11-20")
	p := exemptionPlan(2026, []port.AccountIncome{tr, bank, ibkr}, []decimal.Decimal{d("300"), d("2500"), d("9000")}, now)
	if p == nil || !p.Joint || len(p.Accounts) != 2 || !p.NeedsChange || p.OverAllowance || !p.Applicable {
		t.Fatalf("plan = %+v", p)
	}
	eqDec(t, "allowance", p.Allowance, "2000")
	eqDec(t, "TR suggested", p.Accounts[0].Suggested, "214")    // 300 / 2800 × 2000
	eqDec(t, "bank suggested", p.Accounts[1].Suggested, "1786") // the rest
	eqDec(t, "tax on unused", p.TaxOnUnused, "100")             // 700 unused × 26.375 % > 100 withheld

	// Income below the allowance: each its income, the rest to the largest.
	p = exemptionPlan(2026, []port.AccountIncome{tr, bank}, []decimal.Decimal{d("295"), d("500")}, now)
	eqDec(t, "TR small", p.Accounts[0].Suggested, "300")
	eqDec(t, "bank small", p.Accounts[1].Suggested, "1700")

	// Orders above the allowance.
	tr.ExemptionOrder = d("1500")
	p = exemptionPlan(2026, []port.AccountIncome{tr, bank}, []decimal.Decimal{d("0"), d("0")}, now)
	if !p.OverAllowance || !p.NeedsChange {
		t.Errorf("over = %+v", p)
	}
	eqDec(t, "scaled", p.Accounts[0].Suggested.Add(p.Accounts[1].Suggested), "2000")
	// No domestic account: no plan.
	if p := exemptionPlan(2026, []port.AccountIncome{ibkr}, []decimal.Decimal{d("1")}, now); p != nil {
		t.Errorf("foreign only = %+v", p)
	}
	// A past year's orders are history: the plan is advice only.
	tr.ExemptionJoint = true
	if p := exemptionPlan(2025, []port.AccountIncome{tr, bank}, []decimal.Decimal{d("1"), d("1")}, now); p.Applicable ||
		!p.Accounts[0].Joint || p.Accounts[1].Joint {
		t.Errorf("past year = %+v", p)
	}
}

func TestSuggestLots(t *testing.T) {
	owner, spouse := uuid.New(), uuid.New()
	acme := Instrument{ID: uuid.New(), ISIN: "XX0000000002", Name: "ACME GROUP INC", Kind: InstrumentStock}
	month := func(s string) time.Time { return day(s + "-01") }
	vests := []payrollport.EquityVest{
		{PersonID: owner, PayslipID: uuid.New(), Employer: "ACME GmbH", Period: month("2025-12"), Amount: d("30000"), Inferred: true},
		{PersonID: owner, PayslipID: uuid.New(), Employer: "ACME GmbH", Period: month("2026-05"), Label: "GWV RSU Zuteilung", Amount: d("24130")},
		{PersonID: owner, PayslipID: uuid.New(), Employer: "ACME GmbH", Period: month("2026-11"), Label: "GWV RSU Zuteilung", Amount: d("22000")},
		{PersonID: owner, PayslipID: uuid.New(), Employer: "Former Employer AG", Period: month("2024-03"), Label: "RSU", Amount: d("5000")},
		{PersonID: owner, PayslipID: uuid.New(), Employer: "ACME GmbH", Period: month("2026-05"), Label: "Aktien ESPP", Amount: d("900"),
			Kind: payrollport.EquityPurchase},
		{PersonID: spouse, PayslipID: uuid.New(), Employer: "ACME GmbH", Period: month("2026-05"), Label: "RSU", Amount: d("1000")},
	}
	pb := PriceBook{}
	pb.Add(acme.ID, PriceMark{AsOf: day("2026-05-10"), PriceEUR: d("100.5")})
	got := suggestLots(acme, day("2026-09-22"), owner, vests, pb)
	if len(got) != 3 {
		t.Fatalf("lots = %+v", got)
	}
	dec, may, espp := got[0], got[1], got[2]
	// ESPP: the benefit is the discount only; no share count from it, the price of the month stands.
	if !espp.Purchase || espp.Quantity != nil || espp.PriceEUR == nil || !espp.PriceEUR.Equal(d("100.5")) ||
		espp.Note != "ESPP 05/2026: Kosten = Kurswert beim Kauf (Kaufpreis + geldwerter Vorteil)" {
		t.Errorf("espp = %+v", espp)
	}
	if !dec.AcquiredOn.Equal(day("2025-12-31")) || !dec.Inferred || dec.Quantity != nil || !dec.EmployerMatch {
		t.Errorf("december = %+v", dec)
	}
	if !may.AcquiredOn.Equal(day("2026-05-31")) || may.Quantity == nil || !may.Quantity.Equal(d("240")) ||
		may.Purchase || may.Note != "RSU 05/2026: Kosten = Kurswert bei Vest (geldwerter Vorteil laut Gehaltsabrechnung ÷ Stück)" {
		t.Errorf("may = %+v", may)
	}
	if !employerMatches("ACME GmbH", acme) || employerMatches("Abrechnung der Brutto/Netto-Bezüge", acme) {
		t.Error("employer match")
	}
}

// Audit 2026-11 (payroll F2): a vest with a «Sell to Cover» line suggests the delivered value as the
// lot's cost; with a price the delivered shares are estimated, with one vest and no price the
// transferred quantity prices the lot.
func TestSuggestLotsSellToCover(t *testing.T) {
	owner := uuid.New()
	acme := Instrument{ID: uuid.New(), ISIN: "XX0000000002", Name: "ACME GROUP INC", Kind: InstrumentStock}
	sold := d("41000")
	v := payrollport.EquityVest{PersonID: owner, PayslipID: uuid.New(), Employer: "ACME GmbH", Period: day("2026-05-01"),
		Label: "GWV RSU Zuteilung", Amount: d("100000"), Kind: payrollport.EquityRSU, SoldToCover: &sold}
	got := suggestLots(acme, day("2026-09-22"), owner, []payrollport.EquityVest{v}, PriceBook{})
	if len(got) != 1 || got[0].DeliveredEUR == nil || !got[0].DeliveredEUR.Equal(d("59000")) || got[0].Quantity != nil ||
		!strings.Contains(got[0].Note, "Sell to Cover") {
		t.Fatalf("lots = %+v", got)
	}
	priceSingleDelivered(got, d("500"))
	if got[0].Quantity == nil || !got[0].Quantity.Equal(d("500")) || got[0].PriceEUR == nil || !got[0].PriceEUR.Equal(d("118")) {
		t.Errorf("single vest = %+v", got[0])
	}
	// With a price of the month: the delivered shares.
	pb := PriceBook{}
	pb.Add(acme.ID, PriceMark{AsOf: day("2026-05-10"), PriceEUR: d("100")})
	got = suggestLots(acme, day("2026-09-22"), owner, []payrollport.EquityVest{v}, pb)
	if got[0].Quantity == nil || !got[0].Quantity.Equal(d("590")) {
		t.Errorf("priced = %+v", got[0])
	}
	// A vest another transfer already took from is not assumed to be wholly in this one.
	got = suggestLots(acme, day("2026-09-22"), owner, []payrollport.EquityVest{v}, PriceBook{})
	copyID := uuid.New()
	markTaken(got, []payrollport.EquityVest{{PayslipID: v.PayslipID, PayslipIDs: []uuid.UUID{v.PayslipID, copyID}}},
		map[uuid.UUID]decimal.Decimal{copyID: d("200"), uuid.New(): d("7")})
	priceSingleDelivered(got, d("500"))
	if got[0].TakenElsewhere == nil || !got[0].TakenElsewhere.Equal(d("200")) || got[0].Quantity != nil || got[0].PriceEUR != nil {
		t.Errorf("taken = %+v", got[0])
	}
	// Two vests without a price: the owner splits the quantity.
	v2 := v
	v2.PayslipID, v2.Period = uuid.New(), day("2026-08-01")
	got = suggestLots(acme, day("2026-09-22"), owner, []payrollport.EquityVest{v, v2}, PriceBook{})
	priceSingleDelivered(got, d("500"))
	if len(got) != 2 || got[0].Quantity != nil || got[1].Quantity != nil {
		t.Errorf("two vests = %+v", got)
	}
}

type fakeEquity struct{ vests []payrollport.EquityVest }

func (f fakeEquity) EquityVests(_ context.Context, s scope.Scope, from, to time.Time) ([]payrollport.EquityVest, error) {
	var out []payrollport.EquityVest
	for _, v := range f.vests {
		if v.PersonID == s.UserID && !v.Period.Before(from.AddDate(0, 0, -31)) && !v.Period.After(to) {
			out = append(out, v)
		}
	}
	return out, nil
}

func TestTransferLotsFromPayslips(t *testing.T) {
	f := newFixture(t)
	a, b := f.hh.A, f.hh.B
	acct, _, err := f.svc.CreateAccount(ctx, a, CreateAccountInput{Broker: BrokerOther, AccountRef: "x", Label: "Depot"})
	if err != nil {
		t.Fatal(err)
	}
	vest := payrollport.EquityVest{PersonID: a.UserID, PayslipID: uuid.New(), DocumentID: uuid.New(), Employer: "ACME GmbH",
		Period: day("2026-05-01"), Label: "GWV RSU Zuteilung", Amount: d("1500")}
	in := TransferInput{AccountID: acct.ID, ISIN: "XX0000000002", Name: "ACME Group", ReceivedOn: day("2026-09-22"),
		Lots: []LotInput{{AcquiredOn: day("2026-05-31"), Quantity: d("15"), Total: dp("1500"), PayslipID: &vest.PayslipID}}}
	// Without payroll, or with a payslip that is not the caller's vest: refused.
	if _, err := f.svc.CreateTransfer(ctx, a, in); !errors.Is(err, ErrInvalid) {
		t.Fatalf("no payroll: %v", err)
	}
	f.svc.WithEquity(fakeEquity{vests: []payrollport.EquityVest{vest}})
	forged := in
	other := uuid.New()
	forged.Lots = []LotInput{{AcquiredOn: day("2026-05-31"), Quantity: d("15"), Total: dp("1500"), PayslipID: &other}}
	if _, err := f.svc.CreateTransfer(ctx, a, forged); !errors.Is(err, ErrInvalid) {
		t.Fatalf("forged payslip: %v", err)
	}
	e, err := f.svc.CreateTransfer(ctx, a, in)
	if err != nil {
		t.Fatal(err)
	}
	if len(e.Lots) != 1 || e.Lots[0].SourcePayslipID == nil || *e.Lots[0].SourcePayslipID != vest.PayslipID {
		t.Fatalf("lots = %+v", e.Lots)
	}
	links := func(s scope.Scope) int {
		var n int
		if err := f.db.InScope(ctx, s, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT count(*) FROM evidence_links WHERE from_kind = 'payslip' AND from_id = $1
				AND to_kind = 'broker_event' AND to_id = $2 AND role = 'cost_basis' AND visibility = 'private' AND manual`,
				vest.PayslipID, e.ID).Scan(&n)
		}); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if links(a) != 1 || links(b) != 0 {
		t.Errorf("links: owner %d, spouse %d", links(a), links(b))
	}

	sg, err := f.svc.SuggestTransferLots(ctx, a, e.ID)
	if err != nil || !sg.Available || len(sg.Lots) != 1 || sg.Lots[0].PayslipID != vest.PayslipID || sg.Unestimated != 1 {
		t.Fatalf("suggestions = %+v %v", sg, err)
	}
	if _, err := f.svc.SuggestTransferLots(ctx, b, e.ID); !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrForbidden) {
		t.Errorf("spouse suggestions: %v", err)
	}
	// A second transfer is still offered the vest the first one's lots took from (its shares may come
	// over several transfers), marked with the shares taken and not counted (review D3).
	in2 := TransferInput{AccountID: acct.ID, ISIN: "XX0000000002", Name: "ACME Group", ReceivedOn: day("2026-10-15"),
		Lots: []LotInput{{AcquiredOn: day("2026-05-31"), Quantity: d("3"), Total: dp("300")}}}
	e2, err := f.svc.CreateTransfer(ctx, a, in2)
	if err != nil {
		t.Fatal(err)
	}
	if sg, err := f.svc.SuggestTransferLots(ctx, a, e2.ID); err != nil || len(sg.Lots) != 1 || sg.Lots[0].TakenElsewhere == nil ||
		!sg.Lots[0].TakenElsewhere.Equal(d("15")) || sg.Unestimated != 0 {
		t.Fatalf("taken vest: %+v %v", sg, err)
	}

	// The vest's payslip changes (another copy of the month became the dedup winner, or the payslip
	// was deleted): lots that already name it stay editable.
	f.svc.WithEquity(fakeEquity{})
	edited := []LotInput{{AcquiredOn: day("2026-05-31"), Quantity: d("9"), Price: dp("166.67"), PayslipID: &vest.PayslipID}}
	if _, err := f.svc.SetTransferLots(ctx, a, e.ID, edited); err != nil {
		t.Fatalf("re-save with a stored payslip: %v", err)
	}
	// A new lot may name any stored copy of the vest's month.
	copyID := uuid.New()
	vest2 := vest
	vest2.PayslipID, vest2.PayslipIDs = uuid.New(), []uuid.UUID{copyID}
	vest2.Period = day("2026-08-01")
	f.svc.WithEquity(fakeEquity{vests: []payrollport.EquityVest{vest, vest2}})
	edited = append(edited, LotInput{AcquiredOn: day("2026-08-31"), Quantity: d("2"), Price: dp("100"), PayslipID: &copyID})
	if _, err := f.svc.SetTransferLots(ctx, a, e.ID, edited); err != nil {
		t.Fatalf("copy of the month: %v", err)
	}
	if _, err := f.svc.SetTransferLots(ctx, a, e.ID, append(edited, LotInput{AcquiredOn: day("2026-08-31"), Quantity: d("1"),
		Price: dp("100"), PayslipID: &other})); !errors.Is(err, ErrInvalid) {
		t.Fatalf("forged id on edit: %v", err)
	}

	// Lots without the payslip drop the link.
	plain := []LotInput{{AcquiredOn: day("2026-05-31"), Quantity: d("15"), Total: dp("1500")}}
	if _, err := f.svc.SetTransferLots(ctx, a, e.ID, plain); err != nil {
		t.Fatal(err)
	}
	if links(a) != 0 {
		t.Error("link kept after the lots changed")
	}
	// An event deleted outside the drawer (a sync's reconciliation) takes its links along.
	if _, err := f.svc.SetTransferLots(ctx, a, e.ID, in.Lots); err != nil || links(a) != 1 {
		t.Fatalf("relink: %v %d", err, links(a))
	}
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		if _, err := deleteLots(ctx, tx, e.ID); err != nil {
			return err
		}
		return deleteEvents(ctx, tx, []uuid.UUID{e.ID})
	}); err != nil {
		t.Fatal(err)
	}
	if links(a) != 0 {
		t.Error("cost_basis link left behind a deleted event")
	}
}
