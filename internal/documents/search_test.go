package documents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// extraction is a document_extraction.v1 answer for tests.
type extraction struct {
	docType, lang, title, issuer, date, total, tax, text, summary string
}

func (e extraction) json() []byte {
	null := func(s string) any {
		if s == "" {
			return nil
		}
		return s
	}
	tax := e.tax
	if tax == "" {
		tax = "none"
	}
	b, _ := json.Marshal(map[string]any{
		"doc_type": e.docType, "language": e.lang, "title": e.title,
		"issuer":        map[string]any{"name": null(e.issuer), "vat_id": nil},
		"date":          null(e.date),
		"amounts":       map[string]any{"total": null(e.total), "currency": "EUR", "vat": []any{}},
		"line_items":    []any{map[string]any{"desc": "Bio Vollmilch", "qty": 1, "amount": "1.29"}},
		"tax_relevance": map[string]any{"category": tax, "person": "owner", "year": nil},
		"deadline":      nil, "action_required": nil, "full_text": e.text, "summary": e.summary,
	})
	return b
}

func (f *fixture) uploadAs(t *testing.T, s scope.Scope, name string, v scope.Visibility, src Source, x *extraction) Document {
	t.Helper()
	d, created, err := f.svc.Upload(context.Background(), s, UploadInput{Filename: name, Data: uniquePDF(), Visibility: v, Source: src})
	if err != nil || !created {
		t.Fatalf("upload %s: created=%v err=%v", name, created, err)
	}
	if x != nil {
		err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
			dt := x.docType
			return storeExtraction(context.Background(), tx, d.ID, extractionResult{json: x.json(), docType: &dt, provider: "test", model: "m"})
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return d
}

type searchWorld struct {
	f                                         *fixture
	rewe, reweCopy, vodafone, lease, mentions Document
	bRewe, bLidl, mailDoc                     Document
}

func newSearchWorld(t *testing.T) *searchWorld {
	f := newFixture(t)
	w := &searchWorld{f: f}
	A, B := f.hh.A, f.hh.B
	rewe := extraction{docType: "receipt", lang: "de", title: "REWE Kassenbon", issuer: "REWE Markt GmbH", date: "2026-11-18",
		total: "47.85", text: "REWE Markt GmbH Musterstraße\nBio Vollmilch 1,29\nSUMME EUR 47,85", summary: "Einkauf bei REWE."}
	w.rewe = f.uploadAs(t, A, "REWE-eBon.pdf", scope.Private, SourceGmail, &rewe)
	// The same purchase mailed again arrives as different bytes.
	w.reweCopy = f.uploadAs(t, A, "REWE-eBon (1).pdf", scope.Private, SourceGmail, &rewe)
	w.vodafone = f.uploadAs(t, A, "Invoice-1000012345.pdf", scope.Household, SourceUpload, &extraction{docType: "invoice", lang: "de",
		title: "Vodafone Rechnung", issuer: "Vodafone GmbH", date: "2025-03-01", total: "39.99", tax: "Werbungskosten",
		text: "Ihre Rechnung für Mobilfunk März 2025. Betrag 39,99 EUR", summary: "Mobilfunkrechnung."})
	w.lease = f.uploadAs(t, A, "scan_20261120_0001.pdf", scope.Private, SourceDrive, &extraction{docType: "contract", lang: "de",
		title: "Mietvertrag", text: "Mietvertrag über die Wohnung in der Lindenstraße", summary: "Mietvertrag."})
	// Mentions REWE only deep in the text: ranks below the REWE receipt.
	w.mentions = f.uploadAs(t, A, "kontoauszug.pdf", scope.Private, SourceUpload, &extraction{docType: "bank_letter", lang: "de",
		title: "Kontoauszug November", issuer: "Musterbank", date: "2026-11-05", total: "950.00",
		text: "Lastschrift Miete 950,00 Kartenzahlung rewe 47,85 Kartenzahlung Lidl 12,00", summary: "Kontoauszug."})
	w.bRewe = f.uploadAs(t, B, "rewe-b.pdf", scope.Private, SourceUpload, &extraction{docType: "receipt", lang: "de", title: "REWE",
		issuer: "REWE Markt GmbH", date: "2026-11-10", total: "12.00", text: "REWE geheim", summary: "x"})
	w.bLidl = f.uploadAs(t, B, "lidl.pdf", scope.Household, SourceUpload, &extraction{docType: "receipt", lang: "de", title: "Lidl Bon",
		issuer: "Lidl", date: "2026-10-01", total: "23.50", text: "LIDL sagt danke", summary: "Einkauf."})
	w.mailDoc = f.uploadAs(t, A, "Arztrechnung.pdf", scope.Private, SourceGmail, &extraction{docType: "invoice", lang: "de",
		title: "Arztrechnung", issuer: "Praxis Dr. Muster", date: "2026-09-09", total: "80.00", tax: "Krankheitskosten",
		text: "Privatärztliche Rechnung", summary: "Arzt."})
	return w
}

func ids(p Page) []uuid.UUID {
	out := make([]uuid.UUID, len(p.Items))
	for i, d := range p.Items {
		out[i] = d.ID
	}
	return out
}

func TestListSearchFiltersAndCounts(t *testing.T) {
	w := newSearchWorld(t)
	f, ctx := w.f, context.Background()
	day := func(s string) *time.Time {
		v, _ := time.Parse(time.DateOnly, s)
		return &v
	}
	dec := func(s string) *decimal.Decimal {
		v := decimal.RequireFromString(s)
		return &v
	}
	tests := []struct {
		name  string
		as    scope.Scope
		f     ListFilter
		want  []uuid.UUID // in order
		total int
	}{
		{"default: document date, newest first, copies folded", f.hh.A, ListFilter{},
			[]uuid.UUID{w.lease.ID, w.rewe.ID, w.mentions.ID, w.bLidl.ID, w.mailDoc.ID, w.vodafone.ID}, 6},
		{"search ranks the sender above a mention in the text", f.hh.A, ListFilter{Query: "rewe"},
			[]uuid.UUID{w.rewe.ID, w.mentions.ID}, 2},
		{"prefix", f.hh.A, ListFilter{Query: "vodaf"}, []uuid.UUID{w.vodafone.ID}, 1},
		{"stemmed german", f.hh.A, ListFilter{Query: "Rechnungen", Sort: SortDate}, []uuid.UUID{w.mailDoc.ID, w.vodafone.ID}, 2},
		{"type word in Russian finds receipts", f.hh.A, ListFilter{Query: "чек", Sort: SortDate},
			[]uuid.UUID{w.rewe.ID, w.bLidl.ID}, 2},
		{"words AND", f.hh.A, ListFilter{Query: "чек lidl"}, []uuid.UUID{w.bLidl.ID}, 1},
		{"file name", f.hh.A, ListFilter{Query: "1000012345"}, []uuid.UUID{w.vodafone.ID}, 1},
		{"typo in sender", f.hh.A, ListFilter{Query: "vodafnoe gmbh"}, []uuid.UUID{w.vodafone.ID}, 1},
		{"type", f.hh.A, ListFilter{DocType: "invoice"}, []uuid.UUID{w.mailDoc.ID, w.vodafone.ID}, 2},
		{"unknown type", f.hh.A, ListFilter{DocType: DocTypeUnknown}, nil, 0},
		{"merchant ignores case", f.hh.A, ListFilter{Merchant: "rewe markt gmbh"}, []uuid.UUID{w.rewe.ID}, 1},
		{"period on document date", f.hh.A, ListFilter{From: day("2026-11-01"), To: day("2026-11-19")},
			[]uuid.UUID{w.rewe.ID, w.mentions.ID}, 2},
		{"amount range", f.hh.A, ListFilter{AmountMin: dec("20"), AmountMax: dec("60")},
			[]uuid.UUID{w.rewe.ID, w.bLidl.ID, w.vodafone.ID}, 3},
		{"tax category", f.hh.A, ListFilter{TaxCategory: "Werbungskosten"}, []uuid.UUID{w.vodafone.ID}, 1},
		{"any tax category", f.hh.A, ListFilter{TaxCategory: TaxRelevant}, []uuid.UUID{w.mailDoc.ID, w.vodafone.ID}, 2},
		{"source", f.hh.A, ListFilter{Source: SourceGmail}, []uuid.UUID{w.rewe.ID, w.mailDoc.ID}, 2},
		{"visibility", f.hh.A, ListFilter{Visibility: scope.Household}, []uuid.UUID{w.bLidl.ID, w.vodafone.ID}, 2},
		{"amount sort", f.hh.A, ListFilter{Sort: SortAmountDesc, Scope: ListMine},
			[]uuid.UUID{w.mentions.ID, w.mailDoc.ID, w.rewe.ID, w.vodafone.ID, w.lease.ID}, 5},
		{"recently added", f.hh.A, ListFilter{Sort: SortAdded, Scope: ListMine},
			[]uuid.UUID{w.mailDoc.ID, w.mentions.ID, w.lease.ID, w.vodafone.ID, w.rewe.ID}, 5},

		// The spouse never finds or counts A's private documents, mail-sourced ones included.
		{"spouse search", f.hh.B, ListFilter{Query: "rewe"}, []uuid.UUID{w.bRewe.ID}, 1},
		{"spouse private mail doc", f.hh.B, ListFilter{Query: "arztrechnung"}, nil, 0},
		{"spouse count", f.hh.B, ListFilter{}, []uuid.UUID{w.bRewe.ID, w.bLidl.ID, w.vodafone.ID}, 3},
		{"spouse tax", f.hh.B, ListFilter{TaxCategory: TaxRelevant}, []uuid.UUID{w.vodafone.ID}, 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			page, err := f.svc.List(ctx, tc.as, tc.f)
			if err != nil {
				t.Fatal(err)
			}
			if got := ids(page); !slices.Equal(got, tc.want) && !(len(got) == 0 && len(tc.want) == 0) {
				t.Errorf("ids = %v\nwant %v", names(w, got), names(w, tc.want))
			}
			if page.Total != tc.total {
				t.Errorf("total = %d, want %d", page.Total, tc.total)
			}
		})
	}

	// Copies count over the scope; the card is the first copy imported.
	page, err := f.svc.List(ctx, f.hh.A, ListFilter{Query: "rewe"})
	if err != nil || len(page.Items) == 0 {
		t.Fatal(err)
	}
	top := page.Items[0]
	if top.Copies != 2 || top.Label() != "REWE Markt GmbH" || top.Total == nil || top.Total.StringFixed(2) != "47.85" ||
		top.DocumentDate == nil || top.DocumentDate.Format(time.DateOnly) != "2026-11-18" {
		t.Errorf("card = %+v", top)
	}
	if !slices.ContainsFunc(top.Snippet, func(p SnippetPart) bool { return p.Hit && strings.EqualFold(p.Text, "REWE") }) {
		t.Errorf("snippet = %+v", top.Snippet)
	}
	if page.Items[1].Copies != 1 {
		t.Errorf("mention copies = %d", page.Items[1].Copies)
	}

	// Paging keeps the total and never repeats.
	var seen []uuid.UUID
	cur := ""
	for range 10 {
		p, err := f.svc.List(ctx, f.hh.A, ListFilter{Limit: 4, Cursor: cur})
		if err != nil {
			t.Fatal(err)
		}
		if p.Total != 6 {
			t.Errorf("paged total = %d", p.Total)
		}
		seen = append(seen, ids(p)...)
		if cur = p.NextCursor; cur == "" {
			break
		}
	}
	if len(seen) != 6 || len(slices.Compact(slices.Clone(seen))) != 6 {
		t.Errorf("paged = %v", seen)
	}

	for _, bad := range []ListFilter{{Sort: "best"}, {DocType: "poem"}, {TaxCategory: "Steuer"},
		{From: day("2026-02-01"), To: day("2026-01-01")}, {AmountMin: dec("5"), AmountMax: dec("1")},
		{Query: strings.Repeat("x", MaxQuery+1)}, {Visibility: "public"}} {
		if _, err := f.svc.List(ctx, f.hh.A, bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("%+v: err = %v", bad, err)
		}
	}
	// Nothing in a query is tsquery syntax.
	for _, q := range []string{"a & b", "!rewe", "'", "rewe:*", "(", "||", "😀"} {
		if _, err := f.svc.List(ctx, f.hh.A, ListFilter{Query: q}); err != nil {
			t.Errorf("query %q: %v", q, err)
		}
	}
}

