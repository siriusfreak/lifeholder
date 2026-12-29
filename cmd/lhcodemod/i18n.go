package main

import (
	"errors"
	"fmt"
	"go/ast"
	"go/constant"
	goparser "go/parser"
	"go/token"
	"go/types"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/tools/go/packages"
)

// Options say what a rewrite loads.
type Options struct {
	// Dir is the directory the patterns are relative to (inside the module).
	Dir string
	// Tags are the build tags, comma-separated.
	Tags string
	// Patterns are the packages (go list patterns).
	Patterns []string
	// Overlay replaces file contents before loading (tests).
	Overlay map[string][]byte
}

// Result is a computed rewrite: the new contents of the files it changes, and what it did and
// left alone.
type Result struct {
	// Files are the new contents, Old the contents they replace.
	Files, Old map[string][]byte
	// Done and Refused describe the units (one helper, one type, one site) in order.
	Done, Refused []string
	dir           string
}

const loadMode = packages.NeedName | packages.NeedFiles | packages.NeedCompiledGoFiles | packages.NeedImports |
	packages.NeedDeps | packages.NeedTypes | packages.NeedSyntax | packages.NeedTypesInfo | packages.NeedModule

func load(o Options) ([]*packages.Package, error) {
	cfg := &packages.Config{Mode: loadMode, Dir: o.Dir, Tests: true, Overlay: o.Overlay}
	if o.Tags != "" {
		cfg.BuildFlags = []string{"-tags=" + o.Tags}
	}
	pkgs, err := packages.Load(cfg, o.Patterns...)
	if err != nil {
		return nil, err
	}
	var errs []error
	for _, p := range pkgs {
		for _, e := range p.Errors {
			errs = append(errs, fmt.Errorf("%s: %s", p.ID, e.Msg))
		}
	}
	if len(errs) > 0 {
		return nil, fmt.Errorf("the packages do not load cleanly:\n%w", errors.Join(errs...))
	}
	return pkgs, nil
}

// unit is one rewrite that is done whole or not at all: a pick helper with its calls, a texts
// type with its literals and reads, or one map[bool]string site.
type unit struct {
	key, kind, name string
	edits           map[string]map[string]edit // file → edit key → edit
	collapse        map[string]map[string]edit // texts: the Pick selections, kept unless omits
	refused         []string
	// sites are the places rewritten (a call, a literal, a read), once however many package
	// variants (tests) see them.
	sites map[string]bool
	// pick: keep the declaration (something else still uses the helper); decl removes it.
	keep     bool
	keepWhy  []string
	declFile string
	decl     *edit
	// texts: a literal leaves a field out, so a Pick could answer en where the field read "".
	omits bool
	pkgs  map[string]bool
}

func (u *unit) add(m map[string]map[string]edit, file string, e edit) {
	e.unit = u.name
	if m[file] == nil {
		m[file] = map[string]edit{}
	}
	m[file][e.key()] = e
}

func (u *unit) refuse(why string) {
	if !slices.Contains(u.refused, why) {
		u.refused = append(u.refused, why)
	}
}

func (u *unit) keepFor(why string) {
	u.keep = true
	if !slices.Contains(u.keepWhy, why) {
		u.keepWhy = append(u.keepWhy, why)
	}
}

// pickHelper is a func(locale, ru, en string) string: which argument is which.
type pickHelper struct{ locale, ru, en int }

// textsType is a struct type {ru, en V}.
type textsType struct {
	ruField, enField string // position keys of the field vars
	unit             *unit
}

type rewriter struct {
	fset     *token.FileSet
	i18nPath string
	units    map[string]*unit
	order    []string
	helpers  map[string]pickHelper
	texts    map[string]*textsType // by TypeName position key
	fields   map[string]string     // field var position key → "ru" or "en"
	fieldOf  map[string]*textsType // field var position key → type
	src      map[string][]byte
}

func (r *rewriter) posKey(p token.Pos) string {
	pos := r.fset.Position(p)
	return fmt.Sprintf("%s:%d", pos.Filename, pos.Offset)
}

func (r *rewriter) offset(p token.Pos) (string, int) {
	pos := r.fset.Position(p)
	return pos.Filename, pos.Offset
}

func (r *rewriter) source(file string) []byte {
	if b, ok := r.src[file]; ok {
		return b
	}
	b, err := os.ReadFile(file)
	if err != nil {
		b = nil
	}
	r.src[file] = b
	return b
}

func (r *rewriter) unitFor(key, kind, name string) *unit {
	if u, ok := r.units[key]; ok {
		return u
	}
	u := &unit{key: key, kind: kind, name: name, edits: map[string]map[string]edit{},
		collapse: map[string]map[string]edit{}, pkgs: map[string]bool{}, sites: map[string]bool{}}
	r.units[key] = u
	r.order = append(r.order, key)
	return u
}

// srcOf is the original source of node n.
func (r *rewriter) srcOf(n ast.Node) string {
	file, start := r.offset(n.Pos())
	_, end := r.offset(n.End())
	b := r.source(file)
	if b == nil || end > len(b) {
		return ""
	}
	return string(b[start:end])
}

// between is the original source between two nodes (", " or a comma and a line break).
func (r *rewriter) between(a, b ast.Node) part {
	_, start := r.offset(a.End())
	_, end := r.offset(b.Pos())
	return span(start, end)
}

