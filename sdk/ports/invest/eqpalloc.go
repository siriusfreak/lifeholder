package invest

import (
	"time"

	"github.com/shopspring/decimal"
)

// Allocation layouts.
const (
	AllocVest     = "vest_allocations"
	AllocTransfer = "transfer_allocations"
)

// EquatePlusAllocations is one parsed allocations download.
type EquatePlusAllocations struct {
	Layout string
	// Plan and Instrument as printed on the first row (e.g. «Restricted Stock», a share class name).
	Plan, Instrument string
	// Shares are the gross shares released (vest) or moved (transfer), all grants together.
	Shares decimal.Decimal
	// Price is the market value per share at vest and Currency its currency (vest only).
	Price    decimal.Decimal
	Currency string
	// Tax is what the plan reports withheld for the vest, in Currency (zero when none).
	Tax decimal.Decimal
	// Grants is the number of rows (one per grant).
	Grants int
	// Key identifies the file's content: the source ids of its events derive from it, so the same
	// download imported again adds nothing.
	Key string
}

// Value is the vest's market value in its currency.
func (a EquatePlusAllocations) Value() decimal.Decimal { return a.Shares.Mul(a.Price).Round(2) }

// EquatePlusTransfer is a Computershare «Confirmation of transfer»: shares leaving the plan for a
// brokerage account.
type EquatePlusTransfer struct {
	TransactionID string
	ISIN          string
	Ticker        string
	Name          string
	Executed      time.Time
	Settled       *time.Time
	Shares        decimal.Decimal
	// DestinationAccount and DestinationBroker are the receiving account as printed ("" when not).
	DestinationAccount string
	DestinationBroker  string
}
