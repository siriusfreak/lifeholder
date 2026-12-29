package tax

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// --- R135 ---

func TestMoveServiceKind(t *testing.T) {
	cases := []struct {
		merchant string
		texts    []string
		want     string
	}{
		{"Umzüge Beispiel GmbH", nil, MoveServiceHousehold},
		{"Beispiel Transporte", []string{"Möbeltransport 3 Helfer"}, MoveServiceHousehold},
		{"Glanz & Co", []string{"Endreinigung Wohnung"}, MoveServiceHousehold},
		{"Räumdienst Muster", []string{"Entrümpelung Keller"}, MoveServiceHousehold},
		{"Muster Montageservice", nil, MoveServiceCraft},
		{"Beispiel Handwerk", []string{"Küchenmontage, Arbeitszeit 4 h"}, MoveServiceCraft},
		{"PayPal Europe S.a.r.l. et Cie S.C.A", nil, MoveServiceUnclear},
		{"Klarna", nil, MoveServiceUnclear},
		{"PayPal *Beispielshop", nil, ""}, // a payee behind the wallet: not unclear
		{"Supermarkt Muster", []string{"Lebensmittel"}, ""},
	}
	for _, tc := range cases {
		if got := moveServiceKind(tc.merchant, tc.texts); got != tc.want {
			t.Errorf("%q %v = %q, want %q", tc.merchant, tc.texts, got, tc.want)
		}
	}
}

func TestRentSwitchesAndMerge(t *testing.T) {
	old, nw, other := uuid.New(), uuid.New(), uuid.New()
	rents := []RentContract{
		{ID: old, FirstCharge: ptr(day(2022, 1, 1)), LastCharge: ptr(day(2026, 2, 1))},
		{ID: nw, FirstCharge: ptr(day(2026, 3, 1))},
		{ID: other, FirstCharge: ptr(day(2024, 5, 1))}, // a garage: no other rent stops near it
	}
	got := RentSwitches(rents)
	if len(got) != 1 || !got[0].Equal(day(2026, 3, 1)) {
		t.Fatalf("switches %v", got)
	}
	// A claim detected from the same rent wins; a second, distant rent switch stays.
	ms := mergeMoves([]time.Time{day(2026, 3, 5)}, []time.Time{day(2026, 3, 1), day(2026, 10, 1)})
	if len(ms) != 2 || ms[0].Source != MoveFromClaim || !ms[1].On.Equal(day(2026, 10, 1)) || ms[1].Source != MoveFromRent {
		t.Fatalf("merged %+v", ms)
	}
}

