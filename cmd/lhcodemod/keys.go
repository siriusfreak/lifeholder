package main

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/tools/go/ast/astutil"
)

// keys (ADR 0009 §2 step 2, as built in I4) moves the i18n.Text literals of a package into the
// package's keyed catalogue, so other locales are overlay files (locales/<locale>.yaml) and no
// literal is left that a translator could not name:
//
//   - i18n.Text{i18n.RU: "…", i18n.EN: "…"} whose every value is a string literal (or a sum of
//     them) becomes texts.Message("<key>"); an elided one in a map or slice of i18n.Text too;
//   - with -sprintf, i18n.Text{i18n.RU: fmt.Sprintf("…", a…), i18n.EN: fmt.Sprintf("…", a…)} with
//     the same arguments in every locale becomes texts.Message("<key>").Sprintf(a…);
//   - anything else (a value computed per locale, a literal inside i18n.Messages, which already
//     has a key) stays and is reported.
//
// The catalogue is the file texts_i18n.go of the package: i18n.Register("<unit>", i18n.Messages{…})
// with the moved values verbatim (the server texts inventory reads them as before: a Messages
// entry is an i18n literal), and .WithOverlays of an embedded locales/ once the directory has
// files. A text found twice in a package gets one key. A key is the English text's first words;
// a second run keeps the keys it wrote and adds the new ones. The unit is the package's directory
// below internal/ (packs/<id>/… is <id>.…); a unit that already registers a catalogue under that
// name (a document catalogue) gets ".member". Files with build tags are read like any other.

// KeysOptions are the keys command's flags.
type KeysOptions struct {
	Dir     string
	Sprintf bool
	DryRun  bool
}

// KeysResult is what keys did per package.
type KeysResult struct {
	Packages []KeysPackage
}

// KeysPackage is one package's rewrite.
type KeysPackage struct {
	Dir     string
	Unit    string
	Var     string
	Moved   int
	Left    []string // positions of i18n literals left in place, with the reason
	files   map[string][]byte
	catalog []byte
}

const i18nImport = "github.com/siriusfreak/lifeholder/sdk/i18n"

// catalogueFile is the name of a package's catalogue.
const catalogueFile = "texts_i18n.go"

// Keys rewrites the packages under dirs (directories, not patterns).
func Keys(opt KeysOptions, dirs []string) (*KeysResult, error) {
	res := &KeysResult{}
	for _, d := range dirs {
		p, err := keysPackage(opt, d)
		if err != nil {
			return nil, err
		}
		if p != nil {
			res.Packages = append(res.Packages, *p)
		}
	}
	return res, nil
}

// Report prints a line per package and the literals left.
func (r *KeysResult) Report(w io.Writer) {
	for _, p := range r.Packages {
		fmt.Fprintf(w, "%s: %d moved into %s (unit %s, var %s), %d left\n", p.Dir, p.Moved, catalogueFile, p.Unit, p.Var, len(p.Left))
		for _, l := range p.Left {
			fmt.Fprintf(w, "  left %s\n", l)
		}
	}
}

// Write writes the rewritten files and catalogues.
func (r *KeysResult) Write() error {
	for _, p := range r.Packages {
		for name, src := range p.files {
			if err := os.WriteFile(name, src, 0o644); err != nil {
				return err
			}
		}
		if p.catalog != nil {
			if err := os.WriteFile(filepath.Join(p.Dir, catalogueFile), p.catalog, 0o644); err != nil {
				return err
			}
		}
	}
	return nil
}

type keyedEntry struct {
	key  string
	src  string // the elided literal, {i18n.RU: …, i18n.EN: …}
	sig  string // locale → value source, to find a text twice
	from string
}

type siteEdit struct {
	start, end int
	repl       string
}

var nonWord = regexp.MustCompile(`[^a-z0-9]+`)

// slug is a key from an English text: its first words, lower case, joined by _.
func slug(en string) string {
	s := nonWord.ReplaceAllString(strings.ToLower(en), " ")
	words := strings.Fields(s)
	if len(words) > 6 {
		words = words[:6]
	}
	k := strings.Join(words, "_")
	if k == "" {
		k = "text"
	}
	if len(k) > 60 {
		k = strings.TrimRight(k[:60], "_")
	}
	return k
}

