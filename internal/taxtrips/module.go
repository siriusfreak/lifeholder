package taxtrips

import (
	"net/http"

	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxtrips/v1/taxtripsv1connect"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
)

// Module is taxtrips as a module.Module: it serves lifeholder.taxtrips.v1.TripService (the trips
// register) (ARCH-V2 §2.1: the module's own proto package). The use cases behind the RPCs, their
// request parsing and views are the tax core's (they compute from the core's snapshot and rules and
// keep its findings fresh), so main hands the module the core's handlers (tax.New*RPC); the module
// depends on the generated service interfaces only. Its agent tools (list_trips and plan_trip, with
// plan_trip's action tax.trip_plan) are built by the core too (tax.Module's register agents) and
// registered here, so a disabled register has none (ADR 0001 §6). It has no routes or jobs: the
// REST API stays api/tax.yaml, served by the core (ARCH §7.2).
type Module struct {
	module.Base
	trip  taxtripsv1connect.TripServiceHandler
	tools []agenttools.Tool
	acts  []actions.Action
}

var _ module.Module = (*Module)(nil)

// NewModule builds the module over the core's handlers, tools and actions.
func NewModule(trip taxtripsv1connect.TripServiceHandler, tools []agenttools.Tool, acts []actions.Action) *Module {
	return &Module{trip: trip, tools: tools, acts: acts}
}

// Name implements module.Module.
func (*Module) Name() string { return "taxtrips" }

// Routes implements module.Module: none (the REST routes stay api/tax.yaml, served by the core).
func (*Module) Routes(*http.ServeMux, httpx.Chain) {}

// RPC implements module.Module: the service behind the register gate (rpc_gate.go), so a household
// whose tax system does not list the register gets tax.not_applicable (ADR 0004 §6).
func (m *Module) RPC(s *rpc.Servers) {
	taxtripsv1connect.RegisterTripServiceHandler(s.Public, gateHandler(m.trip))
}

// Tools implements module.Module.
func (m *Module) Tools() []agenttools.Tool { return m.tools }

// Actions implements module.Module.
func (m *Module) Actions() []actions.Action { return m.acts }
