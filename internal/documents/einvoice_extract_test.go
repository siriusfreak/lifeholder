package documents

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/documents/einvoice"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/jobstest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func einvoiceFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("einvoice", "testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// facturXPDF is a one-page PDF with xml embedded as factur-x.xml (EmbeddedFiles + /AF).
func facturXPDF(xml []byte, salt string) []byte {
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R /Names << /EmbeddedFiles << /Names [(factur-x.xml) 5 0 R] >> >> /AF [5 0 R] >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Contents 4 0 R /Resources << >> >>",
		"<< /Length 5 >>\nstream\nBT ET\nendstream",
		"<< /Type /Filespec /F (factur-x.xml) /UF (factur-x.xml) /AFRelationship /Alternative /EF << /F 6 0 R /UF 6 0 R >> >>",
		fmt.Sprintf("<< /Type /EmbeddedFile /Subtype /text#2Fxml /Length %d >>\nstream\n%s\nendstream", len(xml), xml),
	}
	var b bytes.Buffer
	b.WriteString("%PDF-1.7\n% " + salt + "\n")
	offsets := make([]int, len(objs))
	for i, o := range objs {
		offsets[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, off := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	return b.Bytes()
}

func mapFixture(t *testing.T, name, locale string) map[string]any {
	t.Helper()
	inv, err := einvoice.ParseXML(einvoiceFixture(t, name))
	if err != nil {
		t.Fatal(err)
	}
	js, err := einvoiceExtraction(inv, locale)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(js, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// get walks a decoded JSON object by keys and array indexes ("line_items.0.amount").
func get(m any, path string) any {
	for _, k := range strings.Split(path, ".") {
		switch v := m.(type) {
		case map[string]any:
			m = v[k]
		case []any:
			var i int
			if _, err := fmt.Sscan(k, &i); err != nil || i >= len(v) {
				return nil
			}
			m = v[i]
		default:
			return nil
		}
	}
	return m
}

func TestEInvoiceExtractionMapping(t *testing.T) {
	tests := []struct {
		file, locale string
		want         map[string]any // path → value (nil = JSON null)
		contains     map[string]string
	}{
		{"zugferd_basic.xml", "en", map[string]any{
			"doc_type": "invoice", "language": "de", "title": "Sanitär Beispiel GmbH – Rechnung SAN-2026-0815",
			"issuer.name": "Sanitär Beispiel GmbH", "issuer.vat_id": "DE123456789", "date": "2026-11-14",
			"amounts.total": "322.49", "amounts.currency": "EUR", "amounts.vat.0.rate": 19.0, "amounts.vat.0.amount": "51.49",
			"line_items.0.desc": "Arbeitszeit Geselle", "line_items.0.qty": 3.5, "line_items.0.amount": "203.00",
			"line_items.0.unit": "HUR", "line_items.0.unit_price": "58", "line_items.0.labour": true,
			"line_items.1.labour": true, "line_items.2.amount": "24.90", "line_items.2.labour": false,
			"line_items.3.labour":    false,
			"tax_relevance.category": "Handwerkerleistung_35a", "tax_relevance.year": 2026.0,
			"deadline": "2026-12-05", "source": "einvoice", "confidence": 1.0,
			"einvoice.format": "cii", "einvoice.profile": "BASIC", "einvoice.container": "xml",
			"einvoice.invoice_number": "SAN-2026-0815", "einvoice.due_date": "2026-12-05",
			"einvoice.service_period.start": "2026-11-10", "einvoice.service_period.end": "2026-11-11",
			"einvoice.payment.iban": "DE02120300000000202051", "einvoice.payment.reference": "SAN-2026-0815",
			"einvoice.payment.payable": "322.49", "einvoice.payment.direct_debit": false,
			"einvoice.totals.line_total": "271.00", "einvoice.totals.tax_total": "51.49", "einvoice.totals.grand_total": "322.49",
			"einvoice.labour.lines": 2.0, "einvoice.labour.net": "238.00", "einvoice.labour.gross": "283.22",
		}, map[string]string{
			"action_required": "Pay invoice SAN-2026-0815 (Sanitär Beispiel GmbH): 322.49 EUR to IBAN DE02120300000000202051",
			"summary":         "322.49 EUR due by 05.12.2026",
			"full_text":       "Pos. 1: Arbeitszeit Geselle (3.5 HUR × 58) = 203.00 EUR USt 19 % [Arbeitskosten]",
		}},
		{"zugferd_en16931.xml", "ru", map[string]any{
			"amounts.total": "131.74", "amounts.vat.0.amount": "21.03", "line_items.0.amount": "102.81",
			"line_items.0.labour": false, "deadline": nil, "action_required": nil, "einvoice.labour": nil,
			"tax_relevance.category": "none", "einvoice.payment.direct_debit": true,
			"einvoice.payment.mandate_ref": "MANDAT-700123", "einvoice.payment.payable": "11.74",
			"einvoice.totals.prepaid": "120.00", "einvoice.totals.allowance_total": "5.00", "einvoice.totals.tax_basis": "110.71",
		}, map[string]string{
			"summary":   "SEPA-Lastschrift",
			"full_text": "Bereits gezahlt: 120.00 EUR",
		}},
		{"xrechnung_ubl.xml", "ru", map[string]any{
			"amounts.total": "250.54", "amounts.vat.0.amount": "36.67", "amounts.vat.1.rate": 7.0, "amounts.vat.1.amount": "1.37",
			"line_items.0.desc": "Gartenpflege – Hecke schneiden, Laub entfernen", "line_items.0.labour": true,
			"line_items.1.labour": false, "deadline": "2026-12-10", "einvoice.profile": "XRechnung 3.0",
			"einvoice.labour.gross": "199.92", "einvoice.payment.bic": "COBADEFFXXX",
		}, map[string]string{
			"action_required": "Оплатить счёт RE-2026-1142",
			"summary":         "Электронный счёт (XRechnung 3.0 (UBL))",
		}},
		{"xrechnung_cii.xml", "en", map[string]any{
			"amounts.total": "34.99", "deadline": "2026-12-15", "einvoice.service_period.end": "2026-11-30",
			"tax_relevance.category": "none", "einvoice.buyer_reference": "Kundenkonto 88-123456",
		}, nil},
		{"ubl_creditnote.xml", "en", map[string]any{
			"amounts.total": "-11.90", "amounts.vat.0.amount": "-1.90", "line_items.0.amount": "-10.00",
			"deadline": nil, "action_required": nil, "einvoice.credit_note": true, "einvoice.payment.payable": "-11.90",
			"title": "Versand Beispiel GmbH – Gutschrift GS-77",
		}, nil},
	}
	for _, tc := range tests {
		t.Run(tc.file, func(t *testing.T) {
			m := mapFixture(t, tc.file, tc.locale)
			for path, want := range tc.want {
				if got := get(m, path); fmt.Sprint(got) != fmt.Sprint(want) {
					t.Errorf("%s = %v (%T), want %v", path, got, got, want)
				}
			}
			for path, sub := range tc.contains {
				if got, _ := get(m, path).(string); !strings.Contains(got, sub) {
					t.Errorf("%s = %q, want it to contain %q", path, got, sub)
				}
			}
			// The v1 contract: every schema field is present.
			for _, k := range []string{"doc_type", "language", "title", "issuer", "date", "amounts", "line_items",
				"tax_relevance", "deadline", "action_required", "full_text", "summary"} {
				if _, ok := m[k]; !ok {
					t.Errorf("missing %s", k)
				}
			}
		})
	}
}

// logRecorder keeps log records for assertions.
type logRecorder struct {
	mu   sync.Mutex
	recs []string
}

func (l *logRecorder) Enabled(context.Context, slog.Level) bool { return true }
func (l *logRecorder) Handle(_ context.Context, r slog.Record) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	s := r.Message
	r.Attrs(func(a slog.Attr) bool { s += " " + a.Key + "=" + a.Value.String(); return true })
	l.recs = append(l.recs, s)
	return nil
}
func (l *logRecorder) WithAttrs([]slog.Attr) slog.Handler { return l }
func (l *logRecorder) WithGroup(string) slog.Handler      { return l }
func (l *logRecorder) all() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.recs, "\n")
}

