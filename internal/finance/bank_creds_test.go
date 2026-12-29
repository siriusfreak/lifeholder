package finance

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func directASPSP() ASPSP {
	return ASPSP{Name: "Beispielbank Direkt", Country: "DE", Beta: true, MaxConsent: 180 * 24 * time.Hour, AuthMethod: "beispiel-login",
		Credentials: []Credential{{Name: "userId", Title: "Login Name", Required: true, Template: `^[a-z.]{3,}$`}}}
}

func TestStartLinkCredentials(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.provider.aspsps = []ASPSP{directASPSP(), {Name: "American Express", Country: "FR"}}
	if _, err := f.bank.StartLink(ctx, f.hh.A, "Beispielbank Direkt", "DE", nil, nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("missing login name: %v", err)
	}
	if _, err := f.bank.StartLink(ctx, f.hh.A, "Beispielbank Direkt", "DE", nil, map[string]string{"userId": "MAX 1"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("login name against the template: %v", err)
	}
	start, err := f.bank.StartLink(ctx, f.hh.A, "Beispielbank Direkt", "DE", nil, map[string]string{"userId": " max.m ", "other": "x"})
	if err != nil {
		t.Fatal(err)
	}
	got := f.provider.auths[len(f.provider.auths)-1]
	if got.AuthMethod != "beispiel-login" || len(got.Credentials) != 1 || got.Credentials["userId"] != "max.m" {
		t.Fatalf("auth request = %+v", got)
	}
	// The credential is passed through, never stored.
	var row string
	if err := f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT row_to_json(a)::text FROM bank_link_attempts a WHERE id = $1`, start.AttemptID).Scan(&row)
	}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(row, "max.m") {
		t.Fatalf("credential stored: %s", row)
	}
	// American Express is offered in France only: the country goes along.
	if _, err := f.bank.StartLink(ctx, f.hh.A, "American Express", "FR", nil, nil); err != nil {
		t.Fatal(err)
	}
	if got := f.provider.auths[len(f.provider.auths)-1]; got.Country != "FR" || got.Credentials != nil && len(got.Credentials) > 0 {
		t.Fatalf("amex auth = %+v", got)
	}
}

func TestStartLinkRestrictedMode(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.provider.authErr = fmt.Errorf("%w: %w", ErrConsentExpired, &ProviderError{Status: 403, Code: "ACCESS_DENIED"})
	if _, err := f.bank.StartLink(ctx, f.hh.A, "Musterbank", "DE", nil, nil); !errors.Is(err, ErrNotWhitelisted) {
		t.Fatalf("restricted: %v", err)
	}
	if pr, ok := errProblem(fmt.Errorf("%w", ErrNotWhitelisted)); !ok || pr.status != 409 || pr.body.Code == nil || *pr.body.Code != "bank_not_whitelisted" {
		t.Fatalf("problem = %+v", pr)
	}
	f.provider.authErr = &ProviderError{Status: 400, Code: "WRONG_CREDENTIALS_PROVIDED"}
	if _, err := f.bank.StartLink(ctx, f.hh.A, "Musterbank", "DE", nil, nil); !errors.Is(err, ErrWrongCredentials) {
		t.Fatalf("wrong credentials: %v", err)
	}
	f.provider.authErr = nil

	// A session refused for accounts not linked in the Control Panel fails the attempt with that reason.
	for _, sessErr := range []error{&ProviderError{Status: 422, Code: "NO_ACCOUNTS_ADDED"}, nil} {
		f.provider.sessErr = nil
		if sessErr != nil {
			f.provider.sessErr = []error{sessErr}
		}
		f.provider.session = Session{ID: "s", ValidUntil: t0.Add(time.Hour)} // no accounts
		id, state := f.linkState(t, f.hh.A)
		if _, err := f.bank.Callback(ctx, f.hh.A, state, "code", ""); err != nil {
			t.Fatal(err)
		}
		if err := f.bank.CompleteLink(ctx, f.hh.A, id, false); err != nil {
			t.Fatal(err)
		}
		if a, _ := f.attempt(t, f.hh.A, id); a.Status != LinkFailed || a.Error != "not_linked_in_panel" {
			t.Fatalf("attempt (%v) = %+v", sessErr, a)
		}
	}
	// The authorised session without accounts is revoked, not left open at Enable Banking.
	if len(f.provider.deleted) != 1 || f.provider.deleted[0] != "s" {
		t.Fatalf("deleted sessions = %v", f.provider.deleted)
	}
}

// Login data is sent only with the bank's auth method: without the bank list (or for a bank not in
// it) StartLink refuses instead of sending credentials Enable Banking rejects.
func TestStartLinkCredentialsWithoutBankList(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.provider.aspspsErr = &ProviderError{Status: 503, Code: "SERVICE_UNAVAILABLE"}
	creds := map[string]string{"userId": "max.m"}
	if _, err := f.bank.StartLink(ctx, f.hh.A, "Beispielbank Direkt", "DE", nil, creds); err == nil {
		t.Fatal("credentials sent without the bank list")
	}
	if len(f.provider.auths) != 0 {
		t.Fatalf("auth requests = %+v", f.provider.auths)
	}
	// Without credentials the link still starts (the bank asks on its own page).
	if _, err := f.bank.StartLink(ctx, f.hh.A, "Musterbank", "DE", nil, nil); err != nil {
		t.Fatal(err)
	}
	f2 := newFixture(t)
	f2.provider.aspsps = []ASPSP{directASPSP()}
	if _, err := f2.bank.StartLink(ctx, f2.hh.A, "Unknown Bank", "DE", nil, creds); !errors.Is(err, ErrUnknownBank) {
		t.Fatalf("unknown bank with credentials: %v", err)
	}
}

func TestLinkSetsAccountKind(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.provider.aspsps = []ASPSP{{Name: "American Express", Country: "FR"}}
	f.provider.session = Session{ID: "s", ValidUntil: t0.Add(time.Hour), Accounts: []SessionAccount{
		{UID: "amex-1", Name: "Kreditkarte", Currency: "EUR", CashAccountType: "CARD"}}}
	start, err := f.bank.StartLink(ctx, f.hh.A, "American Express", "FR", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var state string
	if i := strings.Index(start.URL, "state="); i >= 0 {
		state = start.URL[i+len("state="):]
	}
	if _, err := f.bank.Callback(ctx, f.hh.A, state, "code", ""); err != nil {
		t.Fatal(err)
	}
	if err := f.bank.CompleteLink(ctx, f.hh.A, start.AttemptID, false); err != nil {
		t.Fatal(err)
	}
	accts, err := f.svc.ListAccounts(ctx, f.hh.A, ListMine)
	if err != nil || len(accts) != 1 || accts[0].Kind != KindCard || accts[0].ProviderType != "CARD" {
		t.Fatalf("accounts = %+v %v", accts, err)
	}
	// A person's kind sticks; the guess leaves it alone.
	wallet := KindWallet
	if a, err := f.svc.UpdateAccount(ctx, f.hh.A, accts[0].ID, AccountPatch{Kind: &wallet}); err != nil || a.Kind != KindWallet || !a.KindManual {
		t.Fatalf("kind patch = %+v %v", a, err)
	}
	f.pair(t, f.hh.A)
	if accts, _ := f.svc.ListAccounts(ctx, f.hh.A, ListMine); accts[0].Kind != KindWallet {
		t.Fatalf("manual kind overwritten: %+v", accts[0])
	}
	bad := AccountKind("piggy")
	if _, err := f.svc.UpdateAccount(ctx, f.hh.A, accts[0].ID, AccountPatch{Kind: &bad}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad kind: %v", err)
	}
}
