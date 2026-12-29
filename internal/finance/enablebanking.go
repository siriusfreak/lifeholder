package finance

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/siriusfreak/lifeholder/internal/finance/port"
)

// The bank provider seam (ADR 0001 §4). The Enable Banking client is the plugin
// plugins/enablebanking since R2 wave 5: it contributes a port.BankLink, and the composition root
// hands the contributions to Module.UseBankLinks in Bind. finance keeps the linking use cases,
// the tables and the redirect (CallbackPath); without a contribution bank linking is off and
// statements come from file imports only.

// The provider's types are the port's (finance/port).
type (
	ASPSP          = port.BankASPSP
	Credential     = port.BankCredential
	AuthRequest    = port.BankAuthRequest
	AuthStart      = port.BankAuthStart
	SessionAccount = port.BankSessionAccount
	Session        = port.BankSession
	Balance        = port.BankBalance
	PSU            = port.BankPSU
	// ProviderError is a non-2xx answer of the provider's API (status and code only).
	ProviderError = port.BankProviderError
)

// BankProvider is the bank API as the use cases (bank.go) call it: the port's, with the
// transactions as statement rows and a gone consent as ErrConsentExpired. providerOf adapts a
// plugin's port.BankProvider; tests use a fake.
type BankProvider interface {
	ASPSPs(ctx context.Context, country string) ([]ASPSP, error)
	StartAuth(ctx context.Context, req AuthRequest) (AuthStart, error)
	CreateSession(ctx context.Context, code string) (Session, error)
	DeleteSession(ctx context.Context, sessionID string) error
	Balances(ctx context.Context, accountUID string, psu *PSU) ([]Balance, error)
	Transactions(ctx context.Context, accountUID string, from, to time.Time, psu *PSU) ([]RawTransaction, error)
}

// bankProviderID is the one provider finance's tables know (bank_connections.provider,
// accounts.source and transactions.source 'enablebanking', bankstore.go).
const bankProviderID = string(AccountEnableBanking)

// UseBankLinks hands the module the bank providers the plugins contribute (port.BankLink), before
// anything serves. None leaves bank linking off; more than one, or a provider other than
// enablebanking (the one the tables know), is a wiring error.
func (m *Module) UseBankLinks(links ...port.BankLink) error {
	switch {
	case len(links) == 0:
		return nil
	case len(links) > 1:
		return fmt.Errorf("finance: %d bank providers contributed, one is supported", len(links))
	case links[0].Provider != bankProviderID:
		return fmt.Errorf("finance: bank provider %q: only %s is supported", links[0].Provider, bankProviderID)
	case links[0].API == nil:
		return fmt.Errorf("finance: bank provider %s without an API", links[0].Provider)
	case m.bank.provider != nil:
		return errors.New("finance: a bank provider is set already")
	}
	m.bank.provider = providerOf(links[0].API)
	return nil
}

// BankLinking reports whether a bank provider is set (Settings shows bank linking as configured).
func (m *Module) BankLinking() bool { return m.bank.provider != nil }

// providerOf adapts a plugin's provider to the use cases: IBANs and names are normalised as the
// statement importers do, a gone consent becomes ErrConsentExpired.
func providerOf(p port.BankProvider) BankProvider { return portProvider{p: p} }

type portProvider struct{ p port.BankProvider }

func (a portProvider) ASPSPs(ctx context.Context, country string) ([]ASPSP, error) {
	out, err := a.p.ASPSPs(ctx, country)
	return out, consentErr(err)
}

func (a portProvider) StartAuth(ctx context.Context, req AuthRequest) (AuthStart, error) {
	out, err := a.p.StartAuth(ctx, req)
	return out, consentErr(err)
}

func (a portProvider) CreateSession(ctx context.Context, code string) (Session, error) {
	s, err := a.p.CreateSession(ctx, code)
	if err != nil {
		return Session{}, consentErr(err)
	}
	for i, acc := range s.Accounts {
		s.Accounts[i].IBAN = NormalizeIBAN(acc.IBAN)
		s.Accounts[i].Name, s.Accounts[i].Product = clean(acc.Name), clean(acc.Product)
	}
	return s, nil
}

func (a portProvider) DeleteSession(ctx context.Context, sessionID string) error {
	return consentErr(a.p.DeleteSession(ctx, sessionID))
}

func (a portProvider) Balances(ctx context.Context, uid string, psu *PSU) ([]Balance, error) {
	out, err := a.p.Balances(ctx, uid, psu)
	return out, consentErr(err)
}

func (a portProvider) Transactions(ctx context.Context, uid string, from, to time.Time, psu *PSU) ([]RawTransaction, error) {
	txs, err := a.p.Transactions(ctx, uid, from, to, psu)
	if err != nil {
		return nil, consentErr(err)
	}
	out := make([]RawTransaction, len(txs))
	for i, t := range txs {
		out[i] = RawTransaction{SourceTxID: t.SourceTxID, BookingDate: t.BookingDate, ValueDate: t.ValueDate,
			Amount: t.Amount, Currency: t.Currency, Counterparty: clean(t.Counterparty),
			CounterpartyIBAN: NormalizeIBAN(t.CounterpartyIBAN), EndToEndID: clean(t.EndToEndID), Purpose: clean(t.Purpose),
			BankTxCode: t.BankTxCode, MCC: t.MCC, Raw: t.Raw}
	}
	return out, nil
}

// consentErr marks the provider's "the session is over" as ErrConsentExpired (the port's error
// stays in the chain).
func consentErr(err error) error {
	if err != nil && errors.Is(err, port.ErrBankConsentGone) && !errors.Is(err, ErrConsentExpired) {
		return fmt.Errorf("%w: %w", ErrConsentExpired, err)
	}
	return err
}

// restrictedCodes are Enable Banking's answers when the application (restricted production mode)
// may not reach a bank or its accounts: they have not been linked in the Control Panel.
var restrictedCodes = map[string]bool{"ACCESS_DENIED": true, "NO_ACCOUNTS_ADDED": true,
	"ASPSP_ACCOUNT_NOT_ACCESSIBLE": true}

// notWhitelisted reports a refusal of an authorisation or session because the bank is not linked
// in the Control Panel (any 403 there: the application may not use the bank).
func notWhitelisted(err error) bool {
	var pe *ProviderError
	return errors.As(err, &pe) && (restrictedCodes[pe.Code] || pe.Status == http.StatusForbidden)
}

// authError maps an error of starting an authorisation to the use-case errors.
func authError(err error) error {
	var pe *ProviderError
	switch {
	case notWhitelisted(err):
		return fmt.Errorf("%w: %w", ErrNotWhitelisted, err)
	case errors.As(err, &pe) && pe.Code == "WRONG_CREDENTIALS_PROVIDED":
		return fmt.Errorf("%w: %w", ErrWrongCredentials, err)
	case errors.As(err, &pe) && pe.Code == "WRONG_ASPSP_PROVIDED":
		return fmt.Errorf("%w: %w", ErrUnknownBank, err)
	}
	return err
}
