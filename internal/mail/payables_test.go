package mail

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestFindDueDate(t *testing.T) {
	issue := time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		text string
		want string
	}{
		{"Rechnungsbetrag 84,00 EUR. Zahlbar bis 01.12.2026 ohne Abzug.", "2026-12-01"},
		{"Fälligkeitsdatum: 2026-12-15", "2026-12-15"},
		{"Der Betrag wird am 03.12.26 von Ihrem Konto abgebucht.", "2026-12-03"},
		{"Please pay within 14 days.", "2026-11-24"},
		{"Bitte überweisen Sie den Betrag bis zum 20.11.2026 auf unser Konto.", "2026-11-20"},
		{"Zahlbar sofort.", "2026-11-10"},
		{"Rechnung vom 10.11.2026, Kundennummer 4711", ""},
		{"Fällig am 01.01.2020", ""},   // before the invoice
		{"zahlbar bis 31.02.2027", ""}, // no such day
		// Not payment deadlines: return policies, delivery dates, appointments, «due» inside a word.
		{"Sie können die Ware innerhalb von 14 Tagen zurücksenden.", ""},
		{"You may return items within 30 days.", ""},
		{"Lieferung voraussichtlich spätestens am 14.11.2026.", ""},
		{"Individuelle Beratung am 20.11.2026", ""},
		{"Nach Erhalt der Zahlung können Sie innerhalb von 14 Tagen widerrufen.", ""},
		{"Zahlbar bis 01.12.2026. Die Lieferung erfolgt am 14.11.2026.", "2026-12-01"},
		{"Zahlbar bis 01.12.2026 nach Lieferung.", "2026-12-01"},
		// Payment terms in other common shapes.
		{"Der Rechnungsbetrag ist innerhalb von 14 Tagen ohne Abzug zu begleichen.", "2026-11-24"},
		{"Zahlbar innerhalb von 10 Tagen.", "2026-11-20"},
		{"Due date: 15/12/2026", "2026-12-15"},
		{"Abbuchung am 05.12.2026", "2026-12-05"},
		{"Der Betrag ist am 01.12.2026 fällig.", "2026-12-01"},
	}
	check(t, issue, cases)
}

// TestFindDueDateMonthNames: dates written with the month's name, English and German, after a lead
// word or before «fällig»; the year may be left out. Delivery and similar dates stay no deadline.
func TestFindDueDateMonthNames(t *testing.T) {
	issue := time.Date(2026, 11, 22, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		text string
		want string
	}{
		// Klarna «Pay in 30 days», mail «Your payment information for Moonshot AI» (2026-11).
		{"Your payment information for Moonshot AI\nYour payment of €1,741.51 is due on 22 December 2026.", "2026-12-22"},
		{"Payment due: December 22, 2026", "2026-12-22"},
		{"Due date: 22 Dec 2026", "2026-12-22"},
		{"Due by 22nd December 2026", "2026-12-22"},
		{"Due on Dec. 22nd, 2026", "2026-12-22"},
		{"Due date 22-Dec-2026", "2026-12-22"},
		{"Fällig am 22. Dezember 2026", "2026-12-22"},
		{"Zahlbar bis 22. Dez. 2026", "2026-12-22"},
		{"Zahlbar bis zum 3. Januar 2027 ohne Abzug.", "2027-01-03"},
		{"Fälligkeitsdatum: 5. März 2027", "2027-03-05"},
		{"Der Rechnungsbetrag ist am 22. Dezember 2026 fällig.", "2026-12-22"},
		{"Der Betrag wird am 22. Dez. 2026 von Ihrem Konto abgebucht.", "2026-12-22"},
		{"Bitte überweisen Sie den Betrag bis zum 22. Dezember auf unser Konto.", "2026-12-22"},
		{"Payment due on 5 January", "2027-01-05"}, // no year: the next 5 January
		// Not deadlines: delivery and return dates, a date before the invoice or too far after it.
		{"Your order is due to arrive on 22 December 2026.", ""},
		{"Lieferung voraussichtlich am 24. Dezember 2026.", ""},
		{"Voraussichtliche Zustellung: 24. Dezember 2026, fällig wird nichts.", ""},
		{"Estimated delivery: December 24, 2026", ""},
		{"Due date for returns: 22 December 2026", ""},
		{"Rücksendung bis 22. Dezember 2026 möglich.", ""},
		{"Your invoice of 22 November 2026. Payment due: 1 January 2020", ""},
		{"Payment due: 22 December 2027", ""},
		{"Payment due in 3 marks", ""},
		{"Zahlbar bis 31. Februar 2027", ""},
		// A month name inside a delivery sentence does not beat the payment term after it.
		{"Your order will be delivered on 24 December 2026. Payment due within 14 days.", "2026-12-06"},
	}
	check(t, issue, cases)
}

