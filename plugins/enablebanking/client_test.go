package enablebanking

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/siriusfreak/lifeholder/sdk/jobs"
	finance "github.com/siriusfreak/lifeholder/sdk/ports/finance"
)

// ebServer is an httptest Enable Banking: it checks the application JWT on every call and serves
// scripted answers.
type ebServer struct {
	t      *testing.T
	key    *rsa.PublicKey
	appID  string
	mu     sync.Mutex
	tokens map[string]bool
	psu    []string
	body   map[string]any
	query  []string
}

func (s *ebServer) handler() http.Handler {
	mux := http.NewServeMux()
	auth := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			raw, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			tok, err := jwt.Parse(raw, func(t *jwt.Token) (any, error) {
				if t.Method != jwt.SigningMethodRS256 {
					return nil, errors.New("alg")
				}
				if t.Header["kid"] != s.appID {
					return nil, errors.New("kid")
				}
				return s.key, nil
			}, jwt.WithAudience("api.enablebanking.com"), jwt.WithIssuer("enablebanking.com"), jwt.WithExpirationRequired(),
				jwt.WithIssuedAt())
			if !ok || err != nil {
				s.t.Errorf("bad token: %v", err)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			claims := tok.Claims.(jwt.MapClaims)
			exp, _ := claims.GetExpirationTime()
			iat, _ := claims.GetIssuedAt()
			if exp.Sub(iat.Time) > 24*time.Hour {
				s.t.Errorf("token lives %s, Enable Banking allows 24h", exp.Sub(iat.Time))
			}
			s.mu.Lock()
			s.tokens[raw] = true
			s.psu = append(s.psu, r.Header.Get("Psu-Ip-Address")+"|"+r.Header.Get("Psu-User-Agent"))
			s.query = append(s.query, r.URL.RawQuery)
			s.mu.Unlock()
			next(w, r)
		}
	}
	js := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("GET /aspsps", auth(func(w http.ResponseWriter, r *http.Request) {
		js(w, map[string]any{"aspsps": []map[string]any{
			{"name": "Musterbank", "country": "DE", "maximum_consent_validity": 15552000, "logo": "https://x/musterbank.svg"},
			{"name": "N26", "country": "DE", "beta": true},
			{"name": "Beispielbank Direkt", "country": "DE", "beta": true, "auth_methods": []map[string]any{
				{"name": "business", "psu_type": "business", "approach": "REDIRECT", "hidden_method": false,
					"credentials": []map[string]any{{"name": "companyId", "title": "Company", "required": true}}},
				{"name": "beispiel-login", "psu_type": "personal", "approach": "REDIRECT", "hidden_method": false,
					"credentials": []map[string]any{{"name": "userId", "title": "Login Name", "required": true,
						"description": "Personal username for online banking"}}},
			}},
		}})
	}))
	mux.HandleFunc("POST /auth", auth(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.body = nil
		_ = json.NewDecoder(r.Body).Decode(&s.body)
		name, _ := s.body["aspsp"].(map[string]any)["name"].(string)
		s.mu.Unlock()
		switch name {
		case "Restricted Bank":
			w.WriteHeader(http.StatusForbidden)
			js(w, map[string]any{"code": 403, "error": "ACCESS_DENIED", "message": "Access to this resource is denied"})
			return
		case "Beispielbank Direkt":
			if c, _ := s.body["credentials"].(map[string]any); c["userId"] != "max.m" {
				w.WriteHeader(http.StatusBadRequest)
				js(w, map[string]any{"code": 400, "error": "WRONG_CREDENTIALS_PROVIDED", "message": "Wrong credentials"})
				return
			}
		}
		js(w, map[string]any{"url": "https://tilisy.example/auth/1", "authorization_id": "a-1"})
	}))
	mux.HandleFunc("POST /sessions", auth(func(w http.ResponseWriter, r *http.Request) {
		var b struct{ Code string }
		_ = json.NewDecoder(r.Body).Decode(&b)
		if b.Code != "good-code" {
			w.WriteHeader(http.StatusUnprocessableEntity)
			js(w, map[string]any{"error": "WRONG_AUTHORIZATION_CODE", "message": "no"})
			return
		}
		js(w, map[string]any{"session_id": "sess-1", "access": map[string]any{"valid_until": "2027-05-19T09:00:00Z"},
			"accounts": []map[string]any{{"uid": "acc-1", "account_id": map[string]any{"iban": "DE02120300000000202051"},
				"name": "Gemeinschaftskonto", "currency": "EUR", "product": "Girokonto", "cash_account_type": "CACC"}}})
	}))
	mux.HandleFunc("DELETE /sessions/{id}", auth(func(w http.ResponseWriter, r *http.Request) {
		js(w, map[string]any{})
	}))
	mux.HandleFunc("GET /accounts/{uid}/balances", auth(func(w http.ResponseWriter, r *http.Request) {
		js(w, map[string]any{"balances": []map[string]any{
			{"balance_type": "ITAV", "balance_amount": map[string]any{"currency": "EUR", "amount": "999.00"}},
			{"balance_type": "CLBD", "balance_amount": map[string]any{"currency": "EUR", "amount": "1180.44"}, "reference_date": "2026-11-18"},
		}})
	}))
	mux.HandleFunc("GET /accounts/{uid}/transactions", auth(func(w http.ResponseWriter, r *http.Request) {
		switch r.PathValue("uid") {
		case "limited":
			w.Header().Set("Retry-After", "120")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		case "expired":
			w.WriteHeader(http.StatusUnauthorized)
			js(w, map[string]any{"error": "EXPIRED_SESSION", "message": "Session expired for account DE02..."})
			return
		case "broken":
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		if r.URL.Query().Get("continuation_key") == "" {
			js(w, map[string]any{"continuation_key": "k2", "transactions": []map[string]any{
				{"entry_reference": "e1", "transaction_amount": map[string]any{"currency": "EUR", "amount": "54.12"},
					"credit_debit_indicator": "DBIT", "status": "BOOK", "booking_date": "2026-11-18", "value_date": "2026-11-18",
					"creditor": map[string]any{"name": "REWE Markt GmbH"}, "creditor_account": map[string]any{"iban": "DE75 5121 0800 1245 1261 99"},
					"remittance_information": []string{"REWE SAGT DANKE", "12345"}, "merchant_category_code": "5411",
					"bank_transaction_code": map[string]any{"code": "PMNT", "sub_code": "CCRD"}},
				{"entry_reference": "e9", "transaction_amount": map[string]any{"currency": "EUR", "amount": "60.00"},
					"credit_debit_indicator": "DBIT", "status": "PDNG", "booking_date": "2026-11-19"},
			}})
			return
		}
		js(w, map[string]any{"transactions": []map[string]any{
			{"transaction_id": "t2", "transaction_amount": map[string]any{"currency": "EUR", "amount": "4120.00"},
				"credit_debit_indicator": "CRDT", "status": "BOOK", "booking_date": "2026-11-15",
				"debtor": map[string]any{"name": "Arbeitgeber GmbH"}, "remittance_information": []string{"Gehalt 11/2026"}},
		}})
	}))
	return mux
}