// where is a position for a report, relative to the working directory.
func (r *rewriter) where(p token.Pos) string {
	pos := r.fset.Position(p)
	return fmt.Sprintf("%s:%d:%d", relPath(pos.Filename), pos.Line, pos.Column)
}

func (r *rewriter) spanOf(n ast.Node) part {
	_, start := r.offset(n.Pos())
	_, end := r.offset(n.End())
	return span(start, end)
}

// Rewrite computes the rewrite of the packages; nothing is written (Result.Write does).
func Rewrite(o Options) (*Result, error) {
	pkgs, err := load(o)
	if err != nil {
		return nil, err
	}
	if len(pkgs) == 0 {
		return nil, errors.New("no packages")
	}
	mod := ""
	for _, p := range pkgs {
		if p.Module != nil {
			mod = p.Module.Path
			break
		}
	}
	if mod == "" {
		return nil, errors.New("the packages are not in a module")
	}
	r := &rewriter{fset: pkgs[0].Fset, i18nPath: strings.TrimSuffix(mod, "/sdk") + "/sdk/i18n", units: map[string]*unit{},
		helpers: map[string]pickHelper{}, texts: map[string]*textsType{}, fields: map[string]string{},
		fieldOf: map[string]*textsType{}, src: map[string][]byte{}}
	for f, b := range o.Overlay {
		r.src[f] = b
	}
	// The i18n package itself is where Text lives: never rewritten.
	var targets []*packages.Package
	for _, p := range pkgs {
		if p.PkgPath != r.i18nPath && !strings.HasPrefix(p.PkgPath, r.i18nPath+"_") {
			targets = append(targets, p)
		}
	}
	for _, p := range targets {
		r.declarations(p)
	}
	for _, p := range targets {
		r.uses(p)
	}
	for _, p := range targets {
		r.ignoredFiles(p)
	}
	res := &Result{Files: map[string][]byte{}, Old: map[string][]byte{}, dir: o.Dir}
	var candidates []*unit
	for _, k := range r.order {
		u := r.units[k]
		switch {
		case len(u.refused) > 0:
			res.Refused = append(res.Refused, fmt.Sprintf("%s %s: left alone: %s", u.kind, u.name, strings.Join(u.refused, "; ")))
		case len(u.sites) == 0 && u.kind == "pick" && u.keep:
			res.Refused = append(res.Refused, fmt.Sprintf("%s %s: left alone: %s", u.kind, u.name, strings.Join(u.keepWhy, "; ")))
		default:
			candidates = append(candidates, u)
		}
	}
	accepted, failures := r.check(o, candidates)
	res.Refused = append(res.Refused, failures...)
	files, err := r.files(accepted)
	if err != nil {
		return nil, err
	}
	for f, b := range files {
		if old := r.source(f); string(old) != string(b) {
			res.Files[f], res.Old[f] = b, old
		}
	}
	for _, u := range accepted {
		line := fmt.Sprintf("%s %s: %d site(s)", u.kind, u.name, len(u.sites))
		switch {
		case u.kind == "pick" && u.keep:
			line += "; the helper stays: " + strings.Join(u.keepWhy, "; ")
		case u.kind == "pick":
			line += "; the helper is removed"
		case u.kind == "texts" && u.omits:
			line += "; reads stay indexed (a literal leaves a field out)"
		}
		res.Done = append(res.Done, line)
	}
	return res, nil
}

// ignoredFiles keeps a helper, and leaves a type alone, that a file of the package names which
// this build does not compile (build tags): the rewrite cannot see what that file needs.
func (r *rewriter) ignoredFiles(p *packages.Package) {
	if len(p.IgnoredFiles) == 0 {
		return
	}
	names := map[string]*unit{}
	for _, u := range r.units {
		if u.kind == "bool" || !u.pkgs[p.PkgPath] && u.declFile == "" {
			continue
		}
		if i := strings.LastIndex(u.name, "."); i >= 0 && strings.HasPrefix(u.name, p.PkgPath+".") {
			names[u.name[i+1:]] = u
		}
	}
	if len(names) == 0 {
		return
	}
	for _, f := range p.IgnoredFiles {
		if !strings.HasSuffix(f, ".go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		syn, err := goparser.ParseFile(token.NewFileSet(), f, src, goparser.SkipObjectResolution)
		if err != nil {
			continue
		}
		ast.Inspect(syn, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.Ident:
				if u, ok := names[n.Name]; ok {
					why := fmt.Sprintf("%s names it and this build does not compile that file (run with its build tags)", relPath(f))
					if u.kind == "pick" {
						u.keepFor(why)
					} else {
						u.refuse(why)
					}
				}
			case *ast.SelectorExpr:
				if n.Sel.Name == "ru" || n.Sel.Name == "en" {
					for _, u := range names {
						if u.kind == "texts" {
							u.refuse(fmt.Sprintf("%s reads a field .%s and this build does not compile that file (run with its build tags)", relPath(f), n.Sel.Name))
						}
					}
				}
			}
			return true
		})
	}
}

