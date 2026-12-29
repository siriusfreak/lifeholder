package documents

import (
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestCleanName(t *testing.T) {
	tests := map[string]string{
		"Imbiss_Musterstrasse_2025-03-14_09:41:05.218_65f2c1a0b3d4e5f607182930.pdf": "Imbiss Musterstrasse 2025-03-14",
		"REWE-eBon.pdf":                                 "REWE-eBon",
		"Invoice-1000012345.pdf":                        "Invoice-1000012345",
		"scan 3f2c1a9e-8d4b-4c2a-9f1e-1234567890ab.pdf": "scan",
		"Rechnung 20.11.2026.pdf":                       "Rechnung 20.11.2026",
		"65f2c1a0b3d4e5f607182930.pdf":                  "",
		"20261120_0001.pdf":                             "",
	}
	for in, want := range tests {
		if got := CleanName(in); got != want {
			t.Errorf("CleanName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLabel(t *testing.T) {
	s := func(v string) *string { return &v }
	name := "Imbiss_Musterstrasse_2025-03-14_09:41:05.218_65f2c1a0b3d4e5f607182930.pdf"
	base := Document{Filename: name, Title: titleFromFilename(name)}
	tests := []struct {
		name string
		mod  func(d *Document)
		want string
	}{
		{"cleaned file name", func(*Document) {}, "Imbiss Musterstrasse 2025-03-14"},
		{"sender", func(d *Document) { d.Issuer = s("Imbiss am Markt") }, "Imbiss am Markt"},
		{"model title", func(d *Document) { d.ExtractedTitle = s("Kassenbon Imbiss am Markt") }, "Kassenbon Imbiss am Markt"},
		{"own title wins", func(d *Document) { d.Title = "Burger"; d.Issuer = s("Imbiss am Markt") }, "Burger"},
		{"nothing readable", func(d *Document) { d.Filename = "1234.pdf"; d.Title = "1234" }, "1234"},
	}
	for _, tc := range tests {
		d := base
		tc.mod(&d)
		if got := d.Label(); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestQueryGroups(t *testing.T) {
	if g := queryGroups("  "); g != nil {
		t.Errorf("blank = %v", g)
	}
	g := queryGroups("REWE & чек! rewe")
	if len(g) != 2 || g[0] != "rewe" || !strings.HasPrefix(g[1], "чек =receipt ") || !strings.Contains(g[1], "=kassenbon") {
		t.Errorf("groups = %q", g)
	}
	// Punctuation inside a token makes a phrase; around it, it is dropped.
	if g := queryGroups("Datum: 14.03.2025, info@rewe.de 47,85 (Steuer-Nr.)"); !reflect.DeepEqual(g,
		[]string{"datum", "14.03.2025", "info.rewe.de", "47.85", "steuer.nr"}) {
		t.Errorf("punctuated = %q", g)
	}
	if g := queryGroups(strings.Repeat("a b c d e f g h i j ", 3)); len(g) != maxQueryWords {
		t.Errorf("bounded = %d", len(g))
	}
}

func TestParseSnippet(t *testing.T) {
	got := parseSnippet("Bio " + hitStart + "REWE" + hitStop + " Markt …  " + hitStart + "rewe" + hitStop)
	want := []SnippetPart{{"Bio", false}, {"REWE", true}, {"Markt …", false}, {"rewe", true}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("parts = %+v", got)
	}
	if parseSnippet("no hit here") != nil {
		t.Error("snippet without a hit")
	}
}

func TestHTTPListParamsFacetsRelated(t *testing.T) {
	uc := &fakeUseCases{doc: sampleDoc()}
	rec := httptest.NewRecorder()
	newHTTP(uc, me, 1024).ServeHTTP(rec, httptest.NewRequest("GET", "/api/documents?q=rewe+bon&type=receipt&merchant=REWE"+
		"&from=2026-01-01&to=2026-11-30&amount_min=10&amount_max=99.5&tax=relevant&visibility=private&sort=amount_desc", nil))
	if rec.Code != 200 {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	got := uc.filter
	if got.Query != "rewe bon" || got.DocType != "receipt" || got.Merchant != "REWE" || got.TaxCategory != TaxRelevant ||
		got.Visibility != scope.Private || got.Sort != SortAmountDesc || got.From.Format("2006-01-02") != "2026-01-01" ||
		got.To.Format("2006-01-02") != "2026-11-30" || got.AmountMin.String() != "10" || got.AmountMax.String() != "99.5" {
		t.Errorf("filter = %+v", got)
	}
	var body struct {
		Total int              `json:"total"`
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Total != 42 || body.Items[0]["label"] != "Rechnung" ||
		body.Items[0]["date_source"] != "imported" || body.Items[0]["effective_date"] != "2026-11-20" || body.Items[0]["copies"] != 1.0 {
		t.Errorf("body = %s", rec.Body)
	}
	for _, bad := range []string{"?type=poem", "?sort=best", "?amount_min=1e9", "?amount_max=abc", "?visibility=public", "?from=yesterday"} {
		rec := httptest.NewRecorder()
		newHTTP(uc, me, 1024).ServeHTTP(rec, httptest.NewRequest("GET", "/api/documents"+bad, nil))
		if rec.Code != 400 {
			t.Errorf("%s: status = %d", bad, rec.Code)
		}
	}

	rec = httptest.NewRecorder()
	newHTTP(uc, me, 1024).ServeHTTP(rec, httptest.NewRequest("GET", "/api/documents/facets?scope=mine", nil))
	if rec.Code != 200 || uc.facetScope != ListMine || !strings.Contains(rec.Body.String(), `"merchants":[{"count":3,"value":"REWE"}]`) {
		t.Errorf("facets: %d %s", rec.Code, rec.Body)
	}

	uc.related = []Related{{Ref: refs.Ref{Kind: "transaction", ID: uuid.New(), Title: "REWE −54,12", URL: "/money?tx=1", Visibility: scope.Household}}}
	rec = httptest.NewRecorder()
	newHTTP(uc, me, 1024).ServeHTTP(rec, httptest.NewRequest("GET", "/api/documents/"+uuid.NewString()+"/related", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"role":"related"`) || !strings.Contains(rec.Body.String(), `"kind":"transaction"`) {
		t.Errorf("related: %d %s", rec.Code, rec.Body)
	}
	uc.err = ErrNotFound
	rec = httptest.NewRecorder()
	newHTTP(uc, me, 1024).ServeHTTP(rec, httptest.NewRequest("GET", "/api/documents/"+uuid.NewString()+"/related", nil))
	if rec.Code != 404 {
		t.Errorf("hidden related: %d", rec.Code)
	}
}

func TestHTTPGetIncludesDuplicates(t *testing.T) {
	d := sampleDoc()
	c := sampleDoc()
	c.Filename = "r (1).pdf"
	uc := &fakeUseCases{doc: d, copies: []Document{c}}
	rec := httptest.NewRecorder()
	newHTTP(uc, me, 1024).ServeHTTP(rec, httptest.NewRequest("GET", "/api/documents/"+d.ID.String(), nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"duplicates":[{`) || !strings.Contains(rec.Body.String(), `"r (1).pdf"`) {
		t.Errorf("get: %d %s", rec.Code, rec.Body)
	}
}

func TestHTTPDownloadInline(t *testing.T) {
	uc := &fakeUseCases{doc: sampleDoc(), content: "%PDF"}
	rec := httptest.NewRecorder()
	newHTTP(uc, me, 1024).ServeHTTP(rec, httptest.NewRequest("GET", "/api/documents/"+uuid.NewString()+"/content?disposition=inline", nil))
	h := rec.Header()
	if rec.Code != 200 || h.Get("Content-Disposition") != `inline; filename*=utf-8''Bescheid%20%C3%A4.pdf` ||
		h.Get("Content-Type") != "application/pdf" || h.Get("Cache-Control") != "private, no-store" ||
		!strings.HasPrefix(h.Get("Content-Security-Policy"), "sandbox") || h.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("inline: %d %v", rec.Code, h)
	}
}
