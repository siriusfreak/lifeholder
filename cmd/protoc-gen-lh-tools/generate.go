package main

import (
	"errors"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"google.golang.org/protobuf/compiler/protogen"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	agentv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/agent/v1"
)

const (
	// defaultAgenttools is the core's agenttools package (agenttools_import names another one).
	defaultAgenttools = protogen.GoImportPath("github.com/siriusfreak/lifeholder/sdk/agenttools")
	connectPkg        = protogen.GoImportPath("connectrpc.com/connect/v2")
	contextPkg        = protogen.GoImportPath("context")
	optionsFile       = "lifeholder/agent/v1/options.proto"
	// registryDir is the core registry's package under the go_package prefix (gen/go/lhtools).
	registryDir = "lhtools"
)

type toolMethod struct {
	file        *protogen.File
	service     *protogen.Service
	method      *protogen.Method
	opt         *agentv1.Tool
	description string
	in, out     string
}

func toolOption(m *protogen.Method) (*agentv1.Tool, bool) {
	if !proto.HasExtension(m.Desc.Options(), agentv1.E_Tool) {
		return nil, false
	}
	o, ok := proto.GetExtension(m.Desc.Options(), agentv1.E_Tool).(*agentv1.Tool)
	return o, ok && o != nil
}

func isAgentService(s *protogen.Service) bool {
	return strings.HasSuffix(string(s.Desc.Name()), "AgentService")
}

func generate(p *protogen.Plugin, cfg config) error {
	var u *unit
	switch {
	case cfg.manifest != "":
		var err error
		if u, err = readUnit(cfg.manifest); err != nil {
			return err
		}
	case cfg.registry != "":
		return errors.New("registry_package needs manifest=: a registry of its own is a unit's (ADR 0001 §9)")
	}
	agenttoolsPkg := protogen.GoImportPath(cfg.agenttools)
	if agenttoolsPkg == "" {
		agenttoolsPkg = defaultAgenttools
	}
	var tools []*toolMethod
	var errs []error
	for _, f := range p.Files {
		if !f.Generate {
			continue
		}
		errs = append(errs, checkImports(f)...)
		for _, svc := range f.Services {
			for _, m := range svc.Methods {
				opt, ok := toolOption(m)
				switch {
				case !ok && isAgentService(svc):
					errs = append(errs, fmt.Errorf("%s: every method of an *AgentService is a tool: add (lifeholder.agent.v1.tool)", m.Desc.FullName()))
					continue
				case !ok:
					continue
				case !isAgentService(svc):
					errs = append(errs, fmt.Errorf("%s: tools live on an *AgentService (served in-process only), not on %s", m.Desc.FullName(), svc.Desc.Name()))
					continue
				}
				t := &toolMethod{file: f, service: svc, method: m, opt: opt, description: comment(m.Comments.Leading)}
				errs = append(errs, checkTool(t)...)
				if u != nil {
					errs = append(errs, unitRules(t, u)...)
				}
				var err error
				if t.in, err = schemaJSON(m.Input, modeInput); err != nil {
					errs = append(errs, fmt.Errorf("%s: arguments: %w", m.Desc.FullName(), err))
				}
				if t.out, err = schemaJSON(m.Output, modeOutput); err != nil {
					errs = append(errs, fmt.Errorf("%s: result: %w", m.Desc.FullName(), err))
				}
				tools = append(tools, t)
			}
		}
	}
	byName := map[string]*toolMethod{}
	for _, t := range tools {
		if o := byName[t.opt.GetName()]; o != nil {
			errs = append(errs, fmt.Errorf("tool name %q is taken by both %s and %s", t.opt.GetName(), o.method.Desc.FullName(), t.method.Desc.FullName()))
		}
		byName[t.opt.GetName()] = t
	}
	actions, err := actionDefaults(tools)
	errs = append(errs, err)
	if err := errors.Join(errs...); err != nil {
		return err
	}
	opts, ok := p.FilesByPath[optionsFile]
	if !ok {
		if len(tools) > 0 {
			return fmt.Errorf("tools need %s", optionsFile)
		}
		return nil
	}
	toolMsg := findMessage(opts, "Tool")
	if toolMsg == nil {
		return fmt.Errorf("%s has no message Tool", optionsFile)
	}
	for _, f := range p.Files {
		if f.Generate {
			if err := generateFile(p, f, tools, toolMsg, agenttoolsPkg); err != nil {
				return err
			}
		}
	}
	reg, err := registryFile(p, opts, cfg.registry)
	if err != nil || reg == nil {
		return err
	}
	return generateRegistry(p, reg, opts, tools, actions, agenttoolsPkg)
}