func check(t *testing.T, issue time.Time, cases []struct {
	text string
	want string
}) {
	t.Helper()
	for _, c := range cases {
		got := FindDueDate(c.text, issue)
		s := ""
		if got != nil {
			s = got.Format(time.DateOnly)
		}
		if s != c.want {
			t.Errorf("FindDueDate(%q) = %q, want %q", c.text, s, c.want)
		}
	}
}

func TestFindPaymentHint(t *testing.T) {
	cases := map[string]string{
		"Zahlungsart: PayPal":                                   port.HintPayPal,
		"Bezahlt mit Klarna Rechnung":                           port.HintKlarna,
		"Zahlungsmethode: Visa endet auf 4242":                  port.HintCard,
		"Der Betrag wird per SEPA-Lastschrift eingezogen":       port.HintDebit,
		"Barzahlung, vielen Dank für Ihren Einkauf":             port.HintCash,
		"Paid with Apple Pay":                                   port.HintApplePay,
		"Vielen Dank für Ihre Bestellung":                       "",
		"Cashback-Aktion: 5 % zurück auf alles (no cash words)": "",
	}
	for text, want := range cases {
		if got := FindPaymentHint(text); got != want {
			t.Errorf("FindPaymentHint(%q) = %q, want %q", text, got, want)
		}
	}
}

// TestPayablesPrivacy: the finance reader gives the owner the email-derived fields (subject, day
// of arrival, due date, payment method) and the spouse a shared receipt without any of them; a
// private receipt does not exist for the spouse. Sharing runs the derived hook in its transaction.
func TestPayablesPrivacy(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	var email, x, offer uuid.UUID
	err := f.db.InScope(ctx, A, func(tx pgx.Tx) error {
		var err error
		if email, err = seedEmail(ctx, tx, A, scope.Private); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE emails SET subject = 'Ihre Rechnung', body_text = $2,
			internal_at = '2026-11-10T08:00:00Z' WHERE id = $1`, email,
			"Rechnungsbetrag 310,00 EUR, zahlbar bis 01.12.2026. Zahlungsart: PayPal"); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO mail_extractions (owner_id, household_id, email_id, kind, merchant, total, currency)
			VALUES ($1, $2, $3, 'invoice', 'Hausverwaltung', 310, 'EUR') RETURNING id`, A.UserID, A.HouseholdID, email).Scan(&x); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `INSERT INTO mail_extractions (owner_id, household_id, email_id, kind, merchant)
			VALUES ($1, $2, $3, 'offer', 'Shop') RETURNING id`, A.UserID, A.HouseholdID, email).Scan(&offer)
	})
	if err != nil {
		t.Fatal(err)
	}
	r := NewPayableReader(f.db, time.UTC)
	own, err := r.Payables(ctx, A, port.PayableFilter{OwnOnly: true, WithHints: true})
	if err != nil || len(own) != 1 {
		t.Fatalf("owner: %+v %v", own, err)
	}
	p := own[0]
	if p.ID != x || p.EmailID == nil || *p.EmailID != email || p.EmailSubject != "Ihre Rechnung" || p.MailDate == nil ||
		p.MailDate.Format(time.DateOnly) != "2026-11-10" || p.DueOn == nil || p.DueOn.Format(time.DateOnly) != "2026-12-01" ||
		p.PaymentHint != port.HintPayPal || p.Total.String() != "310" {
		t.Fatalf("owner's payable: %+v", p)
	}
	if got, _ := r.Payables(ctx, B, port.PayableFilter{}); len(got) != 0 {
		t.Fatalf("spouse sees a private invoice: %+v", got)
	}

	hook := &recordingExtDerived{}
	f.svc.derived = []ExtractionDerived{hook}
	if _, err := f.svc.ShareExtraction(ctx, A, x, scope.Household); err != nil {
		t.Fatal(err)
	}
	if len(hook.calls) != 1 || hook.calls[0] != x.String()+"|household" {
		t.Fatalf("derived hook: %v", hook.calls)
	}
	shared, err := r.Payables(ctx, B, port.PayableFilter{WithHints: true})
	if err != nil || len(shared) != 1 {
		t.Fatalf("spouse after sharing: %+v %v", shared, err)
	}
	s := shared[0]
	if s.EmailID != nil || s.EmailSubject != "" || s.MailDate != nil || s.DueOn != nil || s.PaymentHint != "" || len(s.Documents) != 0 {
		t.Fatalf("the spouse learned about the email: %+v", s)
	}
	if got, _ := r.Payables(ctx, B, port.PayableFilter{OwnOnly: true}); len(got) != 0 {
		t.Fatalf("own-only for the spouse: %+v", got)
	}
}