// files renders the files the units edit.
func (r *rewriter) files(us []*unit) (map[string][]byte, error) {
	byFile := map[string][]edit{}
	for _, u := range us {
		for f, es := range u.edits {
			byFile[f] = append(byFile[f], slices.Collect(maps.Values(es))...)
		}
		if !u.omits {
			for f, es := range u.collapse {
				byFile[f] = append(byFile[f], slices.Collect(maps.Values(es))...)
			}
		}
		if u.decl != nil && !u.keep {
			byFile[u.declFile] = append(byFile[u.declFile], *u.decl)
		}
	}
	out := map[string][]byte{}
	for f, es := range byFile {
		b, err := rewriteFile(f, r.source(f), dedupe(es), r.i18nPath)
		if err != nil {
			return nil, err
		}
		out[f] = b
	}
	return out, nil
}

func dedupe(es []edit) []edit {
	seen := map[string]bool{}
	var out []edit
	for _, e := range es {
		if k := e.key(); !seen[k] {
			seen[k] = true
			out = append(out, e)
		}
	}
	return out
}

// check type-checks the packages of the rewrite (all of o.Patterns, tests included: a package that
// does not change can still stop compiling, comparing two values of a type that became a map) with
// the units' rewrite. When the whole set does not compile, units are added one at a time and a unit
// whose rewrite breaks the build is dropped.
func (r *rewriter) check(o Options, us []*unit) ([]*unit, []string) {
	if len(us) == 0 {
		return nil, nil
	}
	try := func(set []*unit) error {
		files, err := r.files(set)
		if err != nil {
			return err
		}
		overlay := maps.Clone(o.Overlay)
		if overlay == nil {
			overlay = map[string][]byte{}
		}
		maps.Copy(overlay, files)
		_, err = load(Options{Dir: o.Dir, Tags: o.Tags, Patterns: o.Patterns, Overlay: overlay})
		return err
	}
	if try(us) == nil {
		return us, nil
	}
	var ok []*unit
	var failed []string
	for _, u := range us {
		if err := try(append(slices.Clone(ok), u)); err != nil {
			failed = append(failed, fmt.Sprintf("%s %s: left alone: the rewrite does not compile: %v", u.kind, u.name, firstLine(err)))
			continue
		}
		ok = append(ok, u)
	}
	return ok, failed
}

func firstLine(err error) string {
	s := err.Error()
	lines := strings.Split(s, "\n")
	if len(lines) > 1 {
		return lines[1]
	}
	return s
}

// declarations finds the pick helpers and texts types a package declares.
func (r *rewriter) declarations(p *packages.Package) {
	for _, f := range p.Syntax {
		for _, d := range f.Decls {
			switch d := d.(type) {
			case *ast.FuncDecl:
				if h, ok := r.pickShape(p.TypesInfo, d); ok {
					key := r.posKey(d.Name.Pos())
					r.helpers[key] = h
					u := r.unitFor(key, "pick", p.PkgPath+"."+d.Name.Name)
					if d.Name.IsExported() {
						u.refuse("exported: other modules' or unloaded packages' calls would break; rewrite it by hand")
					}
					file, start := r.offset(d.Pos())
					if d.Doc != nil {
						_, start = r.offset(d.Doc.Pos())
					}
					_, end := r.offset(d.End())
					src := r.source(file)
					for end < len(src) && (src[end] == '\n' || src[end] == '\r') {
						end++
					}
					u.declFile, u.decl = file, &edit{start: start, end: end, unit: u.name}
				}
			case *ast.GenDecl:
				if d.Tok != token.TYPE {
					continue
				}
				for _, s := range d.Specs {
					if ts, ok := s.(*ast.TypeSpec); ok {
						r.textsShape(p, ts)
					}
				}
			}
		}
	}
}

// isRU reports whether e is the constant "ru".
func isRU(info *types.Info, e ast.Expr) bool {
	tv, ok := info.Types[e]
	return ok && tv.Value != nil && tv.Value.Kind() == constant.String && constant.StringVal(tv.Value) == "ru"
}

// localeCompare splits cond, `L != "ru"` or `L == "ru"` (either order), into L and whether it is !=.
func localeCompare(info *types.Info, cond ast.Expr) (ast.Expr, bool, bool) {
	b, ok := ast.Unparen(cond).(*ast.BinaryExpr)
	if !ok || (b.Op != token.NEQ && b.Op != token.EQL) {
		return nil, false, false
	}
	switch {
	case isRU(info, b.Y) && !isRU(info, b.X):
		return b.X, b.Op == token.NEQ, true
	case isRU(info, b.X) && !isRU(info, b.Y):
		return b.Y, b.Op == token.NEQ, true
	}
	return nil, false, false
}

