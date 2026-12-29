package subscriptions

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/contractlaw"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Deps are the ports the module is built from.
type Deps struct {
	DB        ModuleDB
	Publisher events.Publisher
	Jobs      JobClient
	// Bookings are finance's bookings (finance/port); required.
	Bookings finport.Bookings
	// Payables are mail's receipts and invoices (mail/port); nil: no mail subscriptions.
	Payables mailport.Payables
	// Mail is the subscription-news scan of the caller's mailbox (mail/port); nil: no signals.
	Mail mailport.SubscriptionMail
	// Documents reads documents for the terms extraction; nil: documents cannot be read.
	Documents DocumentReader
	// Extractor reads contract terms (LLM); nil: terms by hand only.
	Extractor Extractor
	// Tasks creates the to-dos (tasks/port); nil: events only.
	Tasks Tasks
	// Calendar proposes «Lifeholder» calendar reminders (calendar.create_event); nil: none.
	Calendar CalendarProposer
	// Law is the consumer-contract law of the caller's household (ADR 0004 §5; the root:
	// regimes.FromPacks over the host's packs); nil or none for the household: deadlines from the
	// terms as stated, no cancellation letter, no price right.
	Law      regimes.Resolver[contractlaw.Law]
	Clock    clock.Clock
	Location *time.Location
	Logger   *slog.Logger
	// Planner records plan_subscription_change plans (§9.67); nil leaves the tool out.
	Planner agenttools.Planner
}

// Module is the subscriptions bounded context.
type Module struct {
	module.Base
	svc  *Service
	tool agenttools.Tool
	plan agenttools.Tool
	deps Deps
}

var _ module.Module = (*Module)(nil)

// New wires the module (server/wire_subscriptions.go).
func New(d Deps) (*Module, error) {
	if d.DB == nil || d.Publisher == nil || d.Jobs == nil || d.Bookings == nil || d.Logger == nil {
		return nil, errors.New("subscriptions: db, publisher, jobs, bookings and logger are required")
	}
	if d.Clock == nil {
		d.Clock = clock.System{}
	}
	if d.Location == nil {
		d.Location = time.UTC
	}
	svc := &Service{db: d.DB, publisher: d.Publisher, jobs: d.Jobs, bookings: d.Bookings, payables: d.Payables, mail: d.Mail,
		docs: d.Documents, extractor: d.Extractor, tasks: d.Tasks, calendar: d.Calendar, law: d.Law, clock: d.Clock, loc: d.Location,
		logger: d.Logger, vocab: newVocab()}
	tool, err := NewListTool(svc)
	if err != nil {
		return nil, err
	}
	m := &Module{svc: svc, tool: tool, deps: d}
	if d.Planner != nil {
		if m.plan, err = NewPlanTool(svc, d.Planner); err != nil {
			return nil, err
		}
	}
	return m, nil
}

// Service returns the use cases (port.TaxReader and port.InsuranceReader for tax).
func (m *Module) Service() *Service { return m.svc }

// EventHandler queues detection when bookings, receipts or mail change.
func (m *Module) EventHandler() events.Handler {
	return &EventHandler{db: m.deps.DB, ins: m.deps.Jobs, now: m.deps.Clock.Now}
}

// Name implements module.Module.
func (m *Module) Name() string { return "subscriptions" }

// Routes implements module.Module.
func (m *Module) Routes(mux *http.ServeMux, mw httpx.Chain) {
	Mount(mux, mw, NewServer(m.svc), m.deps.Logger)
}

// RPC implements module.Module: lifeholder.subscriptions.v1 next to /api/subscriptions (ARCH-V2
// §7.2: both APIs serve until the web app has moved over).
func (m *Module) RPC(s *rpc.Servers) { NewRPCServer(m.svc).Register(s.Public) }

// Jobs implements module.Module.
func (m *Module) Jobs(r jobs.Registry) error {
	if err := jobs.AddWorker(r, &DetectWorker{svc: m.svc, logger: m.deps.Logger}); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, &PeriodicWorker{db: m.deps.DB, ins: m.deps.Jobs}); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, &PoolWorker{svc: m.svc, logger: m.deps.Logger}); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, &ContractTermsWorker{svc: m.svc, logger: m.deps.Logger}); err != nil {
		return err
	}
	for _, p := range periodicJobs(m.deps.Location) {
		r.AddPeriodic(p)
	}
	return nil
}

// EventKinds implements module.Module.
func (m *Module) EventKinds() []events.KindSpec { return KindSpecs() }

// Tools implements module.Module.
func (m *Module) Tools() []agenttools.Tool {
	if m.plan == nil {
		return []agenttools.Tool{m.tool}
	}
	return []agenttools.Tool{m.tool, m.plan}
}

// Actions implements module.Module: the subscription change plans apply (§9.67).
func (m *Module) Actions() []actions.Action { return []actions.Action{ChangeAction{svc: m.svc}} }

// Resolvers implements module.Module.
func (m *Module) Resolvers() []refs.Resolver { return []refs.Resolver{Resolver{}} }

// DocumentDerived keeps document links and terms suggestions in step with their document (§9.1):
// main adds it to documents.Deps.Derived, so a document that is unshared takes the owner's links
// and suggestions private in the same transaction, and a deleted document takes the owner's links
// with it (the other member's links go with their next detection run, suggestions by the FK).
type DocumentDerived struct{}

// SetSubjectVisibility implements documents.Derived.
func (DocumentDerived) SetSubjectVisibility(ctx context.Context, tx pgx.Tx, subjectKind string, id uuid.UUID, v scope.Visibility) error {
	if subjectKind != linkFromKind {
		return nil
	}
	if _, err := tx.Exec(ctx, `UPDATE evidence_links l SET visibility = CASE WHEN $2 = 'household' AND s.visibility = 'household'
			THEN 'household' ELSE 'private' END
		FROM subscriptions s WHERE s.id = l.to_id AND l.owner_id = lh_user_id() AND l.from_kind = $3 AND l.from_id = $1
		  AND l.to_kind = $4`, id, string(v), linkFromKind, linkToKind); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE subscription_terms_suggestions g SET visibility = CASE WHEN $2 = 'household'
			AND s.visibility = 'household' THEN 'household' ELSE 'private' END
		FROM subscriptions s WHERE s.id = g.subscription_id AND g.owner_id = lh_user_id() AND g.document_id = $1`, id, string(v))
	return err
}

// DeleteSubject implements documents.Derived.
func (DocumentDerived) DeleteSubject(ctx context.Context, tx pgx.Tx, subjectKind string, id uuid.UUID) error {
	if subjectKind != linkFromKind {
		return nil
	}
	_, err := tx.Exec(ctx, `DELETE FROM evidence_links WHERE owner_id = lh_user_id() AND from_kind = $1 AND from_id = $2
		AND to_kind = $3`, linkFromKind, id, linkToKind)
	return err
}
