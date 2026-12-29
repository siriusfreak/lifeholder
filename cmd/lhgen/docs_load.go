package main

// The extraction half of `lhgen docs` (ADR 0001 §12, ADR 0004 §10): it type-checks the module's
// packages and reads the reference out of the Go declarations themselves, so the reference cannot
// drift from the code. What it reads, and why that is the source:
//
//   - manifest fields: the struct types named in manifestTypes, and every struct of this module
//     they reach;
//   - the unit contract: the interfaces in contractTypes (module.Module, host.Host, pack.Pack) and
//     the methods of pack.Registrar;
//   - capabilities: every type argument of module.Capabilities[T], plus every interface a
//     module.Module value is type-asserted to (TriggerProvider, vocab.Consumer, ...): exactly what
//     the platform looks for on a module;
//   - extension points: every type argument of host.Contribute, host.All and host.Contributions,
//     with the packages that contribute and read; pack contribution points: every type argument
//     of pack.Provide, pack.Get, pack.GetOr, pack.Contribution and regimes.FromPacks;
//   - catalogue kinds: every catalog.Declare call, its catalog.Kind literal and its document type;
//   - vocabulary sets: every vocab.Set literal outside the vocab package, and the constant keys of
//     vocab.Values calls and vocab.Entry literals.
//
// Positions are written as module-relative file paths without line numbers, so an edit elsewhere
// in a file does not change the reference.

import (
	"errors"
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/tools/go/packages"
)

// The Go module the generator documents is modulePath (sdk.go), the facade's.

// Well-known declarations, by package path and name.
var (
	pkgModule  = modulePath + "/sdk/module"
	pkgHost    = modulePath + "/sdk/host"
	pkgPack    = modulePath + "/sdk/pack"
	pkgPlugin  = modulePath + "/sdk/plugin"
	pkgCatalog = modulePath + "/sdk/catalog"
	pkgVocab   = modulePath + "/sdk/vocab"
	pkgRegimes = modulePath + "/internal/platform/regimes"
)

// typeRef names a declaration: its package path and name.
type typeRef struct{ Pkg, Name string }

// manifestTypes are the manifests whose fields the reference lists. A type whose package this tree
// does not have is left out, so the list can name one before it exists; an SDK alias of a listed
// type is the same type and listed once.
var manifestTypes = []typeRef{
	{pkgPack, "Manifest"},
	{pkgPlugin, "Manifest"},
	{modulePath + "/sdk/plugin", "Manifest"},
}

// contractTypes are the interfaces a unit implements or is built from.
var contractTypes = []typeRef{
	{pkgModule, "Module"},
	{pkgHost, "Host"},
	{pkgPlugin, "Host"},
	{pkgPlugin, "ConfigReader"},
	{pkgPack, "Pack"},
}

// commonCatalogTypes are the envelope types every catalogue kind shares: the reference documents
// them once instead of under every kind.
var commonCatalogTypes = []typeRef{
	{pkgCatalog, "Header"},
	{pkgCatalog, "Entry"},
	{pkgCatalog, "Source"},
}

// loadPatterns are the trees whose packages are read; one that does not exist is skipped.
var loadPatterns = []string{"internal", "packs", "cmd", "server", "data", "sdk", "plugins"}

// model is everything the reference says.
type model struct {
	Manifests    []structDoc
	Contract     []ifaceDoc
	Registrar    []funcDoc
	Capabilities []capDoc
	Extensions   []pointDoc
	PackPoints   []pointDoc
	CommonTypes  []structDoc
	Kinds        []kindDoc
	// Undeclared are catalogue files whose kind no package declares (read by their own code, or
	// waiting for a consumer): kind -> data folder -> files.
	Undeclared map[string]map[string]int
	Sets       []setDoc
}

// fieldDoc is one field of a struct.
type fieldDoc struct {
	Name, YAML, Type, Doc string
	Inline                bool
}

// structDoc is a struct type with its fields.
type structDoc struct {
	Ref    string // "pack.Manifest"
	Pkg    string // module-relative package directory
	SDK    string // the SDK facade a unit imports it from ("github.com/siriusfreak/lifeholder/sdk/plugin"), "" for none
	Doc    string
	Fields []fieldDoc
	// Tagged: some field carries a yaml tag, so the YAML names are the decoder's, not a guess.
	Tagged bool
}

// funcDoc is a method or function.
type funcDoc struct{ Name, Signature, Doc string }

// ifaceDoc is an interface with its methods.
type ifaceDoc struct {
	Ref, Pkg, Doc string
	SDK           string // as structDoc's
	Methods       []funcDoc
}

// capDoc is a capability: an interface the platform finds on a module.
type capDoc struct {
	ifaceDoc
	CollectedIn   []string // files that collect or assert it
	ImplementedBy []string // packages with a module type that implements it
}

// pointDoc is an extension point or a pack contribution point.
type pointDoc struct {
	Ref, Pkg, Doc string
	SDK           string // as structDoc's
	Kind          string // "interface", "struct", "func", ...
	Methods       []funcDoc
	Providers     []string // packages that contribute or provide
	Readers       []string // packages that read
}

// kindDoc is a catalogue kind.
type kindDoc struct {
	ID            string
	Schema        int64
	RequireSource bool
	UniqueKeys    bool
	Overridable   bool
	OwnCheck      bool
	// Declared: registered with catalog.Declare, so a pack's data folder may hold it; otherwise the
	// declaring package reads its own files with the kind (core language data).
	Declared   bool
	DeclaredIn string // package directory
	File       string // file of the Declare call
	Document   string // the document type
	Types      []structDoc
	Files      map[string]int // data folder -> number of files of the kind
}

// setDoc is a vocabulary set.
type setDoc struct {
	Name, Shape, ShapeConst, Doc string
	Namespaced, RecordKinds      bool
	Columns                      []string
	DeclaredIn                   string
	Keys                         []keyDoc
	ComputedKeys                 []string // files whose vocab.Values calls add keys not known statically
}

// keyDoc is a key of a set and the package that registers it.
type keyDoc struct{ Key, Unit string }

