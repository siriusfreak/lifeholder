package main

import (
	"bytes"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/imports"
)

// movedecls (sweep S7b, roadmap F10b) moves declarations of one package into another folder: the
// named package-level objects and everything of the package they reference (the closure: types
// with their methods, functions, variables, constants), file by file. Each source file's moved
// declarations go to a file of the same name in the destination (name_moved.go when the name is
// taken); what is left keeps its place, and a file left without declarations is removed. Imports
// are pruned and added (golang.org/x/tools/imports). Qualified references to the destination's
// own package (through Self, the import paths that alias it) lose their qualifier, and imports of
// a path in Rewrite are moved to its new path, so the moved code imports what the SDK may.
//
//	lhcodemod movedecls [-n] -from PKG -to DIR -names A,B,... [-self PATH,...] [-map OLD=NEW ...]
//
// A const block that uses iota or an implicit repetition moves whole. The run fails, writing
// nothing, when the package's other code uses an unexported object of the closure (export it or
// copy it first); the module's own aliases of the moved names are lhgen sdk's (kit facades).
// Tests are not moved: a test that reaches a moved unexported name fails to compile and is moved
// by hand.

// MoveOptions are a movedecls run.
type MoveOptions struct {
	Dir     string   // where go list runs (the module's root)
	From    string   // import path of the source package
	To      string   // destination folder (created when missing)
	Names   []string // the objects to move; their closure moves with them
	Self    []string // import paths whose qualified references in moved code become unqualified
	Rewrite []ImportMap
	// Copy are objects of the closure that the destination gets a copy of while the source keeps
	// its own (small unexported helpers both sides use, such as truncate).
	Copy []string
}

// MoveResult are the files a run writes and removes.
type MoveResult struct {
	Write  map[string][]byte
	Remove []string
	Moved  []string // the closure, by name
}

type declPart struct {
	from, to int // byte offsets in the source file
	text     string
}

