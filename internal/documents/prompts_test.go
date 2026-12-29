package documents

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/siriusfreak/lifeholder/internal/platform/prompts"
)

// The prompt snapshots of document extraction and the page-boundary pass (ADR 0004 §9): a German
// household's instructions and schemas are R1's word for word (only v3's language enum follows the
// household's content languages), a household without a pack gets the country-neutral ones.

func germanBook(t *testing.T) *prompts.Book {
	t.Helper()
	b, err := prompts.LoadBook("de", os.DirFS(filepath.Join("..", "..", "packs", "de", "data")))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestPromptSnapshots(t *testing.T) {
	de := germanBook(t)
	for _, b := range []prompts.Base{extractionPrompt, pagesPrompt} {
		if err := prompts.CheckBook(de, b); err != nil {
			t.Error(err)
		}
	}
	german := prompts.NewHousehold("DE", []string{"de", "en", "ru"}, de)
	for locale, lang := range map[string]string{"en": "English", "ru": "Russian"} {
		want := r1Instructions(lang)
		if got := instructions(locale, german).Text; got != want {
			t.Errorf("%s: instructions differ from R1:\n%s\nR1:\n%s", locale, got, want)
		}
	}
	// v3's schema for the German household is v2's but for the order of the language enum (the
	// household's content languages, then other).
	got := strings.Replace(string(ExtractionSchemaFor(german)), `["de","en","ru","other"]`, `["de", "ru", "en", "other"]`, 1)
	got = strings.Replace(got, `["Werbungskosten","Handwerkerleistung_35a","haushaltsnahe_DL_35a","Sonderausgaben","Vorsorge","Krankheitskosten","Kapitalertraege","none"]`,
		`["Werbungskosten", "Handwerkerleistung_35a", "haushaltsnahe_DL_35a", "Sonderausgaben", "Vorsorge", "Krankheitskosten", "Kapitalertraege", "none"]`, 1)
	if got != r1ExtractionSchema {
		t.Errorf("the German schema differs from v2:\n%s", got)
	}
	if got := pagesPrompt.Render(german, "en", nil).Text; got != r1PagesInstructions {
		t.Errorf("pages instructions differ from R1:\n%s", got)
	}
	if got := string(pagesPrompt.RenderSchema(german)); got != r1PagesSchema {
		t.Errorf("pages schema differs from R1:\n%s", got)
	}

	// A household without a pack: nothing German, only none as a tax category, its own languages.
	nl := prompts.NewHousehold("NL", []string{"nl", "en"}, nil)
	text := instructions("en", nl).Text + pagesPrompt.Render(nl, "en", nil).Text + string(pagesPrompt.RenderSchema(nl))
	for _, w := range []string{"German", "Seite", "von 4"} {
		if strings.Contains(text, w) {
			t.Errorf("the neutral prompts say %q:\n%s", w, text)
		}
	}
	var s struct {
		Properties struct {
			Language     struct{ Enum []string } `json:"language"`
			TaxRelevance struct {
				Properties struct {
					Category struct{ Enum []string } `json:"category"`
				} `json:"properties"`
			} `json:"tax_relevance"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(ExtractionSchemaFor(nl), &s); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(s.Properties.Language.Enum, []string{"nl", "en", "other"}) ||
		!slices.Equal(s.Properties.TaxRelevance.Properties.Category.Enum, []string{"none"}) {
		t.Errorf("neutral enums %+v", s)
	}
	for _, schema := range []json.RawMessage{ExtractionSchemaFor(nl), ExtractionSchemaFor(german), pagesPrompt.RenderSchema(german), PagesSchema} {
		if !json.Valid(schema) {
			t.Errorf("not JSON: %s", schema)
		}
	}
	if v := instructions("en", german).Version; !strings.Contains(v, "+de.") {
		t.Errorf("version %q", v)
	}
}

// r1Instructions is the extraction instruction of R1 (document_extraction v2) with lang.
func r1Instructions(lang string) string {
	return "You extract structured data from one household document (a scan, photo, PDF or text export) for a " +
		"German household's records and tax return. Transcribe the full text verbatim into full_text. Use null " +
		"for anything that is not printed on the document; never guess amounts, dates or ids. Amounts are decimal " +
		"strings with a dot. German tax terms stay German. In tax_relevance.person, answer self when the document " +
		"concerns one person, joint when it concerns several people of the household together, unknown when it " +
		"names nobody; the household's records decide which member a named person is. Write summary and " +
		"action_required in " + lang + "."
}

const r1ExtractionSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["doc_type", "language", "title", "issuer", "date", "amounts", "line_items", "tax_relevance", "deadline", "action_required", "full_text", "summary"],
  "properties": {
    "doc_type": {"type": "string", "enum": ["receipt", "invoice", "bank_letter", "tax_notice", "insurance", "contract", "payslip", "broker_statement", "other"]},
    "language": {"type": "string", "enum": ["de", "ru", "en", "other"]},
    "title": {"type": "string", "maxLength": 120, "description": "Short title naming issuer and subject, in the document's language."},
    "issuer": {
      "type": "object", "additionalProperties": false, "required": ["name", "vat_id"],
      "properties": {"name": {"type": ["string", "null"]}, "vat_id": {"type": ["string", "null"]}}
    },
    "date": {"type": ["string", "null"], "pattern": "^[0-9]{4}-[0-9]{2}-[0-9]{2}$", "description": "Document date, YYYY-MM-DD."},
    "amounts": {
      "type": "object", "additionalProperties": false, "required": ["total", "currency", "vat"],
      "properties": {
        "total": {"type": ["string", "null"], "pattern": "^-?[0-9]+(\\.[0-9]{1,2})?$", "description": "Decimal string with a dot, e.g. 123.45."},
        "currency": {"type": ["string", "null"], "pattern": "^[A-Z]{3}$"},
        "vat": {"type": "array", "items": {
          "type": "object", "additionalProperties": false, "required": ["rate", "amount"],
          "properties": {"rate": {"type": "number"}, "amount": {"type": "string", "pattern": "^-?[0-9]+(\\.[0-9]{1,2})?$"}}
        }}
      }
    },
    "line_items": {"type": "array", "items": {
      "type": "object", "additionalProperties": false, "required": ["desc", "qty", "amount"],
      "properties": {"desc": {"type": "string"}, "qty": {"type": ["number", "null"]}, "amount": {"type": ["string", "null"], "pattern": "^-?[0-9]+(\\.[0-9]{1,2})?$"}}
    }},
    "tax_relevance": {
      "type": "object", "additionalProperties": false, "required": ["category", "person", "year"],
      "properties": {
        "category": {"type": "string", "enum": ["Werbungskosten", "Handwerkerleistung_35a", "haushaltsnahe_DL_35a", "Sonderausgaben", "Vorsorge", "Krankheitskosten", "Kapitalertraege", "none"]},
        "person": {"type": "string", "enum": ["self", "other_member", "joint", "unknown"], "description": "Whom the document concerns: self (one person; the household's records decide which member), other_member (one person the document itself calls another member of the household), joint (several people of the household together, e.g. spouses), unknown (nobody named)."},
        "year": {"type": ["integer", "null"]}
      }
    },
    "deadline": {"type": ["string", "null"], "pattern": "^[0-9]{4}-[0-9]{2}-[0-9]{2}$"},
    "action_required": {"type": ["string", "null"]},
    "full_text": {"type": "string", "description": "Verbatim transcription of the whole document."},
    "summary": {"type": "string", "description": "Two sentences at most."}
  }
}`

const r1PagesInstructions = "The PDF is a stack of scanned paper that may hold several letters, with blank back sides " +
	"from duplex scanning. For every page answer whether it is blank, whether it starts a new letter or document " +
	"(a new letterhead, sender or date, «Seite 1 von», a new salutation), and for a first page the sender, the date " +
	"printed on it (YYYY-MM-DD) and a short title. Also give the printed page number and total («Seite 2 von 4», " +
	"«2/4»), whether the page starts or ends in the middle of a sentence, and whether it is upside down. Use null " +
	"for anything not printed. Do not transcribe."

const r1PagesSchema = `{
  "type": "object", "additionalProperties": false, "required": ["pages"],
  "properties": {"pages": {"type": "array", "items": {
    "type": "object", "additionalProperties": false,
    "required": ["page", "blank", "first_page", "sender", "date", "title", "printed_page", "printed_total",
      "starts_mid_sentence", "ends_mid_sentence", "upside_down"],
    "properties": {
      "page": {"type": "integer", "description": "1-based page number."},
      "blank": {"type": "boolean", "description": "The page carries nothing (an empty back side, scanner noise only)."},
      "first_page": {"type": "boolean", "description": "The page starts a new letter or document: a new letterhead, sender, date or 'Seite 1'."},
      "sender": {"type": ["string", "null"], "maxLength": 80},
      "date": {"type": ["string", "null"], "pattern": "^[0-9]{4}-[0-9]{2}-[0-9]{2}$"},
      "title": {"type": ["string", "null"], "maxLength": 100, "description": "Short title of the letter this page starts, in its language."},
      "printed_page": {"type": ["integer", "null"], "description": "The page number printed on the page ('Seite 2 von 4', '2/4'), else null."},
      "printed_total": {"type": ["integer", "null"], "description": "The page total printed with it ('von 4', '/4'), else null."},
      "starts_mid_sentence": {"type": "boolean", "description": "The page's first line continues a sentence from an earlier page."},
      "ends_mid_sentence": {"type": "boolean", "description": "The page's last line breaks off mid-sentence."},
      "upside_down": {"type": "boolean", "description": "The page content is upside down."}
    }
  }}}
}`
