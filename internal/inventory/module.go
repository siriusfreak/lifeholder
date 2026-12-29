package inventory

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/platform/regimes"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/contents"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Deps are the ports the module is built from.
type Deps struct {
	DB        ModuleDB
	Publisher events.Publisher
	Jobs      JobClient
	// Sources are the read ports (purchases, orders, receipts, policies, document text and files);
	// each may be nil.
	Sources Sources
	// Tasks creates and closes the Hausrat to-do (tasks/port); nil: no to-do.
	Tasks Tasks
	// Contents is the contents-insurance law of the caller's household (ADR 0004 §5; the root:
	// regimes.FromPacks over the host's packs); nil or none for the household: the inventory
	// without the check (no finding, suggestion or to-do).
	Contents regimes.Resolver[contents.Check]
	Clock    clock.Clock
	Location *time.Location
	Logger   *slog.Logger
}

// Module is the home inventory bounded context.
type Module struct {
	module.Base
	svc  *Service
	deps Deps
}

var _ module.Module = (*Module)(nil)

// New wires the module (server/wire_inventory.go).
func New(d Deps) (*Module, error) {
	if d.DB == nil || d.Publisher == nil || d.Jobs == nil || d.Logger == nil {
		return nil, errors.New("inventory: db, publisher, jobs and logger are required")
	}
	if d.Clock == nil {
		d.Clock = clock.System{}
	}
	if d.Location == nil {
		d.Location = time.UTC
	}
	svc := &Service{db: d.DB, publisher: d.Publisher, jobs: d.Jobs, src: d.Sources, tasks: d.Tasks, contents: d.Contents, clock: d.Clock,
		loc: d.Location, logger: d.Logger}
	return &Module{svc: svc, deps: d}, nil
}

// Service returns the use cases.
func (m *Module) Service() *Service { return m.svc }

// EventHandler refreshes the warranty dates after an order changed.
func (m *Module) EventHandler() events.Handler {
	return &EventHandler{db: m.deps.DB, ins: m.deps.Jobs, now: m.deps.Clock.Now}
}

// Name implements module.Module.
func (m *Module) Name() string { return "inventory" }

// Routes implements module.Module.
func (m *Module) Routes(mux *http.ServeMux, mw httpx.Chain) {
	Mount(mux, mw, NewServer(m.svc), m.deps.Logger)
}

// RPC implements module.Module: lifeholder.inventory.v1 next to /api/inventory (ARCH-V2 §7.2:
// both APIs serve until the web app has moved over; the claim pack stays a REST download).
func (m *Module) RPC(s *rpc.Servers) { NewRPCServer(m.svc).Register(s.Public) }

// Jobs implements module.Module.
func (m *Module) Jobs(r jobs.Registry) error {
	if err := jobs.AddWorker(r, &CheckWorker{svc: m.svc, logger: m.deps.Logger}); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, &PeriodicWorker{db: m.deps.DB, ins: m.deps.Jobs}); err != nil {
		return err
	}
	for _, p := range periodicJobs(m.deps.Location) {
		r.AddPeriodic(p)
	}
	return nil
}

// EventKinds implements module.Module.
func (m *Module) EventKinds() []events.KindSpec { return KindSpecs() }

// documentSubject is how documents name themselves to their Derived hooks.
const documentSubject = "document"

// DocumentDerived keeps the caller's attachment links in step with a document's visibility (§9.1:
// a link is household only while both the item and the document are). A deleted document's links
// go with it (FK ON DELETE CASCADE).
type DocumentDerived struct{}

// SetSubjectVisibility implements documents.Derived.
func (DocumentDerived) SetSubjectVisibility(ctx context.Context, tx pgx.Tx, subjectKind string, id uuid.UUID, v scope.Visibility) error {
	if subjectKind != documentSubject {
		return nil
	}
	if v != scope.Household {
		return privateDocumentLinks(ctx, tx, id)
	}
	return syncAttachmentVisibility(ctx, tx, nil, &id)
}

// DeleteSubject implements documents.Derived.
func (DocumentDerived) DeleteSubject(context.Context, pgx.Tx, string, uuid.UUID) error { return nil }
