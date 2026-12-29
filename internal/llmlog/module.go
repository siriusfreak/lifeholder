package llmlog

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
)

// Deps are the ports the module is built from.
type Deps struct {
	DB     DB
	Clock  clock.Clock
	Logger *slog.Logger
}

// Module is the LLM call log bounded context.
type Module struct {
	module.Base
	svc    *Service
	logger *slog.Logger
}

var _ module.Module = (*Module)(nil)

// New wires the module (server/wire_llmlog.go).
func New(d Deps) (*Module, error) {
	if d.DB == nil || d.Logger == nil {
		return nil, errors.New("llmlog: db and logger are required")
	}
	if d.Clock == nil {
		d.Clock = clock.System{}
	}
	svc := &Service{db: d.DB, clock: d.Clock, logger: d.Logger, prefs: map[uuid.UUID]cachedPrefs{},
		pruned: map[uuid.UUID]string{}}
	return &Module{svc: svc, logger: d.Logger}, nil
}

// Service returns the use cases; it is also the llm.CallLog and llm.RedactionPrefs.
func (m *Module) Service() *Service { return m.svc }

// Name implements module.Module.
func (m *Module) Name() string { return "llmlog" }

// Routes implements module.Module.
func (m *Module) Routes(mux *http.ServeMux, mw httpx.Chain) {
	Mount(mux, mw, NewServer(m.svc), m.logger)
}

// RPC implements module.Module: lifeholder.llmlog.v1 over the REST handlers (rpc.go).
func (m *Module) RPC(s *rpc.Servers) { NewRPCServer(NewServer(m.svc)).Register(s.Public) }
