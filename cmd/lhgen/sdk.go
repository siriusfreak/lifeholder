package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"go/format"
	"go/types"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/tools/go/packages"
)

func init() {
	commands["sdk"] = command{usage: "sdk [-check] [-root DIR]  write the SDK facade sdk/**/facade_gen.go", run: runSDK}
}

// facadeFile is the generated file of a facade package.
const facadeFile = "facade_gen.go"

// modulePath is the Go module the facade lives in, derived from the SDK's path so that a rename
// of the module (which rewrites "<module>/<top-level folder>" literals, not the bare module path)
// moves it too.
var modulePath = strings.TrimSuffix(sdkModulePath, "/sdk")

// sdkModulePath is the SDK module's path.
const sdkModulePath = "github.com/siriusfreak/lifeholder/sdk"

func runSDK(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("sdk", flag.ContinueOnError)
	fs.SetOutput(stderr)
	check := fs.Bool("check", false, "write nothing; fail when a facade file is out of date")
	root := fs.String("root", ".", "the module's root")
	if err := fs.Parse(args); err != nil {
		return err
	}
	files, err := FacadeFiles(*root, facades)
	if err != nil {
		return err
	}
	var errs []error
	for _, dir := range slices.Sorted(maps.Keys(files)) {
		p := filepath.Join(*root, dir, facadeFile)
		have, _ := os.ReadFile(p)
		if bytes.Equal(have, files[dir]) {
			continue
		}
		if *check {
			errs = append(errs, fmt.Errorf("%s is out of date: run lhgen sdk", p))
			continue
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(p, files[dir], 0o644); err != nil {
			return err
		}
		fmt.Fprintln(stdout, "lhgen sdk:", p)
	}
	return errors.Join(errs...)
}

// facade is one package of the SDK: Dir under the module ("sdk/host"), what it says of itself, and
// the internal packages it re-exports.
type facade struct {
	Dir       string
	Doc       string
	Stability string // experimental | stable (ADR 0001 §8); empty: no Stability line
	From      []source
	// Embedded writes the file into a package of hand-written files (a module that aliases the
	// part of its kit that moved into sdk/ports): its comment is no package comment, which stays
	// the package's own.
	Embedded bool
}

// source is an internal package a facade re-exports: every exported name, or only Only; Skip
// leaves names out (with the reason in the facade table). Variables are re-exported only when
// they are errors or named in Vars: a copy taken at init would not follow a later assignment.
type source struct {
	Path string
	Only []string
	Skip []string
	Vars []string
	// AllVars re-exports every exported variable: for a module's alias of a port that moved into
	// the SDK (roadmap F10b), whose variables (catalogue kinds, lists, errors) nothing assigns.
	AllVars bool
}

// FacadeFiles generates every facade's file, by its folder.
func FacadeFiles(root string, fs []facade) (map[string][]byte, error) {
	var paths []string
	for _, f := range fs {
		for _, s := range f.From {
			paths = append(paths, s.Path)
		}
	}
	cfg := &packages.Config{Mode: packages.NeedName | packages.NeedTypes, Dir: root}
	pkgs, err := packages.Load(cfg, paths...)
	if err != nil {
		return nil, err
	}
	byPath := map[string]*packages.Package{}
	var errs []error
	for _, p := range pkgs {
		for _, e := range p.Errors {
			errs = append(errs, fmt.Errorf("%s: %s", p.PkgPath, e.Msg))
		}
		byPath[p.PkgPath] = p
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	out := map[string][]byte{}
	for _, f := range fs {
		b, err := f.generate(byPath)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f.Dir, err)
		}
		out[f.Dir] = b
	}
	return out, nil
}

// generate writes the facade's file.
func (f facade) generate(pkgs map[string]*packages.Package) ([]byte, error) {
	name := path.Base(f.Dir)
	im := newImports(name)
	srcAlias := map[string]string{}
	for _, s := range f.From {
		srcAlias[s.Path] = im.add(s.Path, pkgs[s.Path].Name)
	}
	var decls []string
	declared := map[string]string{}
	for _, s := range f.From {
		p := pkgs[s.Path]
		if p == nil || p.Types == nil {
			return nil, fmt.Errorf("package %s not loaded", s.Path)
		}
		alias := srcAlias[s.Path]
		scope := p.Types.Scope()
		names := scope.Names()
		for _, only := range slices.Concat(s.Only, s.Skip, s.Vars) {
			if o := scope.Lookup(only); o == nil || !o.Exported() {
				return nil, fmt.Errorf("%s has no exported %s", s.Path, only)
			}
		}
		for _, n := range names {
			obj := scope.Lookup(n)
			if !obj.Exported() || slices.Contains(s.Skip, n) || (len(s.Only) > 0 && !slices.Contains(s.Only, n)) {
				continue
			}
			d, ok, err := declare(obj, alias, s, im)
			if err != nil {
				return nil, fmt.Errorf("%s.%s: %w", s.Path, n, err)
			}
			if !ok {
				continue
			}
			if prev, dup := declared[n]; dup {
				return nil, fmt.Errorf("%s is exported by %s and %s", n, prev, s.Path)
			}
			declared[n] = s.Path
			decls = append(decls, d)
		}
	}
	var buf bytes.Buffer
	buf.WriteString("// Code generated by lhgen sdk. DO NOT EDIT.\n\n")
	for _, line := range strings.Split(strings.TrimSpace(f.Doc), "\n") {
		buf.WriteString(strings.TrimSpace("// "+strings.TrimSpace(line)) + "\n")
	}
	buf.WriteString("//\n// It re-exports, as type aliases and values:\n")
	for _, s := range f.From {
		buf.WriteString("//   - " + s.Path + "\n")
	}
	if f.Stability != "" {
		fmt.Fprintf(&buf, "//\n// Stability: %s\n", f.Stability)
	}
	if f.Embedded {
		buf.WriteString("\n")
	}
	fmt.Fprintf(&buf, "package %s\n\n", name)
	buf.WriteString(im.block())
	for _, d := range decls {
		buf.WriteString(d + "\n")
	}
	out, err := format.Source(buf.Bytes())
	if err != nil {
		return nil, fmt.Errorf("the generated code does not format: %w\n%s", err, buf.String())
	}
	return out, nil
}

