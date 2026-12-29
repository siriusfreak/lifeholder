package llm

import (
	"context"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/google/uuid"
	"google.golang.org/adk/model"
	"google.golang.org/genai"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// A language's words (here the Russian ones of testdata/lang, which lang_fixture_test.go registers
// as the core registers data/lang) label identifiers only for a household whose content languages
// include ru (or an unknown one).
func TestLanguageWords(t *testing.T) {
	if got := RegisteredLanguages(); len(got) == 0 || !strings.Contains(strings.Join(got, ","), "ru") {
		t.Fatalf("languages %v", got)
	}
	in := "паспорт серия 45 12 № 345678, тел. 8 (916) 123-45-67"
	withRU := Find(in, RecognizersFor(Locality{Languages: []string{"en", "ru"}}))
	if len(withRU) != 2 || withRU[0].Class != ClassIDDocument || withRU[0].Norm != "4512345678" || withRU[1].Class != ClassPhone {
		t.Errorf("with ru: %+v", withRU)
	}
	if got := Find(in, RecognizersFor(Locality{Languages: []string{"en"}})); len(got) != 0 {
		t.Errorf("without ru: %+v", got)
	}
	if got := Find(in, nil); len(got) != 2 {
		t.Errorf("the default set: %+v", got)
	}
}

func TestLexiconFiles(t *testing.T) {
	good := "catalog: redaction\nschema: 1\nversion: 2026-12-26\nlanguage: xx\nentries:\n  - key: phone\n    labels: ['tlf']\n"
	langs, err := LoadLanguages(fstest.MapFS{"xx/redact.yaml": {Data: []byte(good)}}, "lang")
	if err != nil || len(langs["xx"].Labels[ClassPhone]) != 1 {
		t.Fatalf("%v %+v", err, langs)
	}
	for name, file := range map[string]string{
		"an unknown class":     strings.Replace(good, "key: phone", "key: bsn", 1),
		"values on phone":      good + "    values: ['[0-9]{9}']\n",
		"a broken pattern":     strings.Replace(good, "'tlf'", "'tlf('", 1),
		"another folder":       strings.Replace(good, "language: xx", "language: yy", 1),
		"an unknown field":     good + "    words: [x]\n",
		"a duplicate class":    good + "  - key: phone\n    labels: ['tel']\n",
		"no language":          strings.Replace(good, "language: xx", "language: Xx", 1),
		"bracket on id_doc":    good + "  - key: id_document\n    bracket: ['x']\n",
		"an empty pattern":     strings.Replace(good, "'tlf'", "''", 1),
		"another catalog kind": strings.Replace(good, "catalog: redaction", "catalog: holidays", 1),
	} {
		if _, err := LoadLanguages(fstest.MapFS{"xx/redact.yaml": {Data: []byte(file)}}, "lang"); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// A pack's recognisers and words are its households' only, and every unknown household's.
func TestPackRecognizers(t *testing.T) {
	t.Cleanup(func() {
		registry.mu.Lock()
		delete(registry.packs, "zz")
		clear(registry.sets)
		registry.mu.Unlock()
	})
	zz := NewRecognizer(ClassSocialSecurity, func(s string, w *Words) []Match {
		var out []Match
		for i := strings.Index(s, "ZZ-"); i >= 0 && i+9 <= len(s); i = -1 {
			if w.LabelNear(ClassSocialSecurity, s, i, 24) {
				out = append(out, Match{Start: i, End: i + 9, Norm: s[i : i+9]})
			}
		}
		return out
	})
	RegisterPack("zz", Lexicon{Labels: map[Class][]string{ClassSocialSecurity: {`sozi`}}}, zz)
	in := "Sozi ZZ-123456"
	if got := Find(in, RecognizersFor(Locality{Pack: "zz"})); len(got) != 1 || got[0].Class != ClassSocialSecurity {
		t.Errorf("the pack's household: %+v", got)
	}
	if got := Find(in, RecognizersFor(Locality{Pack: "yy"})); len(got) != 0 {
		t.Errorf("another pack's household: %+v", got)
	}
	if got := Find(in, nil); len(got) != 1 {
		t.Errorf("an unknown household: %+v", got)
	}
	for name, f := range map[string]func(){
		"twice":          func() { RegisterPack("zz", Lexicon{}) },
		"a malformed id": func() { RegisterPack("ZZZ", Lexicon{}) },
		"a bad pattern":  func() { RegisterPack("zy", Lexicon{PhoneNational: []string{"("}}) },
		"no class":       func() { RegisterPack("zx", Lexicon{}, NewRecognizer("bsn", nil)) },
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: no panic", name)
				}
			}()
			f()
		}()
	}
}

