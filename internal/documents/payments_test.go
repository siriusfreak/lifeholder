package documents

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestScanPaymentText(t *testing.T) {
	var d PaymentDocument
	scanPaymentText(&d, "Stadtwerke Berlin GmbH\nRechnungsnummer: RE-2026-0042\nKundennummer 1234567\n"+
		"Bitte überweisen Sie den Betrag bis 15.03.2026 auf IBAN DE02 1203 0000 0000 2020 51.")
	// The invoice number names the bill; the customer number every bill of this issuer.
	if !slices.Equal(d.Refs, []string{"RE-2026-0042"}) || !slices.Equal(d.AccountRefs, []string{"1234567"}) {
		t.Errorf("refs: %v, account refs: %v", d.Refs, d.AccountRefs)
	}
	if !slices.Equal(d.IBANs, []string{"DE02120300000000202051"}) {
		t.Errorf("ibans: %v", d.IBANs)
	}
	if d.PaymentHint != "transfer" || d.PaidStated {
		t.Errorf("hint %q paid %v", d.PaymentHint, d.PaidStated)
	}

	var r PaymentDocument
	scanPaymentText(&r, "REWE Markt\nSUMME EUR 23,45\nGegeben Mastercard 23,45\nKarte XXXX XXXX XXXX 4242\nBetrag dankend erhalten")
	if r.CardLast4 != "4242" || r.PaymentHint != "card" || !r.PaidStated {
		t.Errorf("receipt: card %q hint %q paid %v", r.CardLast4, r.PaymentHint, r.PaidStated)
	}

	// A request to pay, or «gegeben» in another sense, says nothing is paid.
	for _, text := range []string{
		"Den Auftrag haben Sie uns am 01.10. gegeben. Bitte überweisen Sie den Betrag.",
		"The invoice must be paid by 15.12.2026.",
		"Amount to be paid by bank transfer within 14 days.",
	} {
		var u PaymentDocument
		scanPaymentText(&u, text)
		if u.PaidStated || u.PaymentHint == "cash" {
			t.Errorf("%q: paid %v hint %q", text, u.PaidStated, u.PaymentHint)
		}
	}
	var p PaymentDocument
	scanPaymentText(&p, "Invoice INV-2026-77\nPaid by card on 02.10.2026")
	if !p.PaidStated {
		t.Errorf("paid by card: not paid")
	}

	var e PaymentDocument
	scanPaymentText(&e, "")
	if e.Refs != nil || e.CardLast4 != "" || e.PaymentHint != "" {
		t.Errorf("empty: %+v", e)
	}
}

func TestPaymentDocuments(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	extract := func(s scope.Scope, d Document, js string) {
		t.Helper()
		if err := f.db.InScope(ctx, s, func(tx pgx.Tx) error {
			return storeExtraction(ctx, tx, d.ID, extractionResult{json: []byte(js), provider: "fake", model: "fake"})
		}); err != nil {
			t.Fatal(err)
		}
	}
	a, b := f.hh.A, f.hh.B
	inv := f.upload(t, a, uniquePDF(), scope.Household)
	extract(a, inv, `{"doc_type":"invoice","date":"2026-03-01","issuer":{"name":"Stadtwerke Berlin","vat_id":null},
		"amounts":{"total":"84.00","currency":"EUR","vat":[]},"line_items":[{"desc":"Strom","qty":1,"amount":"84.00"}],
		"deadline":"2026-03-15","full_text":"Rechnungsnummer RE-2026-0042"}`)
	credit := f.upload(t, a, uniquePDF(), scope.Private)
	extract(a, credit, `{"doc_type":"invoice","date":"2026-03-01","issuer":{"name":"X","vat_id":null},
		"amounts":{"total":"-10.00","currency":"EUR","vat":[]},"line_items":[],"full_text":"Gutschrift"}`)
	contract := f.upload(t, a, uniquePDF(), scope.Private)
	extract(a, contract, `{"doc_type":"contract","date":"2026-03-01","issuer":{"name":"Y","vat_id":null},
		"amounts":{"total":"10.00","currency":"EUR","vat":[]},"line_items":[],"full_text":""}`)
	private := f.upload(t, b, uniquePDF(), scope.Private)
	extract(b, private, `{"doc_type":"receipt","date":"2026-03-02","issuer":{"name":"REWE","vat_id":null},
		"amounts":{"total":"5.00","currency":"EUR","vat":[]},"line_items":[],"full_text":""}`)

	got, err := f.svc.PaymentDocuments(ctx, a, PaymentFilter{OwnOnly: true})
	if err != nil || len(got) != 1 || got[0].ID != inv.ID {
		t.Fatalf("own = %+v %v", got, err)
	}
	d := got[0]
	if d.Kind != "invoice" || d.Issuer != "Stadtwerke Berlin" || d.Total.String() != "84" || d.Deadline == nil ||
		d.Deadline.Format(time.DateOnly) != "2026-03-15" || len(d.Items) != 1 || !slices.Contains(d.Refs, "RE-2026-0042") {
		t.Errorf("invoice = %+v", d)
	}
	// The spouse sees the shared invoice, never A's private ones; A never B's private receipt.
	if seen, err := f.svc.PaymentDocuments(ctx, b, PaymentFilter{}); err != nil || len(seen) != 2 {
		t.Fatalf("spouse = %+v %v", seen, err)
	}
	if seen, err := f.svc.PaymentDocuments(ctx, a, PaymentFilter{IDs: []uuid.UUID{private.ID}}); err != nil || len(seen) != 0 {
		t.Fatalf("A sees B's private receipt: %+v %v", seen, err)
	}
}