type recordingRelated struct {
	mu   sync.Mutex
	docs []RelatedDoc
}

func (r *recordingRelated) RelatedTo(_ context.Context, _ pgx.Tx, d RelatedDoc) ([]RelatedKey, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.docs = append(r.docs, d)
	return nil, nil
}

func TestExtractWorkerReadsEInvoices(t *testing.T) {
	basic := einvoiceFixture(t, "zugferd_basic.xml")
	tests := []struct {
		name, filename string
		data           []byte
		wantLLM        bool
		model, total   string
		logged         string
	}{
		{"ZUGFeRD PDF", "rechnung.pdf", facturXPDF(basic, "a"), false, "ZUGFeRD/Factur-X BASIC", "322.49", "document extracted from e-invoice"},
		{"XRechnung UBL file", "rechnung.xml", einvoiceFixture(t, "xrechnung_ubl.xml"), false, "XRechnung 3.0 (UBL)", "250.54", "format=ubl"},
		{"XRechnung CII file", "rechnung.xml", einvoiceFixture(t, "xrechnung_cii.xml"), false, "XRechnung 3.0 (CII)", "34.99", "format=cii"},
		{"malformed embedded XML falls back", "rechnung.pdf", facturXPDF(basic[:len(basic)/2], "b"), true, "", "", "reason=xml_malformed"},
		{"inconsistent totals fall back", "rechnung.pdf",
			facturXPDF(bytes.Replace(basic, []byte(">322.49<"), []byte(">323.49<"), 1), "c"), true, "", "", "reason=totals_mismatch:BR-CO-15"},
		{"scan without XML as before", "scan.pdf", uniquePDF(), true, "", "", ""},
		{"other XML as before", "kontoauszug.xml", einvoiceFixture(t, "camt053.xml"), true, "", "", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			ctx := context.Background()
			doc, _, err := f.svc.Upload(ctx, f.hh.A, UploadInput{Filename: tc.filename, Data: tc.data, Visibility: scope.Household})
			if err != nil {
				t.Fatal(err)
			}
			ex, logs := okExtractor(), &logRecorder{}
			if _, err := jobstest.Run(t, f.db, NewExtractWorker(f.db, f.blobs, ex, f.outbox, false, slog.New(logs)),
				ExtractArgs{ScopedArgs: jobs.Scoped(f.hh.A), DocumentID: doc.ID}, nil); err != nil {
				t.Fatal(err)
			}
			if got := len(ex.reqs) > 0; got != tc.wantLLM {
				t.Fatalf("LLM called = %v, want %v", got, tc.wantLLM)
			}
			if tc.logged != "" && !strings.Contains(logs.all(), tc.logged) {
				t.Errorf("logs = %q, want %q", logs.all(), tc.logged)
			}
			if tc.logged == "" && strings.Contains(logs.all(), "e-invoice") {
				t.Errorf("logged for a document without e-invoice: %q", logs.all())
			}
			if strings.Contains(logs.all(), "Mustermann") || strings.Contains(logs.all(), "Sanitär") {
				t.Errorf("logs leak content: %q", logs.all())
			}
			got, err := f.svc.Get(ctx, f.hh.B, doc.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.Status != StatusExtracted {
				t.Fatalf("status = %s", got.Status)
			}
			if ev := f.eventsFor(t, f.hh.B, doc.ID); ev[len(ev)-1].kind != KindExtracted {
				t.Errorf("events = %+v", ev)
			}
			if tc.wantLLM {
				if *got.ExtractionProvider == EInvoiceProvider {
					t.Errorf("provider = einvoice after fallback")
				}
				return
			}
			if *got.ExtractionProvider != EInvoiceProvider || *got.ExtractionModel != tc.model ||
				got.Total == nil || got.Total.StringFixed(2) != tc.total || *got.DocType != "invoice" || got.Currency == nil || *got.Currency != "EUR" {
				t.Errorf("document = provider %v model %v total %v type %v", *got.ExtractionProvider, *got.ExtractionModel, got.Total, *got.DocType)
			}
		})
	}
}