func (r *rewriter) pickShape(info *types.Info, d *ast.FuncDecl) (pickHelper, bool) {
	if d.Recv != nil || d.Type.TypeParams != nil || d.Body == nil || len(d.Body.List) != 2 {
		return pickHelper{}, false
	}
	obj, ok := info.Defs[d.Name].(*types.Func)
	if !ok {
		return pickHelper{}, false
	}
	sig := obj.Type().(*types.Signature)
	str := types.Typ[types.String]
	if sig.Params().Len() != 3 || sig.Results().Len() != 1 || !types.Identical(sig.Results().At(0).Type(), str) || sig.Variadic() {
		return pickHelper{}, false
	}
	params := map[types.Object]int{}
	for i := range 3 {
		if !types.Identical(sig.Params().At(i).Type(), str) {
			return pickHelper{}, false
		}
		params[sig.Params().At(i)] = i
	}
	param := func(e ast.Expr) (int, bool) {
		id, ok := ast.Unparen(e).(*ast.Ident)
		if !ok {
			return 0, false
		}
		i, ok := params[info.Uses[id]]
		return i, ok
	}
	ifs, ok := d.Body.List[0].(*ast.IfStmt)
	if !ok || ifs.Init != nil || ifs.Else != nil || len(ifs.Body.List) != 1 {
		return pickHelper{}, false
	}
	inner, ok1 := ifs.Body.List[0].(*ast.ReturnStmt)
	outer, ok2 := d.Body.List[1].(*ast.ReturnStmt)
	if !ok1 || !ok2 || len(inner.Results) != 1 || len(outer.Results) != 1 {
		return pickHelper{}, false
	}
	l, neq, ok := localeCompare(info, ifs.Cond)
	if !ok {
		return pickHelper{}, false
	}
	li, ok := param(l)
	if !ok {
		return pickHelper{}, false
	}
	ii, ok1 := param(inner.Results[0])
	oi, ok2 := param(outer.Results[0])
	if !ok1 || !ok2 {
		return pickHelper{}, false
	}
	h := pickHelper{locale: li}
	if neq {
		h.en, h.ru = ii, oi
	} else {
		h.ru, h.en = ii, oi
	}
	if h.ru == h.en || h.ru == h.locale || h.en == h.locale {
		return pickHelper{}, false
	}
	return h, true
}

func (r *rewriter) textsShape(p *packages.Package, ts *ast.TypeSpec) {
	st, ok := ts.Type.(*ast.StructType)
	if !ok || ts.TypeParams != nil || ts.Assign != token.NoPos {
		return
	}
	var names []string
	var fieldType ast.Expr
	for _, f := range st.Fields.List {
		if f.Tag != nil || len(f.Names) == 0 {
			return
		}
		for _, n := range f.Names {
			names = append(names, n.Name)
		}
		if fieldType == nil {
			fieldType = f.Type
		}
	}
	if len(names) != 2 || !slices.Contains(names, "ru") || !slices.Contains(names, "en") {
		return
	}
	tn, ok := p.TypesInfo.Defs[ts.Name].(*types.TypeName)
	if !ok {
		return
	}
	s, ok := tn.Type().Underlying().(*types.Struct)
	if !ok || s.NumFields() != 2 || !types.Identical(s.Field(0).Type(), s.Field(1).Type()) {
		return
	}
	key := r.posKey(tn.Pos())
	if _, done := r.texts[key]; done {
		return
	}
	u := r.unitFor(key, "texts", p.PkgPath+"."+tn.Name())
	if tn.Exported() {
		u.refuse("exported: packages that are not loaded could compare or copy it; rewrite it by hand")
	}
	t := &textsType{unit: u}
	for i := range 2 {
		f := s.Field(i)
		fk := r.posKey(f.Pos())
		r.fields[fk], r.fieldOf[fk] = f.Name(), t
		if f.Name() == "ru" {
			t.ruField = fk
		} else {
			t.enField = fk
		}
	}
	r.texts[key] = t
	if mset := types.NewMethodSet(types.NewPointer(tn.Type())); mset.Len() > 0 {
		u.refuse("it has methods")
	}
	file, start := r.offset(ts.Type.Pos())
	_, end := r.offset(ts.Type.End())
	var parts []part
	if types.Identical(s.Field(0).Type(), types.Typ[types.String]) {
		parts = []part{text("= " + importToken + ".Text")}
	} else {
		parts = []part{text("= " + importToken + ".Variants["), r.spanOf(fieldType), text("]")}
	}
	u.add(u.edits, file, edit{start: start, end: end, parts: parts})
	u.pkgs[p.PkgPath] = true
}

// textsOf returns the texts type t is, nil for another type.
func (r *rewriter) textsOf(t types.Type) *textsType {
	if t == nil {
		return nil
	}
	n, ok := types.Unalias(t).(*types.Named)
	if !ok {
		return nil
	}
	return r.texts[r.posKey(n.Obj().Pos())]
}

// mentions returns a texts type t holds (itself, or in a pointer, slice, array, map, channel or
// struct field), nil for none.
func (r *rewriter) mentions(t types.Type, seen map[types.Type]bool) *textsType {
	if t == nil || seen[t] {
		return nil
	}
	seen[t] = true
	if x := r.textsOf(t); x != nil {
		return x
	}
	switch t := types.Unalias(t).(type) {
	case *types.Named:
		return r.mentions(t.Underlying(), seen)
	case *types.Pointer:
		return r.mentions(t.Elem(), seen)
	case *types.Slice:
		return r.mentions(t.Elem(), seen)
	case *types.Array:
		return r.mentions(t.Elem(), seen)
	case *types.Chan:
		return r.mentions(t.Elem(), seen)
	case *types.Map:
		if x := r.mentions(t.Key(), seen); x != nil {
			return x
		}
		return r.mentions(t.Elem(), seen)
	case *types.Struct:
		for i := range t.NumFields() {
			if x := r.mentions(t.Field(i).Type(), seen); x != nil {
				return x
			}
		}
	}
	return nil
}