// registry is where the registry file goes: its name under the output root and its package.
type registry struct {
	filename   string
	importPath protogen.GoImportPath
}

// registryFile places the registry: under the output root of the generated files (the go_package
// prefix, which a file's import path and its generated name share), at <root>/lhtools by default or
// at pkg (registry_package). nil when no file is generated (nothing to register).
func registryFile(p *protogen.Plugin, opts *protogen.File, pkg string) (*registry, error) {
	ref := opts
	if !ref.Generate {
		ref = nil
		for _, f := range p.Files {
			if f.Generate {
				ref = f
				break
			}
		}
		if ref == nil {
			return nil, nil
		}
	}
	// A file's generated name and its import path end in the same directories: what precedes them
	// in the import path is the output root's (empty for paths=import).
	dir := path.Dir(ref.GeneratedFilenamePrefix)
	root, ok := strings.CutSuffix(string(ref.GoImportPath), dir)
	if !ok || (root != "" && !strings.HasSuffix(root, "/")) {
		return nil, fmt.Errorf("%s: go_package %s does not end in its directory %s", ref.Desc.Path(), ref.GoImportPath, dir)
	}
	if pkg == "" {
		if root == "" {
			// paths=import: the generated names are the import paths, so the go_package prefix is
			// unknown and <prefix>/lhtools cannot be derived.
			return nil, errors.New("paths=import needs registry_package=: the registry's place cannot be derived")
		}
		pkg = root + registryDir
	}
	rel, ok := strings.CutPrefix(pkg, root)
	if !ok || rel == "" {
		return nil, fmt.Errorf("registry_package %s is not under the output root %s of the generated files", pkg, root)
	}
	if !goIdent.MatchString(path.Base(rel)) {
		return nil, fmt.Errorf("registry_package %s: %s is not a package name", pkg, path.Base(rel))
	}
	return &registry{filename: rel + "/registry.lhtools.go", importPath: protogen.GoImportPath(pkg)}, nil
}

// goIdent is a package name the registry can have.
var goIdent = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

func findMessage(f *protogen.File, name protoreflect.Name) *protogen.Message {
	for _, m := range f.Messages {
		if m.Desc.Name() == name {
			return m
		}
	}
	return nil
}

// actionDefaults is the policy table (be-Q15): one entry per action kind; tools that record the
// same kind must agree on its class and mode.
func actionDefaults(tools []*toolMethod) (map[string]*toolMethod, error) {
	out := map[string]*toolMethod{}
	var errs []error
	for _, t := range tools {
		ak := t.opt.GetActionKind()
		if ak == "" {
			continue
		}
		if o := out[ak]; o != nil && (o.opt.GetRisk() != t.opt.GetRisk() || o.opt.GetDefaultMode() != t.opt.GetDefaultMode()) {
			errs = append(errs, fmt.Errorf("action kind %q: %s and %s disagree on risk or default_mode", ak, o.opt.GetName(), t.opt.GetName()))
			continue
		}
		if out[ak] == nil {
			out[ak] = t
		}
	}
	return out, errors.Join(errs...)
}

func header(g *protogen.GeneratedFile, source string) {
	g.P("// Code generated by protoc-gen-lh-tools. DO NOT EDIT.")
	if source != "" {
		g.P("// source: ", source)
	}
	g.P()
}