// loader holds the type-checked packages and the index built over them.
type loader struct {
	root   string
	pkgs   []*packages.Package
	byPath map[string]*packages.Package
	// docs maps the position of a declared name (type, field, method, func, var) to its comment.
	docs map[token.Pos]*ast.CommentGroup
	// values maps a package-level var's position to its initialiser.
	values map[token.Pos]ast.Expr
	// specs maps a named type's position to its struct type expression's fields' order.
	fset *token.FileSet
}

// load type-checks every package of the module's trees under root.
func load(root string) (*loader, error) {
	var patterns []string
	for _, p := range loadPatterns {
		if st, err := os.Stat(filepath.Join(root, p)); err == nil && st.IsDir() {
			if _, err := os.Stat(filepath.Join(root, p, "go.mod")); err == nil {
				// A module of its own (sdk/, roadmap F10), required by this one: by import path.
				patterns = append(patterns, modulePath+"/"+p+"/...")
				continue
			}
			patterns = append(patterns, "./"+p+"/...")
		}
	}
	cfg := &packages.Config{
		Mode: packages.NeedName | packages.NeedFiles | packages.NeedSyntax | packages.NeedTypes |
			packages.NeedTypesInfo | packages.NeedImports,
		Dir: root,
		// The public build: the private overlay's packages and hooks are not documented.
		Env: append(os.Environ(), "GOFLAGS=-tags="),
	}
	pkgs, err := packages.Load(cfg, patterns...)
	if err != nil {
		return nil, err
	}
	var errs []error
	l := &loader{root: root, byPath: map[string]*packages.Package{}, docs: map[token.Pos]*ast.CommentGroup{},
		values: map[token.Pos]ast.Expr{}, fset: cfg.Fset}
	for _, p := range pkgs {
		for _, e := range p.Errors {
			errs = append(errs, fmt.Errorf("%s: %s", p.PkgPath, e.Msg))
		}
		if len(p.Syntax) == 0 || p.Types == nil {
			continue
		}
		if l.fset == nil {
			l.fset = p.Fset
		}
		l.pkgs = append(l.pkgs, p)
		l.byPath[p.PkgPath] = p
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	sort.Slice(l.pkgs, func(i, j int) bool { return l.pkgs[i].PkgPath < l.pkgs[j].PkgPath })
	for _, p := range l.pkgs {
		for _, f := range p.Syntax {
			l.indexFile(f)
		}
	}
	return l, nil
}

// indexFile records the comments of every declared name in f and the initialisers of its vars.
func (l *loader) indexFile(f *ast.File) {
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			if d.Doc != nil {
				l.docs[d.Name.Pos()] = d.Doc
			}
		case *ast.GenDecl:
			for _, s := range d.Specs {
				switch s := s.(type) {
				case *ast.TypeSpec:
					doc := s.Doc
					if doc == nil && len(d.Specs) == 1 {
						doc = d.Doc
					}
					if doc != nil {
						l.docs[s.Name.Pos()] = doc
					}
				case *ast.ValueSpec:
					doc := s.Doc
					if doc == nil && len(d.Specs) == 1 {
						doc = d.Doc
					}
					for i, n := range s.Names {
						if doc != nil {
							l.docs[n.Pos()] = doc
						}
						if i < len(s.Values) {
							l.values[n.Pos()] = s.Values[i]
						}
					}
				}
			}
		}
	}
	ast.Inspect(f, func(n ast.Node) bool {
		var fields *ast.FieldList
		switch n := n.(type) {
		case *ast.StructType:
			fields = n.Fields
		case *ast.InterfaceType:
			fields = n.Methods
		default:
			return true
		}
		for _, fd := range fields.List {
			doc := fd.Doc
			if doc == nil {
				doc = fd.Comment
			}
			if doc == nil {
				continue
			}
			for _, n := range fd.Names {
				l.docs[n.Pos()] = doc
			}
			if len(fd.Names) == 0 { // embedded
				l.docs[embeddedPos(fd.Type)] = doc
			}
		}
		return true
	})
}

// embeddedPos is the position of an embedded field's type name, which go/types uses as the field's.
func embeddedPos(e ast.Expr) token.Pos {
	switch e := e.(type) {
	case *ast.StarExpr:
		return embeddedPos(e.X)
	case *ast.SelectorExpr:
		return e.Sel.Pos()
	case *ast.IndexExpr:
		return embeddedPos(e.X)
	case *ast.IndexListExpr:
		return embeddedPos(e.X)
	}
	return e.Pos()
}

// docOf is the comment of the declaration at pos, as text.
func (l *loader) docOf(pos token.Pos) string {
	if g, ok := l.docs[pos]; ok {
		return strings.TrimSpace(g.Text())
	}
	return ""
}

// relFile is a position's file, relative to the module root.
func (l *loader) relFile(pos token.Pos) string {
	f := l.fset.Position(pos).Filename
	if r, err := filepath.Rel(l.root, f); err == nil {
		return filepath.ToSlash(r)
	}
	return filepath.ToSlash(f)
}

// relPkg is a package path relative to the module ("internal/finance").
func relPkg(path string) string {
	if path == modulePath {
		return "."
	}
	return strings.TrimPrefix(path, modulePath+"/")
}

// lookup finds a named type of the loaded packages.
func (l *loader) lookup(r typeRef) *types.TypeName {
	p, ok := l.byPath[r.Pkg]
	if !ok {
		return nil
	}
	tn, _ := p.Types.Scope().Lookup(r.Name).(*types.TypeName)
	return tn
}

// qualifier writes other packages by name, as Go code does.
func qualifier(*types.Package) types.Qualifier {
	return func(p *types.Package) string { return p.Name() }
}

// typeString renders t with package names.
func typeString(t types.Type) string { return types.TypeString(t, qualifier(nil)) }

// refName is "pkg.Name" for a named type.
func refName(t types.Type) string {
	switch t := types.Unalias(t).(type) {
	case *types.Pointer:
		return "*" + refName(t.Elem())
	case *types.Named:
		o := t.Obj()
		name := o.Name()
		if o.Pkg() != nil {
			name = o.Pkg().Name() + "." + name
		}
		if args := t.TypeArgs(); args != nil && args.Len() > 0 {
			var as []string
			for i := range args.Len() {
				as = append(as, typeString(args.At(i)))
			}
			name += "[" + strings.Join(as, ", ") + "]"
		}
		return name
	}
	return typeString(t)
}