// unitOf is the catalogue unit of a package directory, relative to the module root.
func unitOf(rel string) string {
	rel = filepath.ToSlash(rel)
	switch {
	case strings.HasPrefix(rel, "internal/"):
		rel = strings.TrimPrefix(rel, "internal/")
	case strings.HasPrefix(rel, "packs/"):
		rel = strings.TrimPrefix(rel, "packs/")
	}
	return strings.ReplaceAll(rel, "/", ".")
}

func moduleRoot(dir string) (string, error) {
	d, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(d, "go.mod")); err == nil {
			return d, nil
		}
		parent := filepath.Dir(d)
		if parent == d {
			return "", fmt.Errorf("no go.mod above %s", dir)
		}
		d = parent
	}
}

type keysFile struct {
	name string
	src  []byte
	f    *ast.File
	i18n string // the file's name of the i18n package, "" when it does not import it
}

func keysPackage(opt KeysOptions, dir string) (*KeysPackage, error) {
	root, err := moduleRoot(dir)
	if err != nil {
		return nil, err
	}
	abs, _ := filepath.Abs(dir)
	rel, _ := filepath.Rel(root, abs)
	names, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		return nil, err
	}
	slices.Sort(names)
	fset := token.NewFileSet()
	var files []*keysFile
	declared := map[string]bool{}
	registered := map[string]bool{}
	existing := map[string]keyedEntry{} // key → entry of an existing catalogue
	var catVar, catUnit string
	for _, name := range names {
		src, err := os.ReadFile(name)
		if err != nil {
			return nil, err
		}
		f, err := parser.ParseFile(fset, name, src, parser.ParseComments)
		if err != nil {
			return nil, err
		}
		for _, d := range f.Decls {
			switch d := d.(type) {
			case *ast.FuncDecl:
				if d.Recv == nil {
					declared[d.Name.Name] = true
				}
			case *ast.GenDecl:
				for _, s := range d.Specs {
					switch s := s.(type) {
					case *ast.ValueSpec:
						for _, n := range s.Names {
							declared[n.Name] = true
						}
					case *ast.TypeSpec:
						declared[s.Name.Name] = true
					}
				}
			}
		}
		kf := &keysFile{name: name, src: src, f: f}
		for _, imp := range f.Imports {
			if p, _ := strconv.Unquote(imp.Path.Value); p == i18nImport {
				kf.i18n = "i18n"
				if imp.Name != nil {
					kf.i18n = imp.Name.Name
				}
			}
		}
		if kf.i18n != "" {
			ast.Inspect(f, func(n ast.Node) bool {
				c, ok := n.(*ast.CallExpr)
				if !ok || len(c.Args) < 1 {
					return true
				}
				if sel, ok := c.Fun.(*ast.SelectorExpr); ok && isIdent(sel.X, kf.i18n) && (sel.Sel.Name == "Register" || sel.Sel.Name == "RegisterDocument") {
					if u, err := strconv.Unquote(literalSource(src, fset, c.Args[0])); err == nil {
						registered[u] = true
					}
				}
				return true
			})
		}
		if filepath.Base(name) == catalogueFile {
			catVar, catUnit = readCatalogue(fset, f, src, kf.i18n, existing)
			continue
		}
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		files = append(files, kf)
	}
	p := &KeysPackage{Dir: dir, files: map[string][]byte{}}
	p.Unit, p.Var = catUnit, catVar
	if p.Unit == "" {
		p.Unit = unitOf(rel)
		if registered[p.Unit] {
			p.Unit += ".member"
		}
	}
	if p.Var == "" {
		for _, v := range []string{"texts", "uiTexts", "i18nTexts", "unitTexts"} {
			if !declared[v] {
				p.Var = v
				break
			}
		}
		if p.Var == "" {
			return nil, fmt.Errorf("%s: no free name for the catalogue", dir)
		}
	}
	bySig := map[string]string{}
	usedKeys := map[string]bool{}
	for k, e := range existing {
		bySig[e.sig] = k
		usedKeys[k] = true
	}
	entries := map[string]keyedEntry{}
	for k, e := range existing {
		entries[k] = e
	}
	keyFor := func(sig, en, src, from string) string {
		if k, ok := bySig[sig]; ok {
			return k
		}
		base := slug(en)
		k := base
		for i := 2; usedKeys[k]; i++ {
			k = fmt.Sprintf("%s_%d", base, i)
		}
		usedKeys[k] = true
		bySig[sig] = k
		entries[k] = keyedEntry{key: k, src: src, sig: sig, from: from}
		return k
	}
	for _, kf := range files {
		if kf.i18n == "" {
			continue
		}
		var edits []siteEdit
		ast.Inspect(kf.f, func(n ast.Node) bool {
			lit, ok := n.(*ast.CompositeLit)
			if !ok {
				return true
			}
			if isSel(lit.Type, kf.i18n, "Messages") {
				return false // keyed already
			}
			var elided []*ast.CompositeLit
			if elemIsText(lit.Type, kf.i18n) {
				for _, el := range lit.Elts {
					v := el
					if kv, ok := el.(*ast.KeyValueExpr); ok {
						v = kv.Value
					}
					if c, ok := v.(*ast.CompositeLit); ok && c.Type == nil {
						elided = append(elided, c)
					}
				}
			}
			cands := elided
			if isSel(lit.Type, kf.i18n, "Text") {
				cands = append([]*ast.CompositeLit{lit}, cands...)
			}
			for _, c := range cands {
				pos := fset.Position(c.Pos())
				where := fmt.Sprintf("%s:%d", filepath.Base(kf.name), pos.Line)
				vals, en, ok := localeValues(c, kf.i18n)
				if !ok {
					p.Left = append(p.Left, where+": not keyed by locale constants")
					continue
				}
				start, end := fset.Position(c.Pos()).Offset, fset.Position(c.End()).Offset
				if lits, ok := allLiterals(vals); ok {
					src, sig := elidedSource(kf.src, fset, vals, lits)
					k := keyFor(sig, en(lits), src, where)
					edits = append(edits, siteEdit{start, end, fmt.Sprintf("%s.Message(%q)", p.Var, k)})
					p.Moved++
					continue
				}
				if formats, args, ok := sprintfShape(kf.src, fset, vals); ok && opt.Sprintf {
					src, sig := elidedSource(kf.src, fset, vals, formats)
					k := keyFor(sig, en(formats), src, where)
					edits = append(edits, siteEdit{start, end, fmt.Sprintf("%s.Message(%q).Sprintf(%s)", p.Var, k, args)})
					p.Moved++
					continue
				}
				p.Left = append(p.Left, where+": a value computed per locale")
			}
			return true
		})
		if len(edits) == 0 {
			continue
		}
		slices.SortFunc(edits, func(a, b siteEdit) int { return a.start - b.start })
		var b bytes.Buffer
		last := 0
		for _, e := range edits {
			if e.start < last {
				continue // inside an edit already made (an elided literal of a rewritten one)
			}
			b.Write(kf.src[last:e.start])
			b.WriteString(e.repl)
			last = e.end
		}
		b.Write(kf.src[last:])
		out, err := dropUnusedImport(kf.name, b.Bytes())
		if err != nil {
			return nil, fmt.Errorf("%s: %w", kf.name, err)
		}
		p.files[kf.name] = out
	}
	if len(entries) == 0 {
		return nil, nil
	}
	pkgName := ""
	for _, kf := range files {
		pkgName = kf.f.Name.Name
		break
	}
	if pkgName == "" {
		return nil, fmt.Errorf("%s: no package", dir)
	}
	cat, err := renderCatalogue(dir, pkgName, p.Unit, p.Var, entries)
	if err != nil {
		return nil, err
	}
	p.catalog = cat
	if opt.DryRun {
		p.files, p.catalog = nil, nil
	}
	return p, nil
}