func isInterface(t types.Type) bool {
	if t == nil {
		return false
	}
	_, ok := t.Underlying().(*types.Interface)
	return ok
}

func (r *rewriter) isI18nLocale(t types.Type) bool {
	n, ok := types.Unalias(t).(*types.Named)
	return ok && n.Obj().Pkg() != nil && n.Obj().Pkg().Path() == r.i18nPath && n.Obj().Name() == "Locale"
}

// localeParts are the parts of "<i18n>.Locale(L)", L alone when it is one already.
func (r *rewriter) localeParts(info *types.Info, l ast.Expr) []part {
	if tv, ok := info.Types[l]; ok && tv.Value == nil && r.isI18nLocale(tv.Type) {
		return []part{r.spanOf(l)}
	}
	return []part{text(importToken + ".Locale("), r.spanOf(l), text(")")}
}

// pure reports whether e reads without side effects: names, constants, field and index reads and
// conversions of them.
func pure(info *types.Info, e ast.Expr) bool {
	switch e := e.(type) {
	case *ast.Ident, *ast.BasicLit:
		return true
	case *ast.ParenExpr:
		return pure(info, e.X)
	case *ast.SelectorExpr:
		return pure(info, e.X)
	case *ast.StarExpr:
		return pure(info, e.X)
	case *ast.IndexExpr:
		return pure(info, e.X) && pure(info, e.Index)
	case *ast.CallExpr:
		if tv, ok := info.Types[e.Fun]; ok && tv.IsType() && len(e.Args) == 1 {
			return pure(info, e.Args[0])
		}
	}
	return false
}

// hasCall reports whether e calls a function (a conversion is no call).
func hasCall(info *types.Info, e ast.Expr) bool {
	found := false
	ast.Inspect(e, func(n ast.Node) bool {
		if c, ok := n.(*ast.CallExpr); ok {
			if tv, ok := info.Types[c.Fun]; !ok || !tv.IsType() {
				found = true
			}
		}
		if _, ok := n.(*ast.FuncLit); ok {
			return false
		}
		return !found
	})
	return found
}

// uses finds the rewrites of a package: pick calls, texts literals and reads, Pick selections and
// map[bool]string sites, and what keeps a unit from being rewritten.
func (r *rewriter) uses(p *packages.Package) {
	info := p.TypesInfo
	converted := map[*ast.Ident]bool{}
	for _, f := range p.Syntax {
		file, _ := r.offset(f.Pos())
		bare := bareInHeaders(f)
		written := map[ast.Expr]bool{}
		var markWrite func(ast.Expr)
		markWrite = func(e ast.Expr) {
			written[e] = true
			switch x := e.(type) {
			case *ast.ParenExpr:
				markWrite(x.X)
			case *ast.SelectorExpr:
				if sel, ok := info.Selections[x]; ok && sel.Kind() == types.FieldVal {
					markWrite(x.X)
				}
			case *ast.IndexExpr:
				if _, ok := info.TypeOf(x.X).Underlying().(*types.Array); ok {
					markWrite(x.X)
				}
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.AssignStmt:
				for _, l := range n.Lhs {
					markWrite(l)
				}
			case *ast.IncDecStmt:
				markWrite(n.X)
			case *ast.UnaryExpr:
				if n.Op == token.AND {
					markWrite(n.X)
				}
			case *ast.RangeStmt:
				if n.Key != nil {
					markWrite(n.Key)
				}
				if n.Value != nil {
					markWrite(n.Value)
				}
			}
			return true
		})
		ast.Inspect(f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.CallExpr:
				r.pickCall(p, file, n, converted, bare[n])
				r.interfaceArgs(info, n)
			case *ast.CompositeLit:
				r.textsLiteral(p, file, n)
			case *ast.SelectorExpr:
				r.fieldRead(p, file, n, written)
			case *ast.IndexExpr:
				r.boolSite(p, file, n, bare[n])
			case *ast.AssignStmt:
				for i, l := range n.Lhs {
					if i < len(n.Rhs) && len(n.Lhs) == len(n.Rhs) && isInterface(info.TypeOf(l)) {
						r.escape(info.TypeOf(n.Rhs[i]), "assigned to an interface")
					}
				}
			case *ast.ValueSpec:
				if n.Type != nil && isInterface(info.TypeOf(n.Type)) {
					for _, v := range n.Values {
						r.escape(info.TypeOf(v), "assigned to an interface")
					}
				}
			case *ast.BlockStmt:
				r.selections(p, file, n.List)
			case *ast.CaseClause:
				r.selections(p, file, n.Body)
			case *ast.CommClause:
				r.selections(p, file, n.Body)
			}
			return true
		})
	}
	// A helper used other than in a converted call stays.
	for id, obj := range info.Uses {
		if _, ok := obj.(*types.Func); !ok || converted[id] {
			continue
		}
		if u, ok := r.units[r.posKey(obj.Pos())]; ok && u.kind == "pick" {
			u.keepFor(fmt.Sprintf("used at %s", r.where(id.Pos())))
		}
	}
}

func (r *rewriter) escape(t types.Type, why string) {
	if x := r.mentions(t, map[types.Type]bool{}); x != nil {
		x.unit.refuse("a value is " + why + " (fmt, json and reflection would see a map)")
	}
}

