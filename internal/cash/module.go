// Package cash is quick cash entry («Наличные», ARCHITECTURE.md §9.48): the HTTP surface of the
// cash wallets. The ledger itself (wallets as finance accounts, entries as bookings, ATM
// withdrawals feeding a wallet, counts) is finance's, reached through finance/port.CashBook only,
// so budgets, the review, the tax purchase register and the receipt matcher see cash like any
// booking. The module has no tables of its own.
package cash

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/internal/cash/api"
	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Documents checks a receipt photo: the caller's own document (adapter over documents.Service).
type Documents interface {
	OwnDocument(ctx context.Context, s scope.Scope, id uuid.UUID) (bool, error)
}

// Deps are the module's ports.
type Deps struct {
	Book finport.CashBook
	// Documents may be nil: entries then carry no receipt photo.
	Documents Documents
	Clock     clock.Clock
	Logger    *slog.Logger
}

// Module is the cash bounded context.
type Module struct {
	module.Base
	svc    *Service
	logger *slog.Logger
}

var _ module.Module = (*Module)(nil)

// New wires the module (server/wire_cash.go).
func New(d Deps) (*Module, error) {
	if d.Book == nil || d.Logger == nil {
		return nil, errors.New("cash: book and logger are required")
	}
	if d.Clock == nil {
		d.Clock = clock.System{}
	}
	return &Module{svc: &Service{book: d.Book, docs: d.Documents, clock: d.Clock}, logger: d.Logger}, nil
}

// Service returns the use cases.
func (m *Module) Service() *Service { return m.svc }

// Name implements module.Module.
func (m *Module) Name() string { return "cash" }

// Routes implements module.Module.
func (m *Module) Routes(mux *http.ServeMux, mw httpx.Chain) {
	strict := api.NewStrictHandlerWithOptions(&Server{svc: m.svc}, nil, api.StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  httpx.RequestError,
		ResponseErrorHandlerFunc: httpx.ResponseError(m.logger),
	})
	api.HandlerWithOptions(strict, api.StdHTTPServerOptions{
		BaseURL:          "/api",
		BaseRouter:       mux,
		Middlewares:      []api.MiddlewareFunc{mw.Append(httpx.MaxBody(16 << 10)).Generated()},
		ErrorHandlerFunc: httpx.RequestError,
	})
}

// RPC implements module.Module: lifeholder.cash.v1 next to /api/cash (ARCH-V2 §7.2: both APIs
// serve until the web app has moved over).
func (m *Module) RPC(s *rpc.Servers) { NewRPCServer(m.svc).Register(s.Public) }
