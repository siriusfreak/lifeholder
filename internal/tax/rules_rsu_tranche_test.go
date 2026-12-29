package tax

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	investport "github.com/siriusfreak/lifeholder/internal/invest/port"
)

// R133 (c) with partial data: the shares expected come from the delivered shares' lots when no
// plan confirmation or price mark exists; an unknown count is said, not printed as «0».
func TestR133SellToCoverPartialData(t *testing.T) {
	transferLot := func(qty, cost string) investport.BasisLot {
		return investport.BasisLot{EventID: uuid.New(), Kind: investport.LotTransfer, Broker: "ibkr", Account: "IBKR",
			Acquired: rsuVest, Quantity: dec(qty), CostEUR: dptr(cost)}
	}
	bare := func(t *investport.VestTranche) {
		t.Record, t.Sales, t.MarketPrice, t.Lots = nil, nil, nil, nil
		t.SoldToCover = dptr("4545")
	}
	render := func(t *testing.T, d Draft) string {
		t.Helper()
		var all string
		for _, loc := range []Locale{LocaleRU, LocaleEN} {
			title, detail := RenderFinding(Finding{RuleID: "R133", Variant: d.Variant, Params: d.Params}, loc)
			if strings.Contains(title+detail, "{") || strings.Contains(detail, "()") {
				t.Errorf("%s: %q / %q", loc, title, detail)
			}
			if loc == LocaleEN {
				all = detail
			}
		}
		return all
	}
	runRuleCases(t, ruleRSUBasis, []ruleCase{
		{"the delivered shares' lot gives the value per share", func() Snapshot {
			return rsuSnap(investport.EquityBasis{Tranches: []investport.VestTranche{rsuTrancheOf(func(t *investport.VestTranche) {
				bare(t)
				t.Lots = []investport.BasisLot{transferLot("55", "5555")} // 101 €/share
			})}})
		}, []string{"sell_to_cover"}, func(t *testing.T, ds []Draft) {
			p := ds[0].Params
			if p["shares_expected"] != "100" || p["shares_held"] != "55" || p["fmv_source"] != fmvLots || p["stc_shares"] != "both" ||
				p["fmv_ps"] != "101.00" {
				t.Fatalf("params %v", p)
			}
			if d := render(t, ds[0]); !strings.Contains(d, "About 100 shares vested") || !strings.Contains(d, "55 reached the depots") ||
				!strings.Contains(d, "sell-to-cover credit") || !strings.Contains(d, "net settlement") {
				t.Errorf("text %q", d)
			}
		}},
		{"no record at all, no security: the count is unknown", func() Snapshot {
			return rsuSnap(investport.EquityBasis{Tranches: []investport.VestTranche{rsuTrancheOf(func(t *investport.VestTranche) {
				bare(t)
				t.ISIN, t.Name = "", ""
			})}})
		}, []string{"sell_to_cover"}, func(t *testing.T, ds []Draft) {
			p := ds[0].Params
			if p["shares_expected"] != "—" || p["stc_shares"] != "none" || p["stc_security"] != "unknown" || p["fmv_ps"] != "—" {
				t.Fatalf("params %v", p)
			}
			if d := render(t, ds[0]); !strings.Contains(d, "share count is unknown") || strings.Contains(d, "0 shares") {
				t.Errorf("text %q", d)
			}
		}},
		{"a broker transfer only: the payslip's delivered value over the shares held", func() Snapshot {
			return rsuSnap(investport.EquityBasis{Tranches: []investport.VestTranche{rsuTrancheOf(func(t *investport.VestTranche) {
				bare(t)
				t.Lots = []investport.BasisLot{{EventID: uuid.New(), Kind: investport.LotBroker, Broker: "ibkr", Acquired: rsuVest,
					Quantity: dec("55"), CostEUR: dptr("9000")}}
			})}})
		}, []string{"sell_to_cover"}, func(t *testing.T, ds []Draft) {
			// (10 100 − 4 545) / 55 = 101 € per share → 100 shares.
			if p := ds[0].Params; p["fmv_source"] != fmvPayslip || p["shares_expected"] != "100" || p["stc_shares"] != "both" {
				t.Fatalf("params %v", p)
			}
		}},
		{"a price mark, no depot record of the delivered shares", func() Snapshot {
			return rsuSnap(investport.EquityBasis{Tranches: []investport.VestTranche{rsuTrancheOf(func(t *investport.VestTranche) {
				bare(t)
				t.MarketPrice = dptr("101")
			})}})
		}, []string{"sell_to_cover"}, func(t *testing.T, ds []Draft) {
			if p := ds[0].Params; p["stc_shares"] != "expected" || p["shares_expected"] != "100" {
				t.Fatalf("params %v", p)
			}
			if d := render(t, ds[0]); !strings.Contains(d, "no depot record of the delivered shares") {
				t.Errorf("text %q", d)
			}
		}},
		{"net settlement: the plan withheld the shares, no sale to find", func() Snapshot {
			return rsuSnap(investport.EquityBasis{Tranches: []investport.VestTranche{rsuTrancheOf(func(t *investport.VestTranche) {
				t.Sales, t.SoldToCover, t.NetSettled = nil, dptr("4545"), dec("45")
			})}})
		}, nil, nil},
	})
	// A finding stored before the phrases existed still renders (its old params only).
	old := map[string]string{"person": "Vera", "employer": "Example Employer GmbH", "month": "03/2026", "value_eur": "10100",
		"withheld_eur": "2600", "sold_eur": "4545", "shares_expected": "100", "shares_held": "55", "name": "X", "isin": ""}
	for _, loc := range []Locale{LocaleRU, LocaleEN} {
		if title, detail := RenderFinding(Finding{RuleID: "R133", Variant: "sell_to_cover", Params: old}, loc); strings.Contains(title+detail, "{") {
			t.Errorf("old params %s: %q", loc, detail)
		}
	}
}

