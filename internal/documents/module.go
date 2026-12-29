package documents

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/documents/v1/documentsv1connect"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/index"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
)

// Config is the module's own configuration (module settings stay out of platform config).
type Config struct {
	MaxUploadBytes int64
	// LLMFallbackEnabled is the global kill switch for the secondary LLM provider on documents.
	// Even when on, a document goes there only if its owner opted in (§9.3: "unless the user
	// enables it"); off, nobody's document does.
	LLMFallbackEnabled bool
}

// LoadConfig reads DOCUMENTS_MAX_UPLOAD_MB and DOCUMENTS_LLM_FALLBACK (default on: the per-user
// opt-in, off by default, is what decides).
func LoadConfig(getenv func(string) string) (Config, error) {
	cfg := Config{MaxUploadBytes: DefaultMaxUploadBytes, LLMFallbackEnabled: true}
	if v := strings.TrimSpace(getenv("DOCUMENTS_MAX_UPLOAD_MB")); v != "" {
		mb, err := strconv.Atoi(v)
		if err != nil || mb <= 0 || mb > 500 {
			return Config{}, errors.New("documents: DOCUMENTS_MAX_UPLOAD_MB must be 1..500")
		}
		cfg.MaxUploadBytes = int64(mb) << 20
	}
	if v := strings.TrimSpace(getenv("DOCUMENTS_LLM_FALLBACK")); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return Config{}, errors.New("documents: DOCUMENTS_LLM_FALLBACK must be a boolean")
		}
		cfg.LLMFallbackEnabled = b
	}
	return cfg, nil
}

// Module is the documents bounded context.
type Module struct {
	module.Base
	svc    *Service
	worker *ExtractWorker
	pages  *PagesWorker
	epc    *EPCWorker
	epcAll *EPCPeriodicWorker
	paper  *paperKit
	logger *slog.Logger
	// §9.69 duplex pairing: detector, backfill, agent apply job, the action and the agent tools.
	duplex    *DuplexWorker
	backfill  *DuplexBackfillWorker
	dupAll    *DuplexPeriodicWorker
	dupApply  *DuplexApplyWorker
	dupAction *DuplexMergeAction
	tools     []agenttools.Tool
	// planner records documents_plan_meta's plans (Deps.Planner).
	planner agenttools.Planner
}

var _ module.Module = (*Module)(nil)

// Deps are the ports the module is built from.
type Deps struct {
	DB        DB
	Blobs     Blobs
	Publisher events.Publisher
	Jobs      Inserter
	Extractor Extractor
	Derived   []Derived
	// Related finds records linked to a document outside evidence_links (the source email);
	// Refs resolves them and evidence links into titled links. Both optional.
	Related []RelatedSource
	Refs    RefResolver
	// Proposals records the agent's propose_duplex_merge proposals (§9.69); nil = no such tool.
	Proposals agenttools.ProposalCreator
	// Planner records documents_plan_meta's plans; nil answers the tool Unimplemented.
	Planner agenttools.Planner
	// Records map payslips and other records read from a document to it, so get_document_file
	// takes their refs too; optional.
	Records []RecordDocuments
	// PublicOrigin starts the download links get_document_file hands out (PUBLIC_ORIGIN).
	PublicOrigin string
	// Location is the household zone (HOUSEHOLD_TZ) import days are counted in; nil = UTC.
	Location *time.Location
	Logger   *slog.Logger
}