// dropUnusedImport formats src and removes its imports of the i18n package and of fmt when nothing
// uses them any more (a moved literal was their last use).
func dropUnusedImport(name string, src []byte) ([]byte, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, name, src, parser.ParseComments)
	if err != nil {
		return nil, err
	}
	for _, imp := range slices.Clone(f.Imports) {
		path, _ := strconv.Unquote(imp.Path.Value)
		if (path != i18nImport && path != "fmt") || astutil.UsesImport(f, path) {
			continue
		}
		if imp.Name != nil {
			astutil.DeleteNamedImport(fset, f, imp.Name.Name, path)
		} else {
			astutil.DeleteImport(fset, f, path)
		}
	}
	var b bytes.Buffer
	if err := format.Node(&b, fset, f); err != nil {
		return nil, err
	}
	return format.Source(b.Bytes())
}

// readCatalogue reads an existing texts_i18n.go: its variable, unit and entries.
func readCatalogue(fset *token.FileSet, f *ast.File, src []byte, i18nName string, into map[string]keyedEntry) (string, string) {
	var v, unit string
	ast.Inspect(f, func(n ast.Node) bool {
		vs, ok := n.(*ast.ValueSpec)
		if !ok || len(vs.Names) != 1 || len(vs.Values) != 1 {
			return true
		}
		var reg *ast.CallExpr
		ast.Inspect(vs.Values[0], func(m ast.Node) bool {
			if c, ok := m.(*ast.CallExpr); ok {
				if sel, ok := c.Fun.(*ast.SelectorExpr); ok && isIdent(sel.X, i18nName) && sel.Sel.Name == "Register" && len(c.Args) == 2 {
					reg = c
				}
			}
			return reg == nil
		})
		if reg == nil {
			return true
		}
		v = vs.Names[0].Name
		unit, _ = strconv.Unquote(literalSource(src, fset, reg.Args[0]))
		msgs, ok := reg.Args[1].(*ast.CompositeLit)
		if !ok {
			return false
		}
		for _, el := range msgs.Elts {
			kv, ok := el.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			k, err := strconv.Unquote(literalSource(src, fset, kv.Key))
			c, isLit := kv.Value.(*ast.CompositeLit)
			if err != nil || !isLit {
				continue
			}
			vals, _, ok := localeValues(c, i18nName)
			if !ok {
				continue
			}
			lits, _ := allLiterals(vals)
			s, sig := elidedSource(src, fset, vals, lits)
			into[k] = keyedEntry{key: k, src: s, sig: sig}
		}
		return false
	})
	return v, unit
}

