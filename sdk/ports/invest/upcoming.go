package invest

import (
	"time"

	"github.com/shopspring/decimal"
)

// UpcomingVest is one future vest of the schedule.
type UpcomingVest struct {
	Plan           string
	InstrumentType string
	Date           time.Time
	Shares         decimal.Decimal
	// FileValue is the plan's value in FileCurrency when the file was made (nil: not printed).
	FileValue    *decimal.Decimal
	FileCurrency string
	// ValueEUR is the value now: Shares × the latest price of the security, else FileValue when in
	// euros (ValueSource "price" | "file"; nil and "" when neither is known).
	ValueEUR    *decimal.Decimal
	ValueSource string
}
