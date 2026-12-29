package tax

import (
	"strings"

	"github.com/shopspring/decimal"

	investport "github.com/siriusfreak/lifeholder/internal/invest/port"
	"github.com/siriusfreak/lifeholder/sdk/taxsys"
)

// The German system's facts (ADR 0006 §5): what the rules, the calculation and the sheet read from
// other modules, in the order the overview has always listed them. The engine's own registers
// (purchases, insurances, notices, trips, ...) are read with the year and need no provider.

var _ taxsys.FactNeeder = deSystem{}

// deFactNeeds are the facts of every German year.
var deFactNeeds = []taxsys.FactRequest{{Kind: taxsys.FactWages}, {Kind: taxsys.FactWorkdays}, {Kind: FactCapitalKAP},
	{Kind: taxsys.FactDocuments}, {Kind: taxsys.FactSubscriptions}}

// FactNeeds implements taxsys.FactNeeder.
func (deSystem) FactNeeds(int) []taxsys.FactRequest {
	out := make([]taxsys.FactRequest, len(deFactNeeds))
	copy(out, deFactNeeds)
	return out
}

// kapBrokerYears are the German capital-tax ledger's figures (invest's KAP and KAP-INV per account)
// as the broker years of Anlage KAP: one per account (a person's accounts at one foreign broker come
// summed), with the withheld tax a source gave only as a total kept combined for SplitWithheld, which
// knows the person's church tax rate.
func kapBrokerYears(ci investport.CapitalIncome) []BrokerYear {
	out := make([]BrokerYear, 0, len(ci.Accounts))
	for _, acc := range ci.Accounts {
		by := BrokerYear{UserID: acc.OwnerID, Broker: kapBrokerName(acc), Foreign: !acc.Domestic,
			Income: acc.NetKAP(), StockLosses: acc.StockLossesLeft(), StockGains: acc.Lines.StockGains,
			ForeignTax: acc.Lines.ForeignTaxCreditable, AllowanceUsed: acc.ExemptionUsed, FundIncome: acc.FundGross(),
			Warnings: kapWarnings(acc.Warnings), Visibility: acc.Visibility}
		// The parts the source itemised; the rest it gave only as a total (a CSV «tax» column) stays
		// combined for SplitWithheld.
		by.KapESt, by.Soli, by.KiSt = acc.Withheld.KapESt, acc.Withheld.Soli, acc.Withheld.KiSt
		if !acc.Withheld.Split {
			by.WithheldCombined = acc.Withheld.Total.Sub(by.KapESt).Sub(by.Soli).Sub(by.KiSt)
		}
		if acc.Domestic {
			// Steuerbescheinigung Zeile 8: the positive difference of share gains and losses
			// (BMF 16.05.2025, Rn. 32); a foreign broker's lines keep the gross gains and losses.
			by.StockGains = decimal.Max(decimal.Zero, acc.Lines.StockGains.Sub(acc.Lines.StockLosses))
		} else {
			by.StockLossesGross = acc.Lines.StockLosses
		}
		if acc.Statement == nil {
			for _, f := range acc.Lines.Funds {
				by.FundTaxable = by.FundTaxable.Add(f.TaxableAfterExemption)
			}
		}
		by.StockNet = acc.Lines.StockGains.Sub(acc.Lines.StockLosses)
		for _, o := range acc.OpenStocks {
			by.OpenStocks = append(by.OpenStocks, OpenStock{ISIN: o.ISIN, Name: o.Name, Quantity: o.Quantity,
				Cost: o.CostEUR, Value: o.ValueEUR, Unrealised: o.Unrealized, PriceAsOf: o.PriceAsOf})
		}
		if st := acc.Statement; st != nil {
			// The certificate's share gains are after the bank's offsetting; its share losses are the
			// ones left over.
			by.StockNet = st.StockGains.Sub(st.StockLosses)
			by.StockGains, by.KapESt, by.Soli, by.KiSt = st.StockGains, st.KapESt, st.Soli, st.KiSt
			by.WithheldCombined, by.StockLossesGross = decimal.Zero, decimal.Zero
			by.AllowanceUsed, by.ForeignTax = st.ExemptionUsed, st.ForeignTaxCredited
		}
		for _, id := range acc.Evidence {
			by.Evidence = append(by.Evidence, EvidenceKey{Kind: "broker_event", ID: id})
		}
		out = append(out, by)
	}
	return out
}

// kapWarnings copies invest's warning codes ("missing_cost:<ISIN>", "altbestand:<ISIN>",
// "fund_pre2018:<ISIN>", "lots_reduced:<ISIN>", "oversold:<ISIN>", "missing_price:<ISIN>:<year>",
// "incomplete_cost:<ISIN>", …) onto the broker year without duplicates; R025 explains each in the
// user's language and links to the Investments view.
func kapWarnings(ws []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, w := range ws {
		w = strings.TrimSpace(w)
		if w == "" || seen[w] {
			continue
		}
		seen[w] = true
		out = append(out, w)
	}
	return out
}

func kapBrokerName(a investport.AccountIncome) string {
	if a.Label != "" {
		return a.Label
	}
	return a.Broker
}
