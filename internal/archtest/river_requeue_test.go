package archtest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// requeueOK marks an insert of the worker's own args that is meant to collapse into the running
// job; the comment sits on the line of the literal or the line above, with the reason after it.
const requeueOK = "archtest:requeue-ok"

// A worker that queues its own kind with the args it runs with («the next batch», «more», a
// cursor kept in the database) while it is still running collapses into itself: every unique
// job here lists «running» in ByState (TestRiverUniqueByStateHasRequiredStates), so River drops
// the follow-up and the chain stops after one batch (mail.reparse_nested and mail.workday_scan on
// 2026-11-22). The follow-up must differ in its args (a round, a page, a Rerun slot) or the job
// snoozes instead.
//
// Heuristic, per package: functions reachable from a Work method (by name, within the package)
// that pass a literal of the worker's own args type to an Insert* call, or put one into
// InsertManyParams.Args, where every field set is ScopedArgs or a copy of the same field
// (x.Field). A function that also inserts a variant setting a field that changes (the Rerun
// helper: plain first, the follow-up when it collapsed into a running job) passes.
func TestWorkerDoesNotRequeueItsOwnArgs(t *testing.T) {
	dirs := map[string][]string{}
	// The core, the packs' modules (pension and health live in packs/de since K12) and the SDK (the
	// platform's code since F10).
	for _, tree := range []string{"internal", "packs", "sdk"} {
		err := filepath.WalkDir(filepath.Join("..", "..", tree), func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			dirs[filepath.Dir(path)] = append(dirs[filepath.Dir(path)], path)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	var found []string
	for _, files := range dirs {
		found = append(found, requeuesInPackage(t, files)...)
	}
	sort.Strings(found)
	for _, f := range found {
		t.Error(f)
	}
}

// The heuristic flags the pattern and passes its fixes.
func TestRequeueHeuristic(t *testing.T) {
	src := `package p

type ScanArgs struct{ ScopedArgs; Round int; Rerun bool }

func (w *ScanWorker) Work(ctx context.Context, job *river.Job[ScanArgs]) error {
	w.more(ctx, job)
	w.next(ctx, job)
	w.allowed(ctx, job)
	return river.JobSnooze(time.Second)
}

func (w *ScanWorker) more(ctx context.Context, job *river.Job[ScanArgs]) {
	_, _ = w.ins.InsertTx(ctx, tx, ScanArgs{ScopedArgs: job.Args.ScopedArgs}, nil)
	params := []river.InsertManyParams{{Args: ScanArgs{ScopedArgs: job.Args.ScopedArgs, Round: job.Args.Round}}}
	_, _ = w.ins.InsertManyTx(ctx, tx, params)
	queue(ctx)
}

func (w *ScanWorker) next(ctx context.Context, job *river.Job[ScanArgs]) {
	_, _ = w.ins.InsertTx(ctx, tx, ScanArgs{ScopedArgs: job.Args.ScopedArgs, Round: job.Args.Round + 1}, nil)
}

func (w *ScanWorker) allowed(ctx context.Context, job *river.Job[ScanArgs]) {
	// archtest:requeue-ok the test says so
	_, _ = w.ins.InsertTx(ctx, tx, ScanArgs{ScopedArgs: job.Args.ScopedArgs}, nil)
}

func queue(ctx context.Context) {
	res, _ := ins.InsertTx(ctx, tx, ScanArgs{ScopedArgs: s}, nil)
	if dup(res) {
		_, _ = ins.InsertTx(ctx, tx, ScanArgs{ScopedArgs: s, Rerun: true}, nil)
	}
}

func unrelated() { _, _ = ins.InsertTx(ctx, tx, ScanArgs{ScopedArgs: s}, nil) }
`
	dir := t.TempDir()
	path := filepath.Join(dir, "p.go")
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	got := requeuesInPackage(t, []string{path})
	if len(got) != 2 || !strings.Contains(got[0], "p.go:13:") || !strings.Contains(got[1], "p.go:14:") {
		t.Fatalf("flagged %q, want the two literals of more", got)
	}
}

var insertCalls = map[string]bool{"Insert": true, "InsertTx": true, "InsertMany": true, "InsertManyTx": true,
	"InsertManyFast": true, "InsertManyFastTx": true}

func requeuesInPackage(t *testing.T, files []string) []string {
	t.Helper()
	fset := token.NewFileSet()
	type fn struct {
		decl  *ast.FuncDecl
		names map[string]bool
	}
	byName := map[string][]*fn{}
	var all []*fn
	allowed := map[string]bool{} // file:line of a requeueOK comment
	for _, path := range files {
		f, err := parser.ParseFile(fset, path, nil, parser.ParseComments)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		for _, cg := range f.Comments {
			for _, c := range cg.List {
				if strings.Contains(c.Text, requeueOK) {
					p := fset.Position(c.Pos())
					allowed[p.Filename+":"+strconv.Itoa(p.Line)] = true
				}
			}
		}
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			x := &fn{decl: fd, names: map[string]bool{}}
			// Callees by name: what is called, and functions passed as values (callbacks).
			name := func(e ast.Expr) {
				switch c := e.(type) {
				case *ast.Ident:
					x.names[c.Name] = true
				case *ast.SelectorExpr:
					x.names[c.Sel.Name] = true
				case *ast.IndexExpr: // a generic call f[T](...)
					if id, ok := c.X.(*ast.Ident); ok {
						x.names[id.Name] = true
					}
				}
			}
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				if c, ok := n.(*ast.CallExpr); ok {
					name(c.Fun)
					for _, a := range c.Args {
						name(a)
					}
				}
				return true
			})
			byName[fd.Name.Name] = append(byName[fd.Name.Name], x)
			all = append(all, x)
		}
	}
	var out []string
	seenLit := map[token.Pos]bool{}
	for _, w := range all {
		argsT := workArgsType(w.decl)
		if argsT == "" {
			continue
		}
		from := map[*fn]*fn{w: nil} // reached, and from where
		queue := []*fn{w}
		for len(queue) > 0 {
			c := queue[0]
			queue = queue[1:]
			for name := range c.names {
				if name == "Work" {
					continue
				}
				for _, g := range byName[name] {
					if _, ok := from[g]; !ok {
						from[g] = c
						queue = append(queue, g)
					}
				}
			}
		}
		for g := range from {
			var same []*ast.CompositeLit
			variant := false
			for _, lit := range insertedLiterals(g.decl.Body, argsT) {
				if changesArgs(lit) {
					variant = true
				} else {
					same = append(same, lit)
				}
			}
			if variant {
				continue
			}
			for _, lit := range same {
				p := fset.Position(lit.Pos())
				if seenLit[lit.Pos()] || allowed[p.Filename+":"+strconv.Itoa(p.Line)] || allowed[p.Filename+":"+strconv.Itoa(p.Line-1)] {
					continue
				}
				seenLit[lit.Pos()] = true
				var path []string
				for c := g; c != nil; c = from[c] {
					path = append([]string{funcName(c.decl)}, path...)
				}
				out = append(out, p.String()+": "+argsT+" is queued with the args of the running job ("+
					strings.Join(path, " → ")+"); River drops it as a duplicate. Change a field per round, snooze, or mark it «// "+
					requeueOK+" <reason>»")
			}
		}
	}
	return out
}

