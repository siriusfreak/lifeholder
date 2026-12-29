package documents

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestTaxDocumentsByYearAndVisibility(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	extract := func(d Document, js string) {
		t.Helper()
		err := f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
			return storeExtraction(ctx, tx, d.ID, extractionResult{json: []byte(js), provider: "fake", model: "fake"})
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	extractB := func(d Document, js string) {
		t.Helper()
		err := f.db.InScope(ctx, f.hh.B, func(tx pgx.Tx) error {
			return storeExtraction(ctx, tx, d.ID, extractionResult{json: []byte(js), provider: "fake", model: "fake"})
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	donation := f.upload(t, f.hh.A, uniquePDF(), scope.Private)
	extract(donation, `{"doc_type":"receipt","date":"2026-01-10","issuer":{"name":"Tafel e.V."},"amounts":{"total":"50.00"},
		"tax_relevance":{"category":"Sonderausgaben","year":2025}}`)
	byDate := f.upload(t, f.hh.A, uniquePDF(), scope.Private)
	extract(byDate, `{"doc_type":"invoice","date":"2025-03-01","amounts":{"total":null},
		"tax_relevance":{"category":"Handwerkerleistung_35a","year":null}}`)
	irrelevant := f.upload(t, f.hh.A, uniquePDF(), scope.Private)
	extract(irrelevant, `{"doc_type":"other","date":"2025-03-01","tax_relevance":{"category":"none","year":2025}}`)
	spousePrivate := f.upload(t, f.hh.B, uniquePDF(), scope.Private)
	extractB(spousePrivate, `{"doc_type":"receipt","date":"2025-05-01","tax_relevance":{"category":"Vorsorge","year":2025}}`)
	spouseShared := f.upload(t, f.hh.B, uniquePDF(), scope.Household)
	extractB(spouseShared, `{"doc_type":"receipt","date":"2025-05-02","tax_relevance":{"category":"Vorsorge","year":2025}}`)

	// Hostile or odd model output must neither fail the query nor match by accident.
	overflow := f.upload(t, f.hh.A, uniquePDF(), scope.Private)
	extract(overflow, `{"doc_type":"receipt","date":"2025-02-01","tax_relevance":{"category":"Sonderausgaben","year":99999999999}}`)
	floatYear := f.upload(t, f.hh.A, uniquePDF(), scope.Private)
	extract(floatYear, `{"doc_type":"receipt","date":"2024-02-01","tax_relevance":{"category":"Sonderausgaben","year":2025.0}}`)

	got, err := f.svc.TaxDocuments(ctx, f.hh.A, 2025)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]TaxDocument{}
	for _, d := range got {
		ids[d.ID.String()] = d
	}
	if len(got) != 5 {
		t.Fatalf("got %d documents, want donation, byDate, overflow (by date), floatYear and the shared one: %+v", len(got), got)
	}
	if _, ok := ids[overflow.ID.String()]; !ok {
		t.Error("out-of-range year does not fall back to the document date")
	}
	if _, ok := ids[floatYear.ID.String()]; !ok {
		t.Error("year 2025.0 not read as 2025")
	}
	d, ok := ids[donation.ID.String()]
	if !ok || d.TaxCategory != "Sonderausgaben" || d.Issuer != "Tafel e.V." || d.Total == nil || d.Total.String() != "50" {
		t.Errorf("donation = %+v", d)
	}
	if _, ok := ids[byDate.ID.String()]; !ok {
		t.Error("document without tax year is not matched by its date")
	}
	if _, ok := ids[spousePrivate.ID.String()]; ok {
		t.Error("spouse's private document leaked")
	}
	if sh, ok := ids[spouseShared.ID.String()]; !ok || sh.Visibility != scope.Household {
		t.Errorf("shared document = %+v", sh)
	}
	if none, _ := f.svc.TaxDocuments(ctx, f.hh.A, 2024); len(none) != 0 {
		t.Errorf("2024 = %+v", none)
	}
}

func TestPurchaseDocumentsAndInsuranceText(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	extract := func(s scope.Scope, d Document, js string) {
		t.Helper()
		var head struct {
			DocType *string `json:"doc_type"`
		}
		if err := json.Unmarshal([]byte(js), &head); err != nil {
			t.Fatal(err)
		}
		err := f.db.InScope(ctx, s, func(tx pgx.Tx) error {
			return storeExtraction(ctx, tx, d.ID, extractionResult{json: []byte(js), docType: head.DocType, provider: "fake", model: "fake"})
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	A, B := f.hh.A, f.hh.B
	invoice := f.upload(t, A, uniquePDF(), scope.Private)
	extract(A, invoice, `{"doc_type":"invoice","date":"2025-11-03","issuer":{"name":"Notebooks GmbH","vat_id":"DE123456789"},
		"amounts":{"total":"1190.00","currency":"EUR","vat":[{"rate":19,"amount":"190.00"}]},
		"line_items":[{"desc":"Laptop","qty":1,"amount":"1190.00","labour":false},{"desc":"Hülle","qty":null,"amount":null}],
		"tax_relevance":{"category":"Werbungskosten","person":"owner","year":2025},"full_text":"RECHNUNG Laptop"}`)
	policy := f.upload(t, A, uniquePDF(), scope.Private)
	extract(A, policy, `{"doc_type":"insurance","date":"2025-02-31","issuer":{"name":"Haftpflicht AG","vat_id":null},
		"amounts":{"total":"84.00","currency":"EUR","vat":[]},"line_items":[],
		"tax_relevance":{"category":"Vorsorge","person":"joint","year":null},"full_text":"Beitragsrechnung 2025 Haftpflicht"}`)
	einv := f.upload(t, A, uniquePDF(), scope.Private)
	extract(A, einv, `{"doc_type":"invoice","date":"2025-06-03","issuer":{"name":"Sanitär Meier GmbH","vat_id":null},
		"amounts":{"total":"357.00","currency":"EUR","vat":[{"rate":19,"amount":"57.00"}]},
		"line_items":[{"desc":"Arbeitslohn","qty":2,"amount":"200.00","vat_rate":19,"labour":true},{"desc":"Material","qty":null,"amount":"100.00","labour":false}],
		"tax_relevance":{"category":"Handwerkerleistung_35a","person":"unknown","year":2025},"source":"einvoice","full_text":"Rechnung"}`)
	letter := f.upload(t, A, uniquePDF(), scope.Private)
	extract(A, letter, `{"doc_type":"bank_letter","date":"2025-05-01","tax_relevance":{"category":"none","person":"unknown","year":null}}`)
	later := f.upload(t, A, uniquePDF(), scope.Private)
	extract(A, later, `{"doc_type":"receipt","date":"2027-01-01","amounts":{"total":"5.00","currency":"EUR","vat":[]}}`)
	spouseShared := f.upload(t, B, uniquePDF(), scope.Household)
	extract(B, spouseShared, `{"doc_type":"receipt","date":"2025-05-02","full_text":"spouse"}`)

	from, to := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 1, 31, 0, 0, 0, 0, time.UTC)
	got, err := f.svc.PurchaseDocuments(ctx, A, from, to, nil)
	if err != nil {
		t.Fatal(err)
	}
	// The invoice, and the policy (an invalid date counts by its upload day, which is in the window
	// only when the test runs in it: check by id instead of count).
	byID := map[uuid.UUID]PurchaseDocument{}
	for _, d := range got {
		byID[d.ID] = d
	}
	if _, ok := byID[letter.ID]; ok {
		t.Error("a bank letter without tax relevance is no purchase")
	}
	if _, ok := byID[later.ID]; ok {
		t.Error("a 2027 receipt in the 2025 window")
	}
	if _, ok := byID[spouseShared.ID]; ok {
		t.Error("the spouse's shared document is not the caller's own")
	}
	// The stored extraction is v1's: its person "owner" reads as v2's self (NormalizeTaxPerson).
	inv, ok := byID[invoice.ID]
	if !ok || inv.IssuerName != "Notebooks GmbH" || inv.IssuerVATID != "DE123456789" || inv.Currency != "EUR" ||
		inv.Total == nil || inv.Total.String() != "1190" || len(inv.VAT) != 1 || inv.VAT[0].Rate.String() != "19" ||
		len(inv.Items) != 2 || inv.Items[1].Amount != nil || inv.Items[0].Qty == nil || inv.TaxCategory != "Werbungskosten" ||
		inv.TaxPerson != "self" || inv.TaxYear == nil || *inv.TaxYear != 2025 || inv.IssuedOn == nil {
		t.Fatalf("invoice = %+v", inv)
	}
	// An e-invoice's labour flag crosses to the tax register; a line without it stays unknown.
	if l := inv.Items[0].Labour; l == nil || *l {
		t.Errorf("labour flag of the e-invoice line = %v", l)
	}
	if inv.Items[1].Labour != nil {
		t.Error("a line without the flag has a labour flag")
	}
	if inv.Items[0].Net {
		t.Error("a line of a non-e-invoice extraction is net")
	}
	// An e-invoice's lines are net and carry their VAT rate.
	ei, ok := byID[einv.ID]
	if !ok || len(ei.Items) != 2 || !ei.Items[0].Net || !ei.Items[1].Net || ei.Items[0].VATRate == nil ||
		ei.Items[0].VATRate.String() != "19" || ei.Items[1].VATRate != nil {
		t.Fatalf("e-invoice = %+v", ei)
	}
	// By id: any type, and the invalid date stays nil.
	byIDs, err := f.svc.PurchaseDocuments(ctx, A, time.Time{}, time.Time{}, []uuid.UUID{policy.ID, letter.ID, spouseShared.ID})
	if err != nil || len(byIDs) != 2 {
		t.Fatalf("by ids = %+v %v", byIDs, err)
	}
	for _, d := range byIDs {
		if d.ID == policy.ID && (d.IssuedOn != nil || d.TaxYear != nil || d.TaxCategory != "Vorsorge" || d.DocType != "insurance") {
			t.Errorf("policy = %+v", d)
		}
	}

	text, err := f.svc.InsuranceText(ctx, A, policy.ID)
	if err != nil || text != "Beitragsrechnung 2025 Haftpflicht" {
		t.Fatalf("text = %q %v", text, err)
	}
	if _, err := f.svc.InsuranceText(ctx, A, spouseShared.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("spouse's shared document text: %v", err)
	}
	if _, err := f.svc.InsuranceText(ctx, B, policy.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("spouse read A's text: %v", err)
	}
}
