package archtest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	yaml "go.yaml.in/yaml/v3"
)

// The overlays of the units' keyed catalogues (ADR 0009 §2 step 2, §6; sweep lhcodemod keys, I4):
// every texts_i18n.go is a unit's catalogue and its locales/<locale>.yaml are translations of it.
// A translation keeps the {name} placeholders and the fmt verbs of the English text (in order,
// unless it names them by index), so a Sprintf of a catalogue message gets the same arguments in
// every locale. German, the language of the German pack, is the I4 gate: each catalogue has it
// for at least overlayGate of its messages. Coverage of every locale is reported.

// overlayGate is the share of a catalogue's messages the gated locales need.
const overlayGate = 0.95

// gatedLocales are the locales every keyed catalogue carries (ADR 0009 §6: de for the core and
// the German pack by the end of R2).
var gatedLocales = []string{"de"}

var (
	bracePlaceholder = regexp.MustCompile(`\{[A-Za-z_][A-Za-z0-9_]*\}`)
	fmtVerb          = regexp.MustCompile(`%(\[\d+\])?[-+# 0]*\d*(\.\d+)?[a-zA-Z%]`)
)

// catalogueTexts reads the en text of every message of a texts_i18n.go.
func catalogueTexts(t *testing.T, path string) map[string]string {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	ast.Inspect(f, func(n ast.Node) bool {
		kv, ok := n.(*ast.KeyValueExpr)
		if !ok {
			return true
		}
		lit, ok := kv.Value.(*ast.CompositeLit)
		key, err := strconv.Unquote(basicLit(kv.Key))
		if !ok || err != nil {
			return true
		}
		for _, el := range lit.Elts {
			e, ok := el.(*ast.KeyValueExpr)
			if sel, isSel := e.Key.(*ast.SelectorExpr); ok && isSel && sel.Sel.Name == "EN" {
				if s, ok := stringConst(e.Value); ok {
					out[key] = s
				}
			}
		}
		return false
	})
	return out
}

func basicLit(e ast.Expr) string {
	if b, ok := e.(*ast.BasicLit); ok {
		return b.Value
	}
	return ""
}

func stringConst(e ast.Expr) (string, bool) {
	switch e := e.(type) {
	case *ast.BasicLit:
		s, err := strconv.Unquote(e.Value)
		return s, err == nil
	case *ast.BinaryExpr:
		a, ok1 := stringConst(e.X)
		b, ok2 := stringConst(e.Y)
		return a + b, ok1 && ok2 && e.Op == token.ADD
	}
	return "", false
}

// verbs are the fmt verbs of s without explicit indexes, in order ("%[2]s" counts as named).
func verbs(s string) (plain []string, indexed bool) {
	for _, m := range fmtVerb.FindAllStringSubmatch(s, -1) {
		if m[0] == "%%" {
			continue
		}
		if m[1] != "" {
			indexed = true
			continue
		}
		plain = append(plain, m[0][len(m[0])-1:])
	}
	return plain, indexed
}

func sortedPlaceholders(s string) []string {
	p := bracePlaceholder.FindAllString(s, -1)
	slices.Sort(p)
	return slices.Compact(p)
}

func TestCatalogueOverlays(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	var catalogues []string
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == "node_modules" || d.Name() == "web" || d.Name() == ".git" || d.Name() == "testdata") {
			return filepath.SkipDir
		}
		if !d.IsDir() && d.Name() == "texts_i18n.go" {
			catalogues = append(catalogues, p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(catalogues) == 0 {
		t.Fatal("no keyed catalogues found")
	}
	total, have := map[string]int{}, map[string]int{}
	for _, cat := range catalogues {
		rel, _ := filepath.Rel(root, filepath.Dir(cat))
		en := catalogueTexts(t, cat)
		files, _ := filepath.Glob(filepath.Join(filepath.Dir(cat), "locales", "*.yaml"))
		got := map[string]map[string]string{}
		for _, file := range files {
			loc := strings.TrimSuffix(filepath.Base(file), ".yaml")
			raw, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			var texts map[string]string
			if err := yaml.Unmarshal(raw, &texts); err != nil {
				t.Errorf("%s/locales/%s.yaml: %v", rel, loc, err)
				continue
			}
			got[loc] = texts
			for key, s := range texts {
				ref, ok := en[key]
				if !ok {
					t.Errorf("%s/locales/%s.yaml: %q is not a message of the catalogue", rel, loc, key)
					continue
				}
				if !slices.Equal(sortedPlaceholders(ref), sortedPlaceholders(s)) {
					t.Errorf("%s/locales/%s.yaml: %q has placeholders %v, English %v", rel, loc, key, sortedPlaceholders(s), sortedPlaceholders(ref))
				}
				rv, _ := verbs(ref)
				sv, indexed := verbs(s)
				if !indexed && !slices.Equal(rv, sv) {
					t.Errorf("%s/locales/%s.yaml: %q has the verbs %v, English %v (name them by index to reorder)", rel, loc, key, sv, rv)
				}
				if strings.HasPrefix(ref, " ") != strings.HasPrefix(s, " ") || strings.HasSuffix(ref, " ") != strings.HasSuffix(s, " ") {
					t.Errorf("%s/locales/%s.yaml: %q: the English text's leading or trailing space joins it with another text", rel, loc, key)
				}
			}
		}
		locales := slices.Sorted(func(yield func(string) bool) {
			for l := range got {
				if !yield(l) {
					return
				}
			}
		})
		for _, l := range gatedLocales {
			if !slices.Contains(locales, l) {
				locales = append(locales, l)
			}
		}
		for _, loc := range locales {
			n := 0
			for key := range en {
				if _, ok := got[loc][key]; ok {
					n++
				}
			}
			total[loc] += len(en)
			have[loc] += n
			share := float64(n) / float64(len(en))
			if slices.Contains(gatedLocales, loc) && share < overlayGate {
				t.Errorf("%s: %s has %d of %d messages (%.0f %%, at least %.0f %% needed)", rel, loc, n, len(en), 100*share, 100*overlayGate)
			}
		}
	}
	for loc, n := range total {
		t.Logf("keyed catalogues: %s %d of %d messages (%.1f %%)", loc, have[loc], n, 100*float64(have[loc])/float64(n))
	}
}