type recordingExtDerived struct{ calls []string }

func (r *recordingExtDerived) SetExtractionVisibility(_ context.Context, _ pgx.Tx, id uuid.UUID, v scope.Visibility) error {
	r.calls = append(r.calls, id.String()+"|"+string(v))
	return nil
}

func TestFindCardLast4AndPaid(t *testing.T) {
	for text, want := range map[string]string{
		"Bezahlt mit Visa •••• 4242":                "4242",
		"Ihre Karte endet auf 1234.":                "1234",
		"Charged to card ending in 9876":            "9876",
		"Mastercard ****5555 belastet":              "5555",
		"Karte: XXXX XXXX XXXX 3141":                "3141",
		"Bestellnummer 302-1234567-1234567":         "",
		"Kundennummer 12345678, Rechnung 2026-1234": "",
	} {
		if got := FindCardLast4(text); got != want {
			t.Errorf("FindCardLast4(%q) = %q, want %q", text, got, want)
		}
	}
	for text, want := range map[string]bool{
		"Der Betrag wurde bereits bezahlt.":           true,
		"Payment received – thank you":                true,
		"Amount paid: 9,99 €":                         true,
		"Die Rechnung ist noch nicht bereits bezahlt": false,
		"Bitte zahlen Sie bis zum 10.12.2026":         false,
		"Ihre Rechnung ist unpaid":                    false,
		"The invoice must be paid by 15.12.2026.":     false,
		"Amount to be paid by bank transfer":          false,
		"The invoice must be paid on 15.12.2026.":     false,
		"Paid by card ending in 4242":                 true,
		"This invoice has been paid on 01.12.2026":    true,
	} {
		if got := FindPaidStated(text); got != want {
			t.Errorf("FindPaidStated(%q) = %v, want %v", text, got, want)
		}
	}
}

type fakeDeliveries struct{ at map[string]time.Time }

func (f fakeDeliveries) DeliveredAt(_ context.Context, _ scope.Scope, refs []string) (map[string]time.Time, error) {
	out := map[string]time.Time{}
	for _, r := range refs {
		if t, ok := f.at[r]; ok {
			out[r] = t
		}
	}
	return out, nil
}