// rsuTranches is a wage with RSU tranches of 2026 in the given months and amounts.
func rsuTranches(gross string, vests ...EquityVest) WageSummary {
	w := rsuWage(ownerID, gross, "1", 0)
	w.RSUVests = vests
	return w
}

func vestIn(month time.Month, amount string) EquityVest {
	return EquityVest{Period: day(2026, month, 1), Amount: dec(amount), Label: "GWV RSU", PayslipID: uuid.New()}
}

// R137 looks at each tranche: only one whose vesting period exceeds twelve months can be multi-year
// pay; without grant dates or an employment start only the first vest (the cliff) is assumed to.
func TestR137Tranches(t *testing.T) {
	single := func(ws ...WageSummary) Snapshot {
		s := snapshot(2026)
		s.Persons = s.Persons[:1]
		return withWages(s, ws...)
	}
	// A cliff and two quarterly tranches on a high wage: only the cliff counts, and with it left
	// out of the rest the income lies in the 42 % zone → ≈0 (all three together would reach down
	// into the progressive zone and promise a saving).
	ds := ruleFuenftel(NewRuleContext(single(rsuTranches("260000", vestIn(time.March, "100000"), vestIn(time.June, "40000"),
		vestIn(time.September, "40000")))))
	if len(ds) != 1 || ds[0].Variant != FuenftelLinear || ds[0].Effect != nil {
		t.Fatalf("cliff + quarterly %+v", ds)
	}
	p := ds[0].Params
	if p["months"] != "03/2026" || p["extra_eur"] != "100000.00" || p["other_months"] != "06/2026, 09/2026" ||
		p["other_eur"] != "80000.00" || p["total_eur"] != "180000.00" || p["r137_basis"] != FuenftelCliff || p["r137_others"] != "some" {
		t.Fatalf("params %v", p)
	}
	_, detail := RenderFinding(Finding{RuleID: "R137", Variant: ds[0].Variant, Params: p}, LocaleEN)
	if !strings.Contains(detail, "assumed") || !strings.Contains(detail, "left out") || !strings.Contains(detail, "≈0 because") ||
		strings.Contains(detail, "{") {
		t.Errorf("text %q", detail)
	}
	// The old all-tranches calculation would not have been linear here.
	if all := Fuenftel(NewRuleContext(single(rsuTranches("260000"))).Params, dec(p["zve_eur"]), dec("180000"), false, dec("0")); all.Linear {
		t.Fatalf("setup: all tranches together are linear too %+v", all)
	}

	// A cliff on a moderate wage: material, the regular tranches left out of the extra.
	ds = ruleFuenftel(NewRuleContext(single(rsuTranches("90000", vestIn(time.March, "30000"), vestIn(time.June, "8000")))))
	if len(ds) != 1 || ds[0].Variant != FuenftelMaterial || ds[0].Effect == nil || ds[0].Params["extra_eur"] != "30000.00" ||
		ds[0].Params["months"] != "03/2026" {
		t.Fatalf("material %+v", ds)
	}
	for _, loc := range []Locale{LocaleRU, LocaleEN} {
		if title, detail := RenderFinding(Finding{RuleID: "R137", Variant: ds[0].Variant, Params: ds[0].Params}, loc); strings.Contains(title+detail, "{") {
			t.Errorf("%s: %q", loc, detail)
		}
	}

	// Vests in the two years before (not only the last one): no tranche of this year is a cliff.
	w := rsuTranches("90000", vestIn(time.March, "30000"))
	w.PriorVests = []time.Time{day(2024, 9, 1)}
	ds = ruleFuenftel(NewRuleContext(single(w)))
	if len(ds) != 1 || ds[0].Variant != FuenftelRegular || ds[0].Effect != nil || ds[0].Params["prior_months"] != "09/2024" {
		t.Fatalf("prior vests %+v", ds)
	}
	_, detail = RenderFinding(Finding{RuleID: "R137", Variant: ds[0].Variant, Params: ds[0].Params}, LocaleEN)
	if strings.Contains(detail, "{") || !strings.Contains(detail, "09/2024") {
		t.Errorf("regular text %q", detail)
	}

	// A known vesting start decides, even after earlier vests: 14 months qualify, 12 do not.
	long, short := vestIn(time.May, "30000"), vestIn(time.August, "30000")
	from14, from12 := day(2025, 3, 20), day(2025, 8, 10)
	long.VestingFrom, short.VestingFrom = &from14, &from12
	w = rsuTranches("120000", long, short)
	w.PriorYearVests = 2
	ds = ruleFuenftel(NewRuleContext(single(w)))
	if len(ds) != 1 || ds[0].Params["months"] != "05/2026" || ds[0].Params["r137_basis"] != FuenftelGrant ||
		ds[0].Params["other_months"] != "08/2026" || ds[0].Variant == FuenftelRegular {
		t.Fatalf("grant dates %+v", ds)
	}
}

