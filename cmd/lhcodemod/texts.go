package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// The server texts inventory: every text the server keeps in a shape the i18n rewrite knows (pick
// helper calls, {ru, en} struct literals, map[bool]string picks) and every i18n literal (Text,
// Variants, Messages entries, anything keyed by i18n.RU, i18n.EN, ...), by package and locale.
// It is syntactic, so it reads every file whatever its build tags, and its values are the
// expressions' source in one canonical line: a rewrite that moves an operand verbatim keeps its
// entry as it was, and a pick in an operand reads the same before and after the rewrite. Test
// files, testdata, generated code and the web are not read.

// Entry is one text: its package (directory under the root) and its expression per locale.
type Entry struct {
	Pkg   string            `json:"pkg"`
	Texts map[string]string `json:"texts"`
	Count int               `json:"count,omitempty"`
}

// Inv is the inventory, sorted.
type Inv struct{ Entries []Entry }

// skipDirs are never read: the private overlay (left out of the public tree, so the inventory is
// the same in both) among them.
var skipDirs = map[string]bool{".git": true, "web": true, "node_modules": true, "gen": true, "testdata": true,
	"vendor": true, "docs": true, "private": true}

// privateOnly reports whether a file builds only with the tag private (the composition root's
// hook into the overlay): left out of the public tree, so out of the inventory.
func privateOnly(src []byte) bool {
	for _, line := range strings.Split(string(src), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "package ") {
			return false
		}
		if rest, ok := strings.CutPrefix(line, "//go:build "); ok {
			return strings.Contains(rest, "private") && !strings.Contains(rest, "!private")
		}
	}
	return false
}