// workArgsType is T of a method Work(ctx, *river.Job[T]).
func workArgsType(fd *ast.FuncDecl) string {
	if fd.Recv == nil || fd.Name.Name != "Work" || len(fd.Type.Params.List) == 0 {
		return ""
	}
	pt := fd.Type.Params.List[len(fd.Type.Params.List)-1].Type
	if st, ok := pt.(*ast.StarExpr); ok {
		pt = st.X
	}
	ix, ok := pt.(*ast.IndexExpr)
	if !ok {
		return ""
	}
	if sel, ok := ix.X.(*ast.SelectorExpr); !ok || sel.Sel.Name != "Job" {
		return ""
	}
	id, ok := ix.Index.(*ast.Ident)
	if !ok {
		return ""
	}
	return id.Name
}

// insertedLiterals are the literals of type argsT inside the arguments of an Insert* call or in
// an InsertManyParams{Args: ...}.
func insertedLiterals(body *ast.BlockStmt, argsT string) []*ast.CompositeLit {
	var out []*ast.CompositeLit
	collect := func(e ast.Node) {
		ast.Inspect(e, func(n ast.Node) bool {
			if lit, ok := n.(*ast.CompositeLit); ok {
				if id, ok := lit.Type.(*ast.Ident); ok && id.Name == argsT {
					out = append(out, lit)
					return false
				}
			}
			return true
		})
	}
	ast.Inspect(body, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.CallExpr:
			if sel, ok := x.Fun.(*ast.SelectorExpr); ok && insertCalls[sel.Sel.Name] {
				for _, a := range x.Args {
					collect(a)
				}
				return false
			}
		case *ast.CompositeLit:
			params := func(lit *ast.CompositeLit) {
				for _, e := range lit.Elts {
					if kv, ok := e.(*ast.KeyValueExpr); ok {
						if k, ok := kv.Key.(*ast.Ident); ok && k.Name == "Args" {
							collect(kv.Value)
						}
					}
				}
			}
			if isInsertManyParams(x.Type) {
				params(x)
				return false
			}
			if at, ok := x.Type.(*ast.ArrayType); ok && isInsertManyParams(at.Elt) {
				for _, e := range x.Elts { // []river.InsertManyParams{{Args: ...}}
					if lit, ok := e.(*ast.CompositeLit); ok {
						params(lit)
					}
				}
				return false
			}
		}
		return true
	})
	return out
}

func isInsertManyParams(e ast.Expr) bool {
	switch t := e.(type) {
	case *ast.SelectorExpr:
		return t.Sel.Name == "InsertManyParams"
	case *ast.Ident:
		return t.Name == "InsertManyParams"
	}
	return false
}

// changesArgs: the literal sets a field other than ScopedArgs to something that is not a copy of
// the same field (x.Field).
func changesArgs(lit *ast.CompositeLit) bool {
	for _, e := range lit.Elts {
		kv, ok := e.(*ast.KeyValueExpr)
		if !ok {
			return true // positional: cannot tell
		}
		k, ok := kv.Key.(*ast.Ident)
		if !ok || k.Name == "ScopedArgs" {
			continue
		}
		if sel, ok := kv.Value.(*ast.SelectorExpr); ok && sel.Sel.Name == k.Name {
			continue
		}
		return true
	}
	return false
}

func funcName(fd *ast.FuncDecl) string {
	if fd.Recv == nil || len(fd.Recv.List) == 0 {
		return fd.Name.Name
	}
	t := fd.Recv.List[0].Type
	if s, ok := t.(*ast.StarExpr); ok {
		t = s.X
	}
	if id, ok := t.(*ast.Ident); ok {
		return id.Name + "." + fd.Name.Name
	}
	return fd.Name.Name
}