func TestVestMonths(t *testing.T) {
	for _, c := range []struct {
		from, to time.Time
		want     int
	}{{day(2025, 3, 31), day(2026, 4, 1), 13}, {day(2025, 4, 1), day(2026, 4, 1), 12}, {day(2025, 12, 15), day(2026, 1, 1), 1}} {
		if got := vestMonths(c.from, c.to); got != c.want {
			t.Errorf("%v → %v = %d, want %d", c.from, c.to, got, c.want)
		}
	}
}

// Without grant dates the employment's start bounds every grant: tranches vesting 13 months or more
// after it can qualify, whether or not other tranches vest in other years (BFH VI R 62/05); those
// within twelve months cannot.
func TestR137EmploymentStart(t *testing.T) {
	single := func(ws ...WageSummary) Snapshot {
		s := snapshot(2026)
		s.Persons = s.Persons[:1]
		return withWages(s, ws...)
	}
	render := func(t *testing.T, d Draft) string {
		t.Helper()
		var en string
		for _, loc := range []Locale{LocaleRU, LocaleEN} {
			title, detail := RenderFinding(Finding{RuleID: "R137", Variant: d.Variant, Params: d.Params}, loc)
			if strings.Contains(title+detail, "{") {
				t.Errorf("%s: %q / %q", loc, title, detail)
			}
			en = detail
		}
		return en
	}
	// Employed 14 months before the first vest: all three tranches of the initial grant qualify.
	w := rsuTranches("90000", vestIn(time.March, "30000"), vestIn(time.June, "8000"), vestIn(time.September, "8000"))
	w.EmployedSince = day(2025, 1, 1)
	w.PriorYearVests = 1 // a vest last year does not exclude the later tranches
	w.PriorVests = []time.Time{day(2025, 12, 1)}
	ds := ruleFuenftel(NewRuleContext(single(w)))
	if len(ds) != 1 || ds[0].Params["months"] != "03/2026, 06/2026, 09/2026" || ds[0].Params["extra_eur"] != "46000.00" ||
		ds[0].Params["r137_basis"] != FuenftelEmployment || ds[0].Params["since_month"] != "01/2025" || ds[0].Variant == FuenftelRegular {
		t.Fatalf("initial grant %+v", ds)
	}
	if d := render(t, ds[0]); !strings.Contains(d, "start of the") || !strings.Contains(d, "01/2025") {
		t.Errorf("text %q", d)
	}

	// Employed since 08/2025: March (7 months) cannot qualify, September (13) can.
	w = rsuTranches("90000", vestIn(time.March, "30000"), vestIn(time.September, "8000"))
	w.EmployedSince = day(2025, 8, 1)
	ds = ruleFuenftel(NewRuleContext(single(w)))
	if len(ds) != 1 || ds[0].Params["months"] != "09/2026" || ds[0].Params["other_months"] != "03/2026" ||
		ds[0].Params["r137_others"] != "early" {
		t.Fatalf("partly early %+v", ds)
	}
	if d := render(t, ds[0]); !strings.Contains(d, "within 12 months of the employment's start") {
		t.Errorf("text %q", d)
	}

	// Employed since 06/2025: every 2026 tranche up to May is within twelve months → none qualifies.
	w = rsuTranches("90000", vestIn(time.March, "30000"), vestIn(time.May, "8000"))
	w.EmployedSince = day(2025, 6, 1)
	ds = ruleFuenftel(NewRuleContext(single(w)))
	if len(ds) != 1 || ds[0].Variant != FuenftelRegular || ds[0].Effect != nil || ds[0].Params["r137_none"] != "early" {
		t.Fatalf("all early %+v", ds)
	}
	if d := render(t, ds[0]); !strings.Contains(d, "Every tranche vested within 12 months") {
		t.Errorf("text %q", d)
	}
}