// Inventory reads the Go files under root.
func Inventory(root string) (*Inv, error) {
	byDir := map[string][]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != root && (skipDirs[d.Name()] || strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, "_test.go") {
			byDir[filepath.Dir(p)] = append(byDir[filepath.Dir(p)], p)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	counts := map[string]*Entry{}
	for dir, files := range byDir {
		rel, _ := filepath.Rel(root, dir)
		rel = filepath.ToSlash(rel)
		pkg, err := parsePackage(files)
		if err != nil {
			return nil, err
		}
		for _, texts := range pkg.collect() {
			e := Entry{Pkg: rel, Texts: texts}
			k := e.key()
			if c, ok := counts[k]; ok {
				c.Count++
			} else {
				e.Count = 1
				counts[k] = &e
			}
		}
	}
	inv := &Inv{}
	for _, k := range slices.Sorted(maps.Keys(counts)) {
		e := *counts[k]
		if e.Count == 1 {
			e.Count = 0
		}
		inv.Entries = append(inv.Entries, e)
	}
	return inv, nil
}

func (e Entry) key() string {
	var b strings.Builder
	b.WriteString(e.Pkg)
	for _, l := range localeOrder(e.Texts) {
		b.WriteString("\x00" + l + "\x00" + e.Texts[l])
	}
	return b.String()
}

// localeOrder is en, ru, then the other locales sorted.
func localeOrder(m map[string]string) []string {
	ls := slices.Sorted(maps.Keys(m))
	slices.SortStableFunc(ls, func(a, b string) int {
		rank := func(s string) int {
			switch s {
			case "en":
				return 0
			case "ru":
				return 1
			}
			return 2
		}
		return rank(a) - rank(b)
	})
	return ls
}

// JSON is the inventory with one entry per line.
func (inv *Inv) JSON() []byte {
	var b bytes.Buffer
	b.WriteString("{\"entries\": [\n")
	for i, e := range inv.Entries {
		b.WriteString("  {\"pkg\": ")
		b.Write(mustJSON(e.Pkg))
		b.WriteString(", \"texts\": {")
		for j, l := range localeOrder(e.Texts) {
			if j > 0 {
				b.WriteString(", ")
			}
			b.Write(mustJSON(l))
			b.WriteString(": ")
			b.Write(mustJSON(e.Texts[l]))
		}
		b.WriteString("}")
		if e.Count > 1 {
			fmt.Fprintf(&b, ", \"count\": %d", e.Count)
		}
		b.WriteString("}")
		if i < len(inv.Entries)-1 {
			b.WriteString(",")
		}
		b.WriteString("\n")
	}
	b.WriteString("]}\n")
	return b.Bytes()
}

func mustJSON(v any) []byte {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		panic(err)
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n"))
}

// synPkg is a package's files as parsed, with what the shapes need to know by name.
type synPkg struct {
	fset    *token.FileSet
	files   []*ast.File
	ruConst map[string]bool              // package constants whose value is "ru"
	helpers map[string]pickHelper        // pick helpers by name
	structs map[string][]string          // {ru, en} struct types by name: field order
	i18n    map[*ast.File]string         // the file's name of the i18n package ("" for none)
	locales map[string]string            // i18n constant name → locale
	printed map[ast.Node]string          // canonical forms already computed
	elided  map[*ast.CompositeLit]string // elided literals of a {ru, en} struct type: its name
	// self: the i18n package itself, whose literals name the locales without a qualifier.
	self bool
}

func parsePackage(paths []string) (*synPkg, error) {
	self := len(paths) > 0 && strings.HasSuffix(filepath.ToSlash(filepath.Dir(paths[0])), "/sdk/i18n")
	p := &synPkg{fset: token.NewFileSet(), ruConst: map[string]bool{}, helpers: map[string]pickHelper{},
		structs: map[string][]string{}, i18n: map[*ast.File]string{}, printed: map[ast.Node]string{},
		elided:  map[*ast.CompositeLit]string{},
		locales: map[string]string{"EN": "en", "RU": "ru", "DE": "de"}, self: self}
	slices.Sort(paths)
	for _, path := range paths {
		src, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		if privateOnly(src) {
			continue
		}
		f, err := parser.ParseFile(p.fset, path, src, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		p.files = append(p.files, f)
		p.i18n[f] = ""
		for _, imp := range f.Imports {
			path, _ := strconv.Unquote(imp.Path.Value)
			if strings.HasSuffix(path, "/sdk/i18n") {
				name := "i18n"
				if imp.Name != nil {
					name = imp.Name.Name
				}
				p.i18n[f] = name
			}
		}
	}
	for _, f := range p.files {
		for _, d := range f.Decls {
			gd, ok := d.(*ast.GenDecl)
			if !ok || gd.Tok != token.CONST {
				continue
			}
			for _, s := range gd.Specs {
				vs := s.(*ast.ValueSpec)
				for i, n := range vs.Names {
					if i < len(vs.Values) && isRULit(vs.Values[i]) {
						p.ruConst[n.Name] = true
					}
				}
			}
		}
	}
	for _, f := range p.files {
		for _, d := range f.Decls {
			switch d := d.(type) {
			case *ast.FuncDecl:
				if h, ok := p.pickShape(d); ok {
					p.helpers[d.Name.Name] = h
				}
			case *ast.GenDecl:
				for _, s := range d.Specs {
					ts, ok := s.(*ast.TypeSpec)
					if !ok {
						continue
					}
					if order, ok := ruEnStruct(ts); ok {
						p.structs[ts.Name.Name] = order
					}
				}
			}
		}
	}
	return p, nil
}

func isRULit(e ast.Expr) bool {
	b, ok := ast.Unparen(e).(*ast.BasicLit)
	return ok && b.Kind == token.STRING && b.Value == `"ru"`
}

func (p *synPkg) isRU(e ast.Expr) bool {
	if isRULit(e) {
		return true
	}
	id, ok := ast.Unparen(e).(*ast.Ident)
	return ok && p.ruConst[id.Name]
}

// localeCompare splits `L != "ru"` / `L == "ru"` (either order) syntactically.
func (p *synPkg) localeCompare(cond ast.Expr) (ast.Expr, bool, bool) {
	b, ok := ast.Unparen(cond).(*ast.BinaryExpr)
	if !ok || (b.Op != token.NEQ && b.Op != token.EQL) {
		return nil, false, false
	}
	switch {
	case p.isRU(b.Y) && !p.isRU(b.X):
		return b.X, b.Op == token.NEQ, true
	case p.isRU(b.X) && !p.isRU(b.Y):
		return b.Y, b.Op == token.NEQ, true
	}
	return nil, false, false
}

func (p *synPkg) pickShape(d *ast.FuncDecl) (pickHelper, bool) {
	if d.Recv != nil || d.Type.TypeParams != nil || d.Body == nil || len(d.Body.List) != 2 {
		return pickHelper{}, false
	}
	var names []string
	for _, f := range d.Type.Params.List {
		if id, ok := f.Type.(*ast.Ident); !ok || id.Name != "string" {
			return pickHelper{}, false
		}
		for _, n := range f.Names {
			names = append(names, n.Name)
		}
	}
	res := d.Type.Results
	if len(names) != 3 || res == nil || len(res.List) != 1 || len(res.List[0].Names) > 1 {
		return pickHelper{}, false
	}
	if id, ok := res.List[0].Type.(*ast.Ident); !ok || id.Name != "string" {
		return pickHelper{}, false
	}
	param := func(e ast.Expr) (int, bool) {
		id, ok := ast.Unparen(e).(*ast.Ident)
		if !ok {
			return 0, false
		}
		i := slices.Index(names, id.Name)
		return i, i >= 0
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
	l, neq, ok := p.localeCompare(ifs.Cond)
	if !ok {
		return pickHelper{}, false
	}
	li, ok := param(l)
	ii, ok1 := param(inner.Results[0])
	oi, ok2 := param(outer.Results[0])
	if !ok || !ok1 || !ok2 {
		return pickHelper{}, false
	}
	h := pickHelper{locale: li}
	if neq {
		h.en, h.ru = ii, oi
	} else {
		h.ru, h.en = ii, oi
	}
	return h, h.ru != h.en && h.ru != h.locale && h.en != h.locale
}

func ruEnStruct(ts *ast.TypeSpec) ([]string, bool) {
	st, ok := ts.Type.(*ast.StructType)
	if !ok || ts.TypeParams != nil || ts.Assign != token.NoPos {
		return nil, false
	}
	var names []string
	for _, f := range st.Fields.List {
		if f.Tag != nil || len(f.Names) == 0 {
			return nil, false
		}
		for _, n := range f.Names {
			names = append(names, n.Name)
		}
	}
	if len(names) != 2 || !slices.Contains(names, "ru") || !slices.Contains(names, "en") {
		return nil, false
	}
	return names, true
}

// markElided notes the elided element literals of a map, slice or array literal of a {ru, en}
// struct type.
func (p *synPkg) markElided(lit *ast.CompositeLit) {
	var elem ast.Expr
	switch t := lit.Type.(type) {
	case *ast.MapType:
		elem = t.Value
	case *ast.ArrayType:
		elem = t.Elt
	default:
		return
	}
	id, ok := elem.(*ast.Ident)
	if !ok {
		return
	}
	if _, ok := p.structs[id.Name]; !ok {
		return
	}
	for _, e := range lit.Elts {
		if kv, ok := e.(*ast.KeyValueExpr); ok {
			e = kv.Value
		}
		if c, ok := e.(*ast.CompositeLit); ok && c.Type == nil {
			p.elided[c] = id.Name
		}
	}
}

// collect returns the texts of the package: locale → canonical expression.
func (p *synPkg) collect() []map[string]string {
	var out []map[string]string
	for _, f := range p.files {
		ast.Inspect(f, func(n ast.Node) bool {
			if c, ok := n.(*ast.CompositeLit); ok {
				p.markElided(c)
			}
			return true
		})
	}
	for _, f := range p.files {
		i18nName := p.i18n[f]
		ast.Inspect(f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.CallExpr:
				if t, ok := p.pickCall(n, i18nName); ok {
					out = append(out, t)
				}
			case *ast.CompositeLit:
				if t, ok := p.literal(n, i18nName); ok {
					out = append(out, t)
				}
			case *ast.IndexExpr:
				if t, ok := p.boolSite(n, i18nName); ok {
					out = append(out, t)
				}
			}
			return true
		})
	}
	return out
}

func (p *synPkg) pickCall(c *ast.CallExpr, i18nName string) (map[string]string, bool) {
	id, ok := ast.Unparen(c.Fun).(*ast.Ident)
	if !ok || len(c.Args) != 3 {
		return nil, false
	}
	h, ok := p.helpers[id.Name]
	if !ok {
		return nil, false
	}
	return map[string]string{"ru": p.canon(c.Args[h.ru], i18nName), "en": p.canon(c.Args[h.en], i18nName)}, true
}

// localeKey is the locale an element key names: i18n.RU, a {ru, en} field name, a string literal
// in an i18n.Text.
func (p *synPkg) localeKey(k ast.Expr, i18nName string, plainNames, strings bool) (string, bool) {
	switch k := k.(type) {
	case *ast.SelectorExpr:
		if x, ok := k.X.(*ast.Ident); ok && i18nName != "" && x.Name == i18nName {
			l, ok := p.locales[k.Sel.Name]
			return l, ok
		}
	case *ast.Ident:
		if plainNames && (k.Name == "ru" || k.Name == "en") {
			return k.Name, true
		}
		if p.self {
			l, ok := p.locales[k.Name]
			return l, ok
		}
	case *ast.BasicLit:
		if strings && k.Kind == token.STRING {
			if s, err := strconv.Unquote(k.Value); err == nil && s != "" {
				return s, true
			}
		}
	}
	return "", false
}

func (p *synPkg) isI18nType(e ast.Expr, i18nName string) bool {
	switch e := e.(type) {
	case *ast.SelectorExpr:
		x, ok := e.X.(*ast.Ident)
		return ok && i18nName != "" && x.Name == i18nName && e.Sel.Name == "Text"
	case *ast.IndexExpr:
		s, ok := e.X.(*ast.SelectorExpr)
		if !ok {
			return false
		}
		x, ok := s.X.(*ast.Ident)
		return ok && i18nName != "" && x.Name == i18nName && s.Sel.Name == "Variants"
	}
	return false
}

func (p *synPkg) literal(lit *ast.CompositeLit, i18nName string) (map[string]string, bool) {
	if len(lit.Elts) == 0 {
		return nil, false
	}
	structOrder, isStruct := []string(nil), false
	if id, ok := lit.Type.(*ast.Ident); ok {
		structOrder, isStruct = p.structs[id.Name]
	} else if name, ok := p.elided[lit]; ok {
		structOrder, isStruct = p.structs[name], true
	}
	i18nType := lit.Type != nil && p.isI18nType(lit.Type, i18nName)
	out := map[string]string{}
	plainKeys := 0
	for i, e := range lit.Elts {
		kv, ok := e.(*ast.KeyValueExpr)
		if !ok {
			if !isStruct || i >= len(structOrder) {
				return nil, false
			}
			out[structOrder[i]] = p.canon(e, i18nName)
			continue
		}
		// Plain ru and en keys only in a {ru, en} struct literal, or an elided one in a map of
		// them; otherwise a key names a locale through the i18n package.
		plain := isStruct || (lit.Type == nil && !p.self)
		l, ok := p.localeKey(kv.Key, i18nName, plain, i18nType)
		if !ok {
			return nil, false
		}
		if id, isID := kv.Key.(*ast.Ident); isID && (id.Name == "ru" || id.Name == "en") {
			plainKeys++
		}
		out[l] = p.canon(kv.Value, i18nName)
	}
	if !isStruct && plainKeys > 0 && (plainKeys != 2 || len(out) != 2) {
		return nil, false // an elided literal with keys ru and en must be exactly {ru, en}
	}
	return out, len(out) > 0
}

func (p *synPkg) boolSite(ix *ast.IndexExpr, i18nName string) (map[string]string, bool) {
	lit, ok := ast.Unparen(ix.X).(*ast.CompositeLit)
	if !ok || len(lit.Elts) != 2 {
		return nil, false
	}
	mt, ok := lit.Type.(*ast.MapType)
	if !ok {
		return nil, false
	}
	if k, ok := mt.Key.(*ast.Ident); !ok || k.Name != "bool" {
		return nil, false
	}
	if v, ok := mt.Value.(*ast.Ident); !ok || v.Name != "string" {
		return nil, false
	}
	_, neq, ok := p.localeCompare(ix.Index)
	if !ok {
		return nil, false
	}
	out := map[string]string{}
	for _, e := range lit.Elts {
		kv, ok := e.(*ast.KeyValueExpr)
		if !ok {
			return nil, false
		}
		k, ok := kv.Key.(*ast.Ident)
		if !ok || (k.Name != "true" && k.Name != "false") {
			return nil, false
		}
		l := "ru"
		if (k.Name == "true") == neq {
			l = "en"
		}
		out[l] = p.canon(kv.Value, i18nName)
	}
	return out, len(out) == 2
}

// canon is e's canonical source: one line, gofmt spacing, and a localized operand (a pick call,
// an i18n.Text pick, a map[bool]string pick) in one form whatever its shape:
// «en: E | ru: R»@L.
func (p *synPkg) canon(e ast.Expr, i18nName string) string {
	if s, ok := p.printed[e]; ok {
		return s
	}
	s := p.canonOf(e, i18nName)
	p.printed[e] = s
	return s
}

func (p *synPkg) canonOf(e ast.Expr, i18nName string) string {
	if t, l, ok := p.localized(e, i18nName); ok {
		var parts []string
		for _, loc := range localeOrder(t) {
			parts = append(parts, loc+": "+t[loc])
		}
		return "«" + strings.Join(parts, " | ") + "»@" + l
	}
	// Print with the localized operands inside replaced by their canonical form.
	var repl []struct {
		start, end int
		s          string
	}
	ast.Inspect(e, func(n ast.Node) bool {
		x, ok := n.(ast.Expr)
		if !ok || x == e {
			return true
		}
		if _, _, ok := p.localized(x, i18nName); ok {
			repl = append(repl, struct {
				start, end int
				s          string
			}{p.fset.Position(x.Pos()).Offset, p.fset.Position(x.End()).Offset, p.canon(x, i18nName)})
			return false
		}
		return true
	})
	var buf bytes.Buffer
	if err := printer.Fprint(&buf, p.fset, e); err != nil {
		return fmt.Sprintf("<%v>", err)
	}
	printed := buf.String()
	if len(repl) > 0 {
		// Rebuild from the original source with the replacements, then normalise spacing.
		src, err := os.ReadFile(p.fset.Position(e.Pos()).Filename)
		if err == nil {
			base := p.fset.Position(e.Pos()).Offset
			end := p.fset.Position(e.End()).Offset
			var b strings.Builder
			pos := base
			for _, r := range repl {
				b.Write(src[pos:r.start])
				b.WriteString(r.s)
				pos = r.end
			}
			b.Write(src[pos:end])
			printed = b.String()
		}
	}
	return oneLine(printed)
}

// localized reports whether e is a localized operand and returns its texts and locale.
func (p *synPkg) localized(e ast.Expr, i18nName string) (map[string]string, string, bool) {
	e = ast.Unparen(e)
	if c, ok := e.(*ast.CallExpr); ok {
		if t, ok := p.pickCall(c, i18nName); ok {
			h := p.helpers[ast.Unparen(c.Fun).(*ast.Ident).Name]
			return t, p.canon(c.Args[h.locale], i18nName), true
		}
		// X.Pick(L) of an i18n literal.
		if sel, ok := c.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Pick" && len(c.Args) == 1 {
			if lit, ok := ast.Unparen(sel.X).(*ast.CompositeLit); ok && p.isI18nType(lit.Type, i18nName) {
				if t, ok := p.literal(lit, i18nName); ok {
					return t, p.canon(p.stripLocale(c.Args[0], i18nName), i18nName), true
				}
			}
		}
	}
	if ix, ok := e.(*ast.IndexExpr); ok {
		if t, ok := p.boolSite(ix, i18nName); ok {
			l, _, _ := p.localeCompare(ix.Index)
			return t, p.canon(l, i18nName), true
		}
	}
	return nil, "", false
}

