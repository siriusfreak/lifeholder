package archtest

import (
	"go/build/constraint"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestNoPrivateOverlay keeps the build-tag overlay from coming back (ADR 0010 §2 steps 2-3, R2
// wave 7c, O2b): a deployment's own adapters are plugins of a distribution, a Go module of its own
// that requires this one, and the public tree has no private/ directory, no Go file built only
// with the tag private and no import of <module>/private. The official binary composes the same
// units with or without any tag.
func TestNoPrivateOverlay(t *testing.T) {
	root := filepath.Join("..", "..")
	if _, err := os.Stat(filepath.Join(root, "private")); err == nil {
		t.Error("private/ exists again: a deployment's own adapters belong in its distribution (ADR 0010 §1)")
	}
	privatePath := modulePrefix + "private"
	files := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if n := d.Name(); n == "node_modules" || n == ".git" || n == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		files++
		rel, _ := filepath.Rel(root, path)
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly|parser.ParseComments)
		if err != nil {
			return err
		}
		for _, is := range f.Imports {
			if p, _ := strconv.Unquote(is.Path.Value); p == privatePath || strings.HasPrefix(p, privatePath+"/") {
				t.Errorf("%s imports %s: the overlay is a distribution's plugins now (ADR 0010 §1)", rel, p)
			}
		}
		for _, cg := range f.Comments {
			if cg.Pos() >= f.Package {
				break
			}
			for _, c := range cg.List {
				expr, err := constraint.Parse(c.Text)
				if err != nil {
					continue
				}
				if namesTag(expr, "private") {
					t.Errorf("%s: a build constraint on the tag private (%s): the tag is gone (ADR 0010 §2 step 3)", rel, c.Text)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if files < 100 {
		t.Fatalf("found only %d Go files: the rule checks nothing", files)
	}
}

// namesTag reports whether the build constraint x mentions tag anywhere.
func namesTag(x constraint.Expr, tag string) bool {
	switch x := x.(type) {
	case *constraint.TagExpr:
		return x.Tag == tag
	case *constraint.NotExpr:
		return namesTag(x.X, tag)
	case *constraint.AndExpr:
		return namesTag(x.X, tag) || namesTag(x.Y, tag)
	case *constraint.OrExpr:
		return namesTag(x.X, tag) || namesTag(x.Y, tag)
	}
	return false
}
