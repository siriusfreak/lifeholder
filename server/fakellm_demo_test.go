package server

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"

	"google.golang.org/adk/model"
	"google.golang.org/genai"

	"github.com/siriusfreak/lifeholder/internal/documents"
	"github.com/siriusfreak/lifeholder/internal/finance"
	"github.com/siriusfreak/lifeholder/internal/mail"
	"github.com/siriusfreak/lifeholder/sdk/llm"
)

type demoSource struct{}

func (demoSource) Model(id string, _ llm.Policy) model.LLM { return demoModelBuilder()(id) }

func demoExtractor() *llm.Extractor {
	return llm.NewExtractor(demoSource{}, "fake", slog.New(slog.NewTextHandler(io.Discard, nil)))
}

// The demo's model reads a demo PDF's own text: issuer, date, total and deadline, valid against
// document_extraction.v1; a PDF it cannot read gets the dev fake's answer, still valid.
func TestDemoModelReadsDocuments(t *testing.T) {
	pdf := demoPDF([]string{"Stadtwerke Beispielstadt GmbH", "Musterweg 1, 10115 Berlin", "Jahresabrechnung Strom 2025",
		"Datum: 12.12.2026", "Gesamtbetrag: 1.118,40 €", "Nachzahlung 98,40 EUR, zahlbar bis 09.01.2027.", "Grüße (und Dank)"})
	if !strings.HasPrefix(string(pdf), "%PDF-1.4") || !strings.Contains(string(pdf), "startxref") {
		t.Fatalf("not a PDF: %.40q", pdf)
	}
	ex := demoExtractor()
	for name, data := range map[string][]byte{"demo PDF": pdf, "other PDF": []byte("%PDF-1.7\n%%EOF\n")} {
		res, err := ex.Extract(context.Background(), llm.ExtractRequest{Task: documents.ExtractionTask,
			Instructions: "You extract structured data from one household document (a test).", Schema: documents.ExtractionSchema,
			Attachments: []llm.Attachment{{MIMEType: "application/pdf", Data: data}}})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var got struct {
			DocType string `json:"doc_type"`
			Title   string `json:"title"`
			Issuer  struct {
				Name *string `json:"name"`
			} `json:"issuer"`
			Date    *string `json:"date"`
			Amounts struct {
				Total *string `json:"total"`
			} `json:"amounts"`
			Deadline *string `json:"deadline"`
			FullText string  `json:"full_text"`
		}
		if err := json.Unmarshal(res.JSON, &got); err != nil {
			t.Fatal(err)
		}
		if name == "other PDF" {
			if got.Title != "Fake extraction" {
				t.Errorf("unreadable PDF = %s", res.JSON)
			}
			continue
		}
		if got.DocType != "invoice" || got.Title != "Stadtwerke Beispielstadt GmbH: Jahresabrechnung Strom 2025" ||
			deref(got.Issuer.Name) != "Stadtwerke Beispielstadt GmbH" || deref(got.Date) != "2026-12-12" ||
			deref(got.Amounts.Total) != "1118.40" || deref(got.Deadline) != "2027-01-09" ||
			!strings.Contains(got.FullText, "Grüße (und Dank)") || !strings.Contains(got.FullText, "1.118,40 €") {
			t.Errorf("demo PDF read as %s", res.JSON)
		}
	}
	// A text file the same way.
	res, err := ex.Extract(context.Background(), llm.ExtractRequest{Task: documents.ExtractionTask,
		Instructions: "You extract structured data from one household document.", Schema: documents.ExtractionSchema,
		Text: "Praxis Dr. Muster\nRechnung nach GOÄ\nDatum: 01.02.2026\nRechnungsbetrag: 86,43 EUR"})
	if err != nil || !strings.Contains(string(res.JSON), `"total":"86.43"`) || !strings.Contains(string(res.JSON), `"date":"2026-02-01"`) {
		t.Errorf("text document: %v %s", err, res.JSON)
	}
}