// localeValues are a literal's values by locale constant (RU, EN, ...), in source order; en reads
// the English string of a set of literal values.
func localeValues(c *ast.CompositeLit, i18nName string) ([][2]any, func(map[string]string) string, bool) {
	var vals [][2]any
	for _, el := range c.Elts {
		kv, ok := el.(*ast.KeyValueExpr)
		if !ok {
			return nil, nil, false
		}
		sel, ok := kv.Key.(*ast.SelectorExpr)
		if !ok || !isIdent(sel.X, i18nName) || len(sel.Sel.Name) < 2 || strings.ToUpper(sel.Sel.Name) != sel.Sel.Name {
			return nil, nil, false
		}
		vals = append(vals, [2]any{sel.Sel.Name, kv.Value})
	}
	if len(vals) == 0 {
		return nil, nil, false
	}
	return vals, func(m map[string]string) string { return m["EN"] }, true
}

// allLiterals reads values that are string literals or sums of them, by locale.
func allLiterals(vals [][2]any) (map[string]string, bool) {
	out := map[string]string{}
	for _, v := range vals {
		s, ok := constString(v[1].(ast.Expr))
		if !ok {
			return nil, false
		}
		out[v[0].(string)] = s
	}
	return out, true
}

func constString(e ast.Expr) (string, bool) {
	switch e := e.(type) {
	case *ast.BasicLit:
		if e.Kind != token.STRING {
			return "", false
		}
		s, err := strconv.Unquote(e.Value)
		return s, err == nil
	case *ast.BinaryExpr:
		if e.Op != token.ADD {
			return "", false
		}
		a, ok1 := constString(e.X)
		b, ok2 := constString(e.Y)
		return a + b, ok1 && ok2
	case *ast.ParenExpr:
		return constString(e.X)
	}
	return "", false
}

