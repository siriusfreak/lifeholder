package server

import (
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"

	"github.com/siriusfreak/lifeholder/gen/go/lhtools"
)

// rpc.AgentAuth denies every Agent procedure that has no scope entry (it fails closed), so each
// procedure the app can reach in process must have one: otherwise a tool the owner's clients use
// would answer permission_denied. Every method of every *AgentService linked into the binary is
// checked, without a database.
func TestEveryAgentProcedureHasScopes(t *testing.T) {
	var procs []string
	protoregistry.GlobalFiles.RangeFiles(func(f protoreflect.FileDescriptor) bool {
		for i := range f.Services().Len() {
			svc := f.Services().Get(i)
			if !strings.HasSuffix(string(svc.Name()), "AgentService") {
				continue
			}
			for j := range svc.Methods().Len() {
				procs = append(procs, "/"+string(svc.FullName())+"/"+string(svc.Methods().Get(j).Name()))
			}
		}
		return true
	})
	if len(procs) < len(lhtools.Specs) {
		t.Fatalf("%d agent procedures linked, fewer than the %d generated tools", len(procs), len(lhtools.Specs))
	}
	for _, p := range procs {
		if len(lhtools.ScopesFor(connect.Spec{Procedure: p})) == 0 {
			t.Errorf("agent procedure %s has no scopes: AgentAuth would deny it", p)
		}
	}
}

// The same over what the composed app registers on its Agent server: the procedures the modules
// actually serve, every one with scopes, and every generated tool served.
func TestAppAgentServerProceduresHaveScopes(t *testing.T) {
	e := newE2E(t)
	var served []string
	for spec := range e.app.rpc.Agent.Specs() {
		served = append(served, spec.Procedure)
		if len(lhtools.ScopesFor(spec)) == 0 {
			t.Errorf("%s is served on the Agent server without scopes", spec.Procedure)
		}
	}
	for _, s := range lhtools.Specs {
		if !slices.Contains(served, s.Procedure) {
			t.Errorf("tool %s (%s) is not served by the app", s.Tool.GetName(), s.Procedure)
		}
	}
}