func names(w *searchWorld, ids []uuid.UUID) []string {
	m := map[uuid.UUID]string{w.rewe.ID: "rewe", w.reweCopy.ID: "reweCopy", w.vodafone.ID: "vodafone", w.lease.ID: "lease",
		w.mentions.ID: "mentions", w.bRewe.ID: "bRewe", w.bLidl.ID: "bLidl", w.mailDoc.ID: "mailDoc"}
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = m[id]
	}
	return out
}

func TestDetailCopiesAndFacets(t *testing.T) {
	w := newSearchWorld(t)
	f, ctx := w.f, context.Background()
	d, copies, err := f.svc.Detail(ctx, f.hh.A, w.reweCopy.ID)
	if err != nil || len(copies) != 1 || copies[0].ID != w.rewe.ID || d.Copies != 2 || len(d.Extracted) == 0 {
		t.Fatalf("detail: %v copies=%v d=%+v", err, copies, d.Copies)
	}
	if _, _, err := f.svc.Detail(ctx, f.hh.B, w.rewe.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("spouse detail of a private doc: %v", err)
	}
	// B's own REWE receipt is no copy of A's: grouping is per owner.
	if _, copies, _ := f.svc.Detail(ctx, f.hh.B, w.bRewe.ID); len(copies) != 0 {
		t.Errorf("spouse copies = %v", copies)
	}

	fa, err := f.svc.Facets(ctx, f.hh.A, ListAll)
	if err != nil {
		t.Fatal(err)
	}
	if len(fa.Merchants) == 0 || fa.Merchants[0] != (Facet{Value: "REWE Markt GmbH", Count: 2}) {
		t.Errorf("merchants = %+v", fa.Merchants)
	}
	if !slices.Contains(fa.TaxCategories, Facet{Value: "Werbungskosten", Count: 1}) {
		t.Errorf("tax = %+v", fa.TaxCategories)
	}
	fb, err := f.svc.Facets(ctx, f.hh.B, ListAll)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range fb.Merchants {
		if m.Value == "Praxis Dr. Muster" || m.Value == "Sparkasse Musterstadt" || (m.Value == "REWE Markt GmbH" && m.Count != 1) {
			t.Errorf("spouse sees A's private sender: %+v", fb.Merchants)
		}
	}
	if _, err := f.svc.Facets(ctx, f.hh.A, "everyone"); !errors.Is(err, ErrInvalid) {
		t.Errorf("bad scope: %v", err)
	}
}

