package apperr

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// apiCode is one error code the HTTP API can answer with, found in the source.
type apiCode struct {
	Code   string
	Status string // http.StatusXxx name without the prefix, "" when not a literal status
	At     string // file:line
}

// dynamicCodes expands codes built at run time ("hibob_" + he.Code) into the values they can take.
// Each family names the constants its suffix comes from, read from the source too, so a new
// suffix constant is picked up (and must then be in the catalogue).
var dynamicCodes = map[string]struct {
	dir, constPrefix string
}{
	"hibob_": {dir: "sdk/ports/calendar", constPrefix: "HiBob"}, // the time-off kit (roadmap F10b)
}

// repoRoot is the repository's root (the core module's), two levels above this package since the
// flip (roadmap F10). The scan reads the core's sources: a check of the core's catalogue that
// lives with the catalogue.
func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("no go.mod at %s: %v", root, err)
	}
	return root
}

// scanAPICodes finds every problem code the handlers under internal/, cmd/, server/, packs/ and sdk/
// write: the code argument of apicommon.NewProblem and of each function or closure with a
// `code string` parameter (the 43 per-module mappers are such closures: p(status, code, detail)), every
// `http.StatusXxx, "code"` argument pair, and the Code of apicommon.FieldError literals. A code
// argument that is neither a literal, a known dynamic family nor a pass-through `code` parameter
// is reported in unknown, so a new way of building codes cannot slip past the catalogue.
func scanAPICodes(t *testing.T, root string) (codes []apiCode, unknown []string) {
	t.Helper()
	dirs := map[string][]string{}
	for _, top := range []string{"internal", "cmd", "server", "packs", "sdk"} { // packs: pension and health since K12; server since F9; sdk since F10
		err := filepath.WalkDir(filepath.Join(root, top), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "testdata" || d.Name() == "node_modules" {
					return filepath.SkipDir
				}
				return nil
			}
			name := d.Name()
			if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") || name == "gen.go" {
				return nil
			}
			dirs[filepath.Dir(path)] = append(dirs[filepath.Dir(path)], path)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	fset := token.NewFileSet()
	at := func(n ast.Node) string {
		p := fset.Position(n.Pos())
		rel, _ := filepath.Rel(root, p.Filename)
		return fmt.Sprintf("%s:%d", rel, p.Line)
	}
	parsed := map[string][]*ast.File{}
	for dir, files := range dirs {
		for _, f := range files {
			af, err := parser.ParseFile(fset, f, nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			parsed[dir] = append(parsed[dir], af)
		}
	}
	// Functions with a `code string` parameter that build a problem from it: per package, and the
	// exported ones (httpx.WriteProblem) for calls from other packages too.
	exported := map[string]int{"NewProblem": 1}
	pkgFuncs := map[string]map[string]int{}
	for dir, files := range parsed {
		pkgFuncs[dir] = map[string]int{"NewProblem": 1}
		for _, af := range files {
			for _, d := range af.Decls {
				if fd, ok := d.(*ast.FuncDecl); ok && fd.Recv == nil && fd.Body != nil {
					if i := codeParam(fd.Type); i >= 0 && buildsProblem(fd.Body, pkgFuncs[dir]) {
						pkgFuncs[dir][fd.Name.Name] = i
						if fd.Name.IsExported() {
							exported[fd.Name.Name] = i
						}
					}
				}
			}
		}
	}
	for dir, files := range parsed {
		for _, af := range files {
			for _, d := range af.Decls {
				fd, ok := d.(*ast.FuncDecl)
				if !ok || fd.Body == nil {
					continue
				}
				// Closures such as p := func(status int, code, detail string) live in their
				// function only: the same name means something else elsewhere.
				codeArg := maps.Clone(pkgFuncs[dir])
				ast.Inspect(fd.Body, func(n ast.Node) bool {
					if as, ok := n.(*ast.AssignStmt); ok {
						for i, rhs := range as.Rhs {
							fl, ok := rhs.(*ast.FuncLit)
							if !ok || i >= len(as.Lhs) {
								continue
							}
							if id, ok := as.Lhs[i].(*ast.Ident); ok {
								if j := codeParam(fl.Type); j >= 0 && buildsProblem(fl.Body, pkgFuncs[dir]) {
									codeArg[id.Name] = j
								}
							}
						}
					}
					return true
				})
				ast.Inspect(fd.Body, func(n ast.Node) bool {
					switch x := n.(type) {
					case *ast.CallExpr:
						seen := -1
						i, known := -1, false
						switch f := x.Fun.(type) {
						case *ast.Ident:
							i, known = codeArg[f.Name]
						case *ast.SelectorExpr:
							if _, pkg := f.X.(*ast.Ident); pkg {
								i, known = exported[f.Sel.Name]
							}
						}
						{
							if known && i < len(x.Args) {
								seen = i
								c, bad := codeAt(t, root, x.Args, i, at)
								codes = append(codes, c...)
								unknown = append(unknown, bad...)
							}
						}
						for i := 0; i+1 < len(x.Args); i++ {
							if i+1 == seen || statusName(x.Args, i) == "" {
								continue
							}
							if lit, ok := x.Args[i+1].(*ast.BasicLit); ok && lit.Kind == token.STRING {
								codes = append(codes, apiCode{unquote(t, lit), statusName(x.Args, i), at(lit)})
							}
						}
					case *ast.CompositeLit:
						if typeName(x.Type) != "FieldError" {
							return true
						}
						for _, el := range x.Elts {
							kv, ok := el.(*ast.KeyValueExpr)
							if !ok || typeName(kv.Key) != "Code" {
								continue
							}
							call, ok := kv.Value.(*ast.CallExpr)
							if !ok || len(call.Args) != 1 {
								unknown = append(unknown, at(kv.Value))
								continue
							}
							lit, ok := call.Args[0].(*ast.BasicLit)
							if !ok {
								unknown = append(unknown, at(kv.Value))
								continue
							}
							codes = append(codes, apiCode{unquote(t, lit), "", at(lit)})
						}
					}
					return true
				})
			}
		}
	}
	sort.Slice(codes, func(i, j int) bool {
		if codes[i].Code != codes[j].Code {
			return codes[i].Code < codes[j].Code
		}
		return codes[i].At < codes[j].At
	})
	sort.Strings(unknown)
	return codes, unknown
}

// codeParam is the index of a `code string` parameter, or -1.
func codeParam(ft *ast.FuncType) int {
	i := 0
	for _, f := range ft.Params.List {
		typ, _ := f.Type.(*ast.Ident)
		for _, n := range f.Names {
			if n.Name == "code" && typ != nil && typ.Name == "string" {
				return i
			}
			i++
		}
		if len(f.Names) == 0 {
			i++
		}
	}
	return -1
}

// typeName is the last identifier of a type or key: FieldError for apicommon.FieldError.
func typeName(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.Ident:
		return x.Name
	case *ast.SelectorExpr:
		return x.Sel.Name
	}
	return ""
}