// sprintfShape reads values fmt.Sprintf(format, args...) whose formats are literals and whose
// arguments are the same source in every locale: the formats by locale and the arguments' source.
func sprintfShape(src []byte, fset *token.FileSet, vals [][2]any) (map[string]string, string, bool) {
	formats := map[string]string{}
	args := ""
	for i, v := range vals {
		call, ok := v[1].(*ast.CallExpr)
		if !ok || call.Ellipsis != token.NoPos || len(call.Args) < 2 {
			return nil, "", false
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || !isIdent(sel.X, "fmt") || sel.Sel.Name != "Sprintf" {
			return nil, "", false
		}
		f, ok := constString(call.Args[0])
		if !ok {
			return nil, "", false
		}
		var parts []string
		for _, a := range call.Args[1:] {
			parts = append(parts, literalSource(src, fset, a))
		}
		a := strings.Join(parts, ", ")
		if i > 0 && a != args {
			return nil, "", false
		}
		args = a
		formats[v[0].(string)] = f
	}
	return formats, args, true
}

// elidedSource is the catalogue entry of the values: {i18n.RU: …, i18n.EN: …} in the literal's
// order, each a string literal (the source verbatim for a literal value, the format for a
// Sprintf), and its signature.
func elidedSource(src []byte, fset *token.FileSet, vals [][2]any, strs map[string]string) (string, string) {
	var parts, sig []string
	for _, v := range vals {
		loc := v[0].(string)
		var s string
		if e := v[1].(ast.Expr); isConst(e) {
			s = oneLineSource(literalSource(src, fset, e))
		} else {
			s = strconv.Quote(strs[loc])
		}
		parts = append(parts, "i18n."+loc+": "+s)
		sig = append(sig, loc+"="+strs[loc])
	}
	slices.Sort(sig)
	return "{" + strings.Join(parts, ", ") + "}", strings.Join(sig, "\x00")
}

func isConst(e ast.Expr) bool { _, ok := constString(e); return ok }

// oneLineSource joins a sum of literals split over lines.
func oneLineSource(s string) string {
	if !strings.Contains(s, "\n") {
		return s
	}
	var b strings.Builder
	for i, l := range strings.Split(s, "\n") {
		if i > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(strings.TrimSpace(l))
	}
	return b.String()
}

func literalSource(src []byte, fset *token.FileSet, e ast.Node) string {
	return string(src[fset.Position(e.Pos()).Offset:fset.Position(e.End()).Offset])
}

func isIdent(e ast.Expr, name string) bool {
	id, ok := e.(*ast.Ident)
	return ok && id.Name == name
}

func isSel(e ast.Expr, pkg, name string) bool {
	sel, ok := e.(*ast.SelectorExpr)
	return ok && isIdent(sel.X, pkg) && sel.Sel.Name == name
}

// elemIsText reports a map or slice type whose elements are i18n.Text.
func elemIsText(t ast.Expr, i18nName string) bool {
	switch t := t.(type) {
	case *ast.MapType:
		return isSel(t.Value, i18nName, "Text")
	case *ast.ArrayType:
		return isSel(t.Elt, i18nName, "Text")
	}
	return false
}

// renderCatalogue writes texts_i18n.go: the entries sorted by key, and the overlays of locales/
// when it has files.
func renderCatalogue(dir, pkg, unit, v string, entries map[string]keyedEntry) ([]byte, error) {
	keys := make([]string, 0, len(entries))
	for k := range entries {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	overlays := false
	if ls, _ := filepath.Glob(filepath.Join(dir, "locales", "*.yaml")); len(ls) > 0 {
		overlays = true
	}
	var b bytes.Buffer
	fmt.Fprintf(&b, "package %s\n\n", pkg)
	if overlays {
		b.WriteString("import (\n\t\"embed\"\n\n\t\"" + i18nImport + "\"\n)\n\n")
	} else {
		b.WriteString("import \"" + i18nImport + "\"\n\n")
	}
	fmt.Fprintf(&b, "// %s is the unit's catalogue (ADR 0009 §2, sweep lhcodemod keys): the en and ru texts are\n", v)
	b.WriteString("// edited here, other locales in locales/<locale>.yaml (key: text), which it loads when registered.\n")
	b.WriteString("// A new text is a new key; go run ./cmd/lhcodemod keys moves new i18n.Text literals here.\n")
	if overlays {
		b.WriteString("//\n//go:embed locales\nvar overlayFiles embed.FS\n\n")
	}
	fmt.Fprintf(&b, "var %s = i18n.Register(%q, i18n.Messages{\n", v, unit)
	for _, k := range keys {
		fmt.Fprintf(&b, "\t%q: %s,\n", k, entries[k].src)
	}
	b.WriteString("})")
	if overlays {
		b.WriteString(".WithOverlays(overlayFiles, \"locales\")")
	}
	b.WriteString("\n")
	return format.Source(b.Bytes())
}
