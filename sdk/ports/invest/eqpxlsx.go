package invest

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

// Kinds of a plan order.
const (
	OrderSellToCover = "sell_to_cover" // a vest, part sold for the tax
	OrderDelivery    = "delivery"      // a vest, the tax from the payroll
	OrderTransfer    = "transfer"      // shares out of the plan
	OrderSell        = "sell"
	OrderPurchase    = "purchase" // ESPP
)

// EquatePlusOrder is one row of the export, amounts in the plan's currency.
type EquatePlusOrder struct {
	Reference  string
	Date       time.Time
	Type       string // as printed
	Kind       string // Order*; "" for a type not booked
	Status     string
	Quantity   decimal.Decimal
	NetUnits   *decimal.Decimal
	Price      decimal.Decimal // execution price
	Instrument string
	Product    string
	CostBasis  decimal.Decimal
	Tax        decimal.Decimal
	Fees       decimal.Decimal
	// NetProceeds is the cash left after tax and fees; NetProceedsFX that in FXCurrency at FXRate.
	NetProceeds   decimal.Decimal
	FXCurrency    string
	FXRate        decimal.Decimal
	NetProceedsFX decimal.Decimal
}

// Sold is the shares a sell-to-cover sold (Quantity − Net units).
func (o EquatePlusOrder) Sold() decimal.Decimal {
	if o.NetUnits == nil {
		return decimal.Zero
	}
	return decimal.Max(decimal.Zero, o.Quantity.Sub(*o.NetUnits))
}

// Done reports whether the order was executed (not cancelled, rejected or pending).
func (o EquatePlusOrder) Done() bool {
	switch strings.ToLower(strings.TrimSpace(o.Status)) {
	case "", "executed", "completed", "complete", "settled", "done", "processed":
		return true
	}
	return false
}

// Merge adds o's events and instruments to b.
func (b *Batch) Merge(o Batch) {
	for _, info := range o.Instruments {
		b.instrument(info)
	}
	b.Events = append(b.Events, o.Events...)
	b.Skipped += o.Skipped
	slices.SortStableFunc(b.Events, func(x, y NewEvent) int {
		return cmp.Or(x.TradeDate.Compare(y.TradeDate), cmp.Compare(eventOrder(x.Kind), eventOrder(y.Kind)))
	})
}

// eventOrder inserts a day's vest before its sale and a transfer out last.
func eventOrder(k EventKind) int {
	switch k {
	case KindTransferIn:
		return 0
	case KindSell:
		return 1
	}
	return 2
}
