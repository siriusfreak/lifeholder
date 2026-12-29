package server

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"testing"

	"google.golang.org/adk/model"
	"google.golang.org/genai"

	"github.com/siriusfreak/lifeholder/sdk/llm"
)

type fakeSource struct{}

func (fakeSource) Model(id string, _ llm.Policy) model.LLM { return fakeModelBuilder()(id) }

// The dev fake model answers the tax purchase classification in its shape, so `make run-dev` with
// LLM_FAKE classifies purchase lines instead of parking them as failed.
func TestFakeModelClassifiesPurchases(t *testing.T) {
	ex := llm.NewExtractor(fakeSource{}, "fake", slog.New(slog.NewTextHandler(io.Discard, nil)))
	schema := json.RawMessage(`{"type":"object","required":["lines"],"properties":{"lines":{"type":"array","items":
		{"type":"object","required":["ref","category"],"properties":{"ref":{"type":"string","enum":["L1","L2"]},
		"category":{"type":"string"}}}}}}`)
	res, err := ex.Extract(context.Background(), llm.ExtractRequest{Task: "tax_purchase_class.v1",
		Instructions: "You classify purchase lines of a test household.",
		Text:         "L1 | order | Amazon.de | Dell U2723QE Monitor | qty 1 | 349.00 EUR | 2025-03-02 | fin:-\nL2 | order | Amazon.de | Bio Kaffee | qty 1 | 19.00 EUR | 2025-03-02 | fin:-\n",
		Schema:       schema})
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Lines []struct{ Ref, Category string } `json:"lines"`
	}
	if err := json.Unmarshal(res.JSON, &got); err != nil || len(got.Lines) != 2 ||
		got.Lines[0].Category != "wk.arbeitsmittel" || got.Lines[1].Category != "none" {
		t.Errorf("fake classification %s (%v)", res.JSON, err)
	}
}

// The fake classifier's keyword table: computers at 50 %, furniture, courses, craftsman labour and its
// material (the seed-tax-demo data relies on it).
func TestFakePurchaseClassesTable(t *testing.T) {
	text := "L1 | order | Amazon | Apple MacBook Air 13 M4 | qty 1 | 1299.00 EUR | 2025-03-10 | fin:-\n" +
		"L2 | receipt | IKEA | MARKUS Bürostuhl ergonomisch | qty 1 | 1190.00 EUR | 2025-09-15 | fin:-\n" +
		"L3 | receipt | Udemy | Udemy Kurs: Go Concurrency | qty 1 | 14.99 USD | 2025-07-07 | fin:-\n" +
		"L4 | invoice | Malermeister | Arbeitskosten Malerarbeiten | qty 1 | 600.00 EUR | 2025-10-10 | fin:-\n" +
		"L5 | invoice | Malermeister | Material (Farbe) | qty 1 | 400.00 EUR | 2025-10-10 | fin:-\n"
	var got struct {
		Lines []struct {
			Ref         string   `json:"ref"`
			Category    string   `json:"category"`
			Subcategory string   `json:"subcategory"`
			WorkShare   *float64 `json:"work_share"`
			LabourShare *float64 `json:"labour_share"`
		} `json:"lines"`
	}
	if err := json.Unmarshal([]byte(fakePurchaseClasses([]*genai.Content{genai.NewContentFromText(text, genai.RoleUser)})), &got); err != nil {
		t.Fatal(err)
	}
	want := []struct{ cat, sub string }{{"wk.arbeitsmittel", "computer"}, {"wk.arbeitsmittel", "furniture"},
		{"wk.fortbildung", "course"}, {"35a.handwerker", "service_labour"}, {"35a.handwerker", "service_labour"}}
	if len(got.Lines) != len(want) {
		t.Fatalf("lines = %+v", got.Lines)
	}
	for i, w := range want {
		if got.Lines[i].Category != w.cat || got.Lines[i].Subcategory != w.sub {
			t.Errorf("L%d = %+v, want %s/%s", i+1, got.Lines[i], w.cat, w.sub)
		}
	}
	if s := got.Lines[0].WorkShare; s == nil || *s != 0.5 {
		t.Errorf("computer share = %v", s)
	}
	if l := got.Lines[3].LabourShare; l == nil || *l != 1 {
		t.Errorf("labour share = %v", l)
	}
	if l := got.Lines[4].LabourShare; l == nil || *l != 0 {
		t.Errorf("material labour share = %v", l)
	}
}

// The fake model reads a Beitragsbescheinigung for the insurance-document pass.
func TestFakeModelReadsInsuranceDocument(t *testing.T) {
	ex := llm.NewExtractor(fakeSource{}, "fake", slog.New(slog.NewTextHandler(io.Discard, nil)))
	schema := json.RawMessage(`{"type":"object","required":["doc_kind","ins_type","year","annual_premium"],"properties":{
		"doc_kind":{"type":"string"},"ins_type":{"type":"string"},"year":{"type":["integer","null"]},
		"annual_premium":{"type":["string","null"]}}}`)
	res, err := ex.Extract(context.Background(), llm.ExtractRequest{Task: "tax_insurance_doc.v1",
		Instructions: "You read one German insurance document of a test household.",
		Text:         "issuer: Muster Versicherung AG\ndate: 2026-01-15\n---\nBeitragsbescheinigung 2025 Privathaftpflicht: 66,00 EUR",
		Schema:       schema})
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		DocKind       string `json:"doc_kind"`
		InsType       string `json:"ins_type"`
		Insurer       string `json:"insurer"`
		Year          int    `json:"year"`
		AnnualPremium string `json:"annual_premium"`
	}
	if err := json.Unmarshal(res.JSON, &got); err != nil || got.DocKind != "beitragsbescheinigung" || got.InsType != "haftpflicht" ||
		got.Insurer != "Muster Versicherung AG" || got.Year != 2025 || got.AnnualPremium != "66.00" {
		t.Errorf("fake insurance document %s (%v)", res.JSON, err)
	}
}