// extract reads the whole model.
func (l *loader) extract() (*model, error) {
	m := &model{}
	if err := l.manifests(m); err != nil {
		return nil, err
	}
	if err := l.contract(m); err != nil {
		return nil, err
	}
	l.usages(m)
	if err := l.catalogues(m); err != nil {
		return nil, err
	}
	if err := l.vocabulary(m); err != nil {
		return nil, err
	}
	return m, nil
}

// --- manifests, contract ---------------------------------------------------------------------

func (l *loader) manifests(m *model) error {
	seen := map[*types.TypeName]bool{}
	var queue []*types.TypeName
	for _, r := range manifestTypes {
		if tn := l.lookup(r); tn != nil {
			// The SDK's alias (sdk/plugin.Manifest) is the same type as the one it names: listed
			// once, under its own package.
			if named, ok := types.Unalias(tn.Type()).(*types.Named); ok {
				tn = named.Origin().Obj()
			}
			queue = append(queue, tn)
		}
	}
	if len(queue) == 0 {
		return errors.New("no manifest type found")
	}
	for len(queue) > 0 {
		tn := queue[0]
		queue = queue[1:]
		if seen[tn] {
			continue
		}
		seen[tn] = true
		sd, nested, ok := l.structOf(tn, nil)
		if !ok {
			continue
		}
		m.Manifests = append(m.Manifests, sd)
		queue = append(queue, nested...)
	}
	return nil
}

// structOf documents a named struct type; nested lists the named struct types of this module its
// fields reach (through pointers, slices and maps) that are not in skip.
func (l *loader) structOf(tn *types.TypeName, skip map[string]bool) (structDoc, []*types.TypeName, bool) {
	return l.structOfType(tn.Type(), skip)
}

func (l *loader) structOfType(t types.Type, skip map[string]bool) (structDoc, []*types.TypeName, bool) {
	named, ok := types.Unalias(t).(*types.Named)
	if !ok {
		return structDoc{}, nil, false
	}
	st, ok := named.Underlying().(*types.Struct)
	if !ok {
		return structDoc{}, nil, false
	}
	obj := named.Origin().Obj()
	sd := structDoc{Ref: refName(named), Pkg: relPkg(obj.Pkg().Path()), SDK: sdkImport(obj.Pkg().Path(), obj.Name()),
		Doc: l.docOf(obj.Pos())}
	var nested []*types.TypeName
	for i := range st.NumFields() {
		f := st.Field(i)
		if !f.Exported() {
			continue
		}
		tag := reflect.StructTag(st.Tag(i))
		if _, ok := tag.Lookup("yaml"); ok {
			sd.Tagged = true
		}
		yname, inline, skipField := yamlName(f.Name(), tag)
		if skipField {
			continue
		}
		sd.Fields = append(sd.Fields, fieldDoc{Name: f.Name(), YAML: yname, Inline: inline, Type: typeString(f.Type()),
			Doc: l.docOf(f.Pos())})
		for _, n := range reachedStructs(f.Type()) {
			if !strings.HasPrefix(n.Obj().Pkg().Path(), modulePath+"/") && n.Obj().Pkg().Path() != modulePath {
				continue
			}
			if skip[refName(n)] {
				continue
			}
			nested = append(nested, n.Obj())
		}
	}
	return sd, nested, true
}

// yamlName is the field's YAML key as go.yaml.in/yaml/v3 reads it: the tag's name, else the
// field name in lower case; inline and "-" as the tag says.
func yamlName(field string, tag reflect.StructTag) (name string, inline, skip bool) {
	v, ok := tag.Lookup("yaml")
	if !ok {
		return strings.ToLower(field), false, false
	}
	parts := strings.Split(v, ",")
	if parts[0] == "-" {
		return "", false, true
	}
	if slices.Contains(parts[1:], "inline") {
		return "", true, false
	}
	if parts[0] == "" {
		return strings.ToLower(field), false, false
	}
	return parts[0], false, false
}

// reachedStructs lists the named struct types t is made of.
func reachedStructs(t types.Type) []*types.Named {
	switch t := types.Unalias(t).(type) {
	case *types.Pointer:
		return reachedStructs(t.Elem())
	case *types.Slice:
		return reachedStructs(t.Elem())
	case *types.Array:
		return reachedStructs(t.Elem())
	case *types.Map:
		return append(reachedStructs(t.Key()), reachedStructs(t.Elem())...)
	case *types.Named:
		if _, ok := t.Underlying().(*types.Struct); ok {
			return []*types.Named{t}
		}
	}
	return nil
}

func (l *loader) contract(m *model) error {
	for _, r := range contractTypes {
		tn := l.lookup(r)
		if tn == nil {
			return fmt.Errorf("contract type %s.%s not found", r.Pkg, r.Name)
		}
		d, ok := l.ifaceOf(tn.Type())
		if !ok {
			return fmt.Errorf("%s.%s is no interface", r.Pkg, r.Name)
		}
		m.Contract = append(m.Contract, d)
	}
	reg := l.lookup(typeRef{pkgPack, "Registrar"})
	if reg == nil {
		return errors.New("pack.Registrar not found")
	}
	ms := types.NewMethodSet(types.NewPointer(reg.Type()))
	for i := range ms.Len() {
		f := ms.At(i).Obj().(*types.Func)
		if !f.Exported() {
			continue
		}
		m.Registrar = append(m.Registrar, funcDoc{Name: f.Name(), Signature: sigString(f), Doc: l.docOf(f.Pos())})
	}
	// The generic contribution functions over a Registrar (pack.Provide).
	scope := l.byPath[pkgPack].Types.Scope()
	for _, n := range scope.Names() {
		f, ok := scope.Lookup(n).(*types.Func)
		if !ok || !f.Exported() {
			continue
		}
		sig := f.Type().(*types.Signature)
		if sig.Params().Len() > 0 && refName(sig.Params().At(0).Type()) == "*pack.Registrar" {
			m.Registrar = append(m.Registrar, funcDoc{Name: "pack." + f.Name(), Signature: sigString(f), Doc: l.docOf(f.Pos())})
		}
	}
	return nil
}