// MoveDecls computes a run.
func MoveDecls(o MoveOptions) (*MoveResult, error) {
	cfg := &packages.Config{Mode: packages.LoadAllSyntax, Dir: o.Dir}
	pkgs, err := packages.Load(cfg, o.From)
	if err != nil {
		return nil, err
	}
	if len(pkgs) != 1 || len(pkgs[0].Errors) > 0 {
		return nil, fmt.Errorf("load %s: %v", o.From, pkgs[0].Errors)
	}
	p := pkgs[0]
	scope := p.Types.Scope()

	// Every top-level declaration node and the objects it declares.
	type node struct {
		file  int
		decl  ast.Decl
		spec  ast.Spec // nil: the whole declaration
		objs  []types.Object
		group *ast.GenDecl
	}
	var nodes []*node
	nodeOf := map[types.Object]*node{}
	methodsOf := map[types.Object][]*node{}
	for i, f := range p.Syntax {
		for _, d := range f.Decls {
			switch d := d.(type) {
			case *ast.FuncDecl:
				n := &node{file: i, decl: d}
				nodes = append(nodes, n)
				if d.Recv != nil {
					t := d.Recv.List[0].Type
					if s, ok := t.(*ast.StarExpr); ok {
						t = s.X
					}
					switch x := t.(type) {
					case *ast.IndexExpr:
						t = x.X
					case *ast.IndexListExpr:
						t = x.X
					}
					if id, ok := t.(*ast.Ident); ok {
						recv := scope.Lookup(id.Name)
						methodsOf[recv] = append(methodsOf[recv], n)
					}
					continue
				}
				o := p.TypesInfo.Defs[d.Name]
				n.objs = []types.Object{o}
				nodeOf[o] = n
			case *ast.GenDecl:
				if d.Tok == token.IMPORT {
					continue
				}
				atomic := d.Tok == token.CONST && constBlockAtomic(d)
				var blockNode *node
				if atomic {
					blockNode = &node{file: i, decl: d}
					nodes = append(nodes, blockNode)
				}
				for _, s := range d.Specs {
					n := blockNode
					if n == nil {
						n = &node{file: i, decl: d, spec: s, group: d}
						nodes = append(nodes, n)
					}
					switch s := s.(type) {
					case *ast.TypeSpec:
						o := p.TypesInfo.Defs[s.Name]
						n.objs = append(n.objs, o)
						nodeOf[o] = n
					case *ast.ValueSpec:
						for _, id := range s.Names {
							if o := p.TypesInfo.Defs[id]; o != nil {
								n.objs = append(n.objs, o)
								nodeOf[o] = n
							}
						}
					}
				}
			}
		}
	}

	// The closure, over declaration nodes.
	in := map[*node]bool{}
	var queue []*node
	add := func(o types.Object) {
		if n := nodeOf[o]; n != nil && !in[n] {
			in[n] = true
			queue = append(queue, n)
		}
	}
	for _, name := range o.Names {
		obj := scope.Lookup(name)
		if obj == nil {
			return nil, fmt.Errorf("%s has no %s", o.From, name)
		}
		add(obj)
	}
	refs := func(n ast.Node, visit func(types.Object)) {
		ast.Inspect(n, func(x ast.Node) bool {
			if id, ok := x.(*ast.Ident); ok {
				if obj := p.TypesInfo.Uses[id]; obj != nil && obj.Pkg() == p.Types && obj.Parent() == scope {
					visit(obj)
				}
			}
			return true
		})
	}
	for len(queue) > 0 {
		n := queue[0]
		queue = queue[1:]
		var target ast.Node = n.decl
		if n.spec != nil {
			target = n.spec
		}
		refs(target, add)
		for _, obj := range n.objs {
			for _, m := range methodsOf[obj] {
				if !in[m] {
					in[m] = true
					queue = append(queue, m)
				}
			}
		}
	}

	copied := map[*node]bool{}
	for _, name := range o.Copy {
		obj := scope.Lookup(name)
		if obj == nil || nodeOf[obj] == nil || !in[nodeOf[obj]] {
			return nil, fmt.Errorf("-copy %s: not in the closure", name)
		}
		copied[nodeOf[obj]] = true
	}

	// What stays may not use an unexported object that moves.
	var stuck []string
	for _, n := range nodes {
		if in[n] && !copied[n] {
			continue
		}
		var target ast.Node = n.decl
		if n.spec != nil {
			target = n.spec
		}
		refs(target, func(obj types.Object) {
			if m := nodeOf[obj]; m != nil && in[m] && !copied[m] && !obj.Exported() {
				stuck = append(stuck, fmt.Sprintf("%s (used by %s)", obj.Name(), p.Fset.Position(target.Pos())))
			}
		})
	}
	if len(stuck) > 0 {
		slices.Sort(stuck)
		return nil, fmt.Errorf("the rest of %s uses unexported names that would move:\n  %s", o.From,
			strings.Join(slices.Compact(stuck), "\n  "))
	}

	destPkg := filepath.Base(o.To)
	if existing, err := filepath.Glob(filepath.Join(o.To, "*.go")); err == nil {
		for _, f := range existing {
			if b, err := os.ReadFile(f); err == nil && !strings.HasSuffix(f, "_test.go") {
				if name := packageName(b); name != "" {
					destPkg = name
					break
				}
			}
		}
	}
	res := &MoveResult{Write: map[string][]byte{}}
	for _, n := range nodes {
		if in[n] {
			for _, obj := range n.objs {
				res.Moved = append(res.Moved, obj.Name())
			}
		}
	}
	slices.Sort(res.Moved)

	for i, f := range p.Syntax {
		path := p.CompiledGoFiles[i]
		src, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		tf := p.Fset.File(f.Pos())
		off := func(pos token.Pos) int { return tf.Offset(pos) }
		var moved []declPart
		groups := map[*ast.GenDecl][]*node{}
		for _, n := range nodes {
			if n.file != i || !in[n] {
				continue
			}
			if n.group != nil {
				groups[n.group] = append(groups[n.group], n)
				continue
			}
			start := n.decl.Pos()
			switch d := n.decl.(type) {
			case *ast.FuncDecl:
				if d.Doc != nil {
					start = d.Doc.Pos()
				}
			case *ast.GenDecl:
				if d.Doc != nil {
					start = d.Doc.Pos()
				}
			}
			part := declPart{from: off(start), to: off(n.decl.End())}
			if copied[n] {
				// Into the destination only: a removal of nothing.
				moved = append(moved, declPart{from: -1, text: string(src[part.from:part.to])})
				continue
			}
			moved = append(moved, part)
		}
		for g, ns := range groups {
			anyCopied := slices.ContainsFunc(ns, func(n *node) bool { return copied[n] })
			if len(ns) == len(g.Specs) && !anyCopied {
				start := g.Pos()
				if g.Doc != nil {
					start = g.Doc.Pos()
				}
				moved = append(moved, declPart{from: off(start), to: off(g.End())})
				continue
			}
			// Some specs of a group: each spec (with its comments) leaves the group, and goes into
			// a group of its own kind in the destination.
			// The group's comment goes with them too (it stays on the rest).
			var texts []string
			for _, n := range ns {
				from, to := specRange(n.spec)
				if !copied[n] {
					a, b := wholeLines(src, off(from), off(to))
					moved = append(moved, declPart{from: a, to: b, text: "-"})
				}
				texts = append(texts, string(src[off(from):off(to)]))
			}
			doc := ""
			if g.Doc != nil {
				doc = string(src[off(g.Doc.Pos()):off(g.Doc.End())]) + "\n"
			}
			moved = append(moved, declPart{from: -1, text: doc + g.Tok.String() + " (\n\t" + strings.Join(texts, "\n\t") + "\n)"})
		}
		if len(moved) == 0 {
			continue
		}
		sort.Slice(moved, func(a, b int) bool { return moved[a].from < moved[b].from })
		// The destination file: the moved text in the source's order.
		var body []string
		for _, m := range moved {
			switch {
			case m.from < 0:
				body = append(body, m.text)
			case m.text == "":
				body = append(body, string(src[m.from:m.to]))
			}
		}
		body = stripSelf(body, f, o.Self)
		var dst bytes.Buffer
		fmt.Fprintf(&dst, "package %s\n\n", destPkg)
		if len(f.Imports) > 0 {
			// The standard library, other modules, then this repository's packages: the groups of
			// this repository's files.
			groups := make([][]string, 3)
			// This repository's module: the source package's path before its internal/ (or its own).
			own, _, _ := strings.Cut(o.From, "/internal/")
			for _, im := range f.Imports {
				pth, _ := strconv.Unquote(im.Path.Value)
				if slices.Contains(o.Self, pth) {
					continue
				}
				name := ""
				if im.Name != nil {
					name = im.Name.Name
				}
				if np, ok := mapImport(pth, o.Rewrite); ok {
					if name == "" && filepath.Base(np) != filepath.Base(pth) {
						name = filepath.Base(pth) // the code names the package as before
					}
					pth = np
				}
				line := strconv.Quote(pth)
				if name != "" {
					line = name + " " + line
				}
				g := 0
				if pth == own || strings.HasPrefix(pth, own+"/") {
					g = 2
				} else if first, _, _ := strings.Cut(pth, "/"); strings.Contains(first, ".") {
					g = 1
				}
				groups[g] = append(groups[g], "\t"+line+"\n")
			}
			var blocks []string
			for _, g := range groups {
				if len(g) > 0 {
					blocks = append(blocks, strings.Join(g, ""))
				}
			}
			dst.WriteString("import (\n" + strings.Join(blocks, "\n") + ")\n\n")
		}
		dst.WriteString(strings.Join(body, "\n\n") + "\n")
		name := filepath.Base(path)
		dstPath := filepath.Join(o.To, name)
		if _, err := os.Stat(dstPath); err == nil {
			dstPath = filepath.Join(o.To, strings.TrimSuffix(name, ".go")+"_moved.go")
		}
		out, err := imports.Process(dstPath, dst.Bytes(), &imports.Options{Comments: true, TabIndent: true, TabWidth: 8, FormatOnly: false})
		if err != nil {
			return nil, fmt.Errorf("%s: %w\n%s", dstPath, err, dst.String())
		}
		res.Write[dstPath] = out

		// The source file without them.
		rest := slices.Clone(src)
		for j := len(moved) - 1; j >= 0; j-- {
			m := moved[j]
			if m.from < 0 {
				continue
			}
			rest = slices.Concat(rest[:m.from], rest[m.to:])
		}
		left, err := imports.Process(path, rest, &imports.Options{Comments: true, TabIndent: true, TabWidth: 8})
		if err != nil {
			return nil, fmt.Errorf("%s without the moved declarations: %w", path, err)
		}
		if declCount(left) == 0 {
			res.Remove = append(res.Remove, path)
		} else {
			res.Write[path] = left
		}
	}
	return res, nil
}