// TestPayablesForTax: orders without a total (on request), the date range on the effective date,
// the delivery day of the owner's order, and the extraction sharer.
func TestPayablesForTax(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	var order, receipt, old uuid.UUID
	err := f.db.InScope(ctx, A, func(tx pgx.Tx) error {
		email, err := seedEmail(ctx, tx, A, scope.Private)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE emails SET internal_at = '2025-12-30T23:30:00Z' WHERE id = $1`, email); err != nil {
			return err
		}
		// No occurred_on: dated by the mail's arrival (in Berlin already 2025-12-31).
		if err := tx.QueryRow(ctx, `INSERT INTO mail_extractions (owner_id, household_id, email_id, kind, merchant, order_ref)
			VALUES ($1, $2, $3, 'order', 'Amazon.de', '302-1234567-1234567') RETURNING id`, A.UserID, A.HouseholdID, email).Scan(&order); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO mail_extractions (owner_id, household_id, email_id, kind, merchant, total, currency, occurred_on)
			VALUES ($1, $2, $3, 'receipt', 'Thalia', -24.99, 'EUR', '2026-01-15') RETURNING id`, A.UserID, A.HouseholdID, email).Scan(&receipt); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `INSERT INTO mail_extractions (owner_id, household_id, email_id, kind, merchant, total, currency, occurred_on)
			VALUES ($1, $2, $3, 'invoice', 'Alt', 10, 'EUR', '2024-06-01') RETURNING id`, A.UserID, A.HouseholdID, email).Scan(&old)
	})
	if err != nil {
		t.Fatal(err)
	}
	berlin, _ := time.LoadLocation("Europe/Berlin")
	delivered := time.Date(2026, 1, 2, 23, 30, 0, 0, time.UTC) // 3 January in Berlin
	r := NewPayableReader(f.db, berlin).WithDeliveries(fakeDeliveries{at: map[string]time.Time{"302-1234567-1234567": delivered}})

	// Default: orders without a total stay out, as before.
	if got, err := r.Payables(ctx, A, port.PayableFilter{OwnOnly: true}); err != nil || len(got) != 2 {
		t.Fatalf("default = %+v %v", got, err)
	}
	from, to := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 1, 31, 0, 0, 0, 0, time.UTC)
	got, err := r.Payables(ctx, A, port.PayableFilter{OwnOnly: true, IncludeNoTotal: true, From: from, To: to})
	if err != nil || len(got) != 2 {
		t.Fatalf("tax window = %+v %v", got, err)
	}
	byID := map[uuid.UUID]port.Payable{}
	for _, p := range got {
		byID[p.ID] = p
	}
	o, ok := byID[order]
	if !ok || !o.NoTotal || !o.Total.IsZero() || o.Date() == nil || o.Date().Format(time.DateOnly) != "2025-12-31" ||
		o.DeliveredOn == nil || o.DeliveredOn.Format(time.DateOnly) != "2026-01-03" {
		t.Fatalf("order = %+v", o)
	}
	if rc := byID[receipt]; rc.NoTotal || rc.Total.String() != "24.99" || rc.DeliveredOn != nil {
		t.Fatalf("receipt = %+v", rc)
	}
	if _, ok := byID[old]; ok {
		t.Fatal("2024 invoice in the window")
	}
	// The end is inclusive.
	if got, _ := r.Payables(ctx, A, port.PayableFilter{OwnOnly: true, From: time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC),
		To: time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC)}); len(got) != 1 || got[0].ID != receipt {
		t.Fatalf("one-day window = %+v", got)
	}

	// The sharer: only the owner shares, and the spouse then sees the receipt without a delivery.
	sharer := extractionSharer{svc: f.svc}
	if err := sharer.ShareExtraction(ctx, B, order, scope.Household); err == nil {
		t.Fatal("the spouse shared A's order")
	}
	if err := sharer.ShareExtraction(ctx, A, order, scope.Household); err != nil {
		t.Fatal(err)
	}
	spouse, err := r.Payables(ctx, B, port.PayableFilter{IncludeNoTotal: true})
	if err != nil || len(spouse) != 1 || spouse[0].ID != order || spouse[0].DeliveredOn != nil || spouse[0].MailDate != nil {
		t.Fatalf("spouse = %+v %v", spouse, err)
	}
}