// interfaceArgs refuses a texts type handed to an interface parameter.
func (r *rewriter) interfaceArgs(info *types.Info, c *ast.CallExpr) {
	if tv, ok := info.Types[c.Fun]; ok && tv.IsType() {
		if isInterface(tv.Type) && len(c.Args) == 1 {
			r.escape(info.TypeOf(c.Args[0]), "converted to an interface")
		}
		return
	}
	sig, ok := info.TypeOf(c.Fun).(*types.Signature)
	if !ok {
		if t := info.TypeOf(c.Fun); t != nil {
			sig, ok = t.Underlying().(*types.Signature)
		}
		if !ok {
			// a builtin: append and copy keep types, the rest take none of ours to an interface
			if id, isID := ast.Unparen(c.Fun).(*ast.Ident); isID && (id.Name == "print" || id.Name == "println" || id.Name == "panic") {
				for _, a := range c.Args {
					r.escape(info.TypeOf(a), "handed to an interface")
				}
			}
			return
		}
	}
	params := sig.Params()
	for i, a := range c.Args {
		var pt types.Type
		switch {
		case sig.Variadic() && i >= params.Len()-1:
			last := params.At(params.Len() - 1).Type()
			if c.Ellipsis != token.NoPos {
				pt = last
			} else if s, ok := last.(*types.Slice); ok {
				pt = s.Elem()
			}
		case i < params.Len():
			pt = params.At(i).Type()
		}
		if pt == nil {
			continue
		}
		if isInterface(pt) {
			r.escape(info.TypeOf(a), "handed to an interface")
		}
		if s, ok := pt.(*types.Slice); ok && isInterface(s.Elem()) && c.Ellipsis != token.NoPos {
			r.escape(info.TypeOf(a), "handed to an interface")
		}
	}
}

// parens are what goes around an i18n.Text literal: parentheses where it stands bare in an if, for
// or switch header (bareInHeaders), nothing elsewhere.
func parens(bare bool) (string, string) {
	if bare {
		return "(", ")"
	}
	return "", ""
}

func (r *rewriter) pickCall(p *packages.Package, file string, c *ast.CallExpr, converted map[*ast.Ident]bool, bare bool) {
	var id *ast.Ident
	switch fn := ast.Unparen(c.Fun).(type) {
	case *ast.Ident:
		id = fn
	case *ast.SelectorExpr:
		id = fn.Sel
	default:
		return
	}
	obj, ok := p.TypesInfo.Uses[id].(*types.Func)
	if !ok {
		return
	}
	key := r.posKey(obj.Pos())
	h, ok := r.helpers[key]
	if !ok {
		return
	}
	u := r.units[key]
	if len(c.Args) != 3 || c.Ellipsis != token.NoPos {
		return
	}
	info := p.TypesInfo
	l, ru, en := c.Args[h.locale], c.Args[h.ru], c.Args[h.en]
	if !pure(info, l) && (hasCall(info, ru) || hasCall(info, en)) {
		u.keepFor(fmt.Sprintf("the call at %s reads its locale with side effects next to calls", r.where(c.Pos())))
		return
	}
	converted[id] = true
	// The texts keep their order (their evaluation order) and what stood between them (a line
	// break stays one).
	ruText, enText := text(importToken+".RU: "), text(importToken+".EN: ")
	a, b, aKey, bKey := ru, en, ruText, enText
	if h.en < h.ru {
		a, b, aKey, bKey = en, ru, enText, ruText
	}
	lp, rp := parens(bare)
	parts := []part{text(lp + importToken + ".Text{"), aKey, r.spanOf(a), r.between(a, b), bKey, r.spanOf(b)}
	parts = append(parts, text("}"+rp+".Pick("))
	parts = append(parts, r.localeParts(info, l)...)
	parts = append(parts, text(")"))
	_, start := r.offset(c.Pos())
	_, end := r.offset(c.End())
	u.add(u.edits, file, edit{start: start, end: end, parts: parts})
	u.sites[r.posKey(c.Pos())] = true
	u.pkgs[p.PkgPath] = true
}

func (r *rewriter) textsLiteral(p *packages.Package, file string, lit *ast.CompositeLit) {
	t := r.textsOf(p.TypesInfo.TypeOf(lit))
	if t == nil {
		return
	}
	u := t.unit
	have := map[string]bool{}
	order := []string{"ru", "en"}
	if st, ok := p.TypesInfo.TypeOf(lit).Underlying().(*types.Struct); ok && st.NumFields() == 2 {
		order = []string{st.Field(0).Name(), st.Field(1).Name()}
	}
	for i, e := range lit.Elts {
		if kv, ok := e.(*ast.KeyValueExpr); ok {
			k, ok := kv.Key.(*ast.Ident)
			if !ok || (k.Name != "ru" && k.Name != "en") {
				u.refuse("a literal with an unexpected key")
				return
			}
			have[k.Name] = true
			_, start := r.offset(k.Pos())
			_, end := r.offset(k.End())
			u.add(u.edits, file, edit{start: start, end: end, parts: []part{text(importToken + "." + strings.ToUpper(k.Name))}})
			continue
		}
		if i >= len(order) {
			u.refuse("a literal with too many values")
			return
		}
		have[order[i]] = true
		_, at := r.offset(e.Pos())
		u.add(u.edits, file, edit{start: at, end: at, parts: []part{text(importToken + "." + strings.ToUpper(order[i]) + ": ")}})
	}
	if !have["ru"] || !have["en"] {
		u.omits = true
	}
	u.sites[r.posKey(lit.Pos())] = true
	u.pkgs[p.PkgPath] = true
}

