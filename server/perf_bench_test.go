package server

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/tax"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// perfEnv is the app on a database seeded at the size of a large household after two years: about
// 1.5k bookings on two shared accounts, 15k mails (≈6 KB of text each), 5k extractions of which 500
// invoices, 2k receipt verdicts, 900 documents and 46k events. The bench reads the slow pages of
// that household (Home's brief, receipts, the review queue, the tax year).
type perfEnv struct {
	*e2eEnv
	anna   perfClient
	annaSc scope.Scope
	tax    *tax.Module
}

type perfClient struct {
	base, token string
}

// call runs one request as the client and fails b on a non-200 answer.
func (c perfClient) call(tb testing.TB, method, path, body string) {
	tb.Helper()
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, c.base+path, r)
	if err != nil {
		tb.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if method != http.MethodGet {
		req.Header.Set("Origin", e2eOrigin)
		req.Header.Set(httpx.CSRFHeader, "1")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Connect-Protocol-Version", "1")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		tb.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		tb.Fatalf("%s %s: %d %s", method, path, resp.StatusCode, b)
	}
}

func (c perfClient) rpc(tb testing.TB, procedure string) {
	c.call(tb, http.MethodPost, procedure, "{}")
}

// newPerfEnv builds the app and seeds the household straight into the tables (as the superuser,
// triggers off): the bench measures reading, not the import pipelines.
func newPerfEnv(tb testing.TB) *perfEnv {
	tb.Helper()
	if os.Getenv(dbtest.EnvURL) == "" {
		tb.Skip(dbtest.EnvURL + " is not set (make test-db-up)")
	}
	e := newE2E(tb)
	anna := perfClient{base: e.srv.URL, token: e.idp.token(tb, "sub-anna", "anna@example.test")}
	boris := perfClient{base: e.srv.URL, token: e.idp.token(tb, "sub-boris", "boris@example.test")}
	anna.call(tb, http.MethodGet, "/api/identity/me", "")
	boris.call(tb, http.MethodGet, "/api/identity/me", "")
	u, err := url.Parse(os.Getenv(dbtest.EnvURL))
	if err != nil {
		tb.Fatal(err)
	}
	u.Path = "/" + e.db.Name
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	conn, err := pgx.Connect(ctx, u.String())
	if err != nil {
		tb.Fatal(err)
	}
	defer conn.Close(context.Background())
	if _, err := conn.Exec(ctx, perfSeedSQL); err != nil {
		tb.Fatalf("seed: %v", err)
	}
	p := &perfEnv{e2eEnv: e, anna: anna}
	if err := conn.QueryRow(ctx, `SELECT id, household_id FROM users WHERE email = 'anna@example.test'`).
		Scan(&p.annaSc.UserID, &p.annaSc.HouseholdID); err != nil {
		tb.Fatal(err)
	}
	for _, m := range e.app.modules.Modules() {
		if t, ok := m.(*tax.Module); ok {
			p.tax = t
		}
	}
	// The tax registers of the three years the overview reads, built from the seeded mails the
	// way the refresh jobs do.
	for _, y := range []int{2025, 2026} {
		if _, err := p.tax.Service().RefreshPurchases(ctx, p.annaSc, y, true); err != nil {
			tb.Fatalf("purchases %d: %v", y, err)
		}
	}
	return p
}