// fakeRefs resolves every key of its kinds with a title naming it.
type fakeRefs struct{ kinds []string }

func (r fakeRefs) Kinds() []string { return r.kinds }
func (r fakeRefs) Resolve(_ context.Context, _ pgx.Tx, keys []refs.Key) ([]refs.Ref, error) {
	var out []refs.Ref
	for _, k := range keys {
		if !slices.Contains(r.kinds, k.Kind) {
			return nil, fmt.Errorf("unknown kind %s", k.Kind)
		}
		out = append(out, refs.Ref{Kind: k.Kind, ID: k.ID, Title: k.Kind + " title", URL: "/x/" + k.ID.String(), Visibility: scope.Private})
	}
	return out, nil
}

// sourceEmails plays mail's adapter: the source email of a mail document, for its owner only.
type sourceEmails struct{ email uuid.UUID }

func (s sourceEmails) RelatedTo(_ context.Context, tx pgx.Tx, d RelatedDoc) ([]RelatedKey, error) {
	var me uuid.UUID
	if err := tx.QueryRow(context.Background(), `SELECT lh_user_id()`).Scan(&me); err != nil {
		return nil, err
	}
	if d.Source != SourceGmail || d.OwnerID != me {
		return nil, nil
	}
	return []RelatedKey{{Kind: "email", ID: s.email, Role: "source"}}, nil
}

