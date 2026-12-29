package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/cases"
	"github.com/siriusfreak/lifeholder/internal/documents"
	"github.com/siriusfreak/lifeholder/internal/finance"
	"github.com/siriusfreak/lifeholder/internal/identity"
	"github.com/siriusfreak/lifeholder/internal/invest"
	"github.com/siriusfreak/lifeholder/internal/payroll"
	"github.com/siriusfreak/lifeholder/internal/subscriptions"
	"github.com/siriusfreak/lifeholder/internal/tasks"
	"github.com/siriusfreak/lifeholder/internal/tax"
	"github.com/siriusfreak/lifeholder/internal/utilities"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The synthetic household of the demo seeds (seed-demo in every build, seed-tax-demo in dev
// builds): invented people, firms and IBANs. It writes through the modules' services where one
// exists (bank statements, receipt matching, documents, subscriptions, contracts, tasks, the tax
// year, broker exports) and otherwise in each member's own scope (RLS), never as the system role,
// so row ownership, visibility and the events the services publish are what real use leaves.

// Demo accounts: Anna's Sparkasse and Klarna (private), Boris's joint account (household), Clara's
// own account (private).
const (
	demoIBANAnna   = "DE02120300000000202051"
	demoIBANKlarna = "DE02100100100006820101"
	demoIBANJoint  = "DE02500105170137075030"
)

// demoIBANClara is the third member's account (a valid check sum for an invented account).
var demoIBANClara = germanIBAN("10050000", "0190123456")

// demoIBANs are every account the seeds create.
func demoIBANs() []string {
	return []string{demoIBANAnna, demoIBANKlarna, demoIBANJoint, demoIBANClara, demoIBANNL}
}

// germanIBAN builds a DE IBAN with its check digits (ISO 13616: mod 97 of the BBAN, then DE00).
func germanIBAN(blz, account string) string {
	bban := blz + fmt.Sprintf("%010s", account)
	digits := bban + "1314" + "00" // D=13, E=14
	rem := 0
	for _, r := range digits {
		rem = (rem*10 + int(r-'0')) % 97
	}
	return fmt.Sprintf("DE%02d%s", 98-rem, bban)
}

type demoSeeder struct {
	a   *app
	out io.Writer
	// marker is written into every row's provider, provider-like column or note, so a reset finds
	// the seed's rows again (seed-tax-demo); and names the seed in its output.
	marker string
	// year is the tax year of the purchases, insurances and wage certificates.
	year int

	identity *identity.Service
	finance  *finance.Module
	tax      *tax.Module
	docs     *documents.Service
	subs     *subscriptions.Service
	tasks    *tasks.Service
	utils    *utilities.Service
	invest   *invest.Service
	cases    *cases.Service // the Dutch demo's tax case (seed_demo_nl.go)
}

// newDemoSeeder finds the services the seeds write through.
func newDemoSeeder(a *app, out io.Writer, marker string, year int) (*demoSeeder, error) {
	s := &demoSeeder{a: a, out: out, marker: marker, year: year}
	for _, m := range a.modules.Modules() {
		switch v := m.(type) {
		case *identity.Module:
			s.identity = v.Service()
		case *finance.Module:
			s.finance = v
		case *tax.Module:
			s.tax = v
		case *documents.Module:
			s.docs = v.Service()
		case *subscriptions.Module:
			s.subs = v.Service()
		case *tasks.Module:
			s.tasks = v.Service()
		case *utilities.Module:
			s.utils = v.Service()
		case *invest.Module:
			s.invest = v.Service()
		case *cases.Module:
			s.cases = v.Service()
		}
	}
	if s.identity == nil || s.finance == nil || s.tax == nil || s.docs == nil || s.subs == nil || s.tasks == nil ||
		s.utils == nil || s.invest == nil {
		return nil, fmt.Errorf("%s: a module the seed needs is missing", marker)
	}
	return s, nil
}

func (s *demoSeeder) logf(format string, args ...any) {
	fmt.Fprintf(s.out, s.marker+": "+format+"\n", args...)
}

// day is a date of the tax year ("03-12" → "2025-03-12").
func (s *demoSeeder) day(mmdd string) string { return fmt.Sprintf("%d-%s", s.year, mmdd) }

// member finds a seeded household member and gives them a display name if they have none (and
// name is set).
func (s *demoSeeder) member(ctx context.Context, email, name string) (scope.Scope, error) {
	var sc scope.Scope
	err := s.a.pools.AsSystem(ctx, s.marker+": find the household member", func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT id, household_id FROM users WHERE email = $1`, email).Scan(&sc.UserID, &sc.HouseholdID); err != nil {
			return fmt.Errorf("member %s: %w", email, err)
		}
		return nil
	})
	if err != nil || name == "" {
		return sc, err
	}
	return sc, s.a.pools.InScope(ctx, sc, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE users SET display_name = $1 WHERE id = lh_user_id() AND display_name IN ('', email)`, name)
		return err
	})
}

