package main

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"google.golang.org/protobuf/compiler/protogen"
	"google.golang.org/protobuf/types/descriptorpb"

	agentv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/agent/v1"
)

// The project's rules for tools (ARCH-V2 §3.2 p.6, §2.1). A violation fails `buf generate`.

var toolName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

// maxDescription bounds a new tool's description (the method comment); longer help belongs in
// lh://help/<topic> (help_topic). The 51 frozen tools keep the descriptions they have.
const maxDescription = 600

var knownScopes = []string{"records:read", "records:plan", "records:apply", "jobs:run", "mail:read:self"}

const mailScope = "mail:read:self"

const planMessage = "lifeholder.agent.v1.Plan"

// checkTool checks one tool's option and method.
func checkTool(t *toolMethod) []error {
	var errs []error
	bad := func(format string, args ...any) {
		errs = append(errs, fmt.Errorf("%s (%s): %s", t.method.Desc.FullName(), t.opt.GetName(), fmt.Sprintf(format, args...)))
	}
	o := t.opt
	if !toolName.MatchString(o.GetName()) {
		bad("name must match %s", toolName)
	}
	if t.method.Desc.IsStreamingClient() || t.method.Desc.IsStreamingServer() {
		bad("a tool is a unary method")
	}
	if o.GetKind() == agentv1.ToolKind_TOOL_KIND_UNSPECIFIED || o.GetRisk() == agentv1.Risk_RISK_UNSPECIFIED {
		bad("kind and risk are required")
	}
	if t.description == "" {
		bad("the method comment is the tool's description and is required")
	}
	if n := utf8.RuneCountInString(t.description); !o.GetFrozen() && n > maxDescription {
		bad("description is %d characters, at most %d (move the details to help_topic)", n, maxDescription)
	}
	if len(o.GetSurfaces()) == 0 {
		bad("surfaces are required")
	}
	seen := map[agentv1.Surface]bool{}
	for _, s := range o.GetSurfaces() {
		if s == agentv1.Surface_SURFACE_UNSPECIFIED || seen[s] {
			bad("surface %v is unspecified or repeated", s)
		}
		seen[s] = true
	}
	if len(o.GetScopes()) == 0 {
		bad("scopes are required (records:read at least)")
	}
	for _, s := range o.GetScopes() {
		if !slices.Contains(knownScopes, s) {
			bad("unknown scope %q (known: %s)", s, strings.Join(knownScopes, ", "))
		}
	}
	mode, kind := o.GetDefaultMode(), o.GetKind()
	if mode != agentv1.Mode_MODE_UNSPECIFIED && o.GetActionKind() == "" {
		bad("default_mode needs an action_kind")
	}
	switch kind {
	case agentv1.ToolKind_TOOL_KIND_READ:
		if !o.GetReadOnly() || o.GetDestructive() || o.GetRisk() != agentv1.Risk_RISK_R {
			bad("a read tool is read_only, not destructive, risk R")
		}
		if l := idempotency(t.method); l != descriptorpb.MethodOptions_NO_SIDE_EFFECTS && l != descriptorpb.MethodOptions_IDEMPOTENT {
			bad("a read tool has idempotency_level NO_SIDE_EFFECTS (or IDEMPOTENT when its request must not go into a URL)")
		}
	case agentv1.ToolKind_TOOL_KIND_PLAN:
		if t.method.Output.Desc.FullName() != planMessage {
			bad("a plan tool returns %s", planMessage)
		}
		if o.GetRisk() < agentv1.Risk_RISK_C1 {
			bad("a plan tool's risk is the class of the change it plans (C1..X)")
		}
		fallthrough
	case agentv1.ToolKind_TOOL_KIND_PROPOSE:
		if o.GetActionKind() == "" || mode == agentv1.Mode_MODE_UNSPECIFIED {
			bad("plan and propose tools name their action_kind and default_mode")
		}
	case agentv1.ToolKind_TOOL_KIND_APPLY, agentv1.ToolKind_TOOL_KIND_OPS:
		if seen[agentv1.Surface_SURFACE_SCHEDULE] {
			bad("a schedule applies nothing and runs no jobs (ag-schedule-autonomy)")
		}
	}
	// Mail (ag-mail-taint, be-Q15): whatever reaches mail is applied by the person in the app, and
	// an action on the mailbox is an effect outside lifeholder.
	ak := o.GetActionKind()
	mailAction := strings.HasPrefix(ak, "mail.") || strings.HasPrefix(ak, "gmail.")
	if (slices.Contains(o.GetScopes(), mailScope) || mailAction) && kind != agentv1.ToolKind_TOOL_KIND_READ &&
		mode != agentv1.Mode_MODE_HUMAN_IN_APP {
		bad("a tool that reaches mail has default_mode HUMAN_IN_APP")
	}
	if mailAction && o.GetRisk() != agentv1.Risk_RISK_X {
		bad("an action on the mailbox is risk X")
	}
	// Autonomy (ADR 0001 §7): from class C2 up only the person applies, in the app.
	if o.GetRisk() >= agentv1.Risk_RISK_C2 && mode == agentv1.Mode_MODE_AGENT_APPLY {
		bad("a tool of class C2 or higher has default_mode HUMAN_IN_APP (or FORBIDDEN), never AGENT_APPLY")
	}
	// Taint (ADR 0001 §9): what the result can carry marks the agent session that read it.
	srcs := o.GetUntrustedSources()
	if len(srcs) == 0 && !o.GetReadsMail() {
		bad("declare what the result can carry: untrusted_sources ([SOURCE_NONE] for nothing untrusted), reads_mail or both")
	}
	seenSource := map[agentv1.Source]bool{}
	for _, s := range srcs {
		if s == agentv1.Source_SOURCE_UNSPECIFIED || seenSource[s] {
			bad("untrusted source %v is unspecified or repeated", s)
		}
		seenSource[s] = true
	}
	if seenSource[agentv1.Source_SOURCE_NONE] && (len(srcs) > 1 || o.GetReadsMail()) {
		bad("SOURCE_NONE stands alone: it says the result carries nothing untrusted")
	}
	return errs
}

