package statements

import (
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

// truncate cuts s to at most n runes.
func truncate(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return strings.TrimSpace(string(r[:n]))
}

// clean collapses whitespace (statement fields are often padded or wrapped).
func clean(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// RawTransaction is one booked transaction as a bank API or a statement file reports it, already
// normalised to a signed amount (negative = money out) and plain fields.
type RawTransaction struct {
	// SourceTxID is the bank's own id (Enable Banking entry_reference, CAMT AcctSvcrRef); "" when
	// the source has none, then the dedupe hash alone identifies the row.
	SourceTxID       string
	BookingDate      time.Time
	ValueDate        *time.Time
	Amount           decimal.Decimal
	Currency         string
	Counterparty     string
	CounterpartyIBAN string
	CreditorID       string
	MandateRef       string
	EndToEndID       string
	Purpose          string
	BankTxCode       string
	MCC              string
	// Raw keeps the source fields so parsers and classifiers can be re-run (§4).
	Raw map[string]any
}

// Statement is what a file importer reads: the account it belongs to (when the file says) and
// its booked transactions.
type Statement struct {
	IBAN     string
	Currency string
	BankName string
	// AccountUID identifies an account without an IBAN (a credit card: «amex:12345» from the card
	// number's last digits); AccountName names a new one; Kind is what it is ("" = checking).
	AccountUID string
	// AccountUIDs are every card key the file names, AccountUID first: an Amex download lists the
	// supplementary cards (Zusatzkarten) of the account with their own numbers, so the account is
	// found by any of them, whichever card's row comes first (§9.66).
	AccountUIDs []string
	AccountName string
	Kind        AccountKind
	Balance     *decimal.Decimal
	BalanceAt   *time.Time
	// Opening is the balance before the statement's first entries (CAMT OPBD or PRCD of the earliest
	// statement in the file); OpeningFrom is the first booking day it precedes. Reconciliation starts
	// from it when no checkpoint exists yet (§9.56), never from the closing balance being checked.
	Opening      *decimal.Decimal
	OpeningFrom  *time.Time
	Transactions []RawTransaction
}

// NormalizeIBAN strips spaces and upper-cases; "" when s is not IBAN-shaped.
func NormalizeIBAN(s string) string {
	s = strings.ToUpper(strings.Join(strings.Fields(s), ""))
	if len(s) < 14 || len(s) > 34 {
		return ""
	}
	for i, r := range s {
		switch {
		case i < 2 && (r < 'A' || r > 'Z'):
			return ""
		case i >= 2 && i < 4 && (r < '0' || r > '9'):
			return ""
		case i >= 4 && !(r >= 'A' && r <= 'Z' || r >= '0' && r <= '9'):
			return ""
		}
	}
	return s
}
