package archtest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Tax units (ADR 0006 §4, roadmap T8): who files together is the year's tax unit, derived from the
// household's relationships, never the number of persons. In the tax core and the packs' tax code
// no comparison len(…persons) == 2 or < 2 and no index …persons[1] may stand in for "a married
// couple" or "the spouse": the code reads Unit.Couple() and the members' roles (internal/tax/units.go).
// A count used as a count (len(persons) > 1, == 1, == 0) stays allowed.

// taxUnitDirs are the trees the rule covers; packs/<id>/tax is matched for every pack.
var taxUnitDirs = []string{"internal/tax"}

func TestTaxUnitsNotMemberCounts(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	dirs := append([]string(nil), taxUnitDirs...)
	if packs, err := os.ReadDir(filepath.Join(root, "packs")); err == nil {
		for _, p := range packs {
			if p.IsDir() {
				dirs = append(dirs, filepath.Join("packs", p.Name(), "tax"))
			}
		}
	}
	fset := token.NewFileSet()
	checked := 0
	for _, dir := range dirs {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d os.DirEntry, err error) error {
			if os.IsNotExist(err) {
				return filepath.SkipDir
			}
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "testdata" {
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
			checked++
			for _, p := range memberCountUses(fset, f) {
				t.Errorf("%s: the member count stands in for the tax unit; read Unit.Couple() and the members' roles (internal/tax/units.go)", p)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if checked == 0 {
		t.Fatal("no file checked: internal/tax moved?")
	}
}

// memberCountUses lists the positions of len(…persons) == 2, len(…persons) < 2 (either side) and
// …persons[1] in f.
func memberCountUses(fset *token.FileSet, f *ast.File) []string {
	var out []string
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.BinaryExpr:
			switch {
			case isPersonsLen(n.X) && isIntLit(n.Y, "2") && (n.Op == token.EQL || n.Op == token.LSS),
				isPersonsLen(n.Y) && isIntLit(n.X, "2") && (n.Op == token.EQL || n.Op == token.GTR):
				out = append(out, fset.Position(n.Pos()).String())
			}
		case *ast.IndexExpr:
			if isPersonsExpr(n.X) && isIntLit(n.Index, "1") {
				out = append(out, fset.Position(n.Pos()).String())
			}
		}
		return true
	})
	return out
}

func isPersonsLen(e ast.Expr) bool {
	c, ok := e.(*ast.CallExpr)
	if !ok || len(c.Args) != 1 {
		return false
	}
	if id, ok := c.Fun.(*ast.Ident); !ok || id.Name != "len" {
		return false
	}
	return isPersonsExpr(c.Args[0])
}

// isPersonsExpr reports an identifier or field named persons or Persons (c.Persons, in.Persons,
// persons).
func isPersonsExpr(e ast.Expr) bool {
	switch x := e.(type) {
	case *ast.Ident:
		return strings.EqualFold(x.Name, "persons")
	case *ast.SelectorExpr:
		return strings.EqualFold(x.Sel.Name, "persons")
	}
	return false
}

func isIntLit(e ast.Expr, v string) bool {
	l, ok := e.(*ast.BasicLit)
	return ok && l.Kind == token.INT && l.Value == v
}

// TestMemberCountUsesFinds: the rule sees the forms the German code used before units, and leaves
// counts alone.
func TestMemberCountUsesFinds(t *testing.T) {
	src := `package x
func f(c ctx, in input, persons []int) {
	_ = len(in.Persons) == 2
	_ = len(c.Persons) < 2
	_ = 2 == len(persons)
	_ = c.Persons[1]
	_ = len(in.Persons) > 1
	_ = len(persons) == 1
	_ = c.Persons[0]
}`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "x.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := memberCountUses(fset, f); len(got) != 4 {
		t.Errorf("found %d uses, want 4: %v", len(got), got)
	}
}