// unitRules are the rules of a unit's registry (ADR 0001 §7), on top of checkTool's: its tools are
// its own (the name prefix "<id>_", the proto package lifeholder.<id>.* and the action kinds
// <id>.*, as module.Set.Generated checks at startup), none is one of the
// frozen core tools, and only a unit whose manifest declares the mail capability reaches mail.
func unitRules(t *toolMethod, u *unit) []error {
	var errs []error
	bad := func(format string, args ...any) {
		errs = append(errs, fmt.Errorf("%s (%s): %s", t.method.Desc.FullName(), t.opt.GetName(), fmt.Sprintf(format, args...)))
	}
	o := t.opt
	if !strings.HasPrefix(o.GetName(), u.ID+"_") {
		bad("a tool of unit %s is named %s_<name>", u.ID, u.ID)
	}
	if pkg := "lifeholder." + u.ID + "."; !strings.HasPrefix(string(t.file.Desc.Package()), pkg) {
		bad("a tool of unit %s lives in package %s*, not %s", u.ID, pkg, t.file.Desc.Package())
	}
	if ak := o.GetActionKind(); ak != "" && !strings.HasPrefix(ak, u.ID+".") {
		bad("an action kind of unit %s is %s.<kind>, not %s", u.ID, u.ID, ak)
	}
	if o.GetFrozen() {
		bad("only the core's tools of today are frozen")
	}
	if (slices.Contains(o.GetScopes(), mailScope) || o.GetReadsMail()) && !u.mail() {
		bad("mail:read:self and reads_mail need the %q capability in the manifest of %s", mailCapability, u.ID)
	}
	return errs
}

// sourceName is the agent_sessions.sources value of s (agenttools.Source*): SOURCE_SCAN is "scan".
func sourceName(s agentv1.Source) string {
	return strings.ToLower(strings.TrimPrefix(s.String(), "SOURCE_"))
}

func idempotency(m *protogen.Method) descriptorpb.MethodOptions_IdempotencyLevel {
	if o, ok := m.Desc.Options().(*descriptorpb.MethodOptions); ok {
		return o.GetIdempotencyLevel()
	}
	return descriptorpb.MethodOptions_IDEMPOTENCY_UNKNOWN
}

// sharedPackages are the proto packages every module may import (§2.1); records is the generic
// read layer, the only package allowed to import module packages.
var sharedPackages = []string{"lifeholder/common/", "lifeholder/agent/", "lifeholder/events/"}

// checkImports keeps a module's package from importing another module's: shared records go into
// lifeholder.common.v1 or a Ref (be-Q05, "foreign data only through the owner's port").
func checkImports(f *protogen.File) []error {
	path := f.Desc.Path()
	if !strings.HasPrefix(path, "lifeholder/") || slices.ContainsFunc(sharedPackages, func(p string) bool { return strings.HasPrefix(path, p) }) ||
		strings.HasPrefix(path, "lifeholder/records/") {
		return nil
	}
	own := path[:strings.LastIndexByte(path, '/')+1]
	var errs []error
	imports := f.Desc.Imports()
	for i := range imports.Len() {
		dep := imports.Get(i).Path()
		if !strings.HasPrefix(dep, "lifeholder/") || strings.HasPrefix(dep, own) ||
			slices.ContainsFunc(sharedPackages, func(p string) bool { return strings.HasPrefix(dep, p) }) {
			continue
		}
		errs = append(errs, fmt.Errorf("%s imports %s: a module imports only lifeholder.common, agent and events (move the shared message there, or use a Ref)", path, dep))
	}
	return errs
}