// ---- the tax year: the first member ----

// taxAnna is the first member's tax year (spec §13.1): work equipment bought by mail order and in
// a shop (one refunded, one delivered in the next year, one paid in USD), groceries, a painter's
// invoice paid by transfer, a liability insurance with its certificate, a telecom subscription
// partly used for work, and the wage certificate.
func (s *demoSeeder) taxAnna(ctx context.Context, u scope.Scope) error {
	y := s.year
	giro := []demoBooking{
		{s.day("03-12"), "-1299.00", "AMAZON PAYMENTS EUROPE", "AMZN Mktp DE 302-9000001-0000001", ""},
		{s.day("04-08"), "-487.00", "Klarna", "Klarna Abrechnung Bestellung 302-9000002-0000002", ""},
		{s.day("05-03"), "-54.00", "REWE Markt GmbH", "Kartenzahlung REWE Berlin", ""},
		{s.day("09-15"), "-1190.00", "IKEA Deutschland GmbH", "IKEA Berlin Tempelhof Buerostuhl", ""},
		{s.day("10-20"), "-1000.00", "Malermeister Schulz GmbH", fmt.Sprintf("Rechnung %d-117 Malerarbeiten Wohnzimmer", y), "DE44500105175407324931"},
		{s.day("12-30"), "-89.00", "AMAZON PAYMENTS EUROPE", "AMZN Mktp DE 302-9000004-0000004", ""},
	}
	for m := 1; m <= 12; m++ {
		giro = append(giro,
			demoBooking{fmt.Sprintf("%d-%02d-05", y, m), "-41.30", "Telekom Deutschland GmbH",
				fmt.Sprintf("Festnetz/Internet Rechnung %02d/%d Kundennr 4711", m, y), "DE70700202700000085209"},
			demoBooking{fmt.Sprintf("%d-%02d-01", y, m), "-5.50", "Muster Versicherung AG",
				fmt.Sprintf("Privathaftpflichtversicherung Beitrag %02d/%d", m, y), ""})
	}
	if _, err := s.importStatement(ctx, u, fmt.Sprintf("anna-sparkasse-%d.xml", y), demoIBANAnna, "Sparkasse Berlin", scope.Private, giro); err != nil {
		return err
	}
	klarna := []demoBooking{
		{s.day("04-02"), "-487.00", "AMAZON EU S.A R.L.", "Bestellung 302-9000002-0000002", ""},
		{s.day("06-10"), "-129.00", "AMAZON EU S.A R.L.", "Bestellung 302-9000003-0000003", ""},
		{s.day("06-25"), "129.00", "AMAZON EU S.A R.L.", "Erstattung Bestellung 302-9000003-0000003", ""},
	}
	if _, err := s.importStatement(ctx, u, fmt.Sprintf("anna-klarna-%d.xml", y), demoIBANKlarna, "Klarna Bank AB", scope.Private, klarna); err != nil {
		return err
	}

	item := func(desc, amount string) map[string]any {
		return map[string]any{"desc": desc, "qty": 1, "amount": amount}
	}
	type ext struct {
		key, kind, merchant, total, currency, on, ref string
		items                                         []map[string]any
		pay                                           []string // demoBooking purposes it is matched to
	}
	exts := []ext{
		{"macbook", "order", "Amazon", "1299.00", "EUR", s.day("03-10"), "302-9000001-0000001",
			[]map[string]any{item("Apple MacBook Air 13 M4, 16 GB, 512 GB", "1299.00")}, []string{"AMZN Mktp DE 302-9000001-0000001"}},
		{"klarna-order", "order", "Amazon", "487.00", "EUR", s.day("04-01"), "302-9000002-0000002",
			[]map[string]any{item("Logitech MX Keys Tastatur", "119.00"), item("Bio Kaffee 1kg", "19.00"),
				item("Dell 27 Monitor P2725H", "349.00")}, []string{"Bestellung 302-9000002-0000002"}},
		{"refunded", "order", "Amazon", "129.00", "EUR", s.day("06-09"), "302-9000003-0000003",
			[]map[string]any{item("JBL Bluetooth Lautsprecher", "129.00")}, []string{"Bestellung 302-9000003-0000003"}},
		{"refund", "receipt", "Amazon", "-129.00", "EUR", s.day("06-25"), "302-9000003-0000003",
			[]map[string]any{item("Erstattung: JBL Bluetooth Lautsprecher", "-129.00")}, nil},
		{"webcam", "order", "Amazon", "89.00", "EUR", s.day("12-29"), "302-9000004-0000004",
			[]map[string]any{item("Logitech Brio 4K Webcam", "89.00")}, []string{"AMZN Mktp DE 302-9000004-0000004"}},
		{"chair", "receipt", "IKEA", "1190.00", "EUR", s.day("09-15"), "",
			[]map[string]any{item("MARKUS Bürostuhl ergonomisch", "1190.00")}, []string{"IKEA Berlin Tempelhof Buerostuhl"}},
		{"rewe", "receipt", "REWE", "54.00", "EUR", s.day("05-03"), "",
			[]map[string]any{item("Lebensmittel", "54.00")}, []string{"Kartenzahlung REWE Berlin"}},
		{"udemy", "receipt", "Udemy", "14.99", "USD", s.day("07-07"), "",
			[]map[string]any{item("Udemy Kurs: Go Concurrency in Practice", "14.99")}, nil},
		{"telekom-1", "invoice", "Telekom Deutschland GmbH", "41.30", "EUR", s.day("02-03"), "",
			[]map[string]any{item(fmt.Sprintf("MagentaZuhause L Februar %d", y), "41.30")}, nil},
		{"telekom-2", "invoice", "Telekom Deutschland GmbH", "41.30", "EUR", s.day("03-03"), "",
			[]map[string]any{item(fmt.Sprintf("MagentaZuhause L März %d", y), "41.30")}, nil},
		{"haftpflicht", "invoice", "Muster Versicherung AG", "5.50", "EUR", s.day("01-01"), "",
			[]map[string]any{item(fmt.Sprintf("Privathaftpflicht Januar %d", y), "5.50")}, nil},
	}
	ids := map[string]uuid.UUID{}
	err := s.a.pools.InScope(ctx, u, func(tx pgx.Tx) error {
		for _, e := range exts {
			raw, _ := json.Marshal(e.items)
			var id uuid.UUID
			if err := tx.QueryRow(ctx, `INSERT INTO mail_extractions (owner_id, household_id, kind, merchant, total, currency,
					occurred_on, order_ref, items, llm_provider) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) RETURNING id`,
				u.UserID, u.HouseholdID, e.kind, e.merchant, e.total, e.currency, e.on, e.ref, raw, s.marker).Scan(&id); err != nil {
				return fmt.Errorf("extraction %s: %w", e.key, err)
			}
			ids[e.key] = id
		}
		// The webcam's parcel: ordered on 29 Dec, delivered on 4 Jan (the acquisition year is the next).
		var order uuid.UUID
		if err := tx.QueryRow(ctx, `INSERT INTO orders (owner_id, household_id, shop, order_ref, total, currency, ordered_at, source)
			VALUES ($1, $2, 'amazon', '302-9000004-0000004', 89.00, 'EUR', $3, 'manual') RETURNING id`,
			u.UserID, u.HouseholdID, s.day("12-29")).Scan(&order); err != nil {
			return err
		}
		delivered := fmt.Sprintf("%d-01-04 11:20+01", y+1)
		if _, err := tx.Exec(ctx, `INSERT INTO shipments (owner_id, household_id, carrier, tracking_number, label, order_id,
				status, delivered_at, last_event_at, source)
			VALUES ($1, $2, 'dhl', $4, 'Webcam', $3, 'delivered', $5, $5, 'manual')`,
			u.UserID, u.HouseholdID, order, fmt.Sprintf("DEMOWEBCAM%d", y), delivered); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return err
	}
	// Receipt ↔ booking links through finance's own manual match (as a person would confirm them).
	for _, e := range exts {
		if len(e.pay) == 0 {
			continue
		}
		txs, err := s.bookingIDs(ctx, u, e.pay...)
		if err != nil {
			return err
		}
		if _, err := s.finance.Receipts().MatchManually(ctx, u, ids[e.key], txs); err != nil {
			return fmt.Errorf("match %s: %w", e.key, err)
		}
	}
	refund, err := s.bookingIDs(ctx, u, "Erstattung Bestellung 302-9000003-0000003")
	if err != nil {
		return err
	}
	if err := s.link(ctx, u, "mail_extraction", ids["refunded"], refund[0], "refund"); err != nil {
		return err
	}

	// Telekom: a subscription marked Werbungskosten 20 %, keyed as the detector keys its series.
	if err := s.telekomSubscription(ctx, u); err != nil {
		return err
	}

	// Documents: the liability insurer's Beitragsbescheinigung and the painter's invoice (paid by transfer).
	if _, err := s.document(ctx, u, demoDoc{title: fmt.Sprintf("Muster Versicherung Beitragsbescheinigung %d", y), docType: "insurance",
		issuer: "Muster Versicherung AG", date: fmt.Sprintf("%d-01-15", y+1), total: "66.00", category: "Vorsorge",
		fullText: fmt.Sprintf("Beitragsbescheinigung %d\nPrivathaftpflichtversicherung, Versicherungsnehmerin Anna\n"+
			"Gezahlte Beiträge im Jahr %d: 66,00 EUR", y, y)}); err != nil {
		return err
	}
	painter, err := s.document(ctx, u, demoDoc{title: fmt.Sprintf("Rechnung %d-117 Malerarbeiten", y), docType: "invoice",
		issuer: "Malermeister Schulz GmbH", date: s.day("10-10"), total: "1000.00", category: "Handwerkerleistung_35a",
		items: []map[string]any{{"desc": "Arbeitskosten Malerarbeiten Wohnzimmer", "qty": 1, "amount": "600.00"},
			{"desc": "Material (Farbe, Abdeckung)", "qty": 1, "amount": "400.00"}},
		fullText: fmt.Sprintf("Rechnung %d-117. Arbeitskosten 600,00 EUR, Material 400,00 EUR.", y)})
	if err != nil {
		return err
	}
	transfer, err := s.bookingIDs(ctx, u, fmt.Sprintf("Rechnung %d-117 Malerarbeiten Wohnzimmer", y))
	if err != nil {
		return err
	}
	if err := s.link(ctx, u, "document", painter, transfer[0], "payment"); err != nil {
		return err
	}
	return s.certificate(ctx, u, "Beispiel Software GmbH", certAmounts{gross: "64000.00", lohnsteuer: "12480.00",
		soli: "0.00", rvAN: "5952.00", rvAG: "5952.00", kv: "5280.00", pv: "1152.00", av: "832.00"})
}

func (s *demoSeeder) telekomSubscription(ctx context.Context, u scope.Scope) error {
	return s.a.pools.InScope(ctx, u, func(tx pgx.Tx) error {
		var b subscriptions.BookingIn
		if err := tx.QueryRow(ctx, `SELECT COALESCE(NULLIF(t.display_name, ''), t.counterparty), COALESCE(t.creditor_id, ''),
				COALESCE(t.mandate_ref, ''), COALESCE(t.counterparty_iban, ''), t.merchant_key, t.merchant_name, t.purpose
			FROM transactions t JOIN accounts a ON a.id = t.account_id
			WHERE a.owner_id = lh_user_id() AND a.iban = $1 AND t.purpose LIKE 'Festnetz/Internet%' ORDER BY t.booking_date LIMIT 1`,
			demoIBANAnna).Scan(&b.Name, &b.CreditorID, &b.MandateRef, &b.IBAN, &b.MerchantKey, &b.MerchantName, &b.Purpose); err != nil {
			return err
		}
		key, _, _, ok := subscriptions.SeriesKey(b)
		if !ok {
			key = "n:telekom"
		}
		// The detector may already have found the series: mark it rather than adding a twin.
		var sub uuid.UUID
		if err := tx.QueryRow(ctx, `INSERT INTO subscriptions (owner_id, household_id, status, origin, detect_key, name, merchant,
				category, category_manual, amount, cadence, first_charge, last_charge, tax_kind, work_share, notes)
			VALUES ($1, $2, 'active', 'bank', $3, 'Telekom MagentaZuhause', 'Telekom Deutschland GmbH', 'telecom', true, 41.30,
				'monthly', $5, $6, 'werbungskosten', 0.2, $4)
			ON CONFLICT (owner_id, detect_key) DO UPDATE SET status = 'active', tax_kind = 'werbungskosten', work_share = 0.2
			RETURNING id`, u.UserID, u.HouseholdID, key, s.marker+"; Telekom demo", s.day("01-05"), s.day("12-05")).Scan(&sub); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO subscription_charges (owner_id, household_id, subscription_id, source, transaction_id,
				charged_on, amount)
			SELECT $1, $2, $3, 'bank', t.id, t.booking_date, abs(t.amount)
			FROM transactions t JOIN accounts a ON a.id = t.account_id
			WHERE a.owner_id = lh_user_id() AND a.iban = $4 AND t.purpose LIKE 'Festnetz/Internet%'
			ON CONFLICT DO NOTHING`, u.UserID, u.HouseholdID, sub, demoIBANAnna)
		return err
	})
}

// ---- the tax year: the second member ----

// taxBoris is the second member's tax year: hosting partly for work, legal, car and a health
// fund's extra on the joint account, a clothes shop that is no insurance, and the wage certificate.
func (s *demoSeeder) taxBoris(ctx context.Context, u scope.Scope) error {
	y := s.year
	var rows []demoBooking
	for m := 1; m <= 12; m++ {
		rows = append(rows,
			demoBooking{fmt.Sprintf("%d-%02d-02", y, m), "-5.60", "DigitalOcean LLC",
				fmt.Sprintf("DigitalOcean Cloud Rechnung R%d%02d Kundennr K0815", y, m), "DE89370400440532013000"},
			demoBooking{fmt.Sprintf("%d-%02d-15", y, m), "-24.50", "Beispiel Rechtsschutz Versicherungs-AG",
				fmt.Sprintf("Rechtsschutzversicherung Beitrag %02d/%d Vertrag 55-123", m, y), ""})
	}
	rows = append(rows,
		demoBooking{s.day("01-10"), "-540.00", "Muster Autoversicherung AG", fmt.Sprintf("Kfz-Versicherung Jahresbeitrag %d B-AB 1234", y), ""},
		demoBooking{s.day("04-15"), "-85.00", "Beispiel BKK", fmt.Sprintf("Beitrag freiwillige Zusatzleistung %d", y), ""},
		demoBooking{s.day("08-21"), "-39.00", "TK Maxx", "Kartenzahlung TK Maxx Berlin", ""},
	)
	if _, err := s.importStatement(ctx, u, fmt.Sprintf("boris-gemeinschaftskonto-%d.xml", y), demoIBANJoint, "Deutsche Bank", scope.Household, rows); err != nil {
		return err
	}
	return s.certificate(ctx, u, "Muster Logistik AG", certAmounts{gross: "52000.00", lohnsteuer: "8960.00",
		soli: "0.00", rvAN: "4836.00", rvAG: "4836.00", kv: "4290.00", pv: "936.00", av: "676.00"})
}

// ---- helpers ----

type demoBooking struct {
	date, amount, name, purpose, iban string
}

// importStatement imports the bookings as a camt.053 file through finance's import use case.
func (s *demoSeeder) importStatement(ctx context.Context, u scope.Scope, filename, iban, bank string, v scope.Visibility,
	rows []demoBooking) (finance.Import, error) {
	imp, _, err := s.finance.Service().Import(ctx, u, finance.ImportInput{Filename: filename,
		Data: demoCAMT(iban, bank, strings.TrimSuffix(filename, ".xml"), rows), Visibility: v})
	if err != nil {
		return imp, fmt.Errorf("import %s: %w", filename, err)
	}
	s.logf("%s: %d bookings into %s", filename, imp.Imported, imp.AccountName)
	return imp, nil
}

// bookingIDs finds the user's demo bookings by their purpose text, one per purpose.
func (s *demoSeeder) bookingIDs(ctx context.Context, u scope.Scope, purposes ...string) ([]uuid.UUID, error) {
	var out []uuid.UUID
	err := s.a.pools.InScope(ctx, u, func(tx pgx.Tx) error {
		for _, p := range purposes {
			var id uuid.UUID
			if err := tx.QueryRow(ctx, `SELECT t.id FROM transactions t JOIN accounts a ON a.id = t.account_id
				WHERE a.iban = ANY($1) AND t.purpose = $2 ORDER BY t.booking_date LIMIT 1`,
				demoIBANs(), p).Scan(&id); err != nil {
				return fmt.Errorf("booking %q: %w", p, err)
			}
			out = append(out, id)
		}
		return nil
	})
	return out, err
}

// link writes an evidence link (payment or refund) in the user's scope, as finance's matcher does.
func (s *demoSeeder) link(ctx context.Context, u scope.Scope, fromKind string, from, to uuid.UUID, role string) error {
	return s.a.pools.InScope(ctx, u, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO evidence_links (owner_id, household_id, visibility, from_kind, from_id, to_kind,
				to_id, role, confidence) VALUES ($1, $2, 'private', $3, $4, 'transaction', $5, $6, 1) ON CONFLICT DO NOTHING`,
			u.UserID, u.HouseholdID, fromKind, from, to, role)
		return err
	})
}

