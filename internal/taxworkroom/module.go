package taxworkroom

import (
	"net/http"

	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxworkroom/v1/taxworkroomv1connect"
	taxport "github.com/siriusfreak/lifeholder/internal/tax/port"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
)

// Module is the Arbeitszimmer module: it contributes the plan_arbeitszimmer action, the tools
// arbeitszimmer_status and plan_arbeitszimmer, and serves
// lifeholder.taxworkroom.v1.ArbeitszimmerService (ARCH-V2 §2.1). The tools, the RPCs' use cases,
// request parsing and views are the tax core's (the status compares the options with the core's tax
// effect), so main hands the module the core's handler (tax.NewArbeitszimmerRPC) and tools
// (tax.Module.ArbeitszimmerAgent); the module depends on the generated service interface only. A
// disabled taxworkroom has none of them (ADR 0001 §6).
type Module struct {
	module.Base
	action *SetAction
	rpc    taxworkroomv1connect.ArbeitszimmerServiceHandler
	tools  []agenttools.Tool
}

var _ module.Module = (*Module)(nil)

// NewModule builds the module over its store, the tax core, the core's handler of the RPCs and the
// core's tools.
func NewModule(core taxport.Core, handler taxworkroomv1connect.ArbeitszimmerServiceHandler, tools []agenttools.Tool) *Module {
	return &Module{action: NewSetAction(Store{}, core), rpc: handler, tools: tools}
}

// Name implements module.Module.
func (*Module) Name() string { return "taxworkroom" }

// Pack marks taxworkroom as a module of the German pack (ADR 0004 §6). The core profile leaves
// it out; the composition root still builds it in every build until it drops a pack module whose
// pack is not enabled (a root request of K10). The module name and its API stay as they were.
func (*Module) Pack() string { return PackID }

// PackID is the pack taxworkroom belongs to.
const PackID = "de"

// Routes implements module.Module: none. The Arbeitszimmer's REST routes stay in api/tax.yaml,
// served by the core (ARCH §7.2: the REST API is not split).
func (*Module) Routes(*http.ServeMux, httpx.Chain) {}

// RPC implements module.Module.
func (m *Module) RPC(s *rpc.Servers) {
	if m.rpc != nil {
		taxworkroomv1connect.RegisterArbeitszimmerServiceHandler(s.Public, m.rpc)
	}
}

// Actions implements module.Module.
func (m *Module) Actions() []actions.Action { return []actions.Action{m.action} }

// Tools implements module.Module.
func (m *Module) Tools() []agenttools.Tool { return m.tools }