// ifaceOf documents a named interface with its methods (embedded ones included), sorted.
func (l *loader) ifaceOf(t types.Type) (ifaceDoc, bool) {
	named, ok := types.Unalias(t).(*types.Named)
	if !ok {
		return ifaceDoc{}, false
	}
	it, ok := named.Underlying().(*types.Interface)
	if !ok {
		return ifaceDoc{}, false
	}
	obj := named.Obj()
	d := ifaceDoc{Ref: refName(named), Pkg: relPkg(obj.Pkg().Path()), SDK: sdkImport(obj.Pkg().Path(), obj.Name()),
		Doc: l.docOf(obj.Pos())}
	for i := range it.NumMethods() {
		f := it.Method(i)
		d.Methods = append(d.Methods, funcDoc{Name: f.Name(), Signature: sigString(f), Doc: l.docOf(f.Pos())})
	}
	sort.Slice(d.Methods, func(i, j int) bool { return d.Methods[i].Name < d.Methods[j].Name })
	return d, true
}

// sigString is a func's signature without "func": "Name(h Node, v T)", with its type parameters.
func sigString(f *types.Func) string {
	return f.Name() + strings.TrimPrefix(types.TypeString(f.Type(), qualifier(nil)), "func")
}

// --- capabilities and extension points ---------------------------------------------------------

// genericUse is one instantiation of a generic function of interest.
type genericUse struct {
	fn   string // "module.Capabilities"
	arg  types.Type
	file string
	pkg  string
}

// interesting are the generic functions whose type arguments name capabilities and points.
var interesting = map[typeRef]string{
	{pkgModule, "Capabilities"}: "capability",
	{pkgHost, "Contribute"}:     "contribute",
	{pkgHost, "All"}:            "read",
	{pkgHost, "Contributions"}:  "read",
	{pkgPack, "Provide"}:        "pack-provide",
	{pkgPack, "Get"}:            "pack-read",
	{pkgPack, "GetOr"}:          "pack-read",
	{pkgPack, "Contribution"}:   "pack-read",
	{pkgRegimes, "FromPacks"}:   "pack-read",
}

func (l *loader) usages(m *model) {
	moduleIface := l.lookup(typeRef{pkgModule, "Module"}).Type()
	moduleIt := moduleIface.Underlying().(*types.Interface)

	roles := l.roles()
	caps := map[string]*capDoc{}
	capType := map[string]types.Type{}
	points := map[string]*pointDoc{}
	packPoints := map[string]*pointDoc{}

	addCap := func(t types.Type, file string) {
		if _, ok := types.Unalias(t).(*types.Named); !ok {
			return
		}
		if _, ok := t.Underlying().(*types.Interface); !ok {
			return
		}
		name := refName(t)
		c, ok := caps[name]
		if !ok {
			d, _ := l.ifaceOf(t)
			c = &capDoc{ifaceDoc: d}
			caps[name], capType[name] = c, t
		}
		c.CollectedIn = appendUnique(c.CollectedIn, file)
	}
	addPoint := func(set map[string]*pointDoc, t types.Type, pkg string, provider bool) {
		if _, isParam := t.(*types.TypeParam); isParam {
			return
		}
		name := refName(t)
		p, ok := set[name]
		if !ok {
			p = l.pointOf(t)
			set[name] = p
		}
		if provider {
			p.Providers = appendUnique(p.Providers, pkg)
		} else {
			p.Readers = appendUnique(p.Readers, pkg)
		}
	}

	for _, p := range l.pkgs {
		info := p.TypesInfo
		pkg := relPkg(p.PkgPath)
		for id, inst := range info.Instances {
			f, ok := info.Uses[id].(*types.Func)
			if !ok || f.Pkg() == nil || inst.TypeArgs.Len() == 0 {
				continue
			}
			role, ok := roles[typeRef{f.Pkg().Path(), f.Name()}]
			if !ok {
				continue
			}
			arg := inst.TypeArgs.At(0)
			if _, isParam := arg.(*types.TypeParam); isParam {
				continue
			}
			file := l.relFile(id.Pos())
			switch role {
			case "capability":
				addCap(arg, file)
			case "contribute":
				addPoint(points, arg, pkg, true)
			case "read":
				addPoint(points, arg, pkg, false)
			case "pack-provide":
				addPoint(packPoints, arg, pkg, true)
			case "pack-read":
				addPoint(packPoints, arg, pkg, false)
			}
		}
		// Interfaces a module.Module value is asserted to.
		isModuleExpr := func(e ast.Expr) bool {
			e = ast.Unparen(e)
			if c, ok := e.(*ast.CallExpr); ok && len(c.Args) == 1 {
				if tv, ok := info.Types[c.Fun]; ok && tv.IsType() {
					e = c.Args[0]
				}
			}
			tv, ok := info.Types[e]
			return ok && types.Identical(tv.Type, moduleIface)
		}
		for _, f := range p.Syntax {
			if strings.HasSuffix(l.relFile(f.Pos()), "_test.go") {
				continue
			}
			ast.Inspect(f, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.TypeAssertExpr:
					if n.Type != nil && isModuleExpr(n.X) {
						addCap(info.Types[n.Type].Type, l.relFile(n.Pos()))
					}
				case *ast.TypeSwitchStmt:
					var x ast.Expr
					switch a := n.Assign.(type) {
					case *ast.AssignStmt:
						x = a.Rhs[0].(*ast.TypeAssertExpr).X
					case *ast.ExprStmt:
						x = a.X.(*ast.TypeAssertExpr).X
					}
					if x == nil || !isModuleExpr(x) {
						return true
					}
					for _, cc := range n.Body.List {
						for _, e := range cc.(*ast.CaseClause).List {
							if tv, ok := info.Types[e]; ok && tv.IsType() {
								addCap(tv.Type, l.relFile(n.Pos()))
							}
						}
					}
				}
				return true
			})
		}
	}
	// The module types of the tree, for "implemented by".
	var modules []struct {
		pkg string
		t   types.Type
	}
	for _, p := range l.pkgs {
		if !strings.HasPrefix(p.PkgPath, modulePath+"/internal/") && !strings.HasPrefix(p.PkgPath, modulePath+"/packs/") &&
			!strings.HasPrefix(p.PkgPath, modulePath+"/plugins/") {
			continue
		}
		if strings.HasPrefix(p.PkgPath, pkgModule) {
			continue
		}
		scope := p.Types.Scope()
		for _, n := range scope.Names() {
			tn, ok := scope.Lookup(n).(*types.TypeName)
			if !ok || tn.IsAlias() || !tn.Exported() {
				continue
			}
			if _, isIface := tn.Type().Underlying().(*types.Interface); isIface {
				continue
			}
			pt := types.NewPointer(tn.Type())
			if types.Implements(pt, moduleIt) {
				modules = append(modules, struct {
					pkg string
					t   types.Type
				}{relPkg(p.PkgPath), pt})
			}
		}
	}
	for name, c := range caps {
		it := capType[name].Underlying().(*types.Interface)
		for _, mt := range modules {
			if types.Implements(mt.t, it) && !onlyFromBase(mt.t, it) {
				c.ImplementedBy = appendUnique(c.ImplementedBy, mt.pkg)
			}
		}
	}
	for _, c := range caps {
		sort.Strings(c.CollectedIn)
		sort.Strings(c.ImplementedBy)
		m.Capabilities = append(m.Capabilities, *c)
	}
	sort.Slice(m.Capabilities, func(i, j int) bool { return m.Capabilities[i].Ref < m.Capabilities[j].Ref })
	m.Extensions = sortedPoints(points)
	m.PackPoints = sortedPoints(packPoints)
}