type demoDoc struct {
	title, docType, issuer, date, total, category, fullText string
	items                                                   []map[string]any
}

// document stores a small PDF and its extraction as the documents pipeline would have left them:
// for the tax evidence, whose categories a scripted model could not give.
func (s *demoSeeder) document(ctx context.Context, u scope.Scope, d demoDoc) (uuid.UUID, error) {
	pdf := demoPDF(strings.Split(d.issuer+"\n"+d.title+"\n"+d.fullText, "\n"))
	obj, err := s.a.blobs.Put(ctx, bytes.NewReader(pdf), "application/pdf")
	if err != nil {
		return uuid.Nil, err
	}
	items := d.items
	if items == nil {
		items = []map[string]any{}
	}
	extracted, _ := json.Marshal(map[string]any{"doc_type": d.docType, "language": "de", "title": d.title,
		"issuer": map[string]any{"name": d.issuer, "vat_id": nil}, "date": d.date,
		"amounts":    map[string]any{"total": d.total, "currency": "EUR", "vat": []any{}},
		"line_items": items, "tax_relevance": map[string]any{"category": d.category, "person": "self", "year": s.year},
		"deadline": nil, "action_required": nil, "full_text": d.fullText, "summary": d.title})
	sum := sha256.Sum256(pdf)
	var id uuid.UUID
	err = s.a.pools.InScope(ctx, u, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `INSERT INTO documents (owner_id, household_id, blob_key, sha256, mime_type, size_bytes, filename,
				title, source, status, doc_type, extracted, extraction_provider, extraction_model, extracted_at)
			VALUES ($1, $2, $3, $4, 'application/pdf', $5, $6, $7, 'upload', 'extracted', $8, $9, $10, 'demo', now())
			RETURNING id`, u.UserID, u.HouseholdID, obj.Key, sum[:], len(pdf), d.title+".pdf", d.title, d.docType, extracted,
			s.marker).Scan(&id)
	})
	return id, err
}