// Bank categorisation by keyword, with keys of the real category list; unknown lines left out.
func TestDemoModelCategorises(t *testing.T) {
	text := "t1 | 3412.57 EUR | Beispiel Software GmbH | | LOHN/GEHALT 03/2026\n" +
		"t2 | -1150.00 EUR | Hausverwaltung Beispiel GmbH | | Miete 03/2026 Musterstrasse 12\n" +
		"t3 | -24.50 EUR | Beispiel Rechtsschutz Versicherungs-AG | | Rechtsschutzversicherung Beitrag\n" +
		"t4 | -12.00 EUR | Erika Mustermann | | Danke!\n"
	var got struct {
		Items []struct {
			ID, Category string
			Confidence   float64
		} `json:"items"`
	}
	answer := demoAnswer(&model.LLMRequest{Contents: []*genai.Content{genai.NewContentFromText(text, genai.RoleUser)},
		Config: &genai.GenerateContentConfig{SystemInstruction: genai.NewContentFromText("You categorise the bank transactions of a "+
			"private household in Germany.", genai.RoleUser)}})
	if err := json.Unmarshal([]byte(answer), &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"t1": "income.salary", "t2": "housing.rent", "t3": "insurance.legal"}
	if len(got.Items) != len(want) {
		t.Fatalf("items = %s", answer)
	}
	for _, it := range got.Items {
		if want[it.ID] != it.Category {
			t.Errorf("%s = %s, want %s", it.ID, it.Category, want[it.ID])
		}
	}
	keys := make([]string, 0, len(finance.Categories))
	for _, c := range finance.Categories {
		keys = append(keys, c.Key)
	}
	for _, w := range demoCategoryWords {
		if !slices.Contains(keys, w.key) {
			t.Errorf("keyword category %q is no finance category", w.key)
		}
	}
}

// Any other structured task gets the smallest valid answer; the assistant gets its fixed text.
func TestDemoModelOtherTasks(t *testing.T) {
	res, err := demoExtractor().Extract(context.Background(), llm.ExtractRequest{Task: "mail_classify",
		Instructions: "You classify one e-mail (a test).", Schema: mail.ClassificationSchema, Text: "Hallo"})
	if err != nil {
		t.Fatalf("mail classification: %v", err)
	}
	t.Logf("mail: %s", res.JSON)
	answer := demoAnswer(&model.LLMRequest{Contents: []*genai.Content{genai.NewContentFromText("What did I spend on food?", genai.RoleUser)},
		Config: &genai.GenerateContentConfig{SystemInstruction: genai.NewContentFromText("You are the household's assistant.", genai.RoleUser)}})
	if answer != demoAssistantAnswer {
		t.Errorf("assistant = %q", answer)
	}
	if got := minimalInstance(map[string]any{"type": "array", "minItems": float64(2), "items": map[string]any{"$ref": "#/$defs/x"},
		"$defs": map[string]any{"x": map[string]any{"type": "integer", "minimum": float64(3)}}}); len(got.([]any)) != 2 || got.([]any)[0] != float64(3) {
		t.Errorf("minimal array = %v", got)
	}
}

// LLM_PRIMARY_PROVIDER=fake is the demo's alone.
func TestFakeProviderOnlyInDemo(t *testing.T) {
	env := envFunc(map[string]string{"LLM_PRIMARY_PROVIDER": "fake", "ANTHROPIC_API_KEY": "sk-test"})
	c, err := loadLLMConfig(env)
	if err != nil || !c.fake || c.selection.Primary != nil {
		t.Fatalf("config: %v %+v", err, c.selection)
	}
	acct := llm.NewAccountant(nil, nil, 0, nil)
	if _, err := newProvider(c, env, acct, 0, discardLogger(), nil, http.DefaultClient, false); err == nil ||
		!strings.Contains(err.Error(), "AUTH_MODE=demo") {
		t.Fatalf("outside a demo: %v", err)
	}
	p, err := newProvider(c, env, acct, 0, discardLogger(), nil, http.DefaultClient, true)
	if err != nil {
		t.Fatal(err)
	}
	ex := llm.NewExtractor(p, c.agentModel, discardLogger())
	res, err := ex.Extract(context.Background(), llm.ExtractRequest{Task: documents.ExtractionTask,
		Instructions: "You extract structured data from one household document.", Schema: documents.ExtractionSchema,
		Text: "Beispiel GmbH\nRechnung\nDatum: 01.02.2026\nBetrag: 10,00 EUR"})
	if err != nil || res.Provider != "fake" {
		t.Fatalf("extraction through the demo provider: %v %+v", err, res)
	}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
