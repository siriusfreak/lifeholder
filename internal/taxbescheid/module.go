package taxbescheid

import (
	"net/http"

	"github.com/riverqueue/river"

	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxbescheid/v1/taxbescheidv1connect"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
)

// Module is taxbescheid as a module.Module: it serves lifeholder.taxbescheid.v1.NoticeService (the
// Steuerbescheid check) (ARCH-V2 §2.1: the module's own proto package). The use cases behind the
// RPCs, their request parsing and views are the tax core's (they compute from the core's snapshot
// and rules and keep its findings fresh), so main hands the module the core's handlers
// (tax.New*RPC); the module depends on the generated service interfaces only. It schedules the
// register's periodic job, the core's fan-out (Jobs). It has no routes or tools: the REST API stays
// api/tax.yaml, served by the core (ARCH §7.2).
type Module struct {
	module.Base
	notice taxbescheidv1connect.NoticeServiceHandler
}

var _ module.Module = (*Module)(nil)

// NewModule builds the module over the core's handlers.
func NewModule(notice taxbescheidv1connect.NoticeServiceHandler) *Module {
	return &Module{notice: notice}
}

// Jobs implements module.Module: the notice register's periodic fan-outs, which the core's handler names
// (PeriodicJobs() []*river.PeriodicJob), so a disabled register schedules none (ADR 0001 §6). The
// workers they and the core's event handler queue stay the core's (tax.Module.Jobs).
func (m *Module) Jobs(r jobs.Registry) error {
	if p, ok := m.notice.(interface{ PeriodicJobs() []*river.PeriodicJob }); ok {
		for _, j := range p.PeriodicJobs() {
			r.AddPeriodic(j)
		}
	}
	return nil
}

// Name implements module.Module.
func (*Module) Name() string { return "taxbescheid" }

// Routes implements module.Module: none (the REST routes stay api/tax.yaml, served by the core).
func (*Module) Routes(*http.ServeMux, httpx.Chain) {}

// RPC implements module.Module: the service behind the register gate (rpc_gate.go), so a household
// whose tax system does not list the register gets tax.not_applicable (ADR 0004 §6).
func (m *Module) RPC(s *rpc.Servers) {
	taxbescheidv1connect.RegisterNoticeServiceHandler(s.Public, gateHandler(m.notice))
}