// declare writes the facade's declaration of obj (false: obj is not re-exported).
func declare(obj types.Object, alias string, s source, im *imports) (string, bool, error) {
	q := alias + "." + obj.Name()
	switch o := obj.(type) {
	case *types.TypeName:
		var tps *types.TypeParamList
		switch t := o.Type().(type) {
		case *types.Named:
			if !o.IsAlias() {
				tps = t.TypeParams()
			}
		case *types.Alias:
			tps = t.TypeParams()
		}
		if tps.Len() == 0 {
			return fmt.Sprintf("// %s is %s.\ntype %s = %s", o.Name(), q, o.Name(), q), true, nil
		}
		params, args := typeParams(tps, im)
		return fmt.Sprintf("// %s is %s.\ntype %s[%s] = %s[%s]", o.Name(), q, o.Name(), params, q, args), true, nil
	case *types.Const:
		return fmt.Sprintf("// %s is %s.\nconst %s = %s", o.Name(), q, o.Name(), q), true, nil
	case *types.Var:
		if !types.Identical(o.Type(), types.Universe.Lookup("error").Type()) && !slices.Contains(s.Vars, o.Name()) && !s.AllVars {
			return "", false, nil
		}
		return fmt.Sprintf("// %s is %s (a copy taken at init).\nvar %s = %s", o.Name(), q, o.Name(), q), true, nil
	case *types.Func:
		sig := o.Type().(*types.Signature)
		if sig.TypeParams().Len() == 0 {
			return fmt.Sprintf("// %s is %s.\nvar %s = %s", o.Name(), q, o.Name(), q), true, nil
		}
		return genericWrapper(o, sig, q, im), true, nil
	}
	return "", false, fmt.Errorf("no facade for %T", obj)
}

// typeParams spells a type parameter list and its use as arguments.
func typeParams(tps *types.TypeParamList, im *imports) (string, string) {
	var params, args []string
	for i := range tps.Len() {
		tp := tps.At(i)
		params = append(params, tp.Obj().Name()+" "+types.TypeString(tp.Constraint(), im.qualifier))
		args = append(args, tp.Obj().Name())
	}
	return strings.Join(params, ", "), strings.Join(args, ", ")
}

// genericWrapper is a function forwarding to a generic function: Go has no function aliases.
func genericWrapper(o *types.Func, sig *types.Signature, q string, im *imports) string {
	params, targs := typeParams(sig.TypeParams(), im)
	var ins, call []string
	taken := map[string]bool{}
	for i := range sig.TypeParams().Len() {
		taken[sig.TypeParams().At(i).Obj().Name()] = true
	}
	for i := range sig.Params().Len() {
		v := sig.Params().At(i)
		n := v.Name()
		if n == "" || n == "_" || taken[n] || im.byAlias[n] != "" {
			n = fmt.Sprintf("p%d", i)
		}
		taken[n] = true
		t := types.TypeString(v.Type(), im.qualifier)
		if sig.Variadic() && i == sig.Params().Len()-1 {
			t = "..." + strings.TrimPrefix(t, "[]")
			ins = append(ins, n+" "+t)
			n += "..."
		} else {
			ins = append(ins, n+" "+t)
		}
		call = append(call, n)
	}
	var outs []string
	for i := range sig.Results().Len() {
		outs = append(outs, types.TypeString(sig.Results().At(i).Type(), im.qualifier))
	}
	res := strings.Join(outs, ", ")
	if len(outs) > 1 {
		res = "(" + res + ")"
	}
	ret := "return "
	if len(outs) == 0 {
		ret = ""
	}
	return fmt.Sprintf("// %s forwards to %s.\nfunc %s[%s](%s) %s { %s%s[%s](%s) }", o.Name(), q, o.Name(), params,
		strings.Join(ins, ", "), res, ret, q, targs, strings.Join(call, ", "))
}

// imports are the generated file's imports: each package once, under its own name unless that is
// taken (then its parent folder joins it: identity/port → identityport).
type imports struct {
	self    string
	byPath  map[string]string
	byAlias map[string]string
}

func newImports(self string) *imports {
	return &imports{self: self, byPath: map[string]string{}, byAlias: map[string]string{}}
}

func (im *imports) add(p, name string) string {
	if a, ok := im.byPath[p]; ok {
		return a
	}
	alias := name
	if _, taken := im.byAlias[alias]; taken || alias == im.self {
		alias = path.Base(path.Dir(p)) + name
	}
	for i := 2; ; i++ {
		if _, taken := im.byAlias[alias]; !taken && alias != im.self {
			break
		}
		alias = fmt.Sprintf("%s%d", name, i)
	}
	im.byPath[p], im.byAlias[alias] = alias, p
	return alias
}

func (im *imports) qualifier(p *types.Package) string { return im.add(p.Path(), p.Name()) }

func (im *imports) block() string {
	if len(im.byPath) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("import (\n")
	for _, p := range slices.Sorted(maps.Keys(im.byPath)) {
		a := im.byPath[p]
		if a == path.Base(p) {
			fmt.Fprintf(&b, "\t%q\n", p)
		} else {
			fmt.Fprintf(&b, "\t%s %q\n", a, p)
		}
	}
	b.WriteString(")\n\n")
	return b.String()
}
