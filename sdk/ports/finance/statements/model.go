package statements

import (
	"errors"
)

// Errors of the use cases; the HTTP layer maps them to problem codes.
var (
	ErrInvalid       = errors.New("finance: invalid input")
	ErrUnknownFormat = errors.New("finance: unknown statement format")
	ErrTooLarge      = errors.New("finance: file too large")
)

// Transaction sources.
const (
	TxCAMT053 TxSource = "camt053"
	TxMT940   TxSource = "mt940"
)

// TxSource is where one transaction came from.
type TxSource string

// AccountKind says what an account is; it decides how its bookings pair with other accounts'.
type AccountKind string

// Account kinds.
const (
	KindChecking AccountKind = "checking"
	KindSavings  AccountKind = "savings"
	KindCard     AccountKind = "card"   // credit card: purchases are spending, the settlement is not
	KindWallet   AccountKind = "wallet" // PayPal
	KindBNPL     AccountKind = "bnpl"   // Klarna
	KindOther    AccountKind = "other"
)

// AllAccountKinds lists every kind in display order.
var AllAccountKinds = []AccountKind{KindChecking, KindSavings, KindCard, KindWallet, KindBNPL, KindOther}

// Valid reports whether k is a known kind.
func (k AccountKind) Valid() bool {
	for _, x := range AllAccountKinds {
		if k == x {
			return true
		}
	}
	return false
}
