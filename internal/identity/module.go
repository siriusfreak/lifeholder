package identity

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/siriusfreak/lifeholder/internal/identity/port"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
)

// Module is the identity bounded context.
type Module struct {
	module.Base
	svc    *Service
	logger *slog.Logger
}

var _ module.Module = (*Module)(nil)

// NewModule wires the module around svc. The composition root also passes svc to the auth
// middleware as its httpx.UserResolver.
func NewModule(svc *Service, logger *slog.Logger) *Module {
	return &Module{svc: svc, logger: logger}
}

// Name implements module.Module.
func (m *Module) Name() string { return "identity" }

// Service is the module's use cases (the demo seed renames the members and sets the household's
// start date through it).
func (m *Module) Service() *Service { return m.svc }

// Routes implements module.Module.
func (m *Module) Routes(mux *http.ServeMux, mw httpx.Chain) {
	Mount(mux, mw, NewServer(m.svc), m.logger)
}

// RPC implements module.Module: lifeholder.identity.v1 over the REST handlers (rpc.go).
func (m *Module) RPC(s *rpc.Servers) { NewRPCServer(NewServer(m.svc)).Register(s.Public) }

// EventKinds implements module.Module.
func (m *Module) EventKinds() []events.KindSpec {
	return []events.KindSpec{{Kind: port.KindHouseholdUpdated, SubjectKind: port.SubjectHousehold,
		Description: "a household setting changed; payload {history_start: earlier|later} when the load-data-since date moved"}}
}

// Start seeds the household members from the configuration, then fills the empty household
// settings (FillSettings) and the persons of the logins without one (FillPersons). A failed fill does
// not stop the start: a household whose settings are still empty reads the same defaults the fill
// would have written, a login without a person gets it at the next start (ADR 0011 §2), so the error
// is logged instead of taking the only replica down.
func (m *Module) Start(ctx context.Context) error {
	if err := m.svc.Seed(ctx); err != nil {
		return err
	}
	if err := m.svc.FillSettings(ctx); err != nil {
		m.svc.logger.ErrorContext(ctx, "identity: household settings not filled; they read the defaults until the next start",
			"error", err)
	}
	if err := m.svc.FillPersons(ctx); err != nil {
		m.svc.logger.ErrorContext(ctx, "identity: household persons not filled; the next start tries again", "error", err)
	}
	return nil
}