// A pack id and a language code may be the same two letters (the pack nl, the language nl): the
// household of the pack and the household of the language each get their own set, whichever was
// asked for first.
func TestPackAndLanguageOfOneCode(t *testing.T) {
	t.Cleanup(func() {
		registry.mu.Lock()
		delete(registry.packs, "zw")
		delete(registry.langs, "zw")
		clear(registry.sets)
		registry.mu.Unlock()
	})
	labelled := NewRecognizer(ClassSocialSecurity, func(s string, w *Words) []Match {
		if i := strings.Index(s, "ZW-1234"); i >= 0 && w.LabelNear(ClassSocialSecurity, s, i, 24) {
			return []Match{{Start: i, End: i + 7, Norm: "ZW-1234"}}
		}
		return nil
	})
	RegisterPack("zw", Lexicon{Labels: map[Class][]string{ClassSocialSecurity: {`packword`}}}, labelled)
	RegisterLanguage("zw", Lexicon{Labels: map[Class][]string{ClassSocialSecurity: {`langword`}}})
	byPack, byLang := Locality{Pack: "zw"}, Locality{Languages: []string{"zw"}}
	if got := Find("langword ZW-1234", RecognizersFor(byLang)); len(got) != 0 {
		t.Errorf("the language's household has the pack's recogniser: %+v", got)
	}
	if got := Find("packword ZW-1234", RecognizersFor(byPack)); len(got) != 1 {
		t.Errorf("the pack's household: %+v", got)
	}
	if got := Find("langword ZW-1234", RecognizersFor(byPack)); len(got) != 0 {
		t.Errorf("the pack's household reads the language's words: %+v", got)
	}
	if a, b := RecognizersFor(byPack), RecognizersFor(byLang); a == b {
		t.Errorf("one set for the pack zw and the language zw (%s)", a.Key())
	}
}

// The locality the composition root installs picks a household's recognisers; without it, without
// a scope, or when it cannot tell, every recogniser masks. The prompt version a caller rendered
// reaches the call log.
func TestLocalityAndPromptVersion(t *testing.T) {
	be := &echoLLM{name: "claude"}
	p := NewProvider(Backend{Name: "anthropic", Build: func(string) model.LLM { return be }})
	sink := &callSink{}
	p.UseCallLog(sink)
	req := &model.LLMRequest{Contents: []*genai.Content{genai.NewContentFromText("паспорт 72 1234567", genai.RoleUser)}}
	sent := func(ctx context.Context) string {
		for _, err := range p.Model("m", Policy{Task: "t"}).GenerateContent(ctx, req, false) {
			if err != nil {
				t.Fatal(err)
			}
		}
		return be.seen[len(be.seen)-1].Contents[0].Parts[0].Text
	}
	me := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	ctx := scope.With(context.Background(), me)
	if got := sent(ctx); got != "паспорт [DOC_NO_1]" {
		t.Fatalf("no locality installed: %q", got)
	}
	known := true
	p.UseLocality(func(_ context.Context, s scope.Scope) (Locality, bool) {
		if s != me {
			t.Errorf("locality asked for %v", s)
		}
		return Locality{Languages: []string{"en"}}, known
	})
	if got := sent(WithPromptVersion(ctx, "abc12345+zz.0011aabb")); got != "паспорт 72 1234567" {
		t.Fatalf("an English household: %q", got)
	}
	if c := sink.calls[len(sink.calls)-1]; c.Prompt != "abc12345+zz.0011aabb" || c.Task != "t" {
		t.Fatalf("call %+v", c)
	}
	known = false
	if got := sent(ctx); got != "паспорт [DOC_NO_1]" {
		t.Fatalf("an unreadable household: %q", got)
	}
	if c := sink.calls[len(sink.calls)-1]; c.Prompt != "" {
		t.Fatalf("a call without a prompt version: %+v", c)
	}
	if got := sent(context.Background()); got != "паспорт [DOC_NO_1]" {
		t.Fatalf("no scope: %q", got)
	}
}