func specsVar(svc *protogen.Service) string   { return svc.GoName + "ToolSpecs" }
func clientType(svc *protogen.Service) string { return svc.GoName + "ToolClient" }
func toolsFunc(svc *protogen.Service) string  { return svc.GoName + "Tools" }

func generateFile(p *protogen.Plugin, f *protogen.File, tools []*toolMethod, toolMsg *protogen.Message, agenttoolsPkg protogen.GoImportPath) error {
	var mine []*toolMethod
	for _, t := range tools {
		if t.file == f {
			mine = append(mine, t)
		}
	}
	if len(mine) == 0 {
		return nil
	}
	g := p.NewGeneratedFile(f.GeneratedFilenamePrefix+".lhtools.go", f.GoImportPath)
	header(g, f.Desc.Path())
	g.P("package ", f.GoPackageName)
	g.P()
	for _, svc := range f.Services {
		var ts []*toolMethod
		for _, t := range mine {
			if t.service == svc {
				ts = append(ts, t)
			}
		}
		if len(ts) == 0 {
			continue
		}
		spec := g.QualifiedGoIdent(agenttoolsPkg.Ident("Spec"))
		g.P("// ", specsVar(svc), " are the tools of ", svc.Desc.Name(), ".")
		g.P("var ", specsVar(svc), " = []", spec, "{")
		for _, t := range ts {
			g.P("{")
			g.P("Procedure: ", strconv.Quote("/"+string(svc.Desc.FullName())+"/"+string(t.method.Desc.Name())), ",")
			if err := toolLiteral(g, toolMsg, t.opt); err != nil {
				return fmt.Errorf("%s: %w", t.method.Desc.FullName(), err)
			}
			g.P("Description: ", strconv.Quote(t.description), ",")
			g.P("InputSchema: ", goString(t.in), ",")
			g.P("OutputSchema: ", goString(t.out), ",")
			g.P("},")
		}
		g.P("}")
		g.P()
		g.P("// ", clientType(svc), " is what the tools call: the generated ", svc.GoName, "Client over the Agent server's")
		g.P("// in-process client (rpc.Servers.AgentClient).")
		g.P("type ", clientType(svc), " interface {")
		for _, t := range ts {
			g.P(t.method.GoName, "(", contextPkg.Ident("Context"), ", *", t.method.Input.GoIdent, ") (*", t.method.Output.GoIdent, ", error)")
		}
		g.P("}")
		g.P()
		g.P("// ", toolsFunc(svc), " builds the tools of ", svc.Desc.Name(), " over c.")
		g.P("func ", toolsFunc(svc), "(c ", clientType(svc), ") ([]", agenttoolsPkg.Ident("Tool"), ", error) {")
		g.P("out := make([]", agenttoolsPkg.Ident("Tool"), ", 0, ", len(ts), ")")
		for i, t := range ts {
			g.P("{")
			g.P("t, err := ", agenttoolsPkg.Ident("NewProto"), "(", specsVar(svc), "[", i, "], func(ctx ", contextPkg.Ident("Context"),
				", req *", t.method.Input.GoIdent, ") (*", t.method.Output.GoIdent, ", error) {")
			g.P("return c.", t.method.GoName, "(ctx, req)")
			g.P("})")
			g.P("if err != nil {")
			g.P("return nil, err")
			g.P("}")
			g.P("out = append(out, t)")
			g.P("}")
		}
		g.P("return out, nil")
		g.P("}")
		g.P()
	}
	return nil
}

