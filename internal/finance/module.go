package finance

import (
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/finance/v1/financev1connect"
	"github.com/siriusfreak/lifeholder/internal/finance/port"
	identport "github.com/siriusfreak/lifeholder/internal/identity/port"
	investport "github.com/siriusfreak/lifeholder/internal/invest/port"
	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/embed"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/index"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
)

// Config is the module's own configuration (module settings stay out of platform config). The bank
// provider's (ENABLEBANKING_*) is the enablebanking plugin's since R2 wave 5.
type Config struct {
	MaxUploadBytes int64
	// LLMModel for the categorisation batches; "" = the platform's default extraction model.
	LLMModel string
}

// LoadConfig reads FINANCE_MAX_UPLOAD_MB and FINANCE_LLM_MODEL.
func LoadConfig(getenv func(string) string) (Config, error) {
	cfg := Config{
		MaxUploadBytes: DefaultMaxUploadBytes,
		LLMModel:       strings.TrimSpace(getenv("FINANCE_LLM_MODEL")),
	}
	if v := strings.TrimSpace(getenv("FINANCE_MAX_UPLOAD_MB")); v != "" {
		mb, err := strconv.Atoi(v)
		if err != nil || mb < 1 || mb > 100 {
			return Config{}, errors.New("finance: FINANCE_MAX_UPLOAD_MB must be 1..100")
		}
		cfg.MaxUploadBytes = int64(mb) << 20
	}
	return cfg, nil
}

// ModuleDB is what the module needs from db.DB: scoped transactions plus the system path for the
// periodic member fan-out.
type ModuleDB interface {
	DB
	SystemDB
}

// JobClient enqueues single jobs and fan-out batches.
type JobClient interface {
	Inserter
	jobs.ManyInserter
}

// Deps are the ports the module is built from.
type Deps struct {
	DB        ModuleDB
	Publisher events.Publisher
	Jobs      JobClient
	Sealer    Sealer
	// Provider is the bank API, for tests; the composition root hands a plugin's to UseBankLinks
	// instead. nil: bank linking is off until then.
	Provider BankProvider
	// Embedder enables the kNN step; Extractor the LLM step. Either may be nil.
	Embedder  embed.Embedder
	Extractor Extractor
	Importers Importers
	// Derived holds rows derived from transactions (search chunks); see Derived.
	Derived []Derived
	// HistoryStart is the household's "load data since" date (identity/port); nil = the default.
	HistoryStart identport.HistoryStart
	// Payables are the receipts, invoices and orders from mail (mail/port); nil turns receipt
	// matching off.
	Payables mailport.Payables
	// Documents are receipts and invoices among the documents (scans, uploads, mail attachments)
	// for the matcher; may be nil (mail receipts only).
	Documents DocumentPayables
	// Tasks creates «pay this invoice» to-dos (tasks/port); may be nil.
	Tasks TaskCreator
	// Broker reads broker deposits and withdrawals (invest/port) for the bank ↔ broker pairing; may
	// be nil (those links then stay as they are).
	Broker   investport.CashMovementReader
	Clock    clock.Clock
	Location *time.Location
	// PublicOrigin gives the bank redirect URL (PUBLIC_ORIGIN + /api/bank/callback).
	PublicOrigin string
	Logger       *slog.Logger
	// Planner records the plan_* corrections (§9.67); nil leaves them out.
	Planner agenttools.Planner
	// Klarna reads the owner's Klarna order mails (mail/port) and JobPlanner records the split plans
	// of Klarna lump debits the receipt matching job makes (klarna.go); either nil leaves them out.
	Klarna     mailport.KlarnaMails
	JobPlanner JobPlanner
}

// Module is the finance bounded context.
type Module struct {
	module.Base
	svc    *Service
	rcpt   *ReceiptService
	bank   *Bank
	cat    *Categorizer
	klarna *KlarnaService
	tool   agenttools.Tool
	diag   []agenttools.Tool
	api    *Server // the use cases /api/finance and lifeholder.finance.v1 serve
	deps   Deps
	logger *slog.Logger
}

var _ module.Module = (*Module)(nil)