func TestR135MoveServices(t *testing.T) {
	s := withWages(snapshot(2026), employee(ownerID, "60000", scope.Household))
	s.Facts.Moves = []MoveEvent{{On: day(2026, 3, 10), Source: MoveFromRent}}
	movers := regPurchase(ownerID, scope.Household, "Umzüge Beispiel GmbH", day(2026, 3, 2),
		lineSpec{desc: "Umzug 2 Mann 6 h", amount: "1500", cat: LineUnclassified})
	wallet := regPurchase(ownerID, scope.Household, "PayPal Europe S.a.r.l. et Cie S.C.A", day(2026, 5, 1),
		lineSpec{desc: "", amount: "200", cat: LineUnclassified})
	assembly := regPurchase(ownerID, scope.Private, "Muster Montageservice", day(2026, 5, 20),
		lineSpec{desc: "Schrankmontage", amount: "400", cat: LineNone})
	late := regPurchase(ownerID, scope.Household, "Umzüge Beispiel GmbH", day(2026, 8, 1), // past +3 months
		lineSpec{desc: "Umzug", amount: "900", cat: LineUnclassified})
	classified := regPurchase(ownerID, scope.Household, "Glanz Reinigung", day(2026, 3, 20),
		lineSpec{desc: "Reinigung", amount: "300", cat: LineHaushaltsnah}) // already §35a: R040's
	cash := regPurchase(ownerID, scope.Household, "Glanz Reinigung", day(2026, 3, 21),
		lineSpec{desc: "Endreinigung", amount: "250", cat: LineUnclassified})
	cash.PaymentChannel = channelCash
	small := regPurchase(ownerID, scope.Household, "Muster Montageservice", day(2026, 3, 22),
		lineSpec{desc: "Dübel", amount: "12", cat: LineUnclassified})
	decided := regPurchase(ownerID, scope.Household, "Muster Montageservice", day(2026, 3, 23),
		lineSpec{desc: "Lampenmontage", amount: "150", cat: LineUnclassified})
	decided.Lines[0].Decision = DecisionRejected
	s.Facts.Purchases = []Purchase{movers, wallet, assembly, late, classified, cash, small, decided}

	ds := ruleMoveServices(NewRuleContext(s))
	if len(ds) != 3 {
		t.Fatalf("drafts %+v", ds)
	}
	byKey := map[string]Draft{}
	for _, d := range ds {
		byKey[d.Key] = d
		if !d.Private || d.Form != FormHaushaltsnah || d.Params["date"] != "2026-03-10" {
			t.Errorf("draft %+v", d)
		}
	}
	m := byKey[movers.ID.String()]
	if m.Variant != MoveServiceHousehold || m.Effect == nil || m.Effect.String() != "300" || m.Params["cap_eur"] != "4000.00" {
		t.Errorf("movers %+v", m)
	}
	a := byKey[assembly.ID.String()]
	if a.Variant != MoveServiceCraft || a.Effect == nil || a.Effect.String() != "80" || a.Params["cap_eur"] != "1200.00" {
		t.Errorf("assembly %+v", a)
	}
	w := byKey[wallet.ID.String()]
	if w.Variant != MoveServiceUnclear || w.Effect != nil || w.Severity != SevInfo {
		t.Errorf("wallet %+v", w)
	}
	// The caps hold: movers of 30,000 € credit at most 4,000 €.
	big := regPurchase(ownerID, scope.Household, "Umzüge Beispiel GmbH", day(2026, 3, 3),
		lineSpec{desc: "Umzug", amount: "30000", cat: LineUnclassified})
	s.Facts.Purchases = []Purchase{big}
	if ds := ruleMoveServices(NewRuleContext(s)); len(ds) != 1 || ds[0].Effect.String() != "4000" {
		t.Errorf("capped %+v", ds)
	}
	// The cap is shared with what the household claims already: 3,900 € of credit leave 100 €.
	s.Items = []Item{{ID: uuid.New(), Category: CatHaushaltsnah, Status: ItemConfirmed, Amount: dec("19500"),
		LabourAmount: ptr(dec("19500")), Visibility: scope.Household}}
	if ds := ruleMoveServices(NewRuleContext(s)); len(ds) != 1 || ds[0].Effect.String() != "100" {
		t.Errorf("cap left %+v", ds)
	}
	s.Items = nil
	// A payment a move claim carries is R104's (Werbungskosten or its §35a variant): not twice.
	moveDay := day(2026, 3, 10)
	s.Facts.Trips.Claims = []WorkClaim{{Kind: ClaimMove, Key: "2026-03-10", Status: ClaimSuggested, MoveOn: &moveDay,
		Costs: []TripCost{cost(CostRemoval, "30000", func(c *TripCost) {
			c.SourceKind, c.SourceID = big.Members[0].SubjectKind, ptr(big.Members[0].SubjectID)
		})}}}
	if ds := ruleMoveServices(NewRuleContext(s)); len(ds) != 0 {
		t.Errorf("claimed by R104 %+v", ds)
	}
	s.Facts.Trips.Claims = nil
	// No move: silent.
	s.Facts.Moves = nil
	if ds := ruleMoveServices(NewRuleContext(s)); len(ds) != 0 {
		t.Errorf("without a move %+v", ds)
	}
}