// toolLiteral writes the option as a Go composite literal, field by field from the Tool message,
// so a field added to options.proto needs no change here.
func toolLiteral(g *protogen.GeneratedFile, msg *protogen.Message, opt *agentv1.Tool) error {
	r := opt.ProtoReflect()
	g.P("Tool: &", msg.GoIdent, "{")
	for _, f := range msg.Fields {
		fd := r.Descriptor().Fields().ByNumber(f.Desc.Number())
		if fd == nil || !r.Has(fd) {
			continue
		}
		v := r.Get(fd)
		one := func(x protoreflect.Value) (string, error) {
			switch fd.Kind() {
			case protoreflect.StringKind:
				return strconv.Quote(x.String()), nil
			case protoreflect.BoolKind:
				return strconv.FormatBool(x.Bool()), nil
			case protoreflect.EnumKind:
				for _, ev := range f.Enum.Values {
					if ev.Desc.Number() == x.Enum() {
						return g.QualifiedGoIdent(ev.GoIdent), nil
					}
				}
				return "", fmt.Errorf("%s: unknown value %d", f.Desc.Name(), x.Enum())
			}
			return "", fmt.Errorf("%s: kind %v is not supported in the Tool option", f.Desc.Name(), fd.Kind())
		}
		if fd.IsList() {
			l := v.List()
			elem := "string"
			if f.Enum != nil {
				elem = g.QualifiedGoIdent(f.Enum.GoIdent)
			}
			parts := make([]string, l.Len())
			for i := range l.Len() {
				s, err := one(l.Get(i))
				if err != nil {
					return err
				}
				parts[i] = s
			}
			g.P(f.GoName, ": []", elem, "{", strings.Join(parts, ", "), "},")
			continue
		}
		s, err := one(v)
		if err != nil {
			return err
		}
		g.P(f.GoName, ": ", s, ",")
	}
	g.P("},")
	return nil
}

// goString is s as a Go literal: a raw string when it can be one (the schemas stay readable).
func goString(s string) string {
	if strings.Contains(s, "`") || strings.Contains(s, "\r") {
		return strconv.Quote(s)
	}
	return "`" + s + "`"
}

