package mail

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"

	identport "github.com/siriusfreak/lifeholder/internal/identity/port"
	"github.com/siriusfreak/lifeholder/internal/mail/port"
	shipport "github.com/siriusfreak/lifeholder/internal/shipments/port"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/index"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/pack"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// ModuleDB is what the module needs from db.DB: scoped transactions, plus the system path for the
// periodic sync's account fan-out.
type ModuleDB interface {
	DB
	SystemDB
}

// JobClient enqueues single jobs and fan-out batches (River client or jobs.Deferred).
type JobClient interface {
	Inserter
	jobs.ManyInserter
}

// Deps are the ports the module is built from.
type Deps struct {
	DB        ModuleDB
	Sealer    Sealer
	Blobs     Blobs
	Publisher events.Publisher
	Jobs      JobClient
	Extractor Extractor
	// Shipments receives parcels found in mail (shipments/port.Recorder).
	Shipments ShipmentRecorder
	// Deliveries dates the owner's orders by their parcels for Payables (shipments/port.Deliveries;
	// nil = Payable.DeliveredOn stays empty).
	Deliveries shipport.Deliveries
	// Documents receives PDF attachments (adapter over documents.Service.Upload).
	Documents DocumentSink
	// Proposer records the inbox's Gmail actions (platform actions.Proposals, late-bound).
	Proposer Proposer
	// Derived rows (search chunks) purged when a Google account is disconnected.
	Derived []Derived
	// ExtractionDerived follow an extraction when its owner shares or unshares it (finance's
	// payment verdicts and links).
	ExtractionDerived []ExtractionDerived
	// Packs is the household's pack (the mail signals it contributes, port.Signals); nil reads
	// none.
	Packs pack.Resolver
	// Gmail opens mailbox clients; nil = the mailbox a plugin contributes (UseMailbox; tests set
	// their own).
	Gmail GmailFactory
	// HistoryStart is the household's "load data since" date (identity/port); nil = the default.
	HistoryStart identport.HistoryStart
	// Location is the household's time zone: the date starts at its midnight (nil = UTC).
	Location *time.Location
	Now      func() time.Time
	Logger   *slog.Logger
	// WorkdayRules are provider-specific readers of workday mails (workdays_rules.go); may be empty.
	WorkdayRules []WorkdayRule
}

// Module is the mail bounded context and the owner of the Google connection.
type Module struct {
	module.Base
	cfg        Config
	deps       Deps
	google     *Google
	boxes      *mailboxes
	syncer     *Syncer
	classifier *Classifier
	svc        *Service
	tool       agenttools.Tool
	readTool   agenttools.Tool
	logger     *slog.Logger
	workdays   *WorkdayScanner
	// workdayListener hears changed workday evidence (the calendar; late-bound, §9.73).
	workdayListener WorkdayListener
}

var _ module.Module = (*Module)(nil)

