package taxpurchases

import (
	"net/http"

	"github.com/riverqueue/river"

	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxpurchases/v1/taxpurchasesv1connect"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
)

// Module is taxpurchases as a module.Module: it serves lifeholder.taxpurchases.v1.PurchaseService
// (the purchase register) (ARCH-V2 §2.1: the module's own proto package). The use cases behind the
// RPCs, their request parsing and views are the tax core's (they compute from the core's snapshot
// and rules and keep its findings fresh), so main hands the module the core's handlers
// (tax.New*RPC); the module depends on the generated service interfaces only. Its agent tools
// (list_tax_purchases and plan_tax_purchases, with the action tax.purchase_decide) are built by the
// core too (tax.Module's register agents) and registered here, so a disabled register has none (ADR
// 0001 §6). It schedules the register's periodic jobs, the core's fan-outs (Jobs). It has no
// routes: the REST API stays api/tax.yaml, served by the core (ARCH §7.2).
type Module struct {
	module.Base
	purchase taxpurchasesv1connect.PurchaseServiceHandler
	tools    []agenttools.Tool
	acts     []actions.Action
}

var _ module.Module = (*Module)(nil)

// NewModule builds the module over the core's handlers, tools and actions.
func NewModule(purchase taxpurchasesv1connect.PurchaseServiceHandler, tools []agenttools.Tool, acts []actions.Action) *Module {
	return &Module{purchase: purchase, tools: tools, acts: acts}
}

// Jobs implements module.Module: the purchase register's periodic fan-outs, which the core's handler names
// (PeriodicJobs() []*river.PeriodicJob), so a disabled register schedules none (ADR 0001 §6). The
// workers they and the core's event handler queue stay the core's (tax.Module.Jobs).
func (m *Module) Jobs(r jobs.Registry) error {
	if p, ok := m.purchase.(interface{ PeriodicJobs() []*river.PeriodicJob }); ok {
		for _, j := range p.PeriodicJobs() {
			r.AddPeriodic(j)
		}
	}
	return nil
}

// Name implements module.Module.
func (*Module) Name() string { return "taxpurchases" }

// Routes implements module.Module: none (the REST routes stay api/tax.yaml, served by the core).
func (*Module) Routes(*http.ServeMux, httpx.Chain) {}

// RPC implements module.Module: the service behind the register gate (rpc_gate.go), so a household
// whose tax system does not list the register gets tax.not_applicable (ADR 0004 §6).
func (m *Module) RPC(s *rpc.Servers) {
	taxpurchasesv1connect.RegisterPurchaseServiceHandler(s.Public, gateHandler(m.purchase))
}

// Tools implements module.Module.
func (m *Module) Tools() []agenttools.Tool { return m.tools }

// Actions implements module.Module.
func (m *Module) Actions() []actions.Action { return m.acts }
