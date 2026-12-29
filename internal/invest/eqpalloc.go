package invest

import (
	"github.com/shopspring/decimal"
)

// EquatePlus «Allocations» downloads and the Computershare «Confirmation of transfer» (§9.75).
//
// The allocations of one transaction come in two layouts, both without a date, an ISIN or a type:
//   - a vest (release): Plan, Instrument, Cost basis (+ unit), Gain per unit (+ unit), Quantity,
//     Tax amount (withheld) — one row per grant; the gain per unit is the market value per share at
//     vest (the cost basis of an RSU is 0), the quantity the gross shares released, the tax what
//     the plan reports withheld for them;
//   - a transfer out of the plan: Plan, Instrument, Quantity — the shares of each grant moved.
//
// The equateplus plugin reads them (invest.PlanReader); the vest is placed here by matching it to a
// payslip vest (eqpvest.go), the transfer by the confirmation or the receiving broker's transfer.
// The confirmation PDF has a text layer the plugin reads deterministically (ReadConfirmation); its
// LLM schema stays the fallback for other EquatePlus PDFs.

// SellToCoverShares is how many shares a sale paying tax at price takes: whole shares, rounded up
// (the plan sells whole shares and refunds the rest), never more than the vest.
func SellToCoverShares(tax, price, shares decimal.Decimal) decimal.Decimal {
	if !tax.IsPositive() || !price.IsPositive() {
		return decimal.Zero
	}
	n := tax.Div(price).Ceil()
	if n.GreaterThan(shares) {
		return shares
	}
	return n
}