// buildsProblem reports whether body calls apicommon.NewProblem or one of the package's funcs.
func buildsProblem(body *ast.BlockStmt, funcs map[string]int) bool {
	found := false
	ast.Inspect(body, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok {
			switch f := call.Fun.(type) {
			case *ast.SelectorExpr:
				found = f.Sel.Name == "NewProblem"
			case *ast.Ident:
				_, found = funcs[f.Name]
			}
		}
		return !found
	})
	return found
}

// codeAt reads the code argument args[i] of a problem constructor.
func codeAt(t *testing.T, root string, args []ast.Expr, i int, at func(ast.Node) string) (codes []apiCode, unknown []string) {
	t.Helper()
	switch a := args[i].(type) {
	case *ast.BasicLit:
		return []apiCode{{unquote(t, a), statusName(args, i-1), at(a)}}, nil
	case *ast.BinaryExpr:
		lit, ok := a.X.(*ast.BasicLit)
		if !ok || a.Op != token.ADD {
			return nil, []string{at(a)}
		}
		prefix := unquote(t, lit)
		fam, known := dynamicCodes[prefix]
		if !known {
			return nil, []string{at(a)}
		}
		for _, suffix := range stringConsts(t, filepath.Join(root, fam.dir), fam.constPrefix) {
			codes = append(codes, apiCode{prefix + suffix, statusName(args, i-1), at(a)})
		}
		return codes, nil
	case *ast.Ident:
		if a.Name == "code" { // a constructor passing its own code parameter on
			return nil, nil
		}
	}
	return nil, []string{at(args[i])}
}

// statusName is "NotFound" when args[i] is http.StatusNotFound, else "".
func statusName(args []ast.Expr, i int) string {
	if i < 0 || i >= len(args) {
		return ""
	}
	sel, ok := args[i].(*ast.SelectorExpr)
	if !ok {
		return ""
	}
	pkg, ok := sel.X.(*ast.Ident)
	if !ok || pkg.Name != "http" || !strings.HasPrefix(sel.Sel.Name, "Status") {
		return ""
	}
	return strings.TrimPrefix(sel.Sel.Name, "Status")
}

func unquote(t *testing.T, lit *ast.BasicLit) string {
	t.Helper()
	s, err := strconv.Unquote(lit.Value)
	if err != nil {
		t.Fatalf("%s: %v", lit.Value, err)
	}
	return s
}

// stringConsts are the values of the string constants in dir whose names start with prefix.
func stringConsts(t *testing.T, dir, prefix string) []string {
	t.Helper()
	fset := token.NewFileSet()
	pkgs, err := parser.ParseDir(fset, dir, func(fi fs.FileInfo) bool { return !strings.HasSuffix(fi.Name(), "_test.go") }, 0)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, p := range pkgs {
		for _, f := range p.Files {
			for _, d := range f.Decls {
				gd, ok := d.(*ast.GenDecl)
				if !ok || gd.Tok != token.CONST {
					continue
				}
				for _, s := range gd.Specs {
					vs := s.(*ast.ValueSpec)
					for i, n := range vs.Names {
						if !strings.HasPrefix(n.Name, prefix) || i >= len(vs.Values) {
							continue
						}
						if lit, ok := vs.Values[i].(*ast.BasicLit); ok && lit.Kind == token.STRING {
							out = append(out, unquote(t, lit))
						}
					}
				}
			}
		}
	}
	sort.Strings(out)
	if len(out) == 0 {
		t.Fatalf("no %s* string constants in %s", prefix, dir)
	}
	return out
}
