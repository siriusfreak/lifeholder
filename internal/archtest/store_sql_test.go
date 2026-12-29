package archtest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// storeSQLModules are the modules whose SQL lives only in their store (ARCH §4.2, be-Q04): the
// tax core and the tax modules cut out of it (§4.3). Further modules join when they move to proto.
var storeSQLModules = []string{"tax", "taxworkroom", "taxbescheid", "taxunterhalt", "taxtrips", "taxinsurance", "taxextras", "taxpurchases"}

// storeSQLPending names files that may still hold SQL outside a store file while they are moved.
// It is empty: every statement of the tax modules lives in a store file. It stays for the next
// module that joins storeSQLModules with its SQL still spread.
var storeSQLPending = map[string]bool{}

// sqlLiteral matches a string literal that is a statement (an upper-case keyword first).
var sqlLiteral = regexp.MustCompile(`^\s*(SELECT|INSERT\s+INTO|UPDATE\s+\w+\s+SET|DELETE\s+FROM|WITH\s+\w+\s+AS)\b`)

// dbCalls are the pgx calls that run SQL.
var dbCalls = []string{"Query", "QueryRow", "Exec", "SendBatch", "CopyFrom"}

// isStoreFile reports whether a file may hold SQL: store*.go or anything under a store/ folder.
func isStoreFile(rel string) bool {
	return strings.HasPrefix(filepath.Base(rel), "store") || slices.Contains(strings.Split(filepath.Dir(rel), "/"), "store")
}

// sqlUses lists the SQL literals and pgx calls of a Go source.
func sqlUses(t *testing.T, fset *token.FileSet, path string) []string {
	t.Helper()
	f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.BasicLit:
			if n.Kind != token.STRING {
				return true
			}
			if s, err := strconv.Unquote(n.Value); err == nil && sqlLiteral.MatchString(s) {
				out = append(out, fset.Position(n.Pos()).String()+": SQL literal")
			}
		case *ast.CallExpr:
			if sel, ok := n.Fun.(*ast.SelectorExpr); ok && slices.Contains(dbCalls, sel.Sel.Name) && len(n.Args) >= 2 {
				out = append(out, fset.Position(n.Pos()).String()+": "+sel.Sel.Name+" call")
			}
		}
		return true
	})
	return out
}

// TestSQLOnlyInStore: SQL literals and Query/Exec calls only in a module's store files (be-Q04).
func TestSQLOnlyInStore(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	pending := map[string]bool{}
	for _, m := range storeSQLModules {
		dir := filepath.Join(root, "internal", m)
		err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "api" || d.Name() == "testdata" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			rel, _ := filepath.Rel(filepath.Join(root, "internal"), path)
			if isStoreFile(rel) {
				return nil
			}
			uses := sqlUses(t, fset, path)
			if storeSQLPending[rel] {
				if len(uses) == 0 {
					t.Errorf("%s has no SQL any more: remove it from storeSQLPending", rel)
				}
				pending[rel] = true
				return nil
			}
			for _, u := range uses {
				t.Errorf("%s (move it to a store*.go file)", u)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for f := range storeSQLPending {
		if !pending[f] {
			t.Errorf("storeSQLPending names %s, which does not exist", f)
		}
	}
}

func TestSQLRules(t *testing.T) {
	for s, want := range map[string]bool{
		"SELECT id FROM t":                     true,
		"\n\t\tINSERT INTO t (a) VALUES ($1)":  true,
		"UPDATE tax_items SET status = $1":     true,
		"DELETE FROM t WHERE id = $1":          true,
		"WITH x AS (SELECT 1) SELECT * FROM x": true,
		"Update the year":                      false,
		"select the option":                    false,
		"DELETE":                               false,
	} {
		if got := sqlLiteral.MatchString(s); got != want {
			t.Errorf("%q: %v, want %v", s, got, want)
		}
	}
	for rel, want := range map[string]bool{
		"tax/store.go": true, "tax/store_items_ext.go": true, "taxtrips/store/trips.go": true,
		"tax/trips_store.go": false, "tax/service.go": false,
	} {
		if got := isStoreFile(rel); got != want {
			t.Errorf("%s: %v, want %v", rel, got, want)
		}
	}
}