func TestRelated(t *testing.T) {
	w := newSearchWorld(t)
	f, ctx := w.f, context.Background()
	email := uuid.New()
	f.svc.refs = fakeRefs{kinds: []string{"tax_item", "transaction", "email"}}
	f.svc.related = []RelatedSource{sourceEmails{email: email}}

	taxItem, tx1, chat := uuid.New(), uuid.New(), uuid.New()
	link := func(s scope.Scope, v scope.Visibility, fromKind string, from uuid.UUID, toKind string, to uuid.UUID, role string) {
		t.Helper()
		err := f.db.InScope(ctx, s, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO evidence_links (owner_id, household_id, visibility, from_kind, from_id, to_kind, to_id, role)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`, s.UserID, s.HouseholdID, string(v), fromKind, from, toKind, to, role)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	link(f.hh.A, scope.Household, "tax_item", taxItem, SubjectKind, w.vodafone.ID, "evidence")
	link(f.hh.A, scope.Private, SubjectKind, w.vodafone.ID, "transaction", tx1, "payment")
	link(f.hh.A, scope.Household, "chat_session", chat, SubjectKind, w.vodafone.ID, "citation") // no resolver: skipped

	got, err := f.svc.Related(ctx, f.hh.A, w.vodafone.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Kind != "tax_item" || got[0].Role != "evidence" || got[1].Kind != "transaction" || got[1].Role != "payment" {
		t.Errorf("related = %+v", got)
	}
	// The spouse sees the shared document and the shared tax link, not A's private payment link.
	got, err = f.svc.Related(ctx, f.hh.B, w.vodafone.ID)
	if err != nil || len(got) != 1 || got[0].Kind != "tax_item" {
		t.Errorf("spouse related = %+v %v", got, err)
	}

	// The source email shows for its owner only; the spouse cannot even open the private mail doc.
	got, err = f.svc.Related(ctx, f.hh.A, w.mailDoc.ID)
	if err != nil || len(got) != 1 || got[0].Kind != "email" || got[0].ID != email || got[0].Role != "source" {
		t.Errorf("mail doc related = %+v %v", got, err)
	}
	if _, err := f.svc.Related(ctx, f.hh.B, w.mailDoc.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("spouse related of a private doc: %v", err)
	}
	// Shared by its owner, the mail document still never leads the spouse to the email.
	if _, err := f.svc.SetVisibility(ctx, f.hh.A, w.mailDoc.ID, scope.Household); err != nil {
		t.Fatal(err)
	}
	if got, err := f.svc.Related(ctx, f.hh.B, w.mailDoc.ID); err != nil || len(got) != 0 {
		t.Errorf("spouse related of a shared mail doc = %+v %v", got, err)
	}
}

// The content endpoint over the real service: the spouse gets 404 for a private document and the
// file for a shared one; inline is what the viewer asks for, attachment stays the default.
func TestContentEndpointPermissions(t *testing.T) {
	w := newSearchWorld(t)
	f := w.f
	get := func(s scope.Scope, id uuid.UUID, query string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		newHTTP(f.svc, s, 1<<20).ServeHTTP(rec, httptest.NewRequest("GET", "/api/documents/"+id.String()+"/content"+query, nil))
		return rec
	}
	if rec := get(f.hh.B, w.rewe.ID, "?disposition=inline"); rec.Code != 404 || strings.Contains(rec.Body.String(), "%PDF") {
		t.Errorf("spouse, private: %d", rec.Code)
	}
	if rec := get(f.hh.B, w.mailDoc.ID, ""); rec.Code != 404 {
		t.Errorf("spouse, private mail doc: %d", rec.Code)
	}
	rec := get(f.hh.B, w.vodafone.ID, "?disposition=inline")
	if rec.Code != 200 || !strings.HasPrefix(rec.Body.String(), "%PDF") ||
		rec.Header().Get("Content-Type") != "application/pdf" ||
		rec.Header().Get("Content-Disposition") != `inline; filename=Invoice-1000012345.pdf` {
		t.Errorf("spouse, shared inline: %d %v", rec.Code, rec.Header())
	}
	rec = get(f.hh.A, w.rewe.ID, "")
	if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Disposition"), "attachment;") {
		t.Errorf("owner, download: %d %v", rec.Code, rec.Header())
	}
	if rec := get(f.hh.A, w.rewe.ID, "?disposition=frame"); rec.Code != 400 {
		t.Errorf("bad disposition: %d", rec.Code)
	}
	// Search and related through HTTP keep the same visibility.
	rec = httptest.NewRecorder()
	newHTTP(f.svc, f.hh.B, 1<<20).ServeHTTP(rec, httptest.NewRequest("GET", "/api/documents?q=arztrechnung", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"total":0`) {
		t.Errorf("spouse search: %d %s", rec.Code, rec.Body)
	}
}

// Synonyms added for a type word match whole words only; punctuated tokens (dates, hosts, e-mail
// addresses, amounts) match the text; copies need the same digits, not only sender, day and total.
func TestSearchPrecisionAndCopyKey(t *testing.T) {
	f, ctx := newFixture(t), context.Background()
	A := f.hh.A
	up := func(name string, x extraction) Document {
		if x.lang == "" {
			x.lang = "de"
		}
		return f.uploadAs(t, A, name, scope.Private, SourceUpload, &x)
	}
	taxi := up("taxi.pdf", extraction{docType: "other", title: "Taxi Berlin", text: "Taxi Berlin Fahrt 18,40"})
	telekom := up("telekom.pdf", extraction{docType: "invoice", title: "Telekom Rechnung", issuer: "Telekom",
		text: "Rechnung Steuernummer 12/345 Vertragsnummer 123", summary: "Rechnung."})
	payback := up("payback.pdf", extraction{docType: "other", title: "Payback", text: "Bonus Punkte Payback"})
	bescheid := up("bescheid.pdf", extraction{docType: "tax_notice", title: "Bescheid für 2025", text: "Einkommensteuer 2025"})
	lease := up("lease.pdf", extraction{docType: "contract", title: "Mietvertrag", text: "Mietvertrag Wohnung"})
	bon1 := up("Imbiss_2025-03-14_09:41:05.218_65f2c1a0b3d4e5f607182930.pdf", extraction{docType: "receipt",
		issuer: "Imbiss am Markt", date: "2025-03-14", total: "7.60", text: "Datum 14.03.2025 09:41 Bon 1021 www.burgerhaus.de info@burgerhaus.de Summe 7,60"})
	bon1Copy := up("Imbiss_copy.pdf", extraction{docType: "receipt",
		issuer: "Imbiss am Markt", date: "2025-03-14", total: "7.60", text: "Datum 14.03.2025 09:41 Bon 1021 www.burgerhaus.de info@burgerhaus.de Summe 7,60"})
	bon2 := up("Imbiss_2025-03-14_17:22:48.906_65f2c1a0b3d4e5f607182931.pdf", extraction{docType: "receipt",
		issuer: "Imbiss am Markt", date: "2025-03-14", total: "7.60", text: "Datum 14.03.2025 17:22 Bon 1088 Summe 7,60"})

	tests := []struct {
		q    string
		want []uuid.UUID
	}{
		{"налог", []uuid.UUID{bescheid.ID}},           // not Taxi, not Steuernummer
		{"договор", []uuid.UUID{lease.ID}},            // not Vertragsnummer
		{"чек", []uuid.UUID{bon1.ID, bon2.ID}},        // not Bonus; "Bon" in the text is a whole word
		{"14.03.2025", []uuid.UUID{bon1.ID, bon2.ID}}, // a date inside the text
		{"14.03", []uuid.UUID{bon1.ID, bon2.ID}},      // its beginning
		{"burgerhaus", []uuid.UUID{bon1.ID}},          // a word inside a host
		{"burgerhaus.de", []uuid.UUID{bon1.ID}},
		{"info@burgerhaus.de", []uuid.UUID{bon1.ID}},
		{"7,60", []uuid.UUID{bon1.ID, bon2.ID}},
		{"12/345", []uuid.UUID{telekom.ID}},
		{"taxi", []uuid.UUID{taxi.ID}}, // the typed word stays a prefix
		{"bon", []uuid.UUID{payback.ID, bon1.ID, bon2.ID}},
	}
	for _, tc := range tests {
		page, err := f.svc.List(ctx, A, ListFilter{Query: tc.q, Sort: SortAdded})
		if err != nil {
			t.Fatalf("%s: %v", tc.q, err)
		}
		got := ids(page)
		slices.SortFunc(got, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
		want := slices.Clone(tc.want)
		slices.SortFunc(want, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
		if !slices.Equal(got, want) || page.Total != len(want) {
			t.Errorf("%q: got %v (total %d), want %v", tc.q, got, page.Total, want)
		}
	}

	// The copy of the 09:41 receipt folds into it; the 17:22 purchase of the same total stays apart.
	d, copies, err := f.svc.Detail(ctx, A, bon1.ID)
	if err != nil || len(copies) != 1 || copies[0].ID != bon1Copy.ID || d.Copies != 2 {
		t.Errorf("09:41 copies = %v (%d), err %v", copies, d.Copies, err)
	}
	if d, copies, err := f.svc.Detail(ctx, A, bon2.ID); err != nil || len(copies) != 0 || d.Copies != 1 {
		t.Errorf("17:22 copies = %v (%d), err %v", copies, d.Copies, err)
	}
}
