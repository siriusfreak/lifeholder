package search

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/platform/prompts"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The schema R1 sent for every query; for the default languages the rendered one says the same.
const expansionSchemaR1 = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["de", "en", "ru"],
  "properties": {
    "de": {"type": "array", "maxItems": 4, "items": {"type": "string", "maxLength": 60}},
    "en": {"type": "array", "maxItems": 4, "items": {"type": "string", "maxLength": 60}},
    "ru": {"type": "array", "maxItems": 4, "items": {"type": "string", "maxLength": 60}}
  }
}`

// The instruction R1 sent for every query.
const expansionInstructionsR1 = `You help search a household's personal archive in Germany: e-mails, scanned letters and
documents, bank transactions. Most records are German, some English or Russian. The user's search query is given as input.
Return search keywords a matching record would literally contain, in three languages:
- "de": German words and typical German compound nouns from letters and contracts (e.g. "Mietvertrag", "Kündigung", "Nebenkostenabrechnung");
- "en": English words;
- "ru": Russian words (nominative case).
Translate the query and add close synonyms or the usual official term. Each keyword is one to three words, no punctuation,
no explanations. At most 4 keywords per language; most important first. Names, numbers and brands stay as they are.`

func TestExpansionPromptOfTheDefaultLanguages(t *testing.T) {
	if got := string(expansionSchema(defaultLangs)); got != expansionSchemaR1 {
		t.Errorf("schema for de, en, ru changed:\n%s", got)
	}
	// A German household's prompt stays R1's (the country from its settings, the German hint from
	// the German pack's fragment, K8).
	de, err := prompts.LoadBook("de", os.DirFS(filepath.Join("..", "..", "packs", "de", "data")))
	if err != nil {
		t.Fatal(err)
	}
	if err := prompts.CheckBook(de, expansionPrompt); err != nil {
		t.Fatal(err)
	}
	german := prompts.NewHousehold("DE", defaultLangs, de)
	if got := expansionInstructions(german, defaultLangs).Text; got != expansionInstructionsR1 {
		t.Errorf("instructions for de, en, ru changed:\n%s", got)
	}
	// Another order of the same languages is rendered: the per-language lines are R1's.
	in := expansionInstructions(german, []string{"de", "ru", "en"}).Text
	for _, line := range []string{
		`Most records are German, some Russian or English.`,
		`in three languages:`,
		`- "de": German words and typical German compound nouns from letters and contracts (e.g. "Mietvertrag", "Kündigung", "Nebenkostenabrechnung");`,
		`- "ru": Russian words (nominative case);`,
		`- "en": English words.`,
		`At most 4 keywords per language; most important first. Names, numbers and brands stay as they are.`,
	} {
		if !strings.Contains(in, line) {
			t.Errorf("instructions lack %q:\n%s", line, in)
		}
	}
	// A household without a country or a pack: no country named, the German keywords asked for
	// plainly.
	in = expansionInstructions(prompts.Default(), []string{"de", "ru", "en"}).Text
	if strings.Contains(in, "Germany") || strings.Contains(in, "compound") || !strings.Contains(in, `- "de": German words;`) {
		t.Errorf("instructions name a country:\n%s", in)
	}
}

func TestExpansionRenderedFromTheContentLanguages(t *testing.T) {
	for _, tc := range []struct {
		langs []string
		lines []string
	}{
		{[]string{"nl"}, []string{`The records are in Dutch.`, `in one language:`, `- "nl": Dutch words.`}},
		{[]string{"nl", "en"}, []string{`Most records are Dutch, some English.`, `in two languages:`, `- "nl": Dutch words;`, `- "en": English words.`}},
		{[]string{"de", "uk", "pl", "ru"}, []string{`Most records are German, some Ukrainian, pl or Russian.`, `in four languages:`,
			`- "uk": Ukrainian words;`, `- "pl": pl words;`}},
	} {
		in := expansionInstructions(prompts.Default(), tc.langs).Text
		for _, l := range tc.lines {
			if !strings.Contains(in, l) {
				t.Errorf("%v: instructions lack %q:\n%s", tc.langs, l, in)
			}
		}
		var schema struct {
			Required   []string                   `json:"required"`
			Properties map[string]json.RawMessage `json:"properties"`
		}
		if err := json.Unmarshal(expansionSchema(tc.langs), &schema); err != nil {
			t.Fatalf("%v: %v", tc.langs, err)
		}
		if !slices.Equal(schema.Required, tc.langs) || len(schema.Properties) != len(tc.langs) {
			t.Errorf("%v: schema required %v, %d properties", tc.langs, schema.Required, len(schema.Properties))
		}
	}
}

// A household that changes its content languages never gets the keywords of the old set: the
// language set is part of the cache key, and the LLM is asked for the new lists.
func TestExpanderAsksPerLanguageSet(t *testing.T) {
	ex := &fakeLLM{answer: `{"nl": ["huurcontract", "Huurovereenkomst"], "en": ["lease"], "de": ["Mietvertrag"]}`}
	e := NewLLMExpander(ex, "", 0, nil)
	ctx := context.Background()
	me := uuid.New()
	x, err := e.Expand(ctx, me, []string{"nl-NL", "EN"}, "huurcontract")
	if err != nil {
		t.Fatal(err)
	}
	// Only the languages asked for, normalized; the German list the model added is dropped.
	if want := (Expansion{"nl": {"huurcontract", "huurovereenkomst"}, "en": {"lease"}}); !reflect.DeepEqual(x, want) {
		t.Fatalf("expansion %v, want %v", x, want)
	}
	req := ex.reqs[0]
	var schema struct {
		Required []string `json:"required"`
	}
	if err := json.Unmarshal(req.Schema, &schema); err != nil || !slices.Equal(schema.Required, []string{"nl", "en"}) {
		t.Fatalf("schema %s: %v", req.Schema, err)
	}
	if !strings.Contains(req.Instructions, `"nl": Dutch words`) {
		t.Fatalf("instructions %s", req.Instructions)
	}
	if _, err := e.Expand(ctx, me, []string{"nl", "en"}, "huurcontract"); err != nil || ex.calls() != 1 {
		t.Fatalf("same languages asked again: %d calls %v", ex.calls(), err)
	}
	if _, err := e.Expand(ctx, me, []string{"en", "nl"}, "huurcontract"); err != nil || ex.calls() != 2 {
		t.Fatalf("another language order is another prompt: %d calls %v", ex.calls(), err)
	}
	if _, err := e.Expand(ctx, me, defaultLangs, "huurcontract"); err != nil || ex.calls() != 3 {
		t.Fatalf("another language set served from the cache: %d calls %v", ex.calls(), err)
	}
	// No languages at all means the default ones.
	if _, err := e.Expand(ctx, me, nil, "huurcontract"); err != nil || ex.calls() != 3 {
		t.Fatalf("nil languages are the default set: %d calls %v", ex.calls(), err)
	}
}

// Lexical search stems the query in the household's content languages: "Verträge" reaches a
// German "Vertrag" only when German is one of them, and so on for English and Russian. A Dutch
// household finds its Dutch passages stemmed in Dutch, which no schema change had to add.
func TestLexicalSearchInTheContentLanguages(t *testing.T) {
	f := newFixture(t, false)
	ctx := context.Background()
	a := f.hh.A
	de := f.note(t, a, scope.Private, "de", "Der Vertrag ist unterschrieben")
	en := f.note(t, a, scope.Private, "en", "I run to the station every morning")
	ru := f.note(t, a, scope.Private, "ru", "Пришла квитанция за электричество")
	nl := f.note(t, a, scope.Private, "nl", "De overeenkomst is getekend")
	search := func(langs []string, text string) []uuid.UUID {
		t.Helper()
		var opts []ServiceOption
		if langs != nil {
			opts = append(opts, WithLanguages(FixedLanguages(langs)))
		}
		res, err := NewService(f.db, nil, f.refs, discard, opts...).Search(ctx, a, Query{Text: text})
		if err != nil {
			t.Fatal(err)
		}
		return hitIDs(res)
	}
	for _, tc := range []struct {
		langs []string
		text  string
		want  []uuid.UUID
	}{
		{nil, "Verträge", []uuid.UUID{de}}, // no port: German, English, Russian as before
		{nil, "running", []uuid.UUID{en}},
		{nil, "квитанции", []uuid.UUID{ru}},
		{nil, "overeenkomsten", nil},
		{[]string{"en"}, "Verträge", nil},
		{[]string{"de"}, "Verträge", []uuid.UUID{de}},
		{[]string{"de"}, "running", nil},
		{[]string{"en", "ru"}, "running", []uuid.UUID{en}},
		{[]string{"en", "ru"}, "квитанции", []uuid.UUID{ru}},
		{[]string{"de"}, "квитанции", nil},
		{[]string{"nl"}, "overeenkomsten", []uuid.UUID{nl}},
		{[]string{"uk"}, "Vertrag", []uuid.UUID{de}}, // a language without a configuration: unstemmed only
		{[]string{"uk"}, "Verträge", nil},
	} {
		if got := search(tc.langs, tc.text); !slices.Equal(got, tc.want) {
			t.Errorf("languages %v, %q: hits %v, want %v", tc.langs, tc.text, got, tc.want)
		}
	}
	// The passage's language was stored as given: nl has a configuration of its own now.
	var stored string
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT lang FROM chunks WHERE subject_id = $1`, nl).Scan(&stored)
	}); err != nil || stored != "nl" {
		t.Fatalf("stored lang %q %v", stored, err)
	}
	// A language without a configuration is stored as simple (index.ChunkLang).
	uk := f.note(t, a, scope.Private, "uk", "Договір підписано")
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT lang FROM chunks WHERE subject_id = $1`, uk).Scan(&stored)
	}); err != nil || stored != "simple" {
		t.Fatalf("stored lang of uk %q %v", stored, err)
	}
}

// The expansion's keywords are searched in their own language's stemmer, whatever it is.
func TestExpandedSearchInTheContentLanguages(t *testing.T) {
	f := newFixture(t, false)
	ctx := context.Background()
	a := f.hh.A
	nl := f.note(t, a, scope.Private, "nl", "De huurovereenkomsten voor het appartement")
	llmFake := &fakeLLM{answer: `{"nl": ["huurovereenkomst"], "en": ["lease"]}`}
	svc := NewService(f.db, nil, f.refs, discard, WithLanguages(FixedLanguages{"nl", "en"}),
		WithExpander(NewLLMExpander(llmFake, "", 0, nil)))
	res, err := svc.Search(ctx, a, Query{Text: "rental agreement", Expand: true})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(hitIDs(res), []uuid.UUID{nl}) || !slices.Equal(res.Languages, []string{"nl", "en"}) ||
		!slices.Equal(res.Expansion["nl"], []string{"huurovereenkomst"}) {
		t.Fatalf("hits %v languages %v expansion %v", hitIDs(res), res.Languages, res.Expansion)
	}
}

// A settings port that fails does not fail the search: it runs in the default languages.
func TestContentLanguagesUnavailable(t *testing.T) {
	f := newFixture(t, false)
	ctx := context.Background()
	de := f.note(t, f.hh.A, scope.Private, "de", "Die Rechnung der Stadtwerke ist da")
	broken := LanguagesFunc(func(context.Context, scope.Scope) ([]string, error) { return nil, errors.New("settings down") })
	res, err := NewService(f.db, nil, f.refs, discard, WithLanguages(broken)).Search(ctx, f.hh.A, Query{Text: "Rechnungen"})
	if err != nil || !slices.Equal(hitIDs(res), []uuid.UUID{de}) || !slices.Equal(res.Languages, defaultLangs) {
		t.Fatalf("hits %v languages %v err %v", hitIDs(res), res.Languages, err)
	}
}

func TestFTSQueryNamesOnlyTableConfigurations(t *testing.T) {
	if got, want := ftsQuery([]string{"german", "russian", "english"}),
		`(SELECT websearch_to_tsquery('simple', $1) || websearch_to_tsquery('german', $1) || websearch_to_tsquery('russian', $1) || websearch_to_tsquery('english', $1) AS q) AS fq`; got != want {
		t.Errorf("default query\n%s\nwant\n%s", got, want)
	}
	if got := ftsQuery([]string{"dutch", "x'); DROP TABLE chunks; --", "simple"}); strings.Contains(got, "DROP") ||
		strings.Contains(got, "'simple', $1) || websearch_to_tsquery('simple'") || !strings.Contains(got, "'dutch'") {
		t.Errorf("query %s", got)
	}
}
