package archtest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The core's prompts name no country (ADR 0004 §1, roadmap K8): a country, its nationality, its
// statutes and its legal terms are a pack's prompt fragments (packs/<id>/data/prompts), the
// household's country is rendered from its settings (prompts.Household.Place), and the
// household's languages from its content languages. Checked over the string literals of every
// core file that declares a base prompt (prompts.Register) and of the prompt files of the K8
// inventory; comments may cite whatever they need.

var promptsImport = modulePrefix + "internal/platform/prompts"

// promptFiles are the core's prompt files of the LLM task inventory moved by K8 (roadmap §5), and
// the redaction layer's words: each is checked even if it stopped registering a base.
var promptFiles = []string{
	"internal/agent/prompt.go", "internal/agent/instructions.go", "internal/finance/categorize.go",
	"internal/mail/classify.go", "internal/documents/extract.go", "internal/documents/pages_job.go",
	"internal/search/expand.go", "internal/subscriptions/extract.go", "internal/utilities/letters.go",
	"internal/utilities/scan.go", "sdk/llm/redact.go", "sdk/llm/redact_words.go",
}

// promptCountryExempt are files that name countries on purpose.
var promptCountryExempt = map[string]string{
	// The household sentence's place names in Russian (the prepositional case CLDR lacks): the one
	// place the core names a country, rendered from the household's country code.
	"internal/platform/prompts/place.go": "the household sentence's country names",
}

// countryWords are countries, their adjectives and statutes a core prompt must not carry; the
// language names a prompt asks to write in are rendered (prompts.LanguageEN).
var countryWords = regexp.MustCompile(`\b(Germany|German|Deutschland|Netherlands|Dutch|Nederland|Austria|Österreich|` +
	`Belgium|Russia)\b|Германи|немецк|Немецк|Нидерланд|Росси|§|StBerG|EStG|\bBGB\b`)

func TestCorePromptsNameNoCountry(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]bool{}
	for _, f := range promptFiles {
		if _, err := os.Stat(filepath.Join(root, f)); err != nil {
			t.Errorf("%s: %v (update promptFiles)", f, err)
		}
		files[f] = true
	}
	fset := token.NewFileSet()
	// internal/ and sdk/, where the platform's code is since F10 (the redaction layer of sdk/llm).
	for _, tree := range []string{"internal", "sdk"} {
		err := filepath.WalkDir(filepath.Join(root, tree), func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "testdata" || d.Name() == "archtest" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			rel, _ := filepath.Rel(root, path)
			rel = filepath.ToSlash(rel)
			if files[rel] {
				return nil
			}
			f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			if registersBase(f) {
				files[rel] = true
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, rel := range slices.Sorted(maps.Keys(files)) {
		if _, ok := promptCountryExempt[rel]; ok {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(root, rel), nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			s, err := strconv.Unquote(lit.Value)
			if err != nil {
				return true
			}
			if m := countryWords.FindString(s); m != "" {
				t.Errorf("%s: a core prompt names %q: move it into a pack's fragment (packs/<id>/data/prompts) or render it from the household",
					fset.Position(lit.Pos()), m)
			}
			return true
		})
	}
}

// registersBase reports whether f calls Register of the prompts package.
func registersBase(f *ast.File) bool {
	name := ""
	for _, imp := range f.Imports {
		if p, _ := strconv.Unquote(imp.Path.Value); p == promptsImport {
			name = "prompts"
			if imp.Name != nil {
				name = imp.Name.Name
			}
		}
	}
	if name == "" {
		return false
	}
	found := false
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return !found
		}
		if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Register" {
			if x, ok := sel.X.(*ast.Ident); ok && x.Name == name {
				found = true
			}
		}
		return !found
	})
	return found
}

// The check sees a country in a prompt literal, and not in a comment or another kind of literal.
func TestCountryWords(t *testing.T) {
	for s, want := range map[string]bool{
		"of a German household's": true, "in Germany": true, "(§6 Nr. 2 StBerG)": true, "немецком подоходном налоге": true,
		"a household's": false, "deutsche_post": false, "Germanic": false, "Russian words (nominative case)": false,
	} {
		if got := countryWords.MatchString(s); got != want {
			t.Errorf("%q: %v", s, got)
		}
	}
}