func (r *rewriter) fieldRead(p *packages.Package, file string, sel *ast.SelectorExpr, written map[ast.Expr]bool) {
	s, ok := p.TypesInfo.Selections[sel]
	if !ok || s.Kind() != types.FieldVal {
		return
	}
	fk := r.posKey(s.Obj().Pos())
	t, ok := r.fieldOf[fk]
	if !ok {
		return
	}
	u := t.unit
	if len(s.Index()) != 1 {
		u.refuse("a field reached through an embedding")
		return
	}
	if s.Indirect() {
		u.refuse(fmt.Sprintf("a field read through a pointer at %s", r.where(sel.Pos())))
		return
	}
	if written[sel] {
		u.refuse(fmt.Sprintf("a field written at %s (a map would share what the struct copied)", r.where(sel.Pos())))
		return
	}
	_, start := r.offset(sel.X.End())
	_, end := r.offset(sel.Sel.End())
	u.add(u.edits, file, edit{start: start, end: end, parts: []part{text("[" + importToken + "." + strings.ToUpper(r.fields[fk]) + "]")}})
	u.sites[r.posKey(sel.Pos())] = true
	u.pkgs[p.PkgPath] = true
}

// selections turns "v := x.ru; if L != "ru" { v = x.en }" (or the == form) into v := x.Pick(L).
func (r *rewriter) selections(p *packages.Package, file string, list []ast.Stmt) {
	info := p.TypesInfo
	field := func(e ast.Expr) (*ast.SelectorExpr, *textsType, string) {
		sel, ok := ast.Unparen(e).(*ast.SelectorExpr)
		if !ok {
			return nil, nil, ""
		}
		s, ok := info.Selections[sel]
		if !ok || s.Kind() != types.FieldVal || s.Indirect() {
			return nil, nil, ""
		}
		fk := r.posKey(s.Obj().Pos())
		return sel, r.fieldOf[fk], r.fields[fk]
	}
	for i := 0; i+1 < len(list); i++ {
		a1, ok := list[i].(*ast.AssignStmt)
		if !ok || len(a1.Lhs) != 1 || len(a1.Rhs) != 1 || (a1.Tok != token.DEFINE && a1.Tok != token.ASSIGN) {
			continue
		}
		v1, ok := a1.Lhs[0].(*ast.Ident)
		if !ok {
			continue
		}
		sel1, t1, f1 := field(a1.Rhs[0])
		if t1 == nil {
			continue
		}
		ifs, ok := list[i+1].(*ast.IfStmt)
		if !ok || ifs.Init != nil || ifs.Else != nil || len(ifs.Body.List) != 1 {
			continue
		}
		a2, ok := ifs.Body.List[0].(*ast.AssignStmt)
		if !ok || a2.Tok != token.ASSIGN || len(a2.Lhs) != 1 || len(a2.Rhs) != 1 {
			continue
		}
		v2, ok := a2.Lhs[0].(*ast.Ident)
		if !ok || info.ObjectOf(v1) == nil || info.ObjectOf(v1) != info.ObjectOf(v2) {
			continue
		}
		sel2, t2, f2 := field(a2.Rhs[0])
		if t2 != t1 {
			continue
		}
		l, neq, ok := localeCompare(info, ifs.Cond)
		if !ok || !pure(info, l) || !pure(info, sel1.X) || r.srcOf(sel1.X) != r.srcOf(sel2.X) {
			continue
		}
		if (neq && (f1 != "ru" || f2 != "en")) || (!neq && (f1 != "en" || f2 != "ru")) {
			continue
		}
		parts := []part{r.spanOf(v1), text(" " + a1.Tok.String() + " "), r.spanOf(sel1.X), text(".Pick(")}
		parts = append(parts, r.localeParts(info, l)...)
		parts = append(parts, text(")"))
		_, start := r.offset(a1.Pos())
		_, end := r.offset(ifs.End())
		t1.unit.add(t1.unit.collapse, file, edit{start: start, end: end, parts: parts})
		i++
	}
}

