package archtest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The coverage of the server texts (ADR 0009 §2, §6): every i18n literal of the server, a Text, a
// Variants or an entry of a catalogue's Messages, has an English text, and a Russian one while
// Russian is maintained. A plural form English or Russian does not use (#zero, #two, #few, #many)
// is exempt. The other locales are reported, not required.

var i18nImport = modulePrefix + "sdk/i18n"

// requiredLocales are the locale constants every literal needs.
var requiredLocales = []string{"EN", "RU"}

// localeConsts are the i18n package's locale constants.
var localeConsts = map[string]bool{"EN": true, "RU": true, "DE": true}

// pluralExempt are the plural forms a language may lack.
var pluralExempt = []string{"#zero", "#two", "#few", "#many"}

type i18nLiteral struct {
	pos     string
	locales []string
}

// i18nLiterals finds the i18n literals of a file: composite literals whose keys are the locale
// constants (i18n.EN in other packages, EN in the i18n package itself). exempt are literals that
// are a plural form's entry of a Messages literal.
func i18nLiterals(fset *token.FileSet, f *ast.File, self bool) []i18nLiteral {
	name := ""
	for _, imp := range f.Imports {
		if p, _ := strconv.Unquote(imp.Path.Value); p == i18nImport {
			name = "i18n"
			if imp.Name != nil {
				name = imp.Name.Name
			}
		}
	}
	if name == "" && !self {
		return nil
	}
	locale := func(k ast.Expr) (string, bool) {
		switch k := k.(type) {
		case *ast.SelectorExpr:
			if x, ok := k.X.(*ast.Ident); ok && x.Name == name && localeConsts[k.Sel.Name] {
				return k.Sel.Name, true
			}
		case *ast.Ident:
			if self && localeConsts[k.Name] {
				return k.Name, true
			}
		}
		return "", false
	}
	exempt := map[*ast.CompositeLit]bool{}
	var out []i18nLiteral
	ast.Inspect(f, func(n ast.Node) bool {
		lit, ok := n.(*ast.CompositeLit)
		if !ok || len(lit.Elts) == 0 {
			return true
		}
		// A Messages literal: note its plural-form entries.
		for _, e := range lit.Elts {
			kv, ok := e.(*ast.KeyValueExpr)
			if !ok {
				break
			}
			if k := stringKey(kv.Key); k != "" && slices.ContainsFunc(pluralExempt, func(s string) bool { return strings.HasSuffix(k, s) }) {
				if v, ok := kv.Value.(*ast.CompositeLit); ok {
					exempt[v] = true
				}
			}
		}
		if exempt[lit] {
			return true
		}
		var locales []string
		for _, e := range lit.Elts {
			kv, ok := e.(*ast.KeyValueExpr)
			if !ok {
				return true
			}
			l, ok := locale(kv.Key)
			if !ok {
				return true
			}
			locales = append(locales, l)
		}
		out = append(out, i18nLiteral{pos: fset.Position(lit.Pos()).String(), locales: locales})
		return true
	})
	return out
}

// stringKey is the value of a string-literal key, or a "x" + "#few" concatenation's end.
func stringKey(e ast.Expr) string {
	switch e := e.(type) {
	case *ast.BasicLit:
		if e.Kind == token.STRING {
			s, _ := strconv.Unquote(e.Value)
			return s
		}
	case *ast.BinaryExpr:
		if e.Op == token.ADD {
			return stringKey(e.Y)
		}
	}
	return ""
}

func TestServerTextsCoverage(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	total := 0
	others := map[string]int{}
	for _, top := range []string{"internal", "cmd", "server", "packs", "sdk"} { // packs: pension and health since K12; server since F9; sdk since F10
		err := filepath.WalkDir(filepath.Join(root, top), func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "testdata" || d.Name() == "gen" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			self := strings.HasSuffix(filepath.ToSlash(filepath.Dir(path)), "/sdk/i18n")
			for _, l := range i18nLiterals(fset, f, self) {
				total++
				for _, req := range requiredLocales {
					if !slices.Contains(l.locales, req) {
						rel, _ := filepath.Rel(root, l.pos)
						t.Errorf("%s: a text without %s (ADR 0009 §6: en always, ru while it is maintained)", rel, strings.ToLower(req))
					}
				}
				for _, loc := range l.locales {
					if !slices.Contains(requiredLocales, loc) {
						others[loc]++
					}
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if total == 0 {
		t.Fatal("no i18n literal found: the scan is broken")
	}
	for _, loc := range slices.Sorted(maps.Keys(others)) {
		t.Logf("%s: %d of %d server texts (%.0f %%)", strings.ToLower(loc), others[loc], total, 100*float64(others[loc])/float64(total))
	}
}

// TestI18nLiterals pins the scan: what counts as an i18n literal and what is exempt.
func TestI18nLiterals(t *testing.T) {
	src := `package p

import "github.com/siriusfreak/lifeholder/sdk/i18n"

var a = i18n.Text{i18n.EN: "a", i18n.RU: "а"}
var b = i18n.Messages{
	"k":       {i18n.EN: "x"},
	"n#other": {i18n.EN: "{n} days", i18n.RU: "{n} дня"},
	"n#few":   {i18n.RU: "{n} дня"},
}
var c = map[string]int{"x": 1}
var d = i18n.Text{i18n.DE: "nur deutsch"}
`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "p.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, l := range i18nLiterals(fset, f, false) {
		got = append(got, strings.Join(l.locales, ","))
	}
	if want := []string{"EN,RU", "EN", "EN,RU", "DE"}; !slices.Equal(got, want) {
		t.Errorf("literals = %v, want %v", got, want)
	}
}