// NewModule wires the module.
func NewModule(cfg Config, d Deps) *Module {
	kit := &paperKit{}
	svc := NewService(d.DB, d.Blobs, d.Publisher, d.Jobs, ServiceConfig{MaxUploadBytes: cfg.MaxUploadBytes, Derived: d.Derived,
		Related: d.Related, Refs: d.Refs, Records: d.Records, paper: kit, Location: d.Location}, d.Logger)
	worker := NewExtractWorker(d.DB, d.Blobs, d.Extractor, d.Publisher, cfg.LLMFallbackEnabled, d.Logger)
	worker.paper = kit
	m := &Module{
		svc:    svc,
		worker: worker,
		pages: &PagesWorker{db: d.DB, blobs: d.Blobs, extractor: d.Extractor, publisher: d.Publisher, jobs: d.Jobs,
			fallbackEnabled: cfg.LLMFallbackEnabled, logger: d.Logger},
		epc:    &EPCWorker{db: d.DB, blobs: d.Blobs, publisher: d.Publisher, logger: d.Logger},
		epcAll: &EPCPeriodicWorker{kit: kit},
		paper:  kit,
		logger: d.Logger,

		duplex:    NewDuplexWorker(svc),
		backfill:  &DuplexBackfillWorker{svc: svc},
		dupAll:    &DuplexPeriodicWorker{kit: kit},
		dupApply:  &DuplexApplyWorker{svc: svc},
		dupAction: NewDuplexMergeAction(svc),
		planner:   d.Planner,
	}
	if t, err := NewFindDuplexTool(svc); err == nil {
		m.tools = append(m.tools, t)
	}
	if t, err := NewGetFileTool(svc, d.PublicOrigin); err == nil {
		m.tools = append(m.tools, t)
	}
	if d.Proposals != nil {
		if t, err := NewProposeDuplexTool(svc, d.Proposals); err == nil {
			m.tools = append(m.tools, t)
		}
	}
	return m
}

// Actions implements module.Module: documents.duplex_merge (§9.69) and documents_plan_meta's
// documents.meta.
func (m *Module) Actions() []actions.Action {
	return []actions.Action{m.dupAction, NewMetaAction(m.svc)}
}

// Tools implements module.Module: find_duplex_scans and propose_duplex_merge (§9.69), and
// get_document_file.
func (m *Module) Tools() []agenttools.Tool { return m.tools }

// Service returns the use cases, for main to hand to ingest modules (Drive, mail) behind their
// own ports.
func (m *Module) Service() *Service { return m.svc }

// Name implements module.Module.
func (m *Module) Name() string { return "documents" }

// Routes implements module.Module.
func (m *Module) Routes(mux *http.ServeMux, mw httpx.Chain) {
	Mount(mux, mw, NewServer(m.svc, m.svc.MaxUploadBytes()), m.logger)
}

// RPC implements module.Module: lifeholder.documents.v1 next to /api/documents (ARCH-V2 §7.2: both
// APIs serve until the web app has moved over; the file bytes stay on /api/documents), and the
// DocumentsAgentService (documents_list, documents_plan_meta) on the in-process Agent server only.
// The tools themselves are generated (gen/go/lhtools) and wired by the composition root.
func (m *Module) RPC(s *rpc.Servers) {
	NewRPCServer(m.svc).Register(s.Public)
	documentsv1connect.RegisterDocumentsAgentServiceHandler(s.Agent, &AgentServer{svc: m.svc, planner: m.planner})
}

// Jobs implements module.Module: extraction, the page clean-up proposal (§9.50), the GiroCode
// backfill (§9.51), which runs on start and every two hours, a bounded batch per member, and the
// duplex detector with its daily backfill and the agent's merge job (§9.69).
func (m *Module) Jobs(r jobs.Registry) error {
	if err := jobs.AddWorker(r, m.worker); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, m.pages); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, m.epc); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, m.epcAll); err != nil {
		return err
	}
	r.AddPeriodic(epcPeriodic())
	for _, w := range []func() error{
		func() error { return jobs.AddWorker(r, m.duplex) },
		func() error { return jobs.AddWorker(r, m.backfill) },
		func() error { return jobs.AddWorker(r, m.dupAll) },
		func() error { return jobs.AddWorker(r, m.dupApply) },
	} {
		if err := w(); err != nil {
			return err
		}
	}
	// The duplex backfill (§9.69): on start and daily, proposals only.
	r.AddPeriodic(duplexPeriodic())
	return nil
}

// EventKinds implements module.Module.
func (m *Module) EventKinds() []events.KindSpec { return KindSpecs() }

// Chunkers implements module.Module.
func (m *Module) Chunkers() []index.Chunker { return []index.Chunker{Chunker{}} }

// Resolvers implements module.Module.
func (m *Module) Resolvers() []refs.Resolver { return []refs.Resolver{Resolver{}} }
