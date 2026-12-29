package tax

import (
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	investport "github.com/siriusfreak/lifeholder/internal/invest/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// TestTextsComplete reads workRuleVariants; R133 joins it here.
func init() { maps.Copy(workRuleVariants, rsuRuleVariants) }

var (
	rsuMonth = time.Date(2026, time.March, 1, 0, 0, 0, 0, time.UTC)
	rsuVest  = time.Date(2026, time.March, 16, 0, 0, 0, 0, time.UTC)
)

func dptr(s string) *decimal.Decimal { d := dec(s); return &d }

// rsuTrancheOf is a vest of 100 shares at 101 € (10 100 €, 2 000 € of it tax-free under §3 Nr. 39).
func rsuTrancheOf(mod func(*investport.VestTranche)) investport.VestTranche {
	t := investport.VestTranche{PersonID: ownerID, PayslipID: uuid.New(), DocumentID: uuid.New(), Employer: "Example Employer GmbH",
		Label: "GWV RSU", Period: rsuMonth, Kind: "rsu", Value: dec("10100"), TaxFree: dptr("2000"), Net: dec("4200"),
		Payout: dptr("3100"), Withheld: dec("2600"), ISIN: "US0000000000", Name: "EXAMPLE HOLDINGS INC", Visibility: scope.Private,
		Record: &investport.VestRecord{EventID: uuid.New(), Date: rsuVest, Shares: dec("100"), PriceEUR: dec("101"),
			Price: dec("110"), Currency: "USD", ValueEUR: dec("10100")}}
	t.Lots = []investport.BasisLot{{EventID: t.Record.EventID, Kind: investport.LotVest, Broker: "equateplus", Account: "EquatePlus",
		Acquired: rsuVest, Quantity: dec("100"), CostEUR: dptr("10100")}}
	t.Sales = []investport.BasisSale{{EventID: uuid.New(), Broker: "equateplus", Date: rsuVest, Quantity: dec("45"),
		ProceedsEUR: dec("4545"), SellToCover: true}}
	if mod != nil {
		mod(&t)
	}
	return t
}

func rsuSnap(b investport.EquityBasis) Snapshot {
	s := snapshot(2026)
	b.Year, b.Available = 2026, true
	s.Facts.RSU = &b
	return s
}

func TestR133RSUBasis(t *testing.T) {
	transferLot := func(qty, cost string) investport.BasisLot {
		return investport.BasisLot{EventID: uuid.New(), Kind: investport.LotTransfer, Broker: "ibkr", Account: "IBKR",
			Acquired: rsuVest, Quantity: dec(qty), CostEUR: dptr(cost)}
	}
	noRecord := func(t *investport.VestTranche) {
		t.Record, t.Sales, t.MarketPrice = nil, nil, dptr("101")
		t.Lots = nil
	}
	runRuleCases(t, ruleRSUBasis, []ruleCase{
		{"vest lot at the value at vest, sell to cover imported", func() Snapshot {
			return rsuSnap(investport.EquityBasis{Tranches: []investport.VestTranche{rsuTrancheOf(nil)}})
		}, nil, nil},
		{"imported vest at the payslip's value, the plan sold below it: nothing", func() Snapshot {
			// The plan's FMV at the ECB rate was 96 €/share, the payslip taxed 101 €: the vest lot
			// carries the payslip's value (§20 Abs. 4 S. 1 EStG), the sell-to-cover the plan's price
			// (a small, real loss) — R133 has nothing to say.
			return rsuSnap(investport.EquityBasis{Tranches: []investport.VestTranche{rsuTrancheOf(func(t *investport.VestTranche) {
				t.Sales[0].ProceedsEUR = dec("4320")
			})}})
		}, nil, nil},
		{"imported vest at the plan's value 5 % below the payslip's", func() Snapshot {
			// Booked without a matched payslip («по цене плана»): the lot's cost is not the value taxed.
			return rsuSnap(investport.EquityBasis{Tranches: []investport.VestTranche{rsuTrancheOf(func(t *investport.VestTranche) {
				t.Record.ValueEUR, t.Record.PriceEUR = dec("9600"), dec("96")
				t.Lots[0].CostEUR = dptr("9600")
			})}})
		}, []string{"basis_mismatch"}, func(t *testing.T, ds []Draft) {
			if p := ds[0].Params; p["lot_ps"] != "96.00" || p["ref_ps"] != "101.00" {
				t.Fatalf("params %v", p)
			}
		}},
		{"not available", func() Snapshot {
			s := rsuSnap(investport.EquityBasis{Tranches: []investport.VestTranche{rsuTrancheOf(func(t *investport.VestTranche) {
				t.Sales = nil
			})}})
			s.Facts.RSU.Available = false
			return s
		}, nil, nil},
		{"(a) transfer lot 9 % above the value per share", func() Snapshot {
			return rsuSnap(investport.EquityBasis{Tranches: []investport.VestTranche{rsuTrancheOf(func(t *investport.VestTranche) {
				t.Lots = append(t.Lots, transferLot("55", "6105")) // 111 €/share vs 101
			})}})
		}, []string{"basis_mismatch"}, func(t *testing.T, ds []Draft) {
			d := ds[0]
			if d.Params["lot_ps"] != "111.00" || d.Params["ref_ps"] != "101.00" || d.Params["diff"] != "9.9" || !d.Private ||
				d.Form != FormKAP || d.Severity != SevWarn {
				t.Fatalf("draft %+v", d)
			}
		}},
		{"(a) within 2 %: fine", func() Snapshot {
			return rsuSnap(investport.EquityBasis{Tranches: []investport.VestTranche{rsuTrancheOf(func(t *investport.VestTranche) {
				t.Lots = append(t.Lots, transferLot("55", "5610")) // 102 €/share
			})}})
		}, nil, nil},
		{"(b) basis is the taxed part only", func() Snapshot {
			return rsuSnap(investport.EquityBasis{Tranches: []investport.VestTranche{rsuTrancheOf(func(t *investport.VestTranche) {
				t.Lots = append(t.Lots, transferLot("55", "4455")) // 81 €/share = 8 100 / 100
			})}})
		}, []string{"taxable_only"}, func(t *testing.T, ds []Draft) {
			p := ds[0].Params
			if p["missing_eur"] != "1100.00" || p["free_eur"] != "2000.00" || p["taxable_eur"] != "8100.00" {
				t.Fatalf("params %v", p)
			}
		}},
		{"(b) without shares: the lots' total is the taxed value", func() Snapshot {
			return rsuSnap(investport.EquityBasis{Tranches: []investport.VestTranche{rsuTrancheOf(func(t *investport.VestTranche) {
				noRecord(t)
				t.MarketPrice = nil
				t.SoldToCover = dptr("4545")
				t.Lots = []investport.BasisLot{transferLot("55", "3555")} // 8 100 − 4 545 delivered value of the taxed part
				t.Sales = []investport.BasisSale{{EventID: uuid.New(), Date: rsuVest, Quantity: dec("45"), ProceedsEUR: dec("4545")}}
			})}})
		}, []string{"taxable_only"}, nil},
		{"(c) payslip sell to cover, no sale in the data", func() Snapshot {
			return rsuSnap(investport.EquityBasis{Tranches: []investport.VestTranche{rsuTrancheOf(func(t *investport.VestTranche) {
				noRecord(t)
				t.SoldToCover = dptr("4545")
				t.Lots = []investport.BasisLot{transferLot("55", "5555")}
			})}})
		}, []string{"sell_to_cover"}, func(t *testing.T, ds []Draft) {
			p := ds[0].Params
			if p["reason"] != "payslip" || p["sold_eur"] != "4545.00" || p["shares_expected"] != "100" || p["shares_held"] != "55" {
				t.Fatalf("params %v", p)
			}
			cited := false
			for _, c := range ds[0].Cites {
				cited = cited || strings.Contains(c.Label, "§32d Abs. 3")
			}
			if !cited {
				t.Error("no §32d Abs. 3 citation")
			}
		}},
		{"(c) fewer shares in the depots than vested", func() Snapshot {
			return rsuSnap(investport.EquityBasis{Tranches: []investport.VestTranche{rsuTrancheOf(func(t *investport.VestTranche) {
				noRecord(t)
				t.Withheld = dec("100")
				t.Lots = []investport.BasisLot{transferLot("55", "5555")}
			})}})
		}, []string{"sell_to_cover"}, func(t *testing.T, ds []Draft) {
			if ds[0].Params["reason"] != "shares" || ds[0].Params["sold_eur"] != "4545.00" {
				t.Fatalf("params %v", ds[0].Params)
			}
		}},
		{"(c) tax above the cash wage and a positive payout", func() Snapshot {
			return rsuSnap(investport.EquityBasis{Tranches: []investport.VestTranche{rsuTrancheOf(func(t *investport.VestTranche) {
				noRecord(t)
				t.Gross, t.Withheld = dec("16100"), dec("7000") // 6 000 € cash wage
			})}})
		}, []string{"sell_to_cover"}, func(t *testing.T, ds []Draft) {
			if ds[0].Params["reason"] != "tax" {
				t.Fatalf("params %v", ds[0].Params)
			}
		}},
		{"(c) the month's tax fits in the cash wage: no sale implied", func() Snapshot {
			return rsuSnap(investport.EquityBasis{Tranches: []investport.VestTranche{rsuTrancheOf(func(t *investport.VestTranche) {
				noRecord(t)
				t.Gross, t.Withheld = dec("20100"), dec("7000") // 10 000 € cash wage; 7 000 ≥ 30 % of the shares
			})}})
		}, nil, nil},
		{"(a) a price mark only: a 6 % drift is no mismatch", func() Snapshot {
			return rsuSnap(investport.EquityBasis{Tranches: []investport.VestTranche{rsuTrancheOf(func(t *investport.VestTranche) {
				noRecord(t)
				t.Lots = []investport.BasisLot{transferLot("100", "10706")} // 107.06 €/share vs a mark of 101
			})}})
		}, nil, nil},
		{"(c) the sale is there: fine", func() Snapshot {
			return rsuSnap(investport.EquityBasis{Tranches: []investport.VestTranche{rsuTrancheOf(func(t *investport.VestTranche) {
				noRecord(t)
				t.SoldToCover = dptr("4545")
				t.Lots = []investport.BasisLot{transferLot("55", "5555")}
				t.Sales = []investport.BasisSale{{EventID: uuid.New(), Date: rsuVest, Quantity: dec("45"), ProceedsEUR: dec("4545")}}
			})}})
		}, nil, nil},
		{"another year's tranche", func() Snapshot {
			return rsuSnap(investport.EquityBasis{Tranches: []investport.VestTranche{rsuTrancheOf(func(t *investport.VestTranche) {
				t.Period = rsuMonth.AddDate(-1, 0, 0)
				t.Sales = nil
				t.SoldToCover = dptr("4545")
			})}})
		}, nil, nil},
		{"(d) transfer at market value", func() Snapshot {
			return rsuSnap(investport.EquityBasis{Transfers: []investport.EquityTransfer{
				{EventID: uuid.New(), PersonID: ownerID, Broker: "ibkr", Account: "IBKR", ISIN: "US0000000000", Name: "EXAMPLE HOLDINGS INC",
					Date: time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC), Quantity: dec("50"), CostEUR: dec("7500"), MarketPrice: dptr("150"),
					Vests:      []investport.VestRef{{PayslipID: uuid.New(), Period: rsuMonth, PriceEUR: dptr("101")}},
					Visibility: scope.Household},
				// The broker's cost is the vest value: fine.
				{EventID: uuid.New(), PersonID: ownerID, Broker: "ibkr", Account: "IBKR", ISIN: "US0000000000",
					Date: time.Date(2026, 9, 2, 0, 0, 0, 0, time.UTC), Quantity: dec("10"), CostEUR: dec("1010"), MarketPrice: dptr("150"),
					Vests:      []investport.VestRef{{PayslipID: uuid.New(), Period: rsuMonth, PriceEUR: dptr("101")}},
					Visibility: scope.Household},
			}})
		}, []string{"transfer_value"}, func(t *testing.T, ds []Draft) {
			p := ds[0].Params
			if p["cost_ps"] != "150.00" || p["market_ps"] != "150.00" || p["vest_ps"] != "101.00" || p["vests"] != "03/2026" || ds[0].Private {
				t.Fatalf("draft %+v", ds[0])
			}
		}},
		{"(d) two vests at their average cost, or a cost off the market: fine", func() Snapshot {
			vests := []investport.VestRef{{PayslipID: uuid.New(), Period: rsuMonth, PriceEUR: dptr("100")},
				{PayslipID: uuid.New(), Period: rsuMonth.AddDate(0, 3, 0), PriceEUR: dptr("120")}}
			return rsuSnap(investport.EquityBasis{Transfers: []investport.EquityTransfer{
				{EventID: uuid.New(), PersonID: ownerID, Broker: "ibkr", ISIN: "US0000000000", Date: time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC),
					Quantity: dec("20"), CostEUR: dec("2200"), MarketPrice: dptr("150"), Vests: vests},
				{EventID: uuid.New(), PersonID: ownerID, Broker: "ibkr", ISIN: "US0000000000", Date: time.Date(2026, 9, 2, 0, 0, 0, 0, time.UTC),
					Quantity: dec("10"), CostEUR: dec("900"), MarketPrice: dptr("150"), Vests: vests[:1]},
			}})
		}, nil, nil},
	})
}

func TestR133Texts(t *testing.T) {
	d := run(ruleRSUBasis, rsuSnap(investport.EquityBasis{Tranches: []investport.VestTranche{rsuTrancheOf(func(t *investport.VestTranche) {
		t.Record, t.Sales, t.Lots, t.MarketPrice = nil, nil, nil, dptr("101")
		t.SoldToCover = dptr("4545")
	})}}))
	if len(d) != 1 {
		t.Fatalf("drafts %+v", d)
	}
	for _, loc := range []Locale{LocaleRU, LocaleEN} {
		title, detail := RenderFinding(Finding{RuleID: "R133", Variant: d[0].Variant, Params: d[0].Params}, loc)
		if strings.Contains(title+detail, "{") || !strings.Contains(detail, "§32d Abs. 3") {
			t.Errorf("%s: %q / %q", loc, title, detail)
		}
	}
}