// onlyFromBase reports whether t implements it only through methods promoted from an embedded
// module.Base (its empty defaults, such as Triggers), which is not implementing the capability.
func onlyFromBase(t types.Type, it *types.Interface) bool {
	for i := range it.NumMethods() {
		m := it.Method(i)
		obj, _, _ := types.LookupFieldOrMethod(t, true, m.Pkg(), m.Name())
		f, ok := obj.(*types.Func)
		if !ok {
			return false
		}
		recv := f.Type().(*types.Signature).Recv()
		if recv == nil || refName(recv.Type()) != "module.Base" {
			return false
		}
	}
	return true
}

// pointOf documents the type of an extension or contribution point.
func (l *loader) pointOf(t types.Type) *pointDoc {
	p := &pointDoc{Ref: refName(t), Kind: kindWord(t), SDK: sdkOf(t)}
	base := t
	if pt, ok := types.Unalias(t).(*types.Pointer); ok {
		base = pt.Elem()
	}
	if named, ok := types.Unalias(base).(*types.Named); ok {
		obj := named.Obj()
		if obj.Pkg() != nil {
			p.Pkg = relPkg(obj.Pkg().Path())
		}
		p.Doc = l.docOf(obj.Pos())
		if d, ok := l.ifaceOf(named); ok {
			p.Methods = d.Methods
		}
	}
	return p
}

// kindWord is the kind of a point's type, as the reference names it.
func kindWord(t types.Type) string {
	if pt, ok := types.Unalias(t).(*types.Pointer); ok {
		return "pointer to " + kindWord(pt.Elem())
	}
	switch t.Underlying().(type) {
	case *types.Interface:
		return "interface"
	case *types.Struct:
		return "struct"
	case *types.Signature:
		return "func"
	}
	return "type"
}

func sortedPoints(set map[string]*pointDoc) []pointDoc {
	var out []pointDoc
	for _, p := range set {
		sort.Strings(p.Providers)
		sort.Strings(p.Readers)
		out = append(out, *p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Ref < out[j].Ref })
	return out
}

func appendUnique(s []string, v string) []string {
	if slices.Contains(s, v) {
		return s
	}
	return append(s, v)
}

// --- catalogue kinds ---------------------------------------------------------------------------

func (l *loader) catalogues(m *model) error {
	common := map[string]bool{}
	for _, r := range commonCatalogTypes {
		tn := l.lookup(r)
		if tn == nil {
			return fmt.Errorf("catalogue type %s not found", r.Name)
		}
		sd, _, _ := l.structOf(tn, nil)
		m.CommonTypes = append(m.CommonTypes, sd)
		common[sd.Ref] = true
	}
	var errs []error
	declaredVars := map[*types.Var]bool{}
	for _, p := range l.pkgs {
		info := p.TypesInfo
		for _, f := range p.Syntax {
			file := l.relFile(f.Pos())
			if strings.HasSuffix(file, "_test.go") {
				continue
			}
			ast.Inspect(f, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok || len(call.Args) != 1 {
					return true
				}
				fn := calledFunc(info, call)
				if fn == nil || fn.Pkg() == nil || fn.Pkg().Path() != pkgCatalog || fn.Name() != "Declare" ||
					fn.Type().(*types.Signature).Recv() != nil {
					return true
				}
				k, err := l.kindOf(info, call.Args[0], common)
				if err != nil {
					errs = append(errs, fmt.Errorf("%s: %w", file, err))
					return true
				}
				if v := argVar(info, call.Args[0]); v != nil {
					declaredVars[v] = true
				}
				k.Declared, k.DeclaredIn, k.File = true, relPkg(p.PkgPath), file
				m.Kinds = append(m.Kinds, k)
				return true
			})
		}
	}
	// Package-level kinds nobody declares: the module reads its own files with them.
	for _, p := range l.pkgs {
		scope := p.Types.Scope()
		for _, n := range scope.Names() {
			v, ok := scope.Lookup(n).(*types.Var)
			if !ok || declaredVars[v] || !isKindType(v.Type()) {
				continue
			}
			file := l.relFile(v.Pos())
			if strings.HasSuffix(file, "_test.go") {
				continue
			}
			init, ok := l.values[v.Pos()]
			lit, isLit := ast.Unparen(init).(*ast.CompositeLit)
			if !ok || !isLit {
				continue
			}
			k, err := l.kindFromLit(v.Type().(*types.Named), lit, p.TypesInfo, common)
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", file, err))
				continue
			}
			k.DeclaredIn, k.File = relPkg(p.PkgPath), file
			m.Kinds = append(m.Kinds, k)
		}
	}
	if err := errors.Join(errs...); err != nil {
		return err
	}
	sort.Slice(m.Kinds, func(i, j int) bool {
		if m.Kinds[i].ID != m.Kinds[j].ID {
			return m.Kinds[i].ID < m.Kinds[j].ID
		}
		return m.Kinds[i].DeclaredIn < m.Kinds[j].DeclaredIn
	})
	files, err := l.catalogueFiles()
	if err != nil {
		return err
	}
	for i := range m.Kinds {
		m.Kinds[i].Files = files[m.Kinds[i].ID]
		delete(files, m.Kinds[i].ID)
	}
	m.Undeclared = files
	return nil
}