func TestR104NoOfficeDaysPointsTo35a(t *testing.T) {
	moveDay := day(2025, 4, 1)
	two := 2
	f := TripFacts{Claims: []WorkClaim{{Kind: ClaimMove, Key: "2025-04-01", Status: ClaimSuggested, MoveOn: &moveDay, Persons: &two,
		Costs: []TripCost{cost(CostRemoval, "1400", func(c *TripCost) { c.SourceKind, c.SourceID = CostSourceDocument, ptr(uuid.New()) })}}}}
	s := tripsSnapshot(2025, f)
	s.Facts.Workdays = []WorkdaySummary{{UserID: s.Viewer, OfficeDays: 0, HomeofficeDays: 200, Visibility: scope.Private}}
	r104, ok := findDraft(Evaluate(NewRuleContext(s)), "R104")
	if !ok || r104.Variant != "no_office" || r104.Form != FormHaushaltsnah || r104.Effect == nil || r104.Effect.String() != "280" ||
		r104.Params["credit_eur"] != "280.00" || !hasEvidence(r104.Cites, "document") {
		t.Fatalf("R104 = %+v", r104)
	}
	// A calendar without classified days says nothing: the move stays a Werbungskosten question.
	s.Facts.Workdays[0].HomeofficeDays = 0
	if r104, _ := findDraft(Evaluate(NewRuleContext(s)), "R104"); r104.Variant != "review" {
		t.Errorf("without calendar data %+v", r104)
	}
	// With office days the move stays a Werbungskosten question.
	s.Facts.Workdays[0].OfficeDays = 40
	if r104, _ := findDraft(Evaluate(NewRuleContext(s)), "R104"); r104.Variant != "review" {
		t.Errorf("with office days %+v", r104)
	}
}

// --- R136 ---

func harvestSnapshot(month time.Month) Snapshot {
	s := withWages(snapshot(2026), employee(ownerID, "60000", scope.Household), employee(spouseID, "40000", scope.Household))
	s.Today = time.Date(2026, month, 20, 10, 0, 0, 0, time.UTC)
	s.Facts.Capital = []BrokerYear{{UserID: ownerID, Broker: "Beispielbank", Visibility: scope.Household,
		Income: dec("3000"), StockGains: dec("3000"), StockNet: dec("3000"),
		OpenStocks: []OpenStock{
			{ISIN: "DE000SYN0001", Name: "Synthetik AG", Quantity: dec("10"), Cost: dec("2000"), Value: dec("800"), Unrealised: dec("-1200")},
			{ISIN: "DE000SYN0002", Name: "Gewinn AG", Quantity: dec("5"), Cost: dec("500"), Value: dec("900"), Unrealised: dec("400")},
		}}}
	return s
}

