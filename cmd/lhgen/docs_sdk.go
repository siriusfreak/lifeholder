package main

import (
	"go/ast"
	"go/types"
	"slices"
	"strings"
)

// The SDK side of the reference: a plugin imports only lifeholder/sdk/** (ADR 0001 §8), so the
// reference names, next to each type's own package, the facade a unit imports it from, and it
// counts a unit's calls through a facade's generic wrappers as calls of the functions they forward
// to. Since the flip (roadmap F10) the platform's declarations are in sdk/ themselves.

// sdkImport is the import path of the SDK facade that re-exports the declaration name of package
// pkgPath: the package itself when it is in sdk/, else the facade of the table of lhgen sdk
// (facades.go) that re-exports it, "" when none does. An unexported name is never re-exported.
func sdkImport(pkgPath, name string) string {
	if name == "" || !ast.IsExported(name) {
		return ""
	}
	if strings.HasPrefix(pkgPath, modulePath+"/sdk/") {
		return pkgPath // moved into the SDK (roadmap F10): the package itself
	}
	for _, f := range facades {
		for _, s := range f.From {
			if slices.Contains(s.Skip, name) || len(s.Only) > 0 && !slices.Contains(s.Only, name) {
				continue
			}
			switch {
			case s.Path == pkgPath && !strings.HasPrefix(f.Dir, "internal/"):
				return modulePath + "/" + f.Dir // a facade of the SDK over the core's package
			case modulePath+"/"+f.Dir == pkgPath && strings.HasPrefix(s.Path, modulePath+"/sdk/"):
				return s.Path // a module's alias of what moved into the SDK (roadmap F10b)
			}
		}
	}
	return ""
}

// sdkOf is sdkImport of a named type (through aliases and pointers), "" for any other type.
func sdkOf(t types.Type) string {
	if pt, ok := types.Unalias(t).(*types.Pointer); ok {
		t = pt.Elem()
	}
	named, ok := types.Unalias(t).(*types.Named)
	if !ok || named.Obj().Pkg() == nil {
		return ""
	}
	return sdkImport(named.Obj().Pkg().Path(), named.Obj().Name())
}

// roles are the interesting generic functions (usages) and the SDK's wrappers of them: a generic
// function of a package under sdk/ whose body is a single call of an interesting function, with
// its own type parameters passed on, plays that function's role.
func (l *loader) roles() map[typeRef]string {
	out := make(map[typeRef]string, len(interesting))
	for r, role := range interesting {
		out[r] = role
	}
	for _, p := range l.pkgs {
		if !strings.HasPrefix(p.PkgPath, modulePath+"/sdk/") {
			continue
		}
		for _, f := range p.Syntax {
			for _, d := range f.Decls {
				fd, ok := d.(*ast.FuncDecl)
				if !ok || fd.Recv != nil || fd.Type.TypeParams == nil || fd.Body == nil || len(fd.Body.List) != 1 {
					continue
				}
				call := singleCall(fd.Body.List[0])
				if call == nil {
					continue
				}
				target := calledFunc(p.TypesInfo, call)
				if target == nil || target.Pkg() == nil {
					continue
				}
				if role, ok := interesting[typeRef{target.Pkg().Path(), target.Name()}]; ok {
					out[typeRef{p.PkgPath, fd.Name.Name}] = role
				}
			}
		}
	}
	return out
}

// singleCall is the call a forwarding function's only statement makes: `return f(...)` or `f(...)`.
func singleCall(s ast.Stmt) *ast.CallExpr {
	switch s := s.(type) {
	case *ast.ReturnStmt:
		if len(s.Results) == 1 {
			c, _ := ast.Unparen(s.Results[0]).(*ast.CallExpr)
			return c
		}
	case *ast.ExprStmt:
		c, _ := ast.Unparen(s.X).(*ast.CallExpr)
		return c
	}
	return nil
}