// calledFunc is the function a call calls, through an instantiation.
func calledFunc(info *types.Info, call *ast.CallExpr) *types.Func {
	fun := ast.Unparen(call.Fun)
	switch e := fun.(type) {
	case *ast.IndexExpr:
		fun = e.X
	case *ast.IndexListExpr:
		fun = e.X
	}
	var id *ast.Ident
	switch e := fun.(type) {
	case *ast.Ident:
		id = e
	case *ast.SelectorExpr:
		id = e.Sel
	default:
		return nil
	}
	f, _ := info.Uses[id].(*types.Func)
	return f
}

// kindOf reads the catalog.Kind value passed to Declare: a package-level var or a literal.
func (l *loader) kindOf(info *types.Info, arg ast.Expr, common map[string]bool) (kindDoc, error) {
	tv, ok := info.Types[arg]
	if !ok {
		return kindDoc{}, errors.New("catalog.Declare: argument without a type")
	}
	named, ok := types.Unalias(tv.Type).(*types.Named)
	if !ok || named.Origin().Obj().Pkg().Path() != pkgCatalog || named.Origin().Obj().Name() != "Kind" {
		return kindDoc{}, fmt.Errorf("catalog.Declare(%s): not a catalog.Kind", typeString(tv.Type))
	}
	lit, litInfo := l.literalOf(info, arg)
	if lit == nil {
		return kindDoc{}, fmt.Errorf("catalog.Declare(%s): the kind is not a literal or a package-level var with one",
			types.ExprString(arg))
	}
	return l.kindFromLit(named, lit, litInfo, common)
}

// isKindType reports whether t is an instance of catalog.Kind.
func isKindType(t types.Type) bool {
	named, ok := types.Unalias(t).(*types.Named)
	if !ok {
		return false
	}
	o := named.Origin().Obj()
	return o.Pkg() != nil && o.Pkg().Path() == pkgCatalog && o.Name() == "Kind"
}

// argVar is the package-level var an argument names, if it does.
func argVar(info *types.Info, arg ast.Expr) *types.Var {
	var id *ast.Ident
	switch e := ast.Unparen(arg).(type) {
	case *ast.Ident:
		id = e
	case *ast.SelectorExpr:
		id = e.Sel
	default:
		return nil
	}
	v, _ := info.Uses[id].(*types.Var)
	return v
}

// kindFromLit reads a catalog.Kind literal of type named.
func (l *loader) kindFromLit(named *types.Named, lit *ast.CompositeLit, litInfo *types.Info, common map[string]bool) (kindDoc, error) {
	k := kindDoc{}
	for _, e := range lit.Elts {
		kv, ok := e.(*ast.KeyValueExpr)
		if !ok {
			return kindDoc{}, errors.New("catalog.Kind literal without field names")
		}
		key := kv.Key.(*ast.Ident).Name
		val := litInfo.Types[kv.Value].Value
		switch key {
		case "ID":
			if val == nil || val.Kind() != constant.String {
				return kindDoc{}, errors.New("catalog.Kind: ID is not a constant")
			}
			k.ID = constant.StringVal(val)
		case "Schema":
			if val == nil {
				return kindDoc{}, fmt.Errorf("catalog kind %s: Schema is not a constant", k.ID)
			}
			k.Schema, _ = constant.Int64Val(val)
		case "RequireSource", "UniqueKeys", "Overridable":
			if val == nil || val.Kind() != constant.Bool {
				return kindDoc{}, fmt.Errorf("catalog kind %s: %s is not a constant", k.ID, key)
			}
			b := constant.BoolVal(val)
			switch key {
			case "RequireSource":
				k.RequireSource = b
			case "UniqueKeys":
				k.UniqueKeys = b
			default:
				k.Overridable = b
			}
		case "Check":
			if id, ok := kv.Value.(*ast.Ident); !ok || id.Name != "nil" {
				k.OwnCheck = true
			}
		}
	}
	if k.ID == "" {
		return kindDoc{}, errors.New("catalog.Kind without an ID")
	}
	doc := named.TypeArgs().At(0)
	k.Document = refName(doc)
	// The document and every struct of this module it reaches, the envelope types excepted.
	seen := map[string]bool{}
	queue := []types.Type{doc}
	for len(queue) > 0 {
		t := queue[0]
		queue = queue[1:]
		name := refName(t)
		if seen[name] || common[name] {
			continue
		}
		seen[name] = true
		sd, nested, ok := l.structOfType(t, common)
		if !ok {
			continue
		}
		k.Types = append(k.Types, sd)
		for _, n := range nested {
			queue = append(queue, n.Type())
		}
		// Generic instances (catalog.File[E, P]) reach their entries through the instance's fields.
		if st, ok := t.Underlying().(*types.Struct); ok {
			for i := range st.NumFields() {
				for _, n := range reachedStructs(st.Field(i).Type()) {
					queue = append(queue, n)
				}
			}
		}
	}
	return k, nil
}

// literalOf finds the composite literal of a kind: arg itself, &lit, or the initialiser of the
// package-level var arg names (in its own package's syntax).
func (l *loader) literalOf(info *types.Info, arg ast.Expr) (*ast.CompositeLit, *types.Info) {
	arg = ast.Unparen(arg)
	if u, ok := arg.(*ast.UnaryExpr); ok && u.Op == token.AND {
		arg = u.X
	}
	if lit, ok := arg.(*ast.CompositeLit); ok {
		return lit, info
	}
	var id *ast.Ident
	switch e := arg.(type) {
	case *ast.Ident:
		id = e
	case *ast.SelectorExpr:
		id = e.Sel
	default:
		return nil, nil
	}
	v, ok := info.Uses[id].(*types.Var)
	if !ok || v.Pkg() == nil {
		return nil, nil
	}
	init, ok := l.values[v.Pos()]
	if !ok {
		return nil, nil
	}
	lit, ok := ast.Unparen(init).(*ast.CompositeLit)
	if !ok {
		return nil, nil
	}
	p := l.byPath[v.Pkg().Path()]
	if p == nil {
		return nil, nil
	}
	return lit, p.TypesInfo
}