// boolSite turns map[bool]string{true: A, false: B}[L != "ru"] into an i18n.Text pick.
func (r *rewriter) boolSite(p *packages.Package, file string, ix *ast.IndexExpr, bare bool) {
	info := p.TypesInfo
	lit, ok := ast.Unparen(ix.X).(*ast.CompositeLit)
	if !ok || len(lit.Elts) != 2 {
		return
	}
	m, ok := info.TypeOf(lit).Underlying().(*types.Map)
	if !ok || !types.Identical(m.Key().Underlying(), types.Typ[types.Bool]) || !types.Identical(m.Elem(), types.Typ[types.String]) {
		return
	}
	l, neq, ok := localeCompare(info, ix.Index)
	if !ok || !pure(info, l) {
		return
	}
	var parts []part
	seen := map[bool]bool{}
	for i, e := range lit.Elts {
		kv, ok := e.(*ast.KeyValueExpr)
		if !ok {
			return
		}
		tv, ok := info.Types[kv.Key]
		if !ok || tv.Value == nil || tv.Value.Kind() != constant.Bool {
			return
		}
		b := constant.BoolVal(tv.Value)
		if seen[b] {
			return
		}
		seen[b] = true
		loc := "RU"
		if b == neq { // true means "not ru" for !=, "ru" for ==
			loc = "EN"
		}
		if i > 0 {
			parts = append(parts, r.between(lit.Elts[i-1], kv))
		}
		parts = append(parts, text(importToken+"."+loc+": "), r.spanOf(kv.Value))
	}
	pos := r.fset.Position(ix.Pos())
	u := r.unitFor(r.posKey(ix.Pos()), "bool", fmt.Sprintf("%s:%d", relPath(pos.Filename), pos.Line))
	lp, rp := parens(bare)
	all := append([]part{text(lp + importToken + ".Text{")}, parts...)
	all = append(all, text("}"+rp+".Pick("))
	all = append(all, r.localeParts(info, l)...)
	all = append(all, text(")"))
	_, start := r.offset(ix.Pos())
	_, end := r.offset(ix.End())
	u.add(u.edits, file, edit{start: start, end: end, parts: all})
	u.sites[r.posKey(ix.Pos())] = true
	u.pkgs[p.PkgPath] = true
}

// bareInHeaders are the calls and index expressions of f that stand in the header of an if, for or
// switch statement without parentheses, brackets or braces around them. An i18n.Text literal put
// there would read as the statement's block (the composite literal ambiguity of the Go spec), so
// the rewrite puts it in parentheses: if (i18n.Text{...}).Pick(l) == "" {.
func bareInHeaders(f *ast.File) map[ast.Node]bool {
	bare := map[ast.Node]bool{}
	var walk func(n ast.Node)
	walk = func(n ast.Node) {
		if n == nil { // a header without an init statement, a condition, ...
			return
		}
		ast.Inspect(n, func(x ast.Node) bool {
			switch x := x.(type) {
			case *ast.CallExpr:
				bare[x] = true
				walk(x.Fun) // the arguments are in parentheses
				return false
			case *ast.IndexExpr:
				bare[x] = true
				walk(x.X) // the index is in brackets
				return false
			case *ast.IndexListExpr:
				walk(x.X)
				return false
			case *ast.SliceExpr:
				walk(x.X)
				return false
			case *ast.ParenExpr, *ast.CompositeLit, *ast.FuncLit:
				return false
			}
			return true
		})
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch s := n.(type) {
		case *ast.IfStmt:
			walk(s.Init)
			walk(s.Cond)
		case *ast.ForStmt:
			walk(s.Init)
			walk(s.Cond)
			walk(s.Post)
		case *ast.RangeStmt:
			walk(s.Key)
			walk(s.Value)
			walk(s.X)
		case *ast.SwitchStmt:
			walk(s.Init)
			walk(s.Tag)
		case *ast.TypeSwitchStmt:
			walk(s.Init)
			walk(s.Assign)
		}
		return true
	})
	return bare
}

func relPath(f string) string {
	wd, err := os.Getwd()
	if err != nil {
		return f
	}
	for _, base := range []string{wd, evalSymlinks(wd)} {
		if r, err := filepath.Rel(base, f); err == nil && !strings.HasPrefix(r, "..") {
			return r
		}
	}
	return f
}

func evalSymlinks(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

// Report writes what the rewrite does and leaves alone.
func (res *Result) Report(w io.Writer) {
	for _, l := range res.Done {
		fmt.Fprintln(w, "rewrite", l)
	}
	for _, l := range res.Refused {
		fmt.Fprintln(w, "skip", l)
	}
	files := slices.Sorted(maps.Keys(res.Files))
	for _, f := range files {
		fmt.Fprintln(w, "file", relPath(f))
	}
	fmt.Fprintf(w, "%d unit(s) rewritten, %d left alone, %d file(s) changed\n", len(res.Done), len(res.Refused), len(files))
}

// Write writes the changed files.
func (res *Result) Write() error {
	for _, f := range slices.Sorted(maps.Keys(res.Files)) {
		st, err := os.Stat(f)
		if err != nil {
			return err
		}
		if err := os.WriteFile(f, res.Files[f], st.Mode().Perm()); err != nil {
			return err
		}
	}
	return nil
}

// Diff prints the changes as a unified diff (diff -u).
func (res *Result) Diff(w io.Writer) error {
	tmp, err := os.MkdirTemp("", "lhcodemod-diff-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	for i, f := range slices.Sorted(maps.Keys(res.Files)) {
		a, b := filepath.Join(tmp, fmt.Sprintf("%d.a", i)), filepath.Join(tmp, fmt.Sprintf("%d.b", i))
		if err := os.WriteFile(a, res.Old[f], 0o600); err != nil {
			return err
		}
		if err := os.WriteFile(b, res.Files[f], 0o600); err != nil {
			return err
		}
		rel := relPath(f)
		cmd := exec.Command("diff", "-u", "--label", "a/"+rel, "--label", "b/"+rel, a, b)
		cmd.Stdout = w
		if err := cmd.Run(); err != nil {
			var ee *exec.ExitError
			if !errors.As(err, &ee) || ee.ExitCode() != 1 {
				return err
			}
		}
	}
	return nil
}
