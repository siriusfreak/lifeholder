package enablebanking

import (
	"bytes"
	"context"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/jobs"
	finance "github.com/siriusfreak/lifeholder/sdk/ports/finance"
)

// The port's types, under the names the client has always used.
type (
	ASPSP          = finance.BankASPSP
	Credential     = finance.BankCredential
	AuthRequest    = finance.BankAuthRequest
	AuthStart      = finance.BankAuthStart
	SessionAccount = finance.BankSessionAccount
	Session        = finance.BankSession
	Balance        = finance.BankBalance
	PSU            = finance.BankPSU
	ProviderError  = finance.BankProviderError
)

// BaseURL is the production API.
const BaseURL = "https://api.enablebanking.com"

// Config configures the client. The application id and its private RSA key come from the
// installation's configuration (a file), never from the database (§9.5).
type Config struct {
	AppID      string
	Key        *rsa.PrivateKey
	BaseURL    string
	HTTPClient *http.Client
	Now        func() time.Time
}

// Client is the finance.BankProvider over the Enable Banking API (restricted production mode:
// only accounts linked in the control panel by the household members themselves).
type Client struct {
	cfg Config

	mu       sync.Mutex
	token    string
	tokenExp time.Time
}

var _ finance.BankProvider = (*Client)(nil)

// New builds the client.
func New(cfg Config) (*Client, error) {
	if cfg.AppID == "" || cfg.Key == nil {
		return nil, errors.New("enablebanking: app id and private key are required")
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = BaseURL
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{Timeout: 60 * time.Second}
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Client{cfg: cfg}, nil
}

// ParsePrivateKey reads the application key (PKCS#1 or PKCS#8 PEM).
func ParsePrivateKey(pem []byte) (*rsa.PrivateKey, error) {
	k, err := jwt.ParseRSAPrivateKeyFromPEM(pem)
	if err != nil {
		return nil, fmt.Errorf("enablebanking: private key: %w", err)
	}
	return k, nil
}

// tokenTTL is the lifetime of the API JWT (Enable Banking allows up to 24 h).
const tokenTTL = time.Hour

// jwt returns a cached application token: RS256, kid = application id, iss enablebanking.com,
// aud api.enablebanking.com.
func (c *Client) jwt() (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.cfg.Now()
	if c.token != "" && now.Before(c.tokenExp.Add(-5*time.Minute)) {
		return c.token, nil
	}
	t := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
		"iss": "enablebanking.com",
		"aud": "api.enablebanking.com",
		"iat": now.Unix(),
		"exp": now.Add(tokenTTL).Unix(),
	})
	t.Header["kid"] = c.cfg.AppID
	signed, err := t.SignedString(c.cfg.Key)
	if err != nil {
		return "", fmt.Errorf("enablebanking: sign token: %w", err)
	}
	c.token, c.tokenExp = signed, now.Add(tokenTTL)
	return signed, nil
}

