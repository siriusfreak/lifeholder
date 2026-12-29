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

func TestReadReturnSignal(t *testing.T) {
	tests := []struct {
		name, subject, body, from string
		kind, ref, item, amount   string // kind "" = not a signal
	}{
		{"amazon refund", "Your refund for Aigostar Socket Adapter....", "Order # 302-1234567-7654321\nRefund total: €12.99",
			"rueckgabe@amazon.de", port.RefundIssued, "302-1234567-7654321", "Aigostar Socket Adapter", "12.99"},
		{"amazon return", "Your return of Plant Lamp....", "Bestellnr. 028-1111111-2222222 Erstattungsbetrag: 24,90 €",
			"rueckgabe@amazon.de", port.ReturnStarted, "028-1111111-2222222", "Plant Lamp", "24.90"},
		{"amazon drop-off", "Your return drop-off is confirmed", "Order 302-2222222-3333333", "rueckgabe@amazon.de",
			port.ReturnStarted, "302-2222222-3333333", "", ""},
		{"paypal refund", "Refund confirmation for Decathlon", "Sie haben eine Rückzahlung über 39,99 € EUR erhalten.",
			"service@paypal.de", port.RefundIssued, "", "", "39.99"},
		{"german label", "Ihr Retourenlabel für Ihre Rücksendung", "Bestellnummer: AB12345", "service@shop.de",
			port.ReturnStarted, "AB12345", "", ""},
		{"german received", "Ihre Rücksendung ist bei uns eingegangen", "Auftragsnummer 99887766", "service@zalando.de",
			port.ReturnReceived, "99887766", "", ""},
		{"german refund", "Rückerstattung zu Ihrer Bestellung", "Wir haben Ihnen 59,00 € erstattet.", "shop@otto.de",
			port.RefundIssued, "", "", "59.00"},
		{"returns mailbox, odd subject", "Information about order 302-5555555-6666666", "", "rueckgabe@amazon.de",
			port.ReturnStarted, "302-5555555-6666666", "", ""},
		{"tax refund", "Your tax refund for 2025", "", "news@taxfix.com", "", "", "", ""},
		{"insurer", "Erstattung Ihrer Krankenkasse", "", "service@tk.de", "", "", "", ""},
		// Thousands separators are part of the amount; a shipping cost is not the refund.
		{"german thousands", "Rückerstattung zu Ihrer Bestellung", "Erstattungsbetrag: EUR 1.234,56", "shop@otto.de",
			port.RefundIssued, "", "", "1234.56"},
		{"english thousands", "Your refund for TV Stand....", "Refund total: €1,299.00", "rueckgabe@amazon.de",
			port.RefundIssued, "", "TV Stand", "1299.00"},
		{"shipping is not the refund", "Rückerstattung zu Ihrer Bestellung", "Summe: 5,00 € Versand\nErstattet: 49,90 €",
			"shop@otto.de", port.RefundIssued, "", "", "49.90"},
		{"order confirmation", "Ihre Bestellung bei MediaMarkt", "Rücksendung innerhalb 30 Tagen möglich", "info@mediamarkt.de",
			"", "", "", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sig, ok := ReadReturnSignal(tc.subject, tc.body, tc.from)
			if ok != (tc.kind != "") {
				t.Fatalf("ok = %v, want kind %q (%+v)", ok, tc.kind, sig)
			}
			if !ok {
				return
			}
			amount := ""
			if sig.Amount != nil {
				amount = sig.Amount.StringFixed(2)
			}
			if sig.Kind != tc.kind || sig.OrderRef != tc.ref || sig.Item != tc.item || amount != tc.amount {
				t.Fatalf("got %+v (amount %s)", sig, amount)
			}
		})
	}
	if sig, _ := ReadReturnSignal("Refund confirmation for Decathlon", "", "service@paypal.de"); sig.Merchant != "Decathlon" {
		t.Fatalf("subject shop: %+v", sig)
	}
}

func TestFindGuaranteeMonths(t *testing.T) {
	tests := []struct {
		text string
		want int
	}{
		{"Dieses Gerät hat 3 Jahre Herstellergarantie.", 36},
		{"Includes a 2-year warranty from the manufacturer.", 24},
		{"Garantie: 5 Jahre", 60},
		{"Sichern Sie sich jetzt 3 Jahre Garantie mit unserem Schutzplan!", 0},
		{"30 Tage Geld-zurück-Garantie", 0},
		{"Nothing here", 0},
		{"Der Akkuschrauber kommt mit 5 Jahren Garantie.", 60},
		{"Inklusive 3 Jahren Herstellergarantie", 36},
		{"Garantie: 24 Monaten", 24},
		{"1 Jahr Garantie", 12},
	}
	for _, tc := range tests {
		if got := FindGuaranteeMonths(tc.text); got != tc.want {
			t.Errorf("%q = %d, want %d", tc.text, got, tc.want)
		}
	}
}