// TestFindPaymentHintContext: a method after a payment word wins over one named earlier, and a
// footer or advert offering methods is no payment (receipt audit 2026-11).
func TestFindPaymentHintContext(t *testing.T) {
	cases := map[string]string{
		"Wir akzeptieren PayPal und Klarna.\nZahlungsart: Kreditkarte":          port.HintCard,
		"Vielen Dank für Ihre Bestellung.\n\nJetzt bequem mit Klarna bezahlen!": "",
		"Ihre Bestellung 123. Bezahlt mit PayPal.":                              port.HintPayPal,
		"Sie haben eine Zahlung über PayPal gesendet.":                          port.HintPayPal,
		"Zahlungsarten: PayPal, Visa, Mastercard":                               "",
	}
	for text, want := range cases {
		if got := FindPaymentHint(text); got != want {
			t.Errorf("FindPaymentHint(%q) = %q, want %q", text, got, want)
		}
	}
}

// TestPayablesScanCache: a text is scanned once and served from the cache by its hash (the hash the
// query computes is the one the scan stores), a changed text is scanned again, and the hints are
// scanned only when asked for.
func TestPayablesScanCache(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	var email uuid.UUID
	setBody := func(body string) {
		t.Helper()
		if err := f.db.InScope(ctx, A, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `UPDATE emails SET subject = 'Rechnung', body_text = $2, internal_at = '2026-11-10T08:00:00Z'
				WHERE id = $1`, email, body)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.db.InScope(ctx, A, func(tx pgx.Tx) error {
		var err error
		if email, err = seedEmail(ctx, tx, A, scope.Private); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO mail_extractions (owner_id, household_id, email_id, kind, merchant, total, currency)
			VALUES ($1, $2, $3, 'invoice', 'Muster GmbH', 40, 'EUR')`, A.UserID, A.HouseholdID, email)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	setBody("Betrag 40,00 EUR, zahlbar bis 01.12.2026. Zahlungsart: PayPal")
	r := NewPayableReader(f.db, time.UTC)
	read := func(hints bool) port.Payable {
		t.Helper()
		ps, err := r.Payables(ctx, A, port.PayableFilter{OwnOnly: true, WithHints: hints})
		if err != nil || len(ps) != 1 {
			t.Fatalf("payables = %+v %v", ps, err)
		}
		return ps[0]
	}
	day := func(d *time.Time) string {
		if d == nil {
			return ""
		}
		return d.Format(time.DateOnly)
	}
	if p := read(false); day(p.DueOn) != "2026-12-01" || p.PaymentHint != "" {
		t.Fatalf("first read: due %s hint %q", day(p.DueOn), p.PaymentHint)
	}
	if n := len(r.scans.m); n != 1 {
		t.Fatalf("cache entries = %d, want 1", n)
	}
	// A hit returns what the cache holds: the query's hash finds the scan's entry.
	for k, v := range r.scans.m {
		sentinel := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
		v.due = &sentinel
		r.scans.m[k] = v
	}
	if p := read(false); day(p.DueOn) != "2026-12-24" {
		t.Fatalf("cached read: due %s, want the cached 2026-12-24", day(p.DueOn))
	}
	// Hints were not scanned yet: asking for them reads the text again (and keeps the due date).
	if p := read(true); p.PaymentHint != port.HintPayPal || day(p.DueOn) != "2026-12-01" {
		t.Fatalf("with hints: due %s hint %q", day(p.DueOn), p.PaymentHint)
	}
	// A changed text is a new entry.
	setBody("Betrag 40,00 EUR, zahlbar bis 05.12.2026. Per Lastschrift.")
	if p := read(true); day(p.DueOn) != "2026-12-05" || p.PaymentHint != port.HintDebit {
		t.Fatalf("changed text: due %s hint %q", day(p.DueOn), p.PaymentHint)
	}
}
