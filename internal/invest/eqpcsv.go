package invest

import (
	"strings"
)

// EquatePlus (employee share plans: RSU, ESPP) transaction history, «Transactions → Export» as CSV,
// and the release-confirmation layout (one row per vest with the shares sold to cover). EquatePlus
// publishes no specification: columns are found by header name with English and German aliases.
//
// A vest (release) becomes a transfer_in of every vested share at the market value at vest: the
// shares arrive without a trade, and that value, taxed as wage, is their Anschaffungskosten (§19
// with §20 Abs. 4 S. 1 EStG; the tax-free §3 Nr. 39 part included). Sell-to-cover and other sales
// become sells. Amounts are in the plan's currency (often USD); the EUR value uses the ECB
// reference rate of the day (fx package), as §20 Abs. 4 S. 1 Hs. 2 EStG converts the cost at the
// acquisition date and the proceeds at the sale date. The file's own exchange rate column is kept
// in Raw only (its direction is not stated). The equateplus plugin reads the files (pure parsers,
// contributed as invest.PlanReader); EquatePlusBatch converts what they read.

// IsRSUVestEvent reports whether e is an EquatePlus RSU vest lot (not an ESPP purchase).
func IsRSUVestEvent(source Source, sourceID string, kind EventKind) bool {
	return IsVestEvent(source, sourceID, kind) && strings.HasPrefix(sourceID, VestSourcePrefix)
}

// IsVestEvent reports whether e is an EquatePlus vest or ESPP purchase lot.
func IsVestEvent(source Source, sourceID string, kind EventKind) bool {
	return kind == KindTransferIn && (source == SourceEquatePlus || source == SourcePDF) &&
		(strings.HasPrefix(sourceID, VestSourcePrefix) || strings.HasPrefix(sourceID, PurchaseSourcePrefix))
}

// IsNetSettlementEvent reports whether e is shares a plan withheld at vest for the tax.
func IsNetSettlementEvent(source Source, sourceID string, kind EventKind) bool {
	return kind == KindTransferOut && (source == SourceEquatePlus || source == SourcePDF) &&
		strings.HasPrefix(sourceID, WithholdSourcePrefix)
}

// IsSellToCoverEvent reports whether e is a sale at vest to pay the wage tax.
func IsSellToCoverEvent(sourceID string, kind EventKind) bool {
	return kind == KindSell && strings.HasPrefix(sourceID, SellToCoverSourcePrefix)
}