func newEBTest(t *testing.T) (*Client, *ebServer) {
	t.Helper()
	return newEBTestWith(t, func(h http.Handler) http.Handler { return h })
}

// newEBTestWith is newEBTest with wrap around the server's handler (to record or fail calls).
func newEBTestWith(t *testing.T, wrap func(http.Handler) http.Handler) (*Client, *ebServer) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	s := &ebServer{t: t, key: &key.PublicKey, appID: "app-123", tokens: map[string]bool{}}
	srv := httptest.NewServer(wrap(s.handler()))
	t.Cleanup(srv.Close)
	now := time.Now()
	c, err := New(Config{AppID: s.appID, Key: key, BaseURL: srv.URL + "/",
		HTTPClient: srv.Client(), Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	return c, s
}

func TestEnableBankingFlow(t *testing.T) {
	c, s := newEBTest(t)
	ctx := context.Background()
	banks, err := c.ASPSPs(ctx, "DE")
	if err != nil || len(banks) != 3 || banks[0].MaxConsent != 180*24*time.Hour || !banks[1].Beta || len(banks[0].Credentials) != 0 {
		t.Fatalf("aspsps = %+v %v", banks, err)
	}
	until := time.Date(2027, 5, 19, 9, 0, 0, 0, time.UTC)
	start, err := c.StartAuth(ctx, AuthRequest{ASPSPName: "Musterbank", Country: "DE", ValidUntil: until, State: "st",
		RedirectURL: "https://lh.example/api/bank/callback"})
	if err != nil || start.URL != "https://tilisy.example/auth/1" || start.AuthorizationID != "a-1" {
		t.Fatalf("auth = %+v %v", start, err)
	}
	b := s.body
	if b["state"] != "st" || b["redirect_url"] != "https://lh.example/api/bank/callback" || b["psu_type"] != "personal" ||
		b["aspsp"].(map[string]any)["name"] != "Musterbank" || b["access"].(map[string]any)["valid_until"] != "2027-05-19T09:00:00Z" {
		t.Errorf("auth body = %v", b)
	}
	sess, err := c.CreateSession(ctx, "good-code")
	if err != nil || sess.ID != "sess-1" || !sess.ValidUntil.Equal(until) || len(sess.Accounts) != 1 ||
		sess.Accounts[0] != (SessionAccount{UID: "acc-1", IBAN: "DE02120300000000202051", Name: "Gemeinschaftskonto",
			Product: "Girokonto", Currency: "EUR", CashAccountType: "CACC"}) {
		t.Fatalf("session = %+v %v", sess, err)
	}
	var pe *ProviderError
	if _, err := c.CreateSession(ctx, "bad"); !errors.As(err, &pe) || pe.Status != 422 || pe.Code != "WRONG_AUTHORIZATION_CODE" || pe.Transient() {
		t.Errorf("bad code: %v", err)
	}

	psu := &PSU{IP: "192.0.2.10", UserAgent: "Firefox"}
	from, to := time.Date(2026, 8, 20, 0, 0, 0, 0, time.UTC), time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	txs, err := c.Transactions(ctx, "acc-1", from, to, psu)
	if err != nil {
		t.Fatal(err)
	}
	if len(txs) != 2 {
		t.Fatalf("transactions over two pages, pending skipped: %+v", txs)
	}
	rewe, sal := txs[0], txs[1]
	if rewe.SourceTxID != "e1" || rewe.Amount.StringFixed(2) != "-54.12" || rewe.Counterparty != "REWE Markt GmbH" ||
		rewe.CounterpartyIBAN != "DE75512108001245126199" || rewe.Purpose != "REWE SAGT DANKE 12345" || rewe.MCC != "5411" ||
		rewe.BankTxCode != "PMNT+CCRD" || rewe.Raw["format"] != "enablebanking" {
		t.Errorf("debit = %+v", rewe)
	}
	if sal.SourceTxID != "t2" || sal.Amount.StringFixed(2) != "4120.00" || sal.Counterparty != "Arbeitgeber GmbH" {
		t.Errorf("credit = %+v", sal)
	}
	q := s.query[len(s.query)-2]
	if !strings.Contains(q, "date_from=2026-08-20") || !strings.Contains(q, "date_to=2026-11-20") || !strings.Contains(q, "transaction_status=BOOK") {
		t.Errorf("query = %s", q)
	}
	if !strings.Contains(s.query[len(s.query)-1], "continuation_key=k2") {
		t.Errorf("second page query = %s", s.query[len(s.query)-1])
	}
	if s.psu[len(s.psu)-1] != "192.0.2.10|Firefox" {
		t.Errorf("PSU headers = %v", s.psu)
	}
	bal, err := c.Balances(ctx, "acc-1", nil)
	if err != nil || len(bal) != 2 {
		t.Fatalf("balances = %+v %v", bal, err)
	}
	if b := bal[1]; b.Type != "CLBD" || b.Amount.StringFixed(2) != "1180.44" || b.At == nil {
		t.Errorf("closing balance = %+v", b)
	}
	if s.psu[len(s.psu)-1] != "|" {
		t.Errorf("unattended call sent PSU headers: %q", s.psu[len(s.psu)-1])
	}
	if err := c.DeleteSession(ctx, "sess-1"); err != nil {
		t.Fatal(err)
	}
	// One token for all calls: it is cached until shortly before it expires.
	if len(s.tokens) != 1 {
		t.Errorf("tokens = %d", len(s.tokens))
	}
}

func TestEnableBankingErrors(t *testing.T) {
	c, _ := newEBTest(t)
	ctx := context.Background()
	day := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	_, err := c.Transactions(ctx, "limited", day, day, nil)
	var rl *jobs.RateLimitError
	if !errors.As(err, &rl) || rl.RetryAfter != 2*time.Minute {
		t.Errorf("429: %v", err)
	}
	_, err = c.Transactions(ctx, "expired", day, day, nil)
	if !errors.Is(err, finance.ErrBankConsentGone) || strings.Contains(err.Error(), "DE02") {
		t.Errorf("expired session: %v", err)
	}
	_, err = c.Transactions(ctx, "broken", day, day, nil)
	var pe *ProviderError
	if !errors.As(err, &pe) || !pe.Transient() || errors.Is(err, finance.ErrBankConsentGone) {
		t.Errorf("502: %v", err)
	}
}

func TestEnableBankingKey(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pkcs8, _ := x509.MarshalPKCS8PrivateKey(key)
	for name, block := range map[string]*pem.Block{
		"pkcs8.pem": {Type: "PRIVATE KEY", Bytes: pkcs8},
		"pkcs1.pem": {Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)},
	} {
		k, err := ParsePrivateKey(pem.EncodeToMemory(block))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		c, err := New(Config{AppID: "app", Key: k})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		tok, err := c.jwt()
		if err != nil || strings.Count(tok, ".") != 2 {
			t.Fatalf("%s: token %q %v", name, tok, err)
		}
	}
	if _, err := ParsePrivateKey([]byte("not a key")); err == nil {
		t.Error("garbage key accepted")
	}
	if _, err := New(Config{AppID: "x"}); err == nil {
		t.Error("client without key accepted")
	}
}