func TestPurchaseMailPrivacy(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	var orderMail, refundMail, carrierMail, xid uuid.UUID
	err := f.db.InScope(ctx, A, func(tx pgx.Tx) error {
		var err error
		if orderMail, err = seedEmail(ctx, tx, A, scope.Private); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE emails SET subject = 'Ihre Bestellung', from_name = 'Amazon.de',
			from_addr = 'bestellbestaetigung@amazon.de', body_text = 'Kopfhörer. 2 Jahre Herstellergarantie.',
			internal_at = '2026-10-01T08:00:00Z', kind = 'order' WHERE id = $1`, orderMail); err != nil {
			return err
		}
		// A shared order: the spouse still never gets it through this port (owner's mailbox only).
		if err := tx.QueryRow(ctx, `INSERT INTO mail_extractions (owner_id, household_id, visibility, email_id, kind, merchant,
			total, currency, order_ref, items) VALUES ($1, $2, 'household', $3, 'order', 'Amazon', 79.99, 'EUR', '302-1234567-7654321',
			'[{"desc": "Kopfhörer", "qty": 1, "amount": "79.99"}]') RETURNING id`, A.UserID, A.HouseholdID, orderMail).Scan(&xid); err != nil {
			return err
		}
		if refundMail, err = seedEmail(ctx, tx, A, scope.Private); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE emails SET subject = 'Your refund for Kopfhörer....', from_name = 'Amazon.de',
			from_addr = 'rueckgabe@amazon.de', body_text = 'Order 302-1234567-7654321. Refund total: €79.99',
			internal_at = '2026-10-20T08:00:00Z', kind = 'other' WHERE id = $1`, refundMail)
		if err != nil {
			return err
		}
		// A carrier's mail about a return: the shop is the one its subject names, never the carrier.
		if carrierMail, err = seedEmail(ctx, tx, A, scope.Private); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE emails SET subject = 'Ihre Rücksendung an Otto', from_name = 'DHL Paket',
			from_addr = 'noreply@dhl.de', body_text = 'Sendungsnummer 00340434', internal_at = '2026-10-21T08:00:00Z',
			kind = 'other' WHERE id = $1`, carrierMail)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	r := NewPurchaseReader(f.db, time.UTC)
	orders, err := r.Orders(ctx, A, time.Time{})
	if err != nil || len(orders) != 1 {
		t.Fatalf("orders: %+v %v", orders, err)
	}
	o := orders[0]
	if o.ExtractionID != xid || o.EmailID != orderMail || o.OrderRef != "302-1234567-7654321" || o.GuaranteeMonths != 24 ||
		o.Total == nil || o.Total.StringFixed(2) != "79.99" || len(o.Items) != 1 || o.OrderedOn.Format(time.DateOnly) != "2026-10-01" {
		t.Fatalf("order: %+v", o)
	}
	sigs, err := r.ReturnSignals(ctx, A, port.ReturnFilter{})
	if err != nil || len(sigs) != 2 {
		t.Fatalf("signals: %+v %v", sigs, err)
	}
	if s := sigs[1]; s.EmailID != carrierMail || s.Kind != port.ReturnStarted || s.Merchant != "Otto" {
		t.Fatalf("carrier signal: %+v", s)
	}
	if s := sigs[0]; s.EmailID != refundMail || s.Kind != port.RefundIssued || s.OrderRef != "302-1234567-7654321" ||
		s.Amount == nil || s.Amount.StringFixed(2) != "79.99" || s.Merchant != "Amazon.de" {
		t.Fatalf("signal: %+v", s)
	}
	if got, err := r.Orders(ctx, B, time.Time{}); err != nil || len(got) != 0 {
		t.Fatalf("spouse sees orders: %+v %v", got, err)
	}
	if got, err := r.ReturnSignals(ctx, B, port.ReturnFilter{}); err != nil || len(got) != 0 {
		t.Fatalf("spouse sees signals: %+v %v", got, err)
	}
}
