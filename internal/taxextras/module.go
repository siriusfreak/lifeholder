package taxextras

import (
	"net/http"

	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxextras/v1/taxextrasv1connect"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
)

// Module is taxextras as a module.Module: it serves lifeholder.taxextras.v1.NebenkostenService (the
// Nebenkosten statements) and lifeholder.taxextras.v1.MedicalService (the medical track and its
// care entries) (ARCH-V2 §2.1: the module's own proto package). The use cases behind the RPCs,
// their request parsing and views are the tax core's (they compute from the core's snapshot and
// rules and keep its findings fresh), so main hands the module the core's handlers (tax.New*RPC);
// the module depends on the generated service interfaces only. It has no routes, jobs or tools: the
// REST API stays api/tax.yaml, served by the core (ARCH §7.2).
type Module struct {
	module.Base
	nebenkosten taxextrasv1connect.NebenkostenServiceHandler
	medical     taxextrasv1connect.MedicalServiceHandler
}

var _ module.Module = (*Module)(nil)

// NewModule builds the module over the core's handlers.
func NewModule(nebenkosten taxextrasv1connect.NebenkostenServiceHandler, medical taxextrasv1connect.MedicalServiceHandler) *Module {
	return &Module{nebenkosten: nebenkosten, medical: medical}
}

// Name implements module.Module.
func (*Module) Name() string { return "taxextras" }

// Pack marks taxextras as a module of the German pack (ADR 0004 §6). The core profile leaves
// it out; the composition root still builds it in every build until it drops a pack module whose
// pack is not enabled (a root request of K10). The module name and its API stay as they were.
func (*Module) Pack() string { return PackID }

// PackID is the pack taxextras belongs to.
const PackID = "de"

// Routes implements module.Module: none (the REST routes stay api/tax.yaml, served by the core).
func (*Module) Routes(*http.ServeMux, httpx.Chain) {}

// RPC implements module.Module.
func (m *Module) RPC(s *rpc.Servers) {
	taxextrasv1connect.RegisterNebenkostenServiceHandler(s.Public, m.nebenkosten)
	taxextrasv1connect.RegisterMedicalServiceHandler(s.Public, m.medical)
}