func TestR136LossHarvest(t *testing.T) {
	rc := NewRuleContext(harvestSnapshot(time.November))
	hs := rc.HarvestChecks()
	// 3,000 € gains less the 2,000 € joint Sparer-Pauschbetrag leaves 1,000 € taxed; offsetting the
	// 1,200 € loss frees all of it: 1,000 × 25 % × 1.055 = 263.75 €.
	if len(hs) != 1 || hs[0].Harvestable.StringFixed(2) != "1200.00" || hs[0].Losses.StringFixed(2) != "1200.00" ||
		hs[0].Effect.String() != "264" || len(hs[0].Positions) != 1 {
		t.Fatalf("checks %+v", hs)
	}
	ds := ruleLossHarvest(rc)
	if len(ds) != 1 || ds[0].Severity != SevInfo || ds[0].Form != FormKAP || ds[0].Effect.String() != "264" ||
		ds[0].Params["deadline"] != "2026-12-29" || !strings.Contains(ds[0].Params["positions"], "Synthetik AG -1200 €") ||
		ds[0].Params["church"] != "0" {
		t.Fatalf("drafts %+v", ds)
	}
	// Joint assessment (the cheaper one here): one household check, no person in it.
	if ds[0].Key != "household" || ds[0].Variant != "joint" || ds[0].Person != nil || ds[0].Params["person"] != "" {
		t.Fatalf("joint draft %+v", ds[0])
	}
	title, detail := RenderFinding(Finding{RuleID: "R136", Variant: ds[0].Variant, Params: ds[0].Params}, LocaleEN)
	if !strings.Contains(title, "1,200.00") || !strings.Contains(detail, "2 BvL 3/21") || !strings.Contains(detail, "R096") ||
		!strings.Contains(detail, "wash-sale") || !strings.Contains(detail, "§26b") || strings.Contains(title+detail, "{") {
		t.Errorf("text %q / %q", title, detail)
	}
	// Separate assessment: per person, keyed by them, with their name.
	sep := harvestSnapshot(time.November)
	sep.Year.Assessment = ChoiceSeparate
	ds = ruleLossHarvest(NewRuleContext(sep))
	if len(ds) != 1 || ds[0].Key != ownerID.String() || ds[0].Variant != "" || ds[0].Params["person"] == "" {
		t.Fatalf("separate %+v", ds)
	}
	title, _ = RenderFinding(Finding{RuleID: "R136", Variant: ds[0].Variant, Params: ds[0].Params}, LocaleEN)
	if strings.Contains(title, "{") {
		t.Errorf("separate title %q", title)
	}
	// Before November: silent; a past year: silent.
	if ds := ruleLossHarvest(NewRuleContext(harvestSnapshot(time.October))); len(ds) != 0 {
		t.Errorf("October %+v", ds)
	}
	past := harvestSnapshot(time.November)
	past.Today = time.Date(2027, time.December, 1, 0, 0, 0, 0, time.UTC)
	if ds := ruleLossHarvest(NewRuleContext(past)); len(ds) != 0 {
		t.Errorf("past year %+v", ds)
	}
	// Gains inside the Sparer-Pauschbetrag: nothing to save.
	s := harvestSnapshot(time.December)
	s.Facts.Capital[0].Income, s.Facts.Capital[0].StockNet = dec("1500"), dec("1500")
	if ds := ruleLossHarvest(NewRuleContext(s)); len(ds) != 0 {
		t.Errorf("within allowance %+v", ds)
	}
	// Realised share losses already: nothing to offset.
	s = harvestSnapshot(time.December)
	s.Facts.Capital[0].StockNet = dec("-100")
	if ds := ruleLossHarvest(NewRuleContext(s)); len(ds) != 0 {
		t.Errorf("net loss %+v", ds)
	}
	// A church member: KiSt in the effect, the rate in the text; a private broker keeps it private.
	s = harvestSnapshot(time.December)
	s.Persons[0].Church, s.Persons[0].State = ChurchRk, "BE"
	s.Facts.Capital[0].Visibility = scope.Private
	ds = ruleLossHarvest(NewRuleContext(s))
	if len(ds) != 1 || ds[0].Params["church"] != "9" || !ds[0].Private || !ds[0].Effect.GreaterThan(dec("264")) {
		t.Errorf("church %+v", ds)
	}
}

// Jointly assessed, one spouse's share losses offset the other's share gains (§26b with §20 Abs. 6
// Satz 4 EStG) under the joint Sparer-Pauschbetrag: the gains sit with one spouse, the losing
// position with the other. Per person neither has anything to harvest.
func TestR136JointAcrossSpouses(t *testing.T) {
	s := harvestSnapshot(time.December)
	s.Facts.Capital[0].OpenStocks = s.Facts.Capital[0].OpenStocks[1:] // the owner keeps only a gain
	s.Facts.Capital = append(s.Facts.Capital, BrokerYear{UserID: spouseID, Broker: "Musterdepot", Visibility: scope.Household,
		OpenStocks: []OpenStock{{ISIN: "DE000SYN0003", Name: "Verlust SE", Quantity: dec("4"), Cost: dec("1500"),
			Value: dec("300"), Unrealised: dec("-1200")}}})
	ds := ruleLossHarvest(NewRuleContext(s))
	// 3,000 € gains − 2,000 € joint allowance = 1,000 € taxed; the spouse's 1,200 € loss frees it all.
	if len(ds) != 1 || ds[0].Key != "household" || ds[0].Effect.String() != "264" || ds[0].Params["harvest_eur"] != "1200.00" ||
		!strings.Contains(ds[0].Params["positions"], "Verlust SE") || ds[0].Private {
		t.Fatalf("joint %+v", ds)
	}
	sep := s
	sep.Year.Assessment = ChoiceSeparate
	if ds := ruleLossHarvest(NewRuleContext(sep)); len(ds) != 0 {
		t.Errorf("separate %+v", ds)
	}
	// Only the loss holder is a church member: the offset lowers the owner's gains, no KiSt on them.
	ch := harvestSnapshot(time.December)
	ch.Facts.Capital = s.Facts.Capital
	ch.Persons[1].Church, ch.Persons[1].State = ChurchRk, "BE"
	if ds := ruleLossHarvest(NewRuleContext(ch)); len(ds) != 1 || ds[0].Params["church"] != "0" || ds[0].Effect.String() != "264" {
		t.Errorf("church of the loss holder %+v", ds)
	}
	// The spouse already realised a 500 € share loss: it offsets the owner's gains first.
	s.Facts.Capital[1].StockNet, s.Facts.Capital[1].Income = dec("-500"), dec("-500")
	ds = ruleLossHarvest(NewRuleContext(s))
	if len(ds) != 1 || ds[0].Params["gains_eur"] != "2500.00" || ds[0].Params["harvest_eur"] != "1200.00" {
		t.Fatalf("netted %+v", ds)
	}
	// A private broker makes the joint finding private (it is written in the viewer's scope only).
	s.Facts.Capital[0].Visibility = scope.Private
	if ds = ruleLossHarvest(NewRuleContext(s)); len(ds) != 1 || !ds[0].Private {
		t.Fatalf("private %+v", ds)
	}
}