// catalogueFiles counts the catalogue files of each kind per data folder: every compiled pack's
// packs/<id>/data and the core's data/.
func (l *loader) catalogueFiles() (map[string]map[string]int, error) {
	var roots []string
	for _, p := range l.pkgs {
		rel := relPkg(p.PkgPath)
		if parts := strings.Split(rel, "/"); len(parts) == 2 && parts[0] == "packs" {
			roots = appendUnique(roots, rel+"/data")
		}
	}
	roots = append(roots, "data")
	out := map[string]map[string]int{}
	for _, r := range roots {
		dir := filepath.Join(l.root, r)
		if _, err := os.Stat(dir); err != nil {
			continue
		}
		err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || filepath.Ext(path) != ".yaml" {
				return err
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			id := catalogField(string(b))
			if id == "" {
				return nil
			}
			if out[id] == nil {
				out[id] = map[string]int{}
			}
			out[id][r]++
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// catalogField is the value of a file's top-level catalog: line.
func catalogField(s string) string {
	for line := range strings.Lines(s) {
		if v, ok := strings.CutPrefix(line, "catalog:"); ok {
			v = strings.TrimSpace(v)
			if i := strings.Index(v, "#"); i >= 0 {
				v = strings.TrimSpace(v[:i])
			}
			if u, err := strconv.Unquote(v); err == nil {
				return u
			}
			return strings.Trim(v, `'`)
		}
	}
	return ""
}

// --- vocabulary --------------------------------------------------------------------------------

func (l *loader) vocabulary(m *model) error {
	vp := l.byPath[pkgVocab]
	if vp == nil {
		return errors.New("package vocab not found")
	}
	setType := vp.Types.Scope().Lookup("Set").Type()
	entryType := vp.Types.Scope().Lookup("Entry").Type()
	shapes := map[string]string{} // pattern -> constant name
	for _, n := range vp.Types.Scope().Names() {
		if c, ok := vp.Types.Scope().Lookup(n).(*types.Const); ok && strings.HasPrefix(n, "Shape") {
			shapes[constant.StringVal(c.Val())] = n
		}
	}
	sets := map[string]*setDoc{}
	type key struct{ set, key, unit string }
	var keys []key
	computed := map[string][]string{}
	var errs []error
	addSet := func(s setDoc, pkg, file string) {
		if prev, dup := sets[s.Name]; dup {
			errs = append(errs, fmt.Errorf("%s: vocabulary set %s also declared in %s", file, s.Name, prev.DeclaredIn))
			return
		}
		s.DeclaredIn = pkg
		sets[s.Name] = &s
	}
	for _, p := range l.pkgs {
		if strings.HasPrefix(p.PkgPath, pkgVocab) {
			continue
		}
		info := p.TypesInfo
		pkg := relPkg(p.PkgPath)
		for _, f := range p.Syntax {
			file := l.relFile(f.Pos())
			if strings.HasSuffix(file, "_test.go") {
				continue
			}
			// Helpers that build a set from their parameters (`set := func(name, ...) vocab.Set`):
			// their literal is a template, read at each call with the call's constant arguments.
			templates := setTemplates(info, f, setType)
			inTemplate := func(n ast.Node) bool {
				for _, t := range templates {
					if n.Pos() >= t.body.Pos() && n.End() <= t.body.End() {
						return true
					}
				}
				return false
			}
			ast.Inspect(f, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.CompositeLit:
					tv, ok := info.Types[n]
					if !ok {
						return true
					}
					switch {
					case types.Identical(tv.Type, setType):
						if inTemplate(n) {
							return true
						}
						s, err := setOf(info, nil, n, shapes)
						if err != nil {
							errs = append(errs, fmt.Errorf("%s: %w", file, err))
							return true
						}
						addSet(s, pkg, file)
					case types.Identical(tv.Type, entryType):
						fs := fieldsOf(info, nil, n)
						if s, k := fs["Set"], fs["Key"]; s != nil && k != nil && s.Kind() == constant.String && k.Kind() == constant.String {
							keys = append(keys, key{constant.StringVal(s), constant.StringVal(k), pkg})
						}
					}
				case *ast.CallExpr:
					if tv, ok := info.Types[n]; ok && types.Identical(tv.Type, setType) {
						t := templateOf(info, n, templates)
						if t == nil {
							errs = append(errs, fmt.Errorf("%s: a vocab.Set built by %s, which is no template this generator reads",
								file, types.ExprString(n.Fun)))
							return true
						}
						s, err := setOf(info, t.bind(info, n), t.lit, shapes)
						if err != nil {
							errs = append(errs, fmt.Errorf("%s: %w", file, err))
							return true
						}
						addSet(s, pkg, file)
						return true
					}
					fn := calledFunc(info, n)
					if fn == nil || fn.Pkg() == nil || fn.Pkg().Path() != pkgVocab || fn.Name() != "Values" || len(n.Args) == 0 {
						return true
					}
					sv := info.Types[n.Args[0]].Value
					if sv == nil || sv.Kind() != constant.String {
						errs = append(errs, fmt.Errorf("%s: vocab.Values with a set name that is not a constant", file))
						return true
					}
					set := constant.StringVal(sv)
					if n.Ellipsis.IsValid() {
						computed[set] = appendUnique(computed[set], file)
						return true
					}
					for _, a := range n.Args[1:] {
						v := info.Types[a].Value
						if v == nil || v.Kind() != constant.String {
							computed[set] = appendUnique(computed[set], file)
							continue
						}
						keys = append(keys, key{set, constant.StringVal(v), pkg})
					}
				}
				return true
			})
		}
	}
	if err := errors.Join(errs...); err != nil {
		return err
	}
	for _, k := range keys {
		s, ok := sets[k.set]
		if !ok {
			continue // a key of a set this build does not declare: the registry refuses it at start
		}
		if !slices.Contains(s.Keys, keyDoc{k.key, k.unit}) {
			s.Keys = append(s.Keys, keyDoc{k.key, k.unit})
		}
	}
	for name, files := range computed {
		if s, ok := sets[name]; ok {
			sort.Strings(files)
			s.ComputedKeys = files
		}
	}
	for _, s := range sets {
		sort.Slice(s.Keys, func(i, j int) bool { return s.Keys[i].Key < s.Keys[j].Key })
		m.Sets = append(m.Sets, *s)
	}
	sort.Slice(m.Sets, func(i, j int) bool { return m.Sets[i].Name < m.Sets[j].Name })
	return nil
}

// env binds a template's parameters to the constant arguments of one call.
type env map[types.Object]constant.Value

// setTemplate is a function whose body is `return vocab.Set{...}` over its parameters.
type setTemplate struct {
	obj    types.Object // the func, or the local var holding the func literal
	params []types.Object
	body   *ast.BlockStmt
	lit    *ast.CompositeLit
}

// bind maps the template's parameters to call's constant arguments (a non-constant one is left
// unbound, and setOf reports the field it fills).
func (t *setTemplate) bind(info *types.Info, call *ast.CallExpr) env {
	e := env{}
	for i, p := range t.params {
		if i < len(call.Args) {
			if v := info.Types[call.Args[i]].Value; v != nil {
				e[p] = v
			}
		}
	}
	return e
}

// setTemplates finds the set templates of f: func declarations and `name := func(...)` literals
// that return one vocab.Set built by a single literal.
func setTemplates(info *types.Info, f *ast.File, setType types.Type) []*setTemplate {
	var out []*setTemplate
	add := func(obj types.Object, ft *ast.FuncType, body *ast.BlockStmt) {
		if obj == nil || body == nil || ft.Results == nil || len(ft.Results.List) != 1 || len(body.List) != 1 {
			return
		}
		if tv, ok := info.Types[ft.Results.List[0].Type]; !ok || !types.Identical(tv.Type, setType) {
			return
		}
		ret, ok := body.List[0].(*ast.ReturnStmt)
		if !ok || len(ret.Results) != 1 {
			return
		}
		lit, ok := ast.Unparen(ret.Results[0]).(*ast.CompositeLit)
		if !ok {
			return
		}
		t := &setTemplate{obj: obj, body: body, lit: lit}
		for _, fld := range ft.Params.List {
			for _, n := range fld.Names {
				t.params = append(t.params, info.Defs[n])
			}
		}
		out = append(out, t)
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncDecl:
			if n.Recv == nil {
				add(info.Defs[n.Name], n.Type, n.Body)
			}
		case *ast.AssignStmt:
			if n.Tok == token.DEFINE && len(n.Lhs) == 1 && len(n.Rhs) == 1 {
				if id, ok := n.Lhs[0].(*ast.Ident); ok {
					if fl, ok := n.Rhs[0].(*ast.FuncLit); ok {
						add(info.Defs[id], fl.Type, fl.Body)
					}
				}
			}
		}
		return true
	})
	return out
}