// New wires the module.
func New(cfg Config, d Deps) (*Module, error) {
	if d.DB == nil || d.Publisher == nil || d.Jobs == nil || d.Sealer == nil || d.Logger == nil {
		return nil, errors.New("finance: db, publisher, jobs, sealer and logger are required")
	}
	if d.Clock == nil {
		d.Clock = clock.System{}
	}
	if d.Location == nil {
		d.Location = time.UTC
	}
	derived := append(slices.Clone(d.Derived), receiptLinks{})
	svc := NewService(d.DB, d.Publisher, d.Jobs, d.Clock, d.Importers, ServiceConfig{MaxUploadBytes: cfg.MaxUploadBytes, Derived: derived,
		HistoryStart: d.HistoryStart, ReceiptMatching: d.Payables != nil, Broker: d.Broker, StoryTasks: d.Tasks,
		Location: d.Location}, d.Logger)
	rcpt := NewReceiptService(d.DB, d.Publisher, d.Jobs, d.Payables, d.Tasks, d.Clock, d.Location, d.Logger).
		WithDocuments(d.Documents)
	bank := NewBank(d.DB, svc, d.Provider, d.Sealer, d.Jobs, d.Clock,
		BankConfig{RedirectURL: RedirectURL(d.PublicOrigin), Location: d.Location}, d.Logger)
	cat := NewCategorizer(d.DB, d.Publisher, d.Jobs, d.Embedder, d.Extractor, d.Clock, CategorizerConfig{LLMModel: cfg.LLMModel},
		d.Logger)
	tool, err := NewQueryTool(svc)
	if err != nil {
		return nil, err
	}
	m := &Module{svc: svc, rcpt: rcpt, bank: bank, cat: cat, tool: tool, deps: d, logger: d.Logger,
		klarna: NewKlarnaService(d.DB, d.Klarna, d.JobPlanner, d.Logger)}
	m.api = m.server()
	if m.diag, err = m.newWriteTools(d.Planner); err != nil {
		return nil, err
	}
	return m, nil
}

// Service returns the use cases.
func (m *Module) Service() *Service { return m.svc }

// Receipts returns the receipt matching use cases.
func (m *Module) Receipts() *ReceiptService { return m.rcpt }

// TaxReader is what main hands to the tax module (port.TaxReader).
func (m *Module) TaxReader() port.TaxReader { return NewTaxReader(m.deps.DB) }

// Bookings is what main hands to the subscriptions module (port.Bookings).
func (m *Module) Bookings() port.Bookings { return NewBookingReader(m.deps.DB) }

// PaymentCategories is what main hands to the price history (port.PaymentCategories, §9.44).
func (m *Module) PaymentCategories() port.PaymentCategories {
	return NewPaymentCategoryReader(m.deps.DB)
}

// CashBook is what main hands to the cash module (port.CashBook, §9.48).
func (m *Module) CashBook() port.CashBook { return NewCashBook(m.svc, m.rcpt) }

// FeeBookings is what main hands to the fee audit (port.FeeBookings, §9.46).
func (m *Module) FeeBookings() port.FeeBookings { return NewFeeReader(m.deps.DB) }

// FeedHealth is what main hands to modules that must not trust a stale or drifting balance (the
// forecast): port.FeedHealth.
func (m *Module) FeedHealth() port.FeedHealth { return feedHealthReader{svc: m.svc} }

// Forecast is what main hands to the forecast module (port.ForecastReader).
func (m *Module) Forecast() port.ForecastReader { return ForecastReader{db: m.deps.DB, rcpt: m.rcpt} }

// Name implements module.Module.
func (m *Module) Name() string { return "finance" }

// server wires the use cases both APIs serve.
func (m *Module) server() *Server {
	srv := NewServer(m.svc, m.bank, m.deps.Clock.Now)
	srv.receipts = m.rcpt
	srv.cats = m.svc
	srv.splits = NewSplitService(m.svc, m.rcpt)
	srv.recon = NewReconcileService(m.svc, m.deps.Tasks)
	srv.views, srv.bulk = m.svc, m.svc
	srv.scopes, srv.previews = m.svc, m.svc
	srv.hides = m.svc
	srv.uploads = NewUploadStore(m.deps.DB, m.deps.Sealer, m.deps.Clock.Now)
	return srv
}

// Routes implements module.Module: /api/finance/* and the bank callback /api/bank/callback.
func (m *Module) Routes(mux *http.ServeMux, mw httpx.Chain) {
	Mount(mux, mw, m.api, m.logger)
}