type certAmounts struct {
	gross, lohnsteuer, soli, rvAN, rvAG, kv, pv, av string
}

// certificate stores the year's Lohnsteuerbescheinigung of a GKV employee, shared with the
// household (the joint return reads both spouses' wages). It is stamped with the current parser
// version: at the column's default the server's startup reparse took it for an old reading, could
// not read the demo text again and left it «reparse_pending», so no KV/PV reached the Höchstbetrag.
func (s *demoSeeder) certificate(ctx context.Context, u scope.Scope, employer string, c certAmounts) error {
	y := s.year
	doc, err := s.document(ctx, u, demoDoc{title: fmt.Sprintf("Lohnsteuerbescheinigung %d %s", y, employer), docType: "payslip",
		issuer: employer, date: fmt.Sprintf("%d-02-10", y+1), total: c.gross, category: "none",
		fullText: fmt.Sprintf("Ausdruck der elektronischen Lohnsteuerbescheinigung %d", y)})
	if err != nil {
		return err
	}
	return s.a.pools.InScope(ctx, u, func(tx pgx.Tx) error {
		// The lines as figures ("de:lstb.<line>"), the only place the payroll module reads them since the
		// contract release (ADR 0007 §2): 4 Lohnsteuer, 5 Soli, 22a/23a RV employer/employee, 25-27 KV, PV, AV.
		_, err := tx.Exec(ctx, `INSERT INTO wage_certificates (owner_id, household_id, visibility, document_id, employer, year,
				period_from, period_to, gross, figures, parser, provider, parser_version)
			VALUES ($1, $2, 'household', $3, $4, $15, $16, $17, $5,
				jsonb_build_object('de:lstb.4', $6::numeric, 'de:lstb.5', $7::numeric, 'de:lstb.22a', $8::numeric,
					'de:lstb.23a', $9::numeric, 'de:lstb.25', $10::numeric, 'de:lstb.26', $11::numeric, 'de:lstb.27', $12::numeric),
				'datev', $13, $14)`,
			u.UserID, u.HouseholdID, doc, employer, c.gross, c.lohnsteuer, c.soli, c.rvAG, c.rvAN, c.kv, c.pv, c.av, s.marker,
			payroll.ParserVersion, y, s.day("01-01"), s.day("12-31"))
		return err
	})
}