// constBlockAtomic: a const block whose values depend on their position (iota, or a spec without
// values repeating the one before) moves whole.
func constBlockAtomic(d *ast.GenDecl) bool {
	for _, s := range d.Specs {
		vs := s.(*ast.ValueSpec)
		if len(vs.Values) == 0 {
			return true
		}
		for _, v := range vs.Values {
			found := false
			ast.Inspect(v, func(x ast.Node) bool {
				if id, ok := x.(*ast.Ident); ok && id.Name == "iota" {
					found = true
				}
				return !found
			})
			if found {
				return true
			}
		}
	}
	return false
}

// wholeLines widens [from, to) to whole lines when only blanks precede from on its line and only
// blanks follow to: removing a spec of a group leaves no empty line.
func wholeLines(src []byte, from, to int) (int, int) {
	a := from
	for a > 0 && (src[a-1] == ' ' || src[a-1] == '\t') {
		a--
	}
	if a > 0 && src[a-1] != '\n' {
		return from, to
	}
	b := to
	for b < len(src) && (src[b] == ' ' || src[b] == '\t') {
		b++
	}
	if b < len(src) && src[b] == '\n' {
		return a, b + 1
	}
	return from, to
}

// specRange is a spec with its doc and line comments.
func specRange(s ast.Spec) (token.Pos, token.Pos) {
	from, to := s.Pos(), s.End()
	switch s := s.(type) {
	case *ast.TypeSpec:
		if s.Doc != nil {
			from = s.Doc.Pos()
		}
		if s.Comment != nil {
			to = s.Comment.End()
		}
	case *ast.ValueSpec:
		if s.Doc != nil {
			from = s.Doc.Pos()
		}
		if s.Comment != nil {
			to = s.Comment.End()
		}
	}
	return from, to
}

