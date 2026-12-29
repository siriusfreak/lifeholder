package finance

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/finance/port"
	identport "github.com/siriusfreak/lifeholder/internal/identity/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// portFake is a plugin's provider (port.BankProvider) with scripted answers.
type portFake struct {
	mu        sync.Mutex
	deleted   []string
	deleteErr map[string]error
	countries []string
	session   port.BankSession
	txs       []port.BankTransaction
	txErr     error
}

func (p *portFake) ASPSPs(_ context.Context, country string) ([]port.BankASPSP, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.countries = append(p.countries, country)
	return []port.BankASPSP{{Name: "Bank", Country: country}}, nil
}

func (p *portFake) StartAuth(_ context.Context, r port.BankAuthRequest) (port.BankAuthStart, error) {
	return port.BankAuthStart{URL: "https://bank.example/auth?state=" + r.State}, nil
}

func (p *portFake) CreateSession(context.Context, string) (port.BankSession, error) {
	return p.session, nil
}

func (p *portFake) DeleteSession(_ context.Context, id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.deleted = append(p.deleted, id)
	return p.deleteErr[id]
}

func (p *portFake) deletedIDs() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.deleted...)
}

func (p *portFake) Balances(context.Context, string, *port.BankPSU) ([]port.BankBalance, error) {
	return nil, nil
}

func (p *portFake) Transactions(context.Context, string, time.Time, time.Time, *port.BankPSU) ([]port.BankTransaction, error) {
	return p.txs, p.txErr
}

// TestProviderAdapter: a plugin's answers reach the use cases as before the move: statement rows
// normalised as the importers' are, a gone consent as ErrConsentExpired, a rate limit unchanged.
func TestProviderAdapter(t *testing.T) {
	ctx := context.Background()
	day := time.Date(2026, 11, 18, 0, 0, 0, 0, time.UTC)
	p := &portFake{
		session: port.BankSession{ID: "s", Accounts: []port.BankSessionAccount{{UID: "a", IBAN: "de02 1203 0000 0000 2020 51",
			Name: " Giro  konto ", Product: "Giro\tkonto"}}},
		txs: []port.BankTransaction{{SourceTxID: "e1", BookingDate: day, Amount: decimal.RequireFromString("-54.12"),
			Currency: "EUR", Counterparty: "REWE  Markt", CounterpartyIBAN: "DE75 5121 0800 1245 1261 99", Purpose: " a\nb ",
			MCC: "5411", Raw: map[string]any{"format": "enablebanking"}}},
	}
	c := providerOf(p)
	s, err := c.CreateSession(ctx, "code")
	if err != nil || s.Accounts[0].IBAN != "DE02120300000000202051" || s.Accounts[0].Name != "Giro konto" ||
		s.Accounts[0].Product != "Giro konto" {
		t.Fatalf("session = %+v %v", s, err)
	}
	txs, err := c.Transactions(ctx, "a", day, day, nil)
	if err != nil || len(txs) != 1 {
		t.Fatalf("transactions = %+v %v", txs, err)
	}
	if tx := txs[0]; tx.SourceTxID != "e1" || tx.Amount.StringFixed(2) != "-54.12" || tx.Counterparty != "REWE Markt" ||
		tx.CounterpartyIBAN != "DE75512108001245126199" || tx.Purpose != "a b" || tx.MCC != "5411" || tx.Raw["format"] != "enablebanking" {
		t.Errorf("transaction = %+v", tx)
	}
	gone := &ProviderError{Provider: "enablebanking", Status: 401, Code: "EXPIRED_SESSION"}
	p.txErr = fmt.Errorf("%w: %w", port.ErrBankConsentGone, gone)
	_, err = c.Transactions(ctx, "a", day, day, nil)
	var pe *ProviderError
	if !errors.Is(err, ErrConsentExpired) || !errors.As(err, &pe) || pe.Code != "EXPIRED_SESSION" || transient(err) {
		t.Errorf("gone consent: %v", err)
	}
	p.txErr = &jobs.RateLimitError{Service: "enablebanking", RetryAfter: time.Minute}
	var rl *jobs.RateLimitError
	if _, err := c.Transactions(ctx, "a", day, day, nil); !errors.As(err, &rl) || errors.Is(err, ErrConsentExpired) || !transient(err) {
		t.Errorf("rate limit: %v", err)
	}
	p.txErr = &ProviderError{Status: 502}
	if _, err := c.Transactions(ctx, "a", day, day, nil); !transient(err) || errors.Is(err, ErrConsentExpired) {
		t.Errorf("502: %v", err)
	}
}