// TestEInvoiceFeedsDeadlinesTaxAndMatching: the due date reaches the deadline → to-do sync, labour
// makes it a §35a document, and the related sources get the payment signals.
func TestEInvoiceFeedsDeadlinesTaxAndMatching(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	doc, _, err := f.svc.Upload(ctx, f.hh.A, UploadInput{Filename: "rechnung.pdf",
		Data: facturXPDF(einvoiceFixture(t, "zugferd_basic.xml"), "d"), Visibility: scope.Private})
	if err != nil {
		t.Fatal(err)
	}
	ex := okExtractor()
	if _, err := jobstest.Run(t, f.db, NewExtractWorker(f.db, f.blobs, ex, f.outbox, false, discard),
		ExtractArgs{ScopedArgs: jobs.Scoped(f.hh.A), DocumentID: doc.ID}, nil); err != nil {
		t.Fatal(err)
	}
	dl, err := f.svc.DeadlineDocuments(ctx, f.hh.A, true)
	if err != nil || len(dl) != 1 || dl[0].Deadline == nil || dl[0].Deadline.Format("2006-01-02") != "2026-12-05" ||
		!strings.Contains(dl[0].ActionRequired, "SAN-2026-0815") {
		t.Fatalf("deadlines = %+v, %v", dl, err)
	}
	if dl, _ := f.svc.DeadlineDocuments(ctx, f.hh.B, false); len(dl) != 0 {
		t.Errorf("spouse sees the private invoice's deadline: %+v", dl)
	}
	td, err := f.svc.TaxDocuments(ctx, f.hh.A, 2026)
	if err != nil || len(td) != 1 || td[0].TaxCategory != "Handwerkerleistung_35a" || td[0].Total.StringFixed(2) != "322.49" {
		t.Fatalf("tax documents = %+v, %v", td, err)
	}

	rec := &recordingRelated{}
	f.svc.related = []RelatedSource{rec}
	if _, err := f.svc.Related(ctx, f.hh.A, doc.ID); err != nil {
		t.Fatal(err)
	}
	if len(rec.docs) != 1 || rec.docs[0].Invoice == nil {
		t.Fatalf("related docs = %+v", rec.docs)
	}
	s := rec.docs[0].Invoice
	if s.Number != "SAN-2026-0815" || s.IBAN != "DE02120300000000202051" || s.Payable.StringFixed(2) != "322.49" ||
		s.Currency != "EUR" || s.DueDate == nil || s.IssueDate.Format("2006-01-02") != "2026-11-14" || s.DirectDebit {
		t.Errorf("signals = %+v", s)
	}

	// An LLM extraction never yields signals, whatever its JSON says.
	other := f.upload(t, f.hh.A, uniquePDF(), scope.Private)
	if _, err := jobstest.Run(t, f.db, NewExtractWorker(f.db, f.blobs, ex, f.outbox, false, discard),
		ExtractArgs{ScopedArgs: jobs.Scoped(f.hh.A), DocumentID: other.ID}, nil); err != nil {
		t.Fatal(err)
	}
	rec.docs = nil
	if _, err := f.svc.Related(ctx, f.hh.A, other.ID); err != nil {
		t.Fatal(err)
	}
	if len(rec.docs) != 1 || rec.docs[0].Invoice != nil {
		t.Errorf("LLM document got signals: %+v", rec.docs)
	}
}