// New wires the module.
func New(cfg Config, d Deps) (*Module, error) {
	switch {
	case d.DB == nil, d.Sealer == nil, d.Blobs == nil, d.Publisher == nil, d.Jobs == nil, d.Extractor == nil,
		d.Documents == nil, d.Logger == nil:
		return nil, errors.New("mail: missing dependency")
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	boxes := &mailboxes{}
	if d.Gmail == nil {
		d.Gmail = boxes.open
	}
	g := NewGoogle(cfg, GoogleDeps{DB: d.DB, Sealer: d.Sealer, Publisher: d.Publisher, Jobs: d.Jobs, Blobs: d.Blobs,
		Derived: d.Derived, Now: d.Now, Logger: d.Logger})
	svc := NewService(d.DB, d.Publisher, d.Jobs, d.Proposer, d.Now).WithLocation(d.Location).WithBlobs(d.Blobs)
	svc.derived = d.ExtractionDerived
	tool, err := NewSearchTool(svc)
	if err != nil {
		return nil, err
	}
	readTool, err := NewReadTool(svc) // §9.81
	if err != nil {
		return nil, err
	}
	loc := d.Location
	if loc == nil {
		loc = time.UTC
	}
	m := &Module{
		cfg: cfg, deps: d, google: g, boxes: boxes, svc: svc, tool: tool, readTool: readTool, logger: d.Logger,
		syncer: NewSyncer(SyncerDeps{DB: d.DB, Google: g, Gmail: d.Gmail, Provider: boxes.provider, Blobs: d.Blobs, Publisher: d.Publisher,
			Jobs: d.Jobs, HistoryStart: d.HistoryStart, Location: d.Location, Now: d.Now, Logger: d.Logger}),
		classifier: NewClassifier(ClassifierDeps{DB: d.DB, Extractor: d.Extractor, Shipments: d.Shipments,
			Publisher: d.Publisher, Model: cfg.LLMModel, SecondaryModel: cfg.SecondaryModel, FallbackEnabled: cfg.LLMFallbackEnabled, Logger: d.Logger}),
	}
	m.workdays = &WorkdayScanner{db: d.DB, extractor: d.Extractor, rules: d.WorkdayRules, signals: packSignals(d.Packs), model: cfg.LLMModel, secondaryModel: cfg.SecondaryModel,
		fallbackEnabled: cfg.LLMFallbackEnabled, loc: loc, now: d.Now, logger: d.Logger,
		listener: func() WorkdayListener { return m.workdayListener }}
	return m, nil
}

func (m *Module) reparser() *Reparser {
	return &Reparser{db: m.deps.DB, blobs: m.deps.Blobs, jobs: m.deps.Jobs, pub: m.deps.Publisher, logger: m.logger}
}

// The retro run over stored mail (mail.reparse_nested, §9.85) is deliberately not a run_job trigger:
// the run_job allow-list holds no mail.* run (§9.67). It runs on every start (PeriodicReparseNested)
// and is idempotent by emails.nested_version; a failed run is retried by River.

// WithWorkdayListener hands changed workday evidence to the calendar (late-bound in server:
// the calendar is built after mail, from its Google tokens).
func (m *Module) WithWorkdayListener(l WorkdayListener) { m.workdayListener = l }

// Payables returns the receipts, invoices and orders reader for the finance module (port.Payables).
func (m *Module) Payables() port.Payables {
	return NewPayableReader(m.deps.DB, m.deps.Location).WithDeliveries(m.deps.Deliveries)
}

// KlarnaMails returns the reader of the owner's Klarna order mails for the finance module
// (port.KlarnaMails: lump Klarna debits split by the payments they paid).
func (m *Module) KlarnaMails() port.KlarnaMails { return NewPayableReader(m.deps.DB, m.deps.Location) }

// ExtractionSharer returns the owner's share use case for the tax module (port.ExtractionSharer):
// sharing the receipt behind an accepted tax item, never its email.
func (m *Module) ExtractionSharer() port.ExtractionSharer { return extractionSharer{svc: m.svc} }

// extractionSharer adapts Service.ShareExtraction to port.ExtractionSharer.
type extractionSharer struct{ svc *Service }

func (a extractionSharer) ShareExtraction(ctx context.Context, s scope.Scope, id uuid.UUID, v scope.Visibility) error {
	_, err := a.svc.ShareExtraction(ctx, s, id, v)
	return err
}

// SubscriptionMail returns the subscription news scan for the subscriptions module
// (port.SubscriptionMail).
func (m *Module) SubscriptionMail() port.SubscriptionMail { return NewSubscriptionReader(m.deps.DB) }

// PurchaseMail returns the orders and return/refund scan for the shipments module
// (port.PurchaseMail: order → delivery → return/refund → warranty).
func (m *Module) PurchaseMail() port.PurchaseMail {
	return NewPurchaseReader(m.deps.DB, m.deps.Location)
}

// Tokens returns the Google connection for the drive and calendar modules (port.GoogleTokens).
func (m *Module) Tokens() port.GoogleTokens { return m.google }

// EventHandler catches mail up when the household's "load data since" date moves earlier
// (identity.household_updated); the composition root adds it to the event dispatcher.
func (m *Module) EventHandler() events.Handler {
	return NewHistoryHandler(m.deps.DB, m.deps.Jobs)
}

// Name implements module.Module.
func (m *Module) Name() string { return "mail" }

// Routes implements module.Module: /api/mail/* and /api/google/*.
func (m *Module) Routes(mux *http.ServeMux, mw httpx.Chain) {
	Mount(mux, mw, NewServer(m.svc, m.google, m.logger), m.logger)
}

// RPC implements module.Module: lifeholder.mail.v1 next to /api/mail (ARCH-V2 §7.2: both APIs
// serve until the web app has moved over).
func (m *Module) RPC(s *rpc.Servers) { NewRPCServer(m.svc, m.google).Register(s.Public) }

// Jobs implements module.Module.
func (m *Module) Jobs(r jobs.Registry) error {
	if err := jobs.AddWorker(r, NewSyncAllWorker(m.deps.DB, m.deps.Jobs)); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, &SyncAccountWorker{syncer: m.syncer}); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, &BackfillWorker{syncer: m.syncer}); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, &ExtendHistoryWorker{syncer: m.syncer}); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, &AttachmentWorker{db: m.deps.DB, blobs: m.deps.Blobs, sink: m.deps.Documents, logger: m.logger}); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, &ClassifyWorker{classifier: m.classifier}); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, &WorkdayScanWorker{scanner: m.workdays}); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, &WorkdayScanAllWorker{db: m.deps.DB, ins: m.deps.Jobs}); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, &ReparseNestedWorker{reparser: m.reparser()}); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, &ReparseNestedAllWorker{db: m.deps.DB, ins: m.deps.Jobs}); err != nil {
		return err
	}
	r.AddPeriodic(PeriodicSync(m.cfg.SyncInterval))
	r.AddPeriodic(PeriodicWorkdayScan())
	r.AddPeriodic(PeriodicReparseNested())
	return nil
}

// EventKinds implements module.Module.
func (m *Module) EventKinds() []events.KindSpec {
	return KindSpecs()
}

// Actions implements module.Module.
func (m *Module) Actions() []actions.Action {
	mut := gmailMutator{tokens: m.google, gmail: m.deps.Gmail, pub: m.deps.Publisher}
	return []actions.Action{LabelAction{m: mut}, ArchiveAction{m: mut}}
}

// Tools implements module.Module.
func (m *Module) Tools() []agenttools.Tool {
	return []agenttools.Tool{m.tool, m.readTool}
}

// Chunkers implements module.Module.
func (m *Module) Chunkers() []index.Chunker {
	return []index.Chunker{Chunker{}}
}

// Resolvers implements module.Module.
func (m *Module) Resolvers() []refs.Resolver {
	return []refs.Resolver{EmailResolver{}, ExtractionResolver{}}
}
