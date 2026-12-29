package finance

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/shopspring/decimal"
)

// The bank-API port (ADR 0001 §4): a bank plugin (plugins/enablebanking) contributes a BankLink,
// finance reads the contributions in Bind and links banks, syncs accounts and keeps the consents
// through it. The linking use cases, the tables and the redirect /api/bank/callback stay finance's.
// Account calls carry the PSU (the person) when they are present, which lifts the bank's limit on
// unattended access.

// BankLink is a bank plugin's contribution: the provider id (its unit id, the value finance writes
// into bank_connections.provider) and the API.
type BankLink struct {
	Provider string
	API      BankProvider
}

// BankProvider is the API of an account-information provider (PSD2 AIS).
type BankProvider interface {
	// ASPSPs are the banks of a country (ISO 3166-1 alpha-2) one can link.
	ASPSPs(ctx context.Context, country string) ([]BankASPSP, error)
	// StartAuth starts a consent at a bank: where to send the person.
	StartAuth(ctx context.Context, req BankAuthRequest) (BankAuthStart, error)
	// CreateSession exchanges the redirect's code for an authorised session.
	CreateSession(ctx context.Context, code string) (BankSession, error)
	// DeleteSession ends a session at the provider.
	DeleteSession(ctx context.Context, sessionID string) error
	// Balances are the reported balances of an account; psu is nil for an unattended call.
	Balances(ctx context.Context, accountUID string, psu *BankPSU) ([]BankBalance, error)
	// Transactions are the booked transactions of [from, to].
	Transactions(ctx context.Context, accountUID string, from, to time.Time, psu *BankPSU) ([]BankTransaction, error)
}

// BankASPSP is a bank ("account servicing payment service provider") one can link.
type BankASPSP struct {
	Name    string
	Country string
	Logo    string
	// MaxConsent is the longest consent the bank grants; 0 = unknown.
	MaxConsent time.Duration
	Beta       bool
	// Credentials the bank wants when the authorisation starts (some banks: the login name), from
	// the personal auth method; AuthMethod is that method's name ("" = the bank's default).
	Credentials []BankCredential
	AuthMethod  string
}

// BankCredential is one value a bank asks for before the redirect.
type BankCredential struct {
	Name        string
	Title       string
	Required    bool
	Description string
	// Template is a (PCRE) pattern the value must match; "" = any.
	Template string
}

// BankAuthRequest starts a consent at a bank. Credentials are passed through to the bank and
// never stored or logged.
type BankAuthRequest struct {
	ASPSPName   string
	Country     string
	ValidUntil  time.Time
	State       string
	RedirectURL string
	AuthMethod  string
	Credentials map[string]string
}

// BankAuthStart is where to send the person.
type BankAuthStart struct {
	URL             string
	AuthorizationID string
}

// BankSessionAccount is an account the person granted access to.
type BankSessionAccount struct {
	UID      string
	IBAN     string
	Name     string
	Product  string
	Currency string
	// CashAccountType is ISO 20022's CACC (current), CARD, SVGS, LOAN, CASH or OTHR.
	CashAccountType string
}

// BankSession is an authorised consent.
type BankSession struct {
	ID         string
	ValidUntil time.Time
	Accounts   []BankSessionAccount
}

// BankBalance is one reported balance of an account.
type BankBalance struct {
	Type   string // CLBD (closing booked), ITAV, XPCD, ...
	Amount decimal.Decimal
	At     *time.Time
}

// BankPSU identifies the person when they trigger a call themselves.
type BankPSU struct {
	IP        string
	UserAgent string
}

// BankTransaction is one booked transaction as the provider reports it. Amount is signed (debits
// are negative); Raw keeps the provider's fields so parsers and classifiers can be re-run.
type BankTransaction struct {
	// SourceTxID is the bank's own id; "" when it has none.
	SourceTxID       string
	BookingDate      time.Time
	ValueDate        *time.Time
	Amount           decimal.Decimal
	Currency         string
	Counterparty     string
	CounterpartyIBAN string
	EndToEndID       string
	Purpose          string
	BankTxCode       string
	MCC              string
	Raw              map[string]any
}

// ErrBankConsentGone wraps a provider answer that means the session is over (expired, revoked,
// closed): the person must link again.
var ErrBankConsentGone = errors.New("bank consent expired or revoked")

// BankProviderError is a non-2xx answer of the provider's API. It carries the status and an error
// code only, never the response body (which can echo account data).
type BankProviderError struct {
	// Provider names the provider in the message ("" = "bank").
	Provider string
	Status   int
	Code     string
}

func (e *BankProviderError) Error() string {
	p := e.Provider
	if p == "" {
		p = "bank"
	}
	if e.Code != "" {
		return fmt.Sprintf("%s: HTTP %d (%s)", p, e.Status, e.Code)
	}
	return fmt.Sprintf("%s: HTTP %d", p, e.Status)
}

// Transient reports whether retrying may help (server side trouble).
func (e *BankProviderError) Transient() bool { return e.Status >= 500 }