// do sends one request and decodes a JSON answer into out (nil = ignore the body).
func (c *Client) do(ctx context.Context, method, path string, query url.Values, body, out any, psu *PSU) error {
	token, err := c.jwt()
	if err != nil {
		return err
	}
	u := c.cfg.BaseURL + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if psu != nil {
		if psu.IP != "" {
			req.Header.Set("Psu-Ip-Address", psu.IP)
		}
		if psu.UserAgent != "" {
			req.Header.Set("Psu-User-Agent", psu.UserAgent)
		}
	}
	resp, err := c.cfg.HTTPClient.Do(req)
	if err != nil {
		// The URL holds account ids; keep it out of job errors and logs.
		var uerr *url.Error
		if errors.As(err, &uerr) {
			err = uerr.Err
		}
		return fmt.Errorf("enablebanking: request: %w", err)
	}
	defer resp.Body.Close()
	if rl := jobs.RateLimitFromResponse("enablebanking", resp, c.cfg.Now()); rl != nil {
		return rl
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		var e struct {
			Error string `json:"error"`
			Code  any    `json:"code"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&e)
		pe := &ProviderError{Provider: "enablebanking", Status: resp.StatusCode, Code: errorCode(e.Error)}
		if consentGone(pe) {
			return fmt.Errorf("%w: %w", finance.ErrBankConsentGone, pe)
		}
		return pe
	}
	if out == nil {
		return nil
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(out); err != nil {
		return fmt.Errorf("enablebanking: decode: %w", err)
	}
	return nil
}

// errorCode keeps an API error code if it looks like one (UPPER_SNAKE), dropping free text.
func errorCode(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 60 {
		return ""
	}
	for _, r := range s {
		if !(r >= 'A' && r <= 'Z' || r == '_' || r >= '0' && r <= '9') {
			return ""
		}
	}
	return s
}

// consentGone reports answers that mean the session is over: the person must link again.
func consentGone(e *ProviderError) bool {
	switch {
	case strings.Contains(e.Code, "EXPIRED"), strings.Contains(e.Code, "REVOKED"), strings.Contains(e.Code, "CLOSED"),
		strings.Contains(e.Code, "SESSION"), strings.Contains(e.Code, "CONSENT"):
		return true
	}
	return e.Status == http.StatusForbidden
}

type ebAmount struct {
	Currency string `json:"currency"`
	Amount   string `json:"amount"`
}

type ebParty struct {
	Name string `json:"name"`
}

type ebAccountRef struct {
	IBAN  string `json:"iban"`
	Other *struct {
		Identification string `json:"identification"`
	} `json:"other"`
}

type ebTransaction struct {
	EntryReference       string        `json:"entry_reference"`
	TransactionID        string        `json:"transaction_id"`
	MerchantCategoryCode string        `json:"merchant_category_code"`
	Amount               ebAmount      `json:"transaction_amount"`
	Creditor             *ebParty      `json:"creditor"`
	CreditorAccount      *ebAccountRef `json:"creditor_account"`
	Debtor               *ebParty      `json:"debtor"`
	DebtorAccount        *ebAccountRef `json:"debtor_account"`
	BankTransactionCode  *struct {
		Description string `json:"description"`
		Code        string `json:"code"`
		SubCode     string `json:"sub_code"`
	} `json:"bank_transaction_code"`
	CreditDebit     string   `json:"credit_debit_indicator"`
	Status          string   `json:"status"`
	BookingDate     string   `json:"booking_date"`
	ValueDate       string   `json:"value_date"`
	TransactionDate string   `json:"transaction_date"`
	Remittance      []string `json:"remittance_information"`
	ReferenceNumber string   `json:"reference_number"`
}

// ASPSPs implements finance.BankProvider.
func (c *Client) ASPSPs(ctx context.Context, country string) ([]ASPSP, error) {
	var body struct {
		ASPSPs []struct {
			Name        string `json:"name"`
			Country     string `json:"country"`
			Logo        string `json:"logo"`
			MaxConsent  int64  `json:"maximum_consent_validity"`
			Beta        bool   `json:"beta"`
			AuthMethods []struct {
				Name        string `json:"name"`
				PSUType     string `json:"psu_type"`
				Hidden      bool   `json:"hidden_method"`
				Credentials []struct {
					Name        string `json:"name"`
					Title       string `json:"title"`
					Required    bool   `json:"required"`
					Description string `json:"description"`
					Template    string `json:"template"`
				} `json:"credentials"`
			} `json:"auth_methods"`
		} `json:"aspsps"`
	}
	if err := c.do(ctx, http.MethodGet, "/aspsps", url.Values{"country": {country}, "psu_type": {"personal"}}, nil, &body, nil); err != nil {
		return nil, err
	}
	out := make([]ASPSP, 0, len(body.ASPSPs))
	for _, a := range body.ASPSPs {
		x := ASPSP{Name: a.Name, Country: a.Country, Logo: a.Logo, Beta: a.Beta,
			MaxConsent: time.Duration(a.MaxConsent) * time.Second}
		// The first visible method for private persons decides what to ask for.
		for _, m := range a.AuthMethods {
			if m.Hidden || (m.PSUType != "" && m.PSUType != "personal") {
				continue
			}
			x.AuthMethod = m.Name
			for _, cr := range m.Credentials {
				if cr.Name == "" {
					continue
				}
				x.Credentials = append(x.Credentials, Credential{Name: cr.Name, Title: firstNonEmpty(cr.Title, cr.Name),
					Required: cr.Required, Description: cr.Description, Template: cr.Template})
			}
			break
		}
		out = append(out, x)
	}
	return out, nil
}

// StartAuth implements finance.BankProvider.
func (c *Client) StartAuth(ctx context.Context, r AuthRequest) (AuthStart, error) {
	body := map[string]any{
		"access":       map[string]any{"valid_until": r.ValidUntil.UTC().Format(time.RFC3339)},
		"aspsp":        map[string]any{"name": r.ASPSPName, "country": r.Country},
		"state":        r.State,
		"redirect_url": r.RedirectURL,
		"psu_type":     "personal",
	}
	if len(r.Credentials) > 0 {
		// Only with credentials: the method they belong to. Without them the bank picks its default.
		body["credentials"] = r.Credentials
		if r.AuthMethod != "" {
			body["auth_method"] = r.AuthMethod
		}
	}
	var out struct {
		URL             string `json:"url"`
		AuthorizationID string `json:"authorization_id"`
	}
	if err := c.do(ctx, http.MethodPost, "/auth", nil, body, &out, nil); err != nil {
		return AuthStart{}, err
	}
	if out.URL == "" {
		return AuthStart{}, errors.New("enablebanking: auth answer without url")
	}
	return AuthStart{URL: out.URL, AuthorizationID: out.AuthorizationID}, nil
}

// CreateSession implements finance.BankProvider.
func (c *Client) CreateSession(ctx context.Context, code string) (Session, error) {
	var out struct {
		SessionID string `json:"session_id"`
		Accounts  []struct {
			UID       string       `json:"uid"`
			AccountID ebAccountRef `json:"account_id"`
			Name      string       `json:"name"`
			Product   string       `json:"product"`
			Currency  string       `json:"currency"`
			CashType  string       `json:"cash_account_type"`
		} `json:"accounts"`
		Access struct {
			ValidUntil time.Time `json:"valid_until"`
		} `json:"access"`
	}
	if err := c.do(ctx, http.MethodPost, "/sessions", nil, map[string]string{"code": code}, &out, nil); err != nil {
		return Session{}, err
	}
	if out.SessionID == "" {
		return Session{}, errors.New("enablebanking: session answer without session_id")
	}
	s := Session{ID: out.SessionID, ValidUntil: out.Access.ValidUntil}
	for _, a := range out.Accounts {
		s.Accounts = append(s.Accounts, SessionAccount{UID: a.UID, IBAN: NormalizeIBAN(a.AccountID.IBAN),
			Name: clean(a.Name), Product: clean(a.Product), Currency: a.Currency, CashAccountType: cashType(a.CashType)})
	}
	return s, nil
}

// cashType keeps an ISO cash account type code (four capitals), else "".
func cashType(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	if len(s) != 4 {
		return ""
	}
	for _, r := range s {
		if r < 'A' || r > 'Z' {
			return ""
		}
	}
	return s
}

// DeleteSession implements finance.BankProvider.
func (c *Client) DeleteSession(ctx context.Context, sessionID string) error {
	return c.do(ctx, http.MethodDelete, "/sessions/"+url.PathEscape(sessionID), nil, nil, nil, nil)
}

// Balances implements finance.BankProvider.
func (c *Client) Balances(ctx context.Context, uid string, psu *PSU) ([]Balance, error) {
	var out struct {
		Balances []struct {
			Amount        ebAmount `json:"balance_amount"`
			Type          string   `json:"balance_type"`
			ReferenceDate string   `json:"reference_date"`
		} `json:"balances"`
	}
	if err := c.do(ctx, http.MethodGet, "/accounts/"+url.PathEscape(uid)+"/balances", nil, nil, &out, psu); err != nil {
		return nil, err
	}
	var bs []Balance
	for _, b := range out.Balances {
		amt, err := decimal.NewFromString(b.Amount.Amount)
		if err != nil {
			continue
		}
		bal := Balance{Type: b.Type, Amount: amt}
		if t, err := time.Parse(time.DateOnly, b.ReferenceDate); err == nil {
			bal.At = &t
		}
		bs = append(bs, bal)
	}
	return bs, nil
}

// maxTxPages bounds one sync (continuation keys): a year of a busy account is a few pages.
const maxTxPages = 100

// Transactions implements finance.BankProvider: booked transactions of [from, to], following continuation
// keys.
func (c *Client) Transactions(ctx context.Context, uid string, from, to time.Time, psu *PSU) ([]finance.BankTransaction, error) {
	var out []finance.BankTransaction
	key := ""
	for page := 0; page < maxTxPages; page++ {
		q := url.Values{"date_from": {from.Format(time.DateOnly)}, "date_to": {to.Format(time.DateOnly)},
			"transaction_status": {"BOOK"}}
		if key != "" {
			q.Set("continuation_key", key)
		}
		var body struct {
			Transactions    []json.RawMessage `json:"transactions"`
			ContinuationKey string            `json:"continuation_key"`
		}
		if err := c.do(ctx, http.MethodGet, "/accounts/"+url.PathEscape(uid)+"/transactions", q, nil, &body, psu); err != nil {
			return nil, err
		}
		for _, raw := range body.Transactions {
			t, ok, err := ebToRaw(raw)
			if err != nil {
				return nil, err
			}
			if ok {
				out = append(out, t)
			}
		}
		if body.ContinuationKey == "" || body.ContinuationKey == key {
			return out, nil
		}
		key = body.ContinuationKey
	}
	return out, errors.New("enablebanking: too many transaction pages")
}

// ebToRaw maps one API transaction; ok is false for bookings that are not booked yet.
func ebToRaw(raw json.RawMessage) (finance.BankTransaction, bool, error) {
	var e ebTransaction
	if err := json.Unmarshal(raw, &e); err != nil {
		return finance.BankTransaction{}, false, fmt.Errorf("enablebanking: transaction: %w", err)
	}
	if e.Status != "" && e.Status != "BOOK" {
		return finance.BankTransaction{}, false, nil
	}
	date := firstNonEmpty(e.BookingDate, e.ValueDate, e.TransactionDate)
	booking, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return finance.BankTransaction{}, false, fmt.Errorf("enablebanking: transaction without booking date")
	}
	debit := e.CreditDebit == "DBIT"
	amt, err := signed(e.Amount.Amount, debit)
	if err != nil {
		return finance.BankTransaction{}, false, err
	}
	t := finance.BankTransaction{SourceTxID: firstNonEmpty(e.EntryReference, e.TransactionID), BookingDate: booking, Amount: amt,
		Currency: e.Amount.Currency, Purpose: clean(strings.Join(e.Remittance, " ")), EndToEndID: clean(e.ReferenceNumber),
		MCC: e.MerchantCategoryCode}
	if v, err := time.Parse(time.DateOnly, e.ValueDate); err == nil {
		t.ValueDate = &v
	}
	party, acct := e.Debtor, e.DebtorAccount
	if debit {
		party, acct = e.Creditor, e.CreditorAccount
	}
	if party != nil {
		t.Counterparty = clean(party.Name)
	}
	if acct != nil {
		t.CounterpartyIBAN = NormalizeIBAN(acct.IBAN)
	}
	if e.BankTransactionCode != nil {
		t.BankTxCode = strings.Trim(strings.Join([]string{e.BankTransactionCode.Code, e.BankTransactionCode.SubCode}, "+"), "+")
		if t.Purpose == "" {
			t.Purpose = clean(e.BankTransactionCode.Description)
		}
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err == nil {
		m["format"] = "enablebanking"
		t.Raw = m
	}
	return t, true, nil
}

// The statement helpers the client shares with finance's importers (finance normalises again).

// NormalizeIBAN strips spaces and upper-cases; "" when it is not IBAN-shaped.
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

// clean collapses whitespace.
func clean(s string) string { return strings.Join(strings.Fields(s), " ") }

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s = strings.TrimSpace(s); s != "" {
			return s
		}
	}
	return ""
}

// signed is an amount with the sign of its direction (debits negative), rounded to cents.
func signed(v string, debit bool) (decimal.Decimal, error) {
	d, err := decimal.NewFromString(strings.TrimSpace(v))
	if err != nil {
		return decimal.Decimal{}, fmt.Errorf("enablebanking: amount %q", v)
	}
	d = d.Abs().Round(2)
	if debit {
		d = d.Neg()
	}
	return d, nil
}