func TestEnableBankingCredentials(t *testing.T) {
	c, s := newEBTest(t)
	ctx := context.Background()
	banks, err := c.ASPSPs(ctx, "DE")
	if err != nil {
		t.Fatal(err)
	}
	direct := banks[2]
	if direct.AuthMethod != "beispiel-login" || len(direct.Credentials) != 1 || direct.Credentials[0] != (Credential{Name: "userId",
		Title: "Login Name", Required: true, Description: "Personal username for online banking"}) || !direct.Beta {
		t.Fatalf("direct = %+v", direct)
	}
	until := time.Date(2027, 5, 19, 9, 0, 0, 0, time.UTC)
	if _, err := c.StartAuth(ctx, AuthRequest{ASPSPName: "Beispielbank Direkt", Country: "DE", ValidUntil: until, State: "st",
		RedirectURL: "https://lh.example/api/bank/callback", AuthMethod: "beispiel-login",
		Credentials: map[string]string{"userId": "max.m"}}); err != nil {
		t.Fatal(err)
	}
	if creds, _ := s.body["credentials"].(map[string]any); creds["userId"] != "max.m" || s.body["auth_method"] != "beispiel-login" {
		t.Errorf("auth body = %v", s.body)
	}
	// Without credentials neither field is sent (the bank picks its default method).
	if _, err := c.StartAuth(ctx, AuthRequest{ASPSPName: "Musterbank", Country: "DE", ValidUntil: until, State: "st"}); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.body["credentials"]; ok || s.body["auth_method"] != nil {
		t.Errorf("auth body without credentials = %v", s.body)
	}
	// The codes finance maps to its use-case errors (wrong credentials, not linked in the panel).
	var pe *ProviderError
	_, err = c.StartAuth(ctx, AuthRequest{ASPSPName: "Beispielbank Direkt", Country: "DE", ValidUntil: until, State: "st",
		Credentials: map[string]string{"userId": "wrong"}})
	if !errors.As(err, &pe) || pe.Code != "WRONG_CREDENTIALS_PROVIDED" || pe.Status != 400 {
		t.Errorf("wrong credentials: %v", err)
	}
	_, err = c.StartAuth(ctx, AuthRequest{ASPSPName: "Restricted Bank", Country: "DE", ValidUntil: until, State: "st"})
	if !errors.As(err, &pe) || pe.Code != "ACCESS_DENIED" || pe.Status != 403 {
		t.Errorf("restricted: %v", err)
	}
	// The error text keeps codes only, never the credential.
	if err != nil && strings.Contains(err.Error(), "max.m") {
		t.Errorf("credential in error: %v", err)
	}
}