// perfSeedSQL fills Anna's (and a little of Boris's) household. Names and texts are made up.
const perfSeedSQL = `
SET session_replication_role = replica;
CREATE TEMP TABLE ids AS SELECT
	(SELECT id FROM users WHERE email = 'anna@example.test') AS anna,
	(SELECT id FROM users WHERE email = 'boris@example.test') AS boris,
	(SELECT household_id FROM users WHERE email = 'anna@example.test') AS hh;
UPDATE households SET history_start = DATE '2025-01-01';

INSERT INTO accounts (id, owner_id, household_id, visibility, source, iban, name, bank_name, currency, balance, balance_at, kind)
SELECT gen_random_uuid(), anna, hh, 'household', 'file', iban, name, 'Musterbank', 'EUR', bal, current_date, kind
FROM ids, (VALUES ('DE00100000000000000001', 'Girokonto', 2450.10, 'checking'),
                  ('DE00100000000000000002', 'Tagesgeld', 8200.00, 'savings')) AS a(iban, name, bal, kind);

-- 1500 bookings since 2025-01-02: purchases at 60 merchants, a salary a month, transfers, a review queue.
INSERT INTO transactions (owner_id, household_id, visibility, account_id, booking_date, value_date, amount, currency,
	counterparty, counterparty_iban, purpose, source, dedupe_hash, merchant_key, merchant_name, category_key,
	category_source, needs_review, is_transfer)
SELECT anna, hh, 'household',
	(SELECT id FROM accounts WHERE name = CASE WHEN g % 16 = 0 THEN 'Tagesgeld' ELSE 'Girokonto' END),
	d, d,
	CASE WHEN g % 50 = 0 THEN 3100.00 WHEN g % 16 = 0 THEN -200.00 ELSE -round((5 + (g * 37 % 23000) / 100.0)::numeric, 2) END,
	'EUR',
	CASE WHEN g % 50 = 0 THEN 'Muster GmbH' ELSE 'Händler ' || (g % 60) END,
	'DE0020000000000000' || lpad((g % 60)::text, 4, '0'),
	'Kartenzahlung Einkauf ' || g || ' Karte 1234',
	'csv', encode(sha256(('perf-' || g)::bytea), 'hex'),
	'haendler-' || (g % 60), 'Händler ' || (g % 60),
	CASE WHEN g % 3 = 0 THEN NULL WHEN g % 50 = 0 THEN 'income.salary' ELSE 'shopping.general' END,
	CASE WHEN g % 3 = 0 THEN NULL ELSE 'rule' END,
	g % 3 = 0, g % 16 = 0
FROM ids, generate_series(1, 1500) g, LATERAL (SELECT DATE '2025-01-02' + (g * 700 / 1500) AS d) dd;

INSERT INTO google_accounts (owner_id, household_id, visibility, google_sub, email, refresh_token_sealed, status)
SELECT anna, hh, 'private', 'g-anna', 'anna@example.test', 'sealed', 'active' FROM ids;

-- 15000 mails of about 6 KB.
INSERT INTO emails (id, owner_id, household_id, visibility, account_id, gmail_id, thread_id, internal_at, from_addr,
	from_name, subject, snippet, body_text, kind)
SELECT gen_random_uuid(), anna, hh, 'private', (SELECT id FROM google_accounts LIMIT 1), to_hex(g), to_hex(g),
	timestamptz '2025-01-02 09:00+01' + (g * interval '1 hour' * 16800 / 15000),
	'shop' || (g % 60) || '@example.test', 'Händler ' || (g % 60), 'Ihre Bestellung ' || g, 'Vielen Dank',
	repeat('Sehr geehrte Kundin, vielen Dank für Ihren Einkauf bei der Muster GmbH. Die Lieferung erfolgt '
		|| 'innerhalb von 3 Tagen. Ihre Bestellnummer lautet 4711-' || g || '. Rückgabe innerhalb von 30 Tagen. ', 20 + g % 30)
	|| CASE WHEN g % 30 = 0 THEN ' Rechnung vom 01.11.2026. Bitte überweisen Sie den Betrag bis zum 15.11.2026. '
		|| 'Zahlungsart: Lastschrift.' ELSE ' Zahlungsart: PayPal.' END,
	'other'
FROM ids, generate_series(1, 15000) g;

-- 4900 extractions: 500 invoices, 1100 receipts, 1900 offers, 1400 orders, each from its own mail.
INSERT INTO mail_extractions (id, owner_id, household_id, visibility, email_id, kind, merchant, total, currency, occurred_on,
	order_ref, items)
SELECT gen_random_uuid(), e.owner_id, e.household_id, CASE WHEN rn % 5 = 0 THEN 'household' ELSE 'private' END, e.id,
	CASE WHEN rn % 30 = 0 OR rn <= 50 THEN 'invoice' WHEN rn % 3 = 0 THEN 'receipt' WHEN rn % 3 = 1 THEN 'offer' ELSE 'order' END,
	'Händler ' || (rn % 60), CASE WHEN rn % 3 = 1 AND rn % 30 <> 0 THEN NULL ELSE round((5 + (rn * 37 % 23000) / 100.0)::numeric, 2) END,
	'EUR', e.internal_at::date, '4711-' || rn,
	jsonb_build_array(jsonb_build_object('desc', 'Artikel ' || rn, 'qty', 1, 'amount', '9.99'))
FROM (SELECT e.*, row_number() OVER (ORDER BY internal_at) rn FROM emails e) e WHERE rn % 3 <> 2 OR rn % 30 = 0;

-- Verdicts for the mail payables with a total: a third matched (with the payment link), a few awaiting.
INSERT INTO finance_receipt_matches (owner_id, household_id, visibility, extraction_id, kind, status, source, reason,
	confidence, candidates)
SELECT x.owner_id, x.household_id, x.visibility, x.id, x.kind,
	CASE WHEN rn % 3 = 0 THEN 'matched' WHEN rn % 500 = 1 THEN 'awaiting' ELSE 'unmatched' END, 'mail',
	CASE WHEN rn % 3 = 0 THEN 'amount_date' ELSE 'no_booking' END, 0.9, '[]'
FROM (SELECT x.*, row_number() OVER (ORDER BY id) rn FROM mail_extractions x WHERE total IS NOT NULL AND kind <> 'offer') x;

INSERT INTO evidence_links (owner_id, household_id, visibility, from_kind, from_id, to_kind, to_id, role, confidence)
SELECT m.owner_id, m.household_id, m.visibility, 'mail_extraction', m.extraction_id, 'transaction', t.id, 'payment', 0.9
FROM (SELECT m.*, row_number() OVER (ORDER BY extraction_id) rn FROM finance_receipt_matches m WHERE status = 'matched') m
JOIN (SELECT t.id, row_number() OVER (ORDER BY id) rn FROM transactions t WHERE amount < 0) t ON t.rn = m.rn;

-- 930 documents, 220 of them receipts and invoices with a verdict.
INSERT INTO documents (id, owner_id, household_id, visibility, blob_key, sha256, mime_type, size_bytes, filename, title, source,
	status, doc_type, extracted, extracted_at)
SELECT gen_random_uuid(), anna, hh, 'private', gen_random_uuid(), sha256(('doc' || g)::bytea), 'application/pdf', 1000,
	'scan-' || g || '.pdf', 'Beleg ' || g, 'upload', 'extracted', CASE WHEN g <= 220 THEN 'invoice' ELSE 'other' END,
	jsonb_build_object('doc_type', CASE WHEN g <= 220 THEN 'invoice' ELSE 'other' END, 'total', '19.99', 'currency', 'EUR',
		'issuer', 'Muster GmbH', 'date', '2026-10-01', 'full_text', repeat('Rechnung Muster GmbH Betrag 19,99 EUR. ', 100)),
	now()
FROM ids, generate_series(1, 930) g;
INSERT INTO finance_receipt_matches (owner_id, household_id, visibility, extraction_id, kind, status, source, reason, confidence, candidates)
SELECT owner_id, household_id, visibility, id, 'invoice', 'unmatched', 'document', 'no_booking', 0.5, '[]' FROM documents WHERE doc_type = 'invoice';

-- The outbox of two years.
INSERT INTO events (id, kind, subject_kind, subject_id, owner_id, household_id, visibility, correlation_id, origin, created_at)
SELECT gen_random_uuid(), 'finance.transaction_imported', 'transaction', gen_random_uuid(), anna, hh, 'private',
	gen_random_uuid(), 'system', now() - g * interval '20 minutes'
FROM ids, generate_series(1, 46000) g;

SET session_replication_role = origin;
ANALYZE;
`