func generateRegistry(p *protogen.Plugin, reg *registry, opts *protogen.File, tools []*toolMethod, actions map[string]*toolMethod,
	agenttoolsPkg protogen.GoImportPath) error {
	name := path.Base(string(reg.importPath))
	g := p.NewGeneratedFile(reg.filename, reg.importPath)
	header(g, "")
	g.P("// Package ", name, " is the registry of every agent tool generated in this run (ARCH-V2 §3.2 p.5):")
	g.P("// the specs in a fixed order (a prompt-cache prefix), the tools over the Agent server, the scopes")
	g.P("// each procedure needs, the policy defaults per action kind, what each tool's result can carry")
	g.P("// and the editable fields per message.")
	g.P("package ", name)
	g.P()

	sorted := slices.Clone(tools)
	slices.SortFunc(sorted, func(a, b *toolMethod) int { return strings.Compare(a.opt.GetName(), b.opt.GetName()) })
	index := map[*toolMethod]int{}
	for _, t := range tools {
		n := 0
		for _, o := range tools {
			if o == t {
				break
			}
			if o.service == t.service {
				n++
			}
		}
		index[t] = n
	}
	g.P("// Specs are every generated tool, sorted by name.")
	g.P("var Specs = []", agenttoolsPkg.Ident("Spec"), "{")
	for _, t := range sorted {
		g.P(t.file.GoImportPath.Ident(specsVar(t.service)), "[", index[t], "], // ", t.opt.GetName())
	}
	g.P("}")
	g.P()

	g.P("// Tools builds every generated tool over c, the Agent server's in-process client")
	g.P("// (rpc.Servers.AgentClient); agenttools.NewRegistry and NewOpsRegistry sort them by name.")
	g.P("func Tools(c *", connectPkg.Ident("Client"), ") ([]", agenttoolsPkg.Ident("Tool"), ", error) {")
	g.P("var out []", agenttoolsPkg.Ident("Tool"))
	var services []*toolMethod
	for _, t := range tools {
		if !slices.ContainsFunc(services, func(o *toolMethod) bool { return o.service == t.service }) {
			services = append(services, t)
		}
	}
	for _, t := range services {
		connectGo := protogen.GoImportPath(string(t.file.GoImportPath) + "/" + string(t.file.GoPackageName) + "connect")
		g.P("{")
		g.P("ts, err := ", t.file.GoImportPath.Ident(toolsFunc(t.service)), "(", connectGo.Ident("New"+t.service.GoName+"Client"), "(c))")
		g.P("if err != nil {")
		g.P("return nil, err")
		g.P("}")
		g.P("out = append(out, ts...)")
		g.P("}")
	}
	g.P("return out, nil")
	g.P("}")
	g.P()

	g.P("var scopes = map[string][]string{")
	for _, t := range sorted {
		quoted := make([]string, len(t.opt.GetScopes()))
		for i, s := range t.opt.GetScopes() {
			quoted[i] = strconv.Quote(s)
		}
		g.P(strconv.Quote("/"+string(t.service.Desc.FullName())+"/"+string(t.method.Desc.Name())), ": {", strings.Join(quoted, ", "), "},")
	}
	g.P("}")
	g.P()
	g.P("// ScopesFor returns the token scopes a procedure needs: rpc.Config.AgentScopes of the Agent")
	g.P("// server. Every tool has at least one (the generator refuses a tool without). nil for a")
	g.P("// procedure that is not a tool, which rpc.AgentAuth denies.")
	g.P("func ScopesFor(spec ", connectPkg.Ident("Spec"), ") []string { return scopes[spec.Procedure] }")
	g.P()

	agentPkg := opts.GoImportPath
	g.P("// ActionDefaults are the autonomy policy's defaults per action kind (be-Q15): the class of the")
	g.P("// plans, the default mode and the surfaces of the tools that record it.")
	g.P("var ActionDefaults = map[string]", agenttoolsPkg.Ident("ActionDefault"), "{")
	for _, ak := range slices.Sorted(maps.Keys(actions)) {
		t := actions[ak]
		var surfaces []string
		for _, s := range t.opt.GetSurfaces() {
			surfaces = append(surfaces, g.QualifiedGoIdent(agentPkg.Ident("Surface_"+s.String())))
		}
		g.P(strconv.Quote(ak), ": {Risk: ", agentPkg.Ident("Risk_"+t.opt.GetRisk().String()), ", Mode: ",
			agentPkg.Ident("Mode_"+t.opt.GetDefaultMode().String()), ", Surfaces: []", agentPkg.Ident("Surface"), "{", strings.Join(surfaces, ", "), "}},")
	}
	g.P("}")
	g.P()

	g.P("// Sources says what each tool's result can carry, by tool name: its untrusted_sources and")
	g.P("// reads_mail (ADR 0001 §9), which mark the agent session that read it.")
	g.P("var Sources = ", agenttoolsPkg.Ident("SourceTable"), "{")
	for _, t := range sorted {
		var untrusted []string
		for _, s := range t.opt.GetUntrustedSources() {
			if s != agentv1.Source_SOURCE_NONE {
				untrusted = append(untrusted, strconv.Quote(sourceName(s)))
			}
		}
		var fields []string
		if len(untrusted) > 0 {
			fields = append(fields, "Untrusted: []string{"+strings.Join(untrusted, ", ")+"}")
		}
		if t.opt.GetReadsMail() {
			fields = append(fields, "Mail: true")
		}
		g.P(strconv.Quote(t.opt.GetName()), ": {", strings.Join(fields, ", "), "},")
	}
	g.P("}")
	g.P()

	g.P("// Editable lists the fields marked (lifeholder.agent.v1.field).editable per message: what the")
	g.P("// shared change engine may edit (be-Q13) and the history archtest checks (be-Q14).")
	g.P("var Editable = map[string][]string{")
	for _, f := range p.Files {
		if !f.Generate {
			continue
		}
		var walk func(ms []*protogen.Message)
		walk = func(ms []*protogen.Message) {
			for _, m := range ms {
				var names []string
				for _, fl := range m.Fields {
					if o, ok := proto.GetExtension(fl.Desc.Options(), agentv1.E_Field).(*agentv1.Field); ok && o.GetEditable() {
						names = append(names, strconv.Quote(string(fl.Desc.Name())))
					}
				}
				if len(names) > 0 {
					g.P(strconv.Quote(string(m.Desc.FullName())), ": {", strings.Join(names, ", "), "},")
				}
				walk(m.Messages)
			}
		}
		walk(f.Messages)
	}
	g.P("}")
	return nil
}