// stripLocale is L of i18n.Locale(L).
func (p *synPkg) stripLocale(e ast.Expr, i18nName string) ast.Expr {
	if c, ok := ast.Unparen(e).(*ast.CallExpr); ok && len(c.Args) == 1 {
		if s, ok := c.Fun.(*ast.SelectorExpr); ok && s.Sel.Name == "Locale" {
			if x, ok := s.X.(*ast.Ident); ok && x.Name == i18nName {
				return c.Args[0]
			}
		}
	}
	return e
}

// oneLine joins the lines of a printed expression with single spaces outside string literals, and
// drops the comma gofmt puts before a line break.
func oneLine(s string) string {
	var b []byte
	inStr, raw := byte(0), false
	space := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inStr != 0 {
			b = append(b, c)
			if c == '\\' && !raw && i+1 < len(s) {
				i++
				b = append(b, s[i])
				continue
			}
			if c == inStr {
				inStr = 0
			}
			continue
		}
		switch c {
		case ' ', '\t', '\n', '\r':
			space = true
			continue
		case ')', '}', ']':
			if n := len(b); n > 0 && b[n-1] == ',' {
				b = b[:n-1]
			}
			space = false
		}
		if space {
			last := byte(0)
			if n := len(b); n > 0 {
				last = b[n-1]
			}
			if last != 0 && last != '(' && last != '{' && last != '[' && c != ',' {
				b = append(b, ' ')
			}
			space = false
		}
		if c == '"' || c == '\'' || c == '`' {
			inStr, raw = c, c == '`'
		}
		b = append(b, c)
	}
	return string(b)
}