// templateOf is the template a call calls, if any.
func templateOf(info *types.Info, call *ast.CallExpr, templates []*setTemplate) *setTemplate {
	id, ok := ast.Unparen(call.Fun).(*ast.Ident)
	if !ok {
		return nil
	}
	obj := info.Uses[id]
	for _, t := range templates {
		if t.obj == obj {
			return t
		}
	}
	return nil
}

// constOf is e's constant value, through the template's bound parameters.
func constOf(info *types.Info, e env, x ast.Expr) constant.Value {
	if v := info.Types[x].Value; v != nil {
		return v
	}
	if id, ok := ast.Unparen(x).(*ast.Ident); ok && e != nil {
		return e[info.Uses[id]]
	}
	return nil
}

// fieldsOf is a keyed literal's constant field values.
func fieldsOf(info *types.Info, e env, lit *ast.CompositeLit) map[string]constant.Value {
	out := map[string]constant.Value{}
	for _, el := range lit.Elts {
		if kv, ok := el.(*ast.KeyValueExpr); ok {
			if id, ok := kv.Key.(*ast.Ident); ok {
				out[id.Name] = constOf(info, e, kv.Value)
			}
		}
	}
	return out
}

// setOf reads a vocab.Set literal; its name, shape and columns must be constants.
func setOf(info *types.Info, e env, lit *ast.CompositeLit, shapes map[string]string) (setDoc, error) {
	var s setDoc
	for _, el := range lit.Elts {
		kv, ok := el.(*ast.KeyValueExpr)
		if !ok {
			return s, errors.New("vocab.Set literal without field names")
		}
		key := kv.Key.(*ast.Ident).Name
		val := constOf(info, e, kv.Value)
		str := func() (string, error) {
			if val == nil || val.Kind() != constant.String {
				return "", fmt.Errorf("vocab.Set %s: %s is not a constant", s.Name, key)
			}
			return constant.StringVal(val), nil
		}
		var err error
		switch key {
		case "Name":
			s.Name, err = str()
		case "Shape":
			s.Shape, err = str()
			s.ShapeConst = shapes[s.Shape]
		case "Doc":
			s.Doc, err = str()
		case "Namespaced", "RecordKinds":
			if val == nil || val.Kind() != constant.Bool {
				return s, fmt.Errorf("vocab.Set %s: %s is not a constant", s.Name, key)
			}
			if key == "Namespaced" {
				s.Namespaced = constant.BoolVal(val)
			} else {
				s.RecordKinds = constant.BoolVal(val)
			}
		case "Columns":
			cl, ok := kv.Value.(*ast.CompositeLit)
			if !ok {
				return s, fmt.Errorf("vocab.Set %s: Columns is not a literal", s.Name)
			}
			for _, ce := range cl.Elts {
				c, ok := ce.(*ast.CompositeLit)
				if !ok {
					return s, fmt.Errorf("vocab.Set %s: a column is not a literal", s.Name)
				}
				fs := fieldsOf(info, e, c)
				t, col := fs["Table"], fs["Column"]
				if t == nil || col == nil {
					return s, fmt.Errorf("vocab.Set %s: a column's table or name is not a constant", s.Name)
				}
				name := constant.StringVal(t) + "." + constant.StringVal(col)
				if a := fs["Array"]; a != nil && constant.BoolVal(a) {
					name += " (text[])"
				}
				s.Columns = append(s.Columns, name)
			}
		}
		if err != nil {
			return s, err
		}
	}
	if s.Name == "" {
		return s, errors.New("vocab.Set without a constant Name")
	}
	return s, nil
}
