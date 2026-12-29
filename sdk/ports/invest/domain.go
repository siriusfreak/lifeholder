package invest

import (
	"errors"
	"regexp"
)

// Sources (broker_events.source, broker_imports.source).
const (
	SourceIBKR  Source = "ibkr_flex"
	SourceTRCSV Source = "tr_csv"
	// SourceEquatePlus is an EquatePlus transaction history (CSV export).
	SourceEquatePlus Source = "equateplus_csv"
)

// Errors the HTTP layer maps to problems.
var (
	ErrInvalid = errors.New("invest: invalid input")
	ErrBadFile = errors.New("invest: the file is not a supported broker export")
)

// Broker identifies a broker.
type Broker string

// Brokers with an importer.
const (
	BrokerIBKR          Broker = "ibkr"
	BrokerTradeRepublic Broker = "trade_republic"
	// BrokerEquatePlus is the employee share plan platform (RSU / ESPP plans): a foreign custodian
	// that withholds no German tax; its vests are acquisition lots at the market value at vest.
	BrokerEquatePlus Broker = "equateplus"
	BrokerOther      Broker = "other"
)

// Valid reports whether b is known.
func (b Broker) Valid() bool {
	return b == BrokerIBKR || b == BrokerTradeRepublic || b == BrokerEquatePlus || b == BrokerOther
}

// DefaultDomestic is whether the broker withholds German Abgeltungsteuer.
func (b Broker) DefaultDomestic() bool { return b == BrokerTradeRepublic }

// DisplayName is the broker's name in any language.
func (b Broker) DisplayName() string {
	switch b {
	case BrokerIBKR:
		return "Interactive Brokers"
	case BrokerTradeRepublic:
		return "Trade Republic"
	case BrokerEquatePlus:
		return "EquatePlus"
	}
	return "Broker"
}

// EventKind is the kind of a broker event.
type EventKind string

// Event kinds (broker_events.kind).
const (
	KindBuy             EventKind = "buy"
	KindSell            EventKind = "sell"
	KindDividend        EventKind = "dividend"
	KindInterest        EventKind = "interest"
	KindFee             EventKind = "fee"
	KindTax             EventKind = "tax"
	KindWithholding     EventKind = "withholding"
	KindVorabpauschale  EventKind = "vorabpauschale"
	KindCorporateAction EventKind = "corporate_action"
	KindDeposit         EventKind = "deposit"
	KindWithdrawal      EventKind = "withdrawal"
	// KindTransferIn / KindTransferOut move units without a trade (stock award, broker transfer,
	// or holdings older than the imported history): IBKR sync books them so the holdings match
	// the statement's open positions. Amounts are the value at cost basis, not cash.
	KindTransferIn  EventKind = "transfer_in"
	KindTransferOut EventKind = "transfer_out"
)

// AllEventKinds lists the kinds in display order.
var AllEventKinds = []EventKind{KindBuy, KindSell, KindDividend, KindInterest, KindFee, KindTax, KindWithholding,
	KindVorabpauschale, KindCorporateAction, KindDeposit, KindWithdrawal, KindTransferIn, KindTransferOut}

// Valid reports whether k is known.
func (k EventKind) Valid() bool {
	for _, x := range AllEventKinds {
		if x == k {
			return true
		}
	}
	return false
}

// InstrumentKind is the legal form of a security.
type InstrumentKind string

// Instrument kinds.
const (
	InstrumentStock InstrumentKind = "stock"
	InstrumentETF   InstrumentKind = "etf"
	InstrumentFund  InstrumentKind = "fund"
	InstrumentBond  InstrumentKind = "bond"
	InstrumentOther InstrumentKind = "other"
)

// Valid reports whether k is known.
func (k InstrumentKind) Valid() bool {
	switch k {
	case InstrumentStock, InstrumentETF, InstrumentFund, InstrumentBond, InstrumentOther:
		return true
	}
	return false
}

// IsFund reports whether the instrument is an investment fund under the InvStG.
func (k InstrumentKind) IsFund() bool { return k == InstrumentETF || k == InstrumentFund }

// Source is where an event came from.
type Source string

var isinPattern = regexp.MustCompile(`^[A-Z]{2}[A-Z0-9]{9}[0-9]$`)

// ValidISIN checks the format and the ISO 6166 check digit.
func ValidISIN(s string) bool {
	if !isinPattern.MatchString(s) {
		return false
	}
	var digits []int
	for _, r := range s[:11] {
		if r >= 'A' && r <= 'Z' {
			v := int(r-'A') + 10
			digits = append(digits, v/10, v%10)
		} else {
			digits = append(digits, int(r-'0'))
		}
	}
	sum := 0
	for i := len(digits) - 1; i >= 0; i-- {
		d := digits[i]
		if (len(digits)-1-i)%2 == 0 {
			d *= 2
			if d > 9 {
				d -= 9
			}
		}
		sum += d
	}
	return (10-sum%10)%10 == int(s[11]-'0')
}