// --- R137 ---

func TestFuenftelCalc(t *testing.T) {
	p, _ := ParamsFor(2025)
	f := p.Tariff.Tax
	// 60,000 € zvE with 20,000 € extraordinary: ESt(40,000) + 5 × (ESt(44,000) − ESt(40,000)).
	fc := Fuenftel(p, dec("60000"), dec("20000"), false, decimal.Zero)
	want := f(dec("40000")).Add(f(dec("44000")).Sub(f(dec("40000"))).Mul(decimal.NewFromInt(5)))
	if !fc.Reduced.Equal(want) || !fc.Normal.Equal(f(dec("60000"))) || fc.Linear || !fc.Saving.IsPositive() ||
		fc.Rest.String() != "40000" || fc.Fifth.String() != "44000" {
		t.Fatalf("calc %+v (want reduced %s)", fc, want)
	}
	// Both points inside the 42 % zone: the same tax (whole-euro rounding aside).
	fc = Fuenftel(p, dec("150000"), dec("30000"), false, decimal.Zero)
	if !fc.Linear || fc.ESt.Abs().GreaterThan(decimal.NewFromInt(5)) || fc.LinearFrom.String() != "68481" {
		t.Fatalf("linear %+v", fc)
	}
	// Splitting halves the zones: 150,000 € joint is zone 4 per half only from 136,962 €.
	fc = Fuenftel(p, dec("150000"), dec("30000"), true, decimal.Zero)
	if fc.Linear || !fc.Saving.IsPositive() || fc.LinearFrom.String() != "136962" {
		t.Fatalf("joint %+v", fc)
	}
	// Negative remaining zvE: 5 × ESt(zvE / 5) (§34 Abs. 1 Satz 3).
	fc = Fuenftel(p, dec("50000"), dec("60000"), false, decimal.Zero)
	if !fc.Reduced.Equal(f(dec("10000")).Mul(decimal.NewFromInt(5))) || !fc.Reduced.IsZero() {
		t.Fatalf("negative rest %+v", fc)
	}
	// Church tax adds its rate on the ESt difference.
	plain := Fuenftel(p, dec("60000"), dec("20000"), false, decimal.Zero)
	church := Fuenftel(p, dec("60000"), dec("20000"), false, dec("0.09"))
	if !church.KiSt.Equal(plain.ESt.Mul(dec("0.09")).Round(2)) || !church.Saving.GreaterThan(plain.Saving) {
		t.Fatalf("church %+v", church)
	}
}

func rsuWage(user uuid.UUID, gross, vest string, prior int) WageSummary {
	w := employee(user, gross, scope.Household)
	w.Employer = "Beispiel Tech GmbH"
	w.RSUVests = []EquityVest{{Period: day(2026, 3, 1), Amount: dec(vest), Label: "GWV RSU", PayslipID: uuid.New()}}
	w.PriorYearVests = prior
	return w
}