// TestProviderErrors maps the provider's codes to the use-case errors, codes only in the text.
func TestProviderErrors(t *testing.T) {
	if err := authError(&ProviderError{Status: 400, Code: "WRONG_CREDENTIALS_PROVIDED"}); !errors.Is(err, ErrWrongCredentials) {
		t.Errorf("wrong credentials: %v", err)
	}
	restricted := fmt.Errorf("%w: %w", port.ErrBankConsentGone, &ProviderError{Status: 403, Code: "ACCESS_DENIED"})
	if err := authError(restricted); !errors.Is(err, ErrNotWhitelisted) || !notWhitelisted(restricted) {
		t.Errorf("restricted: %v", err)
	}
	if err := authError(&ProviderError{Status: 400, Code: "WRONG_ASPSP_PROVIDED"}); !errors.Is(err, ErrUnknownBank) {
		t.Errorf("unknown bank: %v", err)
	}
	if b, ok := pickBalance([]Balance{{Type: "ITAV", Amount: decimal.RequireFromString("999")},
		{Type: "CLBD", Amount: decimal.RequireFromString("1180.44")}}); !ok || b.Type != "CLBD" {
		t.Errorf("picked balance = %+v", b)
	}
	if got := (&ProviderError{Provider: "enablebanking", Status: 422, Code: "X"}).Error(); got != "enablebanking: HTTP 422 (X)" {
		t.Errorf("message = %q", got)
	}
}

// TestUseBankLinks: one enablebanking link turns linking on; none leaves it off; another provider,
// two, or one over a set provider is a wiring error.
func TestUseBankLinks(t *testing.T) {
	newModule := func(p BankProvider) *Module {
		return &Module{bank: NewBank(nil, nil, p, nil, nil, nil, BankConfig{}, discard)}
	}
	m := newModule(nil)
	if err := m.UseBankLinks(); err != nil || m.BankLinking() {
		t.Fatalf("none: %v %v", err, m.BankLinking())
	}
	if err := m.UseBankLinks(port.BankLink{Provider: "enablebanking", API: &portFake{}}); err != nil || !m.BankLinking() {
		t.Fatalf("enablebanking: %v %v", err, m.BankLinking())
	}
	for name, links := range map[string][]port.BankLink{
		"other":  {{Provider: "gocardless", API: &portFake{}}},
		"two":    {{Provider: "enablebanking", API: &portFake{}}, {Provider: "enablebanking", API: &portFake{}}},
		"no api": {{Provider: "enablebanking"}},
	} {
		if err := newModule(nil).UseBankLinks(links...); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if err := newModule(&fakeProvider{}).UseBankLinks(port.BankLink{Provider: "enablebanking", API: &portFake{}}); err == nil ||
		!strings.Contains(err.Error(), "already") {
		t.Errorf("over a set provider: %v", err)
	}
}

// TestBankCountryOfHousehold: without a country the bank list and a link are the household's
// (ADR 0004 §4), not DE; a given country wins.
func TestBankCountryOfHousehold(t *testing.T) {
	ctx := context.Background()
	p := &portFake{}
	b := NewBank(nil, nil, providerOf(p), nil, nil, clock.NewFake(t0), BankConfig{}, discard)
	sc := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	if _, err := b.Banks(ctx, sc, ""); err != nil {
		t.Fatal(err)
	}
	b.households = identport.FixedSettings{Country: "NL"}
	if _, err := b.Banks(ctx, sc, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Banks(ctx, sc, "AT"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(p.countries, ","); got != "DE,NL,AT" {
		t.Errorf("countries asked = %s", got)
	}
	if c, err := b.country(ctx, sc, ""); err != nil || c != "NL" {
		t.Errorf("link country = %q %v", c, err)
	}
}
