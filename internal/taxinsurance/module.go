package taxinsurance

import (
	"net/http"

	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxinsurance/v1/taxinsurancev1connect"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
)

// Module is taxinsurance as a module.Module: it serves lifeholder.taxinsurance.v1.InsuranceService
// (the insurance register) (ARCH-V2 §2.1: the module's own proto package). The use cases behind the
// RPCs, their request parsing and views are the tax core's (they compute from the core's snapshot
// and rules and keep its findings fresh), so main hands the module the core's handlers
// (tax.New*RPC); the module depends on the generated service interfaces only. Its agent tools
// (list_insurances and plan_insurance_update, with the action tax.insurance_set) are built by the
// core too (tax.Module's register agents) and registered here, so a disabled register has none (ADR
// 0001 §6). It has no routes or jobs: the REST API stays api/tax.yaml, served by the core (ARCH
// §7.2).
type Module struct {
	module.Base
	insurance taxinsurancev1connect.InsuranceServiceHandler
	tools     []agenttools.Tool
	acts      []actions.Action
}

var _ module.Module = (*Module)(nil)

// NewModule builds the module over the core's handlers, tools and actions.
func NewModule(insurance taxinsurancev1connect.InsuranceServiceHandler, tools []agenttools.Tool, acts []actions.Action) *Module {
	return &Module{insurance: insurance, tools: tools, acts: acts}
}

// Name implements module.Module.
func (*Module) Name() string { return "taxinsurance" }

// Routes implements module.Module: none (the REST routes stay api/tax.yaml, served by the core).
func (*Module) Routes(*http.ServeMux, httpx.Chain) {}

// RPC implements module.Module: the service behind the register gate (rpc_gate.go), so a household
// whose tax system does not list the register gets tax.not_applicable (ADR 0004 §6).
func (m *Module) RPC(s *rpc.Servers) {
	taxinsurancev1connect.RegisterInsuranceServiceHandler(s.Public, gateHandler(m.insurance))
}

// Tools implements module.Module.
func (m *Module) Tools() []agenttools.Tool { return m.tools }

// Actions implements module.Module.
func (m *Module) Actions() []actions.Action { return m.acts }