// stripSelf drops the qualifier of references to the destination itself (an import of the file
// named by one of self's paths): "calport.Day" becomes "Day".
func stripSelf(body []string, f *ast.File, self []string) []string {
	var names []string
	for _, im := range f.Imports {
		pth, _ := strconv.Unquote(im.Path.Value)
		if !slices.Contains(self, pth) {
			continue
		}
		name := filepath.Base(pth)
		if im.Name != nil {
			name = im.Name.Name
		}
		names = append(names, name)
	}
	if len(names) == 0 {
		return body
	}
	out := make([]string, len(body))
	for i, b := range body {
		for _, n := range names {
			b = replaceQualifier(b, n)
		}
		out[i] = b
	}
	return out
}

// replaceQualifier removes "name." where it is an identifier's qualifier (not inside a longer
// identifier). Strings and comments are rewritten too, which a review of the moved file sees.
func replaceQualifier(s, name string) string {
	var b strings.Builder
	for {
		i := strings.Index(s, name+".")
		if i < 0 {
			b.WriteString(s)
			return b.String()
		}
		prevOK := i == 0 || !isIdentByte(s[i-1]) && s[i-1] != '.'
		nextOK := i+len(name)+1 < len(s) && isIdentStart(s[i+len(name)+1])
		b.WriteString(s[:i])
		if !prevOK || !nextOK {
			b.WriteString(name + ".")
		}
		s = s[i+len(name)+1:]
	}
}

func isIdentByte(c byte) bool {
	return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

func isIdentStart(c byte) bool { return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }

// packageName is a Go file's package clause.
func packageName(src []byte) string {
	for _, line := range strings.Split(string(src), "\n") {
		if rest, ok := strings.CutPrefix(line, "package "); ok {
			return strings.TrimSpace(rest)
		}
	}
	return ""
}

// declCount counts a file's top-level declarations besides its imports (-1: it does not parse).
func declCount(src []byte) int {
	f, err := parser.ParseFile(token.NewFileSet(), "", src, parser.SkipObjectResolution)
	if err != nil {
		return -1
	}
	n := 0
	for _, d := range f.Decls {
		if g, ok := d.(*ast.GenDecl); ok && g.Tok == token.IMPORT {
			continue
		}
		n++
	}
	return n
}

// Report prints what a run does.
func (r *MoveResult) Report(w io.Writer) {
	fmt.Fprintf(w, "lhcodemod movedecls: %d declarations; %d files written, %d removed\n", len(r.Moved), len(r.Write), len(r.Remove))
	fmt.Fprintln(w, "  moved:", strings.Join(r.Moved, " "))
	for _, p := range slices.Sorted(maps.Keys(r.Write)) {
		fmt.Fprintln(w, "  write", p)
	}
	for _, p := range r.Remove {
		fmt.Fprintln(w, "  remove", p)
	}
}

// Apply writes and removes the files.
func (r *MoveResult) Apply(to string) error {
	if err := os.MkdirAll(to, 0o755); err != nil {
		return err
	}
	var errs []error
	for _, p := range slices.Sorted(maps.Keys(r.Write)) {
		errs = append(errs, os.WriteFile(p, r.Write[p], 0o644))
	}
	for _, p := range r.Remove {
		errs = append(errs, os.Remove(p))
	}
	return errors.Join(errs...)
}