// RPC implements module.Module: lifeholder.finance.v1 next to /api/finance (ARCH-V2 §7.2: both
// APIs serve until the web app has moved over), and the FinanceAgentService (finance_plan_links,
// finance_plan_merchant_rule) on the in-process Agent server only. The tools themselves are
// generated (gen/go/lhtools) and wired by the composition root.
func (m *Module) RPC(s *rpc.Servers) {
	NewRPCServer(m.api).Register(s.Public)
	financev1connect.RegisterFinanceAgentServiceHandler(s.Agent, &AgentServer{svc: m.svc, rcpt: m.rcpt, planner: m.deps.Planner})
}

// Jobs implements module.Module.
func (m *Module) Jobs(r jobs.Registry) error {
	d := m.deps
	for _, add := range []func() error{
		func() error { return jobs.AddWorker(r, NewCategorizeWorker(m.cat)) },
		func() error { return jobs.AddWorker(r, &CompleteLinkWorker{bank: m.bank}) },
		func() error { return jobs.AddWorker(r, &SyncAccountWorker{bank: m.bank}) },
		func() error { return jobs.AddWorker(r, &PeriodicSyncWorker{db: d.DB, ins: d.Jobs}) },
		func() error { return jobs.AddWorker(r, &SyncUserWorker{db: d.DB, ins: d.Jobs}) },
		func() error { return jobs.AddWorker(r, &ResyncUserWorker{db: d.DB, ins: d.Jobs}) },
		func() error { return jobs.AddWorker(r, &PeriodicUpkeepWorker{db: d.DB, ins: d.Jobs}) },
		func() error {
			return jobs.AddWorker(r, &UpkeepUserWorker{db: d.DB, bank: m.bank, ins: d.Jobs, pub: d.Publisher})
		},
		func() error { return jobs.AddWorker(r, &MatchReceiptsWorker{svc: m.rcpt, klarna: m.klarna}) },
		func() error { return jobs.AddWorker(r, &PairWorker{svc: m.svc}) },
		func() error { return jobs.AddWorker(r, &StoryWorker{svc: m.svc}) },
		func() error { return jobs.AddWorker(r, &FeedHealthWorker{svc: m.svc}) },
	} {
		if err := add(); err != nil {
			return err
		}
	}
	for _, p := range periodicJobs(d.Location) {
		r.AddPeriodic(p)
	}
	return nil
}

// EventHandler re-syncs bank accounts when the household's "load data since" date moves earlier
// (identity.household_updated), pairs bookings between own accounts when bookings arrive or accounts
// change, runs the stories again when payroll's salary matching changed (payroll.salary_checked),
// and queues receipt matching when receipts or bookings arrive; the
// composition root adds it to the event dispatcher.
func (m *Module) EventHandler() events.Handler {
	hs := handlers{&HistoryHandler{db: m.deps.DB, ins: m.deps.Jobs},
		&PairHandler{db: m.deps.DB, ins: m.deps.Jobs, now: m.deps.Clock.Now}, &StoryHandler{db: m.deps.DB, ins: m.deps.Jobs}}
	if m.deps.Payables != nil {
		hs = append(hs, &ReceiptHandler{db: m.deps.DB, ins: m.deps.Jobs, now: m.deps.Clock.Now})
	}
	return hs
}

// EventKinds implements module.Module.
func (m *Module) EventKinds() []events.KindSpec { return append(KindSpecs(), reconcileKindSpecs()...) }

// Actions implements module.Module.
func (m *Module) Actions() []actions.Action {
	return []actions.Action{SetCategoryAction{svc: m.svc}, BulkEditAction{svc: m.svc}, ReceiptResolveAction{r: m.rcpt},
		LinksAction{svc: m.svc, rcpt: m.rcpt}, MerchantRuleAction{svc: m.svc},
		KlarnaSplitAction{splits: NewSplitService(m.svc, m.rcpt), rcpt: m.rcpt}}
}

// Tools implements module.Module.
func (m *Module) Tools() []agenttools.Tool {
	if m.tool == nil {
		return m.diag
	}
	return append([]agenttools.Tool{m.tool}, m.diag...)
}

// Chunkers implements module.Module.
func (m *Module) Chunkers() []index.Chunker { return []index.Chunker{Chunker{}} }

// Resolvers implements module.Module.
func (m *Module) Resolvers() []refs.Resolver { return []refs.Resolver{Resolver{}} }