func TestR137Fuenftel(t *testing.T) {
	single := func(ws ...WageSummary) Snapshot {
		s := snapshot(2026)
		s.Persons = s.Persons[:1]
		return withWages(s, ws...)
	}
	// A cliff of 30,000 € on 70,000 € gross: the rest lies in zone 3, the effect is material.
	ds := ruleFuenftel(NewRuleContext(single(rsuWage(ownerID, "70000", "30000", 0))))
	if len(ds) != 1 || ds[0].Variant != FuenftelMaterial || ds[0].Severity != SevHint || ds[0].Effect == nil ||
		!ds[0].Effect.GreaterThan(dec("1000")) || ds[0].Params["months"] != "03/2026" || !hasEvidence(ds[0].Cites, "payslip") {
		t.Fatalf("material %+v", ds)
	}
	_, detail := RenderFinding(Finding{RuleID: "R137", Variant: ds[0].Variant, Params: ds[0].Params}, LocaleEN)
	if !strings.Contains(detail, "since 2025") || !strings.Contains(detail, "12 months") {
		t.Errorf("text %q", detail)
	}
	// RSUs vested the year before too: the same effect, flagged as doubtful, no opportunity.
	ds = ruleFuenftel(NewRuleContext(single(rsuWage(ownerID, "70000", "30000", 4))))
	if len(ds) != 1 || ds[0].Variant != FuenftelRegular || ds[0].Effect != nil || ds[0].Severity != SevInfo {
		t.Fatalf("regular %+v", ds)
	}
	// 200,000 € gross with 20,000 € RSUs: all of it in the 42 % zone → «≈0, because …».
	ds = ruleFuenftel(NewRuleContext(single(rsuWage(ownerID, "200000", "20000", 0))))
	if len(ds) != 1 || ds[0].Variant != FuenftelLinear || ds[0].Effect != nil || ds[0].Params["linear_eur"] != "69879.00" {
		t.Fatalf("linear %+v", ds)
	}
	_, detail = RenderFinding(Finding{RuleID: "R137", Variant: ds[0].Variant, Params: ds[0].Params}, LocaleEN)
	if !strings.Contains(detail, "≈0 because") || !strings.Contains(detail, "42 %") {
		t.Errorf("linear text %q", detail)
	}
	// A vest of another year, or none: silent.
	w := rsuWage(ownerID, "70000", "30000", 0)
	w.RSUVests[0].Period = day(2025, 12, 1)
	if ds := ruleFuenftel(NewRuleContext(single(w))); len(ds) != 0 {
		t.Errorf("other year %+v", ds)
	}
}

func TestEstimateToolFuenftel(t *testing.T) {
	gross := 200000.0
	out, err := estimate(t.Context(), nil, scope.Scope{}, ScenarioInput{Year: 2026,
		Persons: []ScenarioPerson{{Role: "owner", GrossWage: &gross, MultiYearPay: 20000}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Fuenftel) != 1 || !out.Fuenftel[0].Linear || !strings.HasPrefix(out.Fuenftel[0].Explain, "≈0") {
		t.Fatalf("linear %+v", out.Fuenftel)
	}
	gross = 70000
	out, err = estimate(t.Context(), nil, scope.Scope{}, ScenarioInput{Year: 2026,
		Persons: []ScenarioPerson{{Role: "owner", GrossWage: &gross, MultiYearPay: 30000}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Fuenftel) != 1 || out.Fuenftel[0].Linear || dec(out.Fuenftel[0].Saving).LessThan(dec("1000")) {
		t.Fatalf("material %+v", out.Fuenftel)
	}
}

func TestHarvestDeadline(t *testing.T) {
	// T+2 on TARGET days, Xetra closed on 24 and 31 December: a 31 December on a weekend moves the
	// deadline back past the weekend's settlement gap.
	for year, want := range map[int]time.Time{
		2022: day(2022, 12, 28), // 31.12. a Saturday
		2023: day(2023, 12, 27), // 31.12. a Sunday
		2024: day(2024, 12, 27),
		2025: day(2025, 12, 29),
		2026: day(2026, 12, 29),
		2028: day(2028, 12, 27),
	} {
		if got := harvestDeadline(year); !got.Equal(want) {
			t.Errorf("%d: %s, want %s", year, got.Format(time.DateOnly), want.Format(time.DateOnly))
		}
	}
}