// demoCAMT renders bookings as a camt.053.001.02 statement.
func demoCAMT(iban, bank, ref string, rows []demoBooking) []byte {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<Document xmlns="urn:iso:std:iso:20022:tech:xsd:camt.053.001.02"><BkToCstmrStmt><GrpHdr><MsgId>` + ref + `</MsgId></GrpHdr>
<Stmt><Id>` + ref + `</Id><Acct><Id><IBAN>` + iban + `</IBAN></Id><Ccy>EUR</Ccy><Svcr><FinInstnId><Nm>` + xmlText(bank) +
		`</Nm></FinInstnId></Svcr></Acct>`)
	for i, r := range rows {
		ind, party, acct := "DBIT", "Cdtr", "CdtrAcct"
		amount := r.amount
		if !strings.HasPrefix(amount, "-") {
			ind, party, acct = "CRDT", "Dbtr", "DbtrAcct"
		}
		amount = strings.TrimPrefix(amount, "-")
		cp := `<` + party + `><Nm>` + xmlText(r.name) + `</Nm></` + party + `>`
		if r.iban != "" {
			cp += `<` + acct + `><Id><IBAN>` + r.iban + `</IBAN></Id></` + acct + `>`
		}
		fmt.Fprintf(&b, `<Ntry><Amt Ccy="EUR">%s</Amt><CdtDbtInd>%s</CdtDbtInd><Sts>BOOK</Sts><BookgDt><Dt>%s</Dt></BookgDt>
<AcctSvcrRef>%s-%03d</AcctSvcrRef><NtryDtls><TxDtls><RltdPties>%s</RltdPties><RmtInf><Ustrd>%s</Ustrd></RmtInf></TxDtls></NtryDtls></Ntry>
`, amount, ind, r.date, ref, i, cp, xmlText(r.purpose))
	}
	b.WriteString(`</Stmt></BkToCstmrStmt></Document>`)
	return []byte(b.String())
}

func xmlText(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}