// perfPages are the requests that were slow on a household of that size (2–4 s each before tuning).
var perfPages = []struct {
	name, method, path, body string
}{
	// Home asks in the page's scope («all» by default).
	{"GetBrief", http.MethodPost, "/lifeholder.home.v1.HomeService/GetBrief", `{"scope":"LIST_SCOPE_ALL"}`},
	// The parts «Состояние» asks for one by one.
	{"GetBrief/money", http.MethodPost, "/lifeholder.home.v1.HomeService/GetBrief", `{"scope":"LIST_SCOPE_ALL","parts":["BRIEF_PART_MONEY"]}`},
	{"GetBrief/forecast", http.MethodPost, "/lifeholder.home.v1.HomeService/GetBrief", `{"scope":"LIST_SCOPE_ALL","parts":["BRIEF_PART_FORECAST"]}`},
	{"GetBrief/net_worth", http.MethodPost, "/lifeholder.home.v1.HomeService/GetBrief", `{"scope":"LIST_SCOPE_ALL","parts":["BRIEF_PART_NET_WORTH"]}`},
	{"GetBrief/sources", http.MethodPost, "/lifeholder.home.v1.HomeService/GetBrief", `{"scope":"LIST_SCOPE_ALL","parts":["BRIEF_PART_SOURCES"]}`},
	{"ListReceipts", http.MethodPost, "/lifeholder.finance.v1.ReceiptService/ListReceipts", "{}"},
	{"ListLinkSuggestions", http.MethodPost, "/lifeholder.finance.v1.LinkService/ListLinkSuggestions", "{}"},
	{"TaxOverview", http.MethodPost, "/lifeholder.tax.v1.TaxService/GetTaxOverview", `{"year":2025}`},
}

// BenchmarkSeededTaxRefresh times the tax purchase register's refresh of a year (a background job
// that runs after each mail sync with news), on the seeded household with its register built.
func BenchmarkSeededTaxRefresh(b *testing.B) {
	e := newPerfEnv(b)
	ctx := context.Background()
	for b.Loop() {
		if _, err := e.tax.Service().RefreshPurchases(ctx, e.annaSc, 2025, false); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkSeededPages times the slow pages on the seeded household (one request per op, the
// caches warm after the first): LIFEHOLDER_TEST_DATABASE_URL=… go test ./cmd/lifeholder -run '^$'
// -bench SeededPages -benchtime 20x.
func BenchmarkSeededPages(b *testing.B) {
	e := newPerfEnv(b)
	for _, p := range perfPages {
		b.Run(p.name, func(b *testing.B) {
			for b.Loop() {
				e.anna.call(b, p.method, p.path, p.body)
			}
		})
	}
}
