package shipments

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/shipments/v1/shipmentsv1connect"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/contractlaw"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/jobctl"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Config is the module's own configuration (module settings stay out of platform config). The
// carrier APIs are plugins with their own configuration (plugins/dhl, plugins/gls,
// plugins/track17); they contribute their adapters (Adapter, BindAdapters).
type Config struct {
	// RecipientPLZ is the installation's postal code (SHIPMENTS_RECIPIENT_PLZ, formerly
	// SHIPMENTS_DHL_RECIPIENT_PLZ): handed to an overlay's optional adapter that asks for it
	// (AdapterEnv), on calls about that carrier's own parcels for full event detail ("" = never
	// sent). The DHL plugin reads the household's address instead, this value as its fallback.
	RecipientPLZ string
	PollInterval time.Duration
	// Cadence overrides the poll interval per status (nil: DefaultCadence).
	Cadence map[StatusCode]time.Duration
	// RefundAlertDays: a return without a refund mail or credit this many days after it started
	// opens the «возврат денег не пришёл» to-do.
	RefundAlertDays int
}

var plzPattern = regexp.MustCompile(`^[0-9]{5}$`)

// LoadConfig reads SHIPMENTS_RECIPIENT_PLZ (or its old name SHIPMENTS_DHL_RECIPIENT_PLZ),
// SHIPMENTS_POLL_INTERVAL, SHIPMENTS_POLL_CADENCE and SHIPMENTS_REFUND_ALERT_DAYS. The carrier
// plugins and an overlay's optional adapters (AdapterFactory) read their own settings.
func LoadConfig(getenv func(string) string) (Config, error) {
	cfg := Config{PollInterval: DefaultPollInterval, RefundAlertDays: DefaultRefundAlertDays}
	plz, old := strings.TrimSpace(getenv("SHIPMENTS_RECIPIENT_PLZ")), strings.TrimSpace(getenv("SHIPMENTS_DHL_RECIPIENT_PLZ"))
	if plz != "" && old != "" && plz != old {
		return Config{}, errors.New("shipments: SHIPMENTS_RECIPIENT_PLZ and the old SHIPMENTS_DHL_RECIPIENT_PLZ differ; set only SHIPMENTS_RECIPIENT_PLZ")
	}
	if plz == "" {
		plz = old
	}
	if plz != "" {
		if !plzPattern.MatchString(plz) {
			return Config{}, errors.New("shipments: SHIPMENTS_RECIPIENT_PLZ must be a five-digit German postal code")
		}
		cfg.RecipientPLZ = plz
	}
	if v := strings.TrimSpace(getenv("SHIPMENTS_POLL_CADENCE")); v != "" {
		cad, err := parseCadence(v)
		if err != nil {
			return Config{}, err
		}
		cfg.Cadence = cad
	}
	if v := strings.TrimSpace(getenv("SHIPMENTS_REFUND_ALERT_DAYS")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 3 || n > 90 {
			return Config{}, errors.New("shipments: SHIPMENTS_REFUND_ALERT_DAYS must be 3..90")
		}
		cfg.RefundAlertDays = n
	}
	if v := strings.TrimSpace(getenv("SHIPMENTS_POLL_INTERVAL")); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < 15*time.Minute || d > 24*time.Hour {
			return Config{}, errors.New("shipments: SHIPMENTS_POLL_INTERVAL must be a duration from 15m to 24h")
		}
		cfg.PollInterval = d
	}
	return cfg, nil
}

// parseCadence reads "out_for_delivery=1h,in_transit=3h,..." over DefaultCadence.
func parseCadence(v string) (map[StatusCode]time.Duration, error) {
	bad := errors.New("shipments: SHIPMENTS_POLL_CADENCE must be status=duration pairs (15m..24h), e.g. in_transit=3h")
	cad := DefaultCadence()
	for _, part := range strings.Split(v, ",") {
		k, d, ok := strings.Cut(strings.TrimSpace(part), "=")
		st := StatusCode(strings.TrimSpace(k))
		if !ok || !st.Valid() || st.Terminal() {
			return nil, bad
		}
		dur, err := time.ParseDuration(strings.TrimSpace(d))
		if err != nil || dur < 15*time.Minute || dur > 24*time.Hour {
			return nil, bad
		}
		cad[st] = dur
	}
	return cad, nil
}

// ModuleDB is what the module needs from db.DB: scoped transactions, plus the system path for the
// poller's member fan-out.
type ModuleDB interface {
	DB
	SystemDB
}

// Deps are the ports the module is built from.
type Deps struct {
	DB        ModuleDB
	Publisher events.Publisher
	Jobs      interface {
		Inserter
		jobs.ManyInserter
	}
	Carriers Carriers
	// Unused names adapters that are configured but carry no carrier (service → fixed reason):
	// system_status shows them as unused instead of not_configured.
	Unused map[string]string
	// Services are the optional adapters' services (AdapterFactory.Service): system_status lists
	// them next to the built-in ones, configured or not.
	Services []AdapterService
	Clock    clock.Clock
	Logger   *slog.Logger
	// Regions resolves the deadline rules of the caller's household (ADR 0005): the withdrawal
	// and warranty dates of the purchases. nil: the installation default (region.Default).
	Regions region.Resolver
	// ContractLaw is the consumer-contract law of the caller's household (ADR 0004 §5; the root:
	// regimes.FromPacks over the host's packs): the withdrawal, presumption and warranty terms of
	// the purchases. nil or none for the household: the EU minimum.
	ContractLaw regimes.Resolver[contractlaw.Law]
}

// Module is the shipments bounded context.
type Module struct {
	module.Base
	cfg    Config
	svc    *Service
	deps   Deps
	tool   agenttools.Tool
	logger *slog.Logger
	// planner records shipments_plan_change's plans (BindPlanner); nil answers the tool
	// Unimplemented.
	planner agenttools.Planner
}

var _ module.Module = (*Module)(nil)

// NewModule wires the module.
func NewModule(cfg Config, d Deps) (*Module, error) {
	if d.Clock == nil {
		d.Clock = clock.System{}
	}
	if d.Carriers == nil {
		d.Carriers = NewCarriers(nil)
	}
	svc := NewService(d.DB, d.Publisher, d.Jobs, d.Carriers, d.Clock, ServiceConfig{PollInterval: cfg.PollInterval,
		Cadence: cfg.Cadence}, d.Logger)
	svc.regions, svc.contracts = d.Regions, d.ContractLaw
	tool, err := NewListTool(svc, d.Clock.Now)
	if err != nil {
		return nil, err
	}
	return &Module{cfg: cfg, svc: svc, deps: d, tool: tool, logger: d.Logger}, nil
}

// Service returns the use cases; main hands it to the mail module as a port.Recorder.
func (m *Module) Service() *Service { return m.svc }

// Name implements module.Module.
func (m *Module) Name() string { return "shipments" }

// Routes implements module.Module.
func (m *Module) Routes(mux *http.ServeMux, mw httpx.Chain) {
	Mount(mux, mw, NewServer(m.svc), m.logger)
}

// RPC implements module.Module: lifeholder.shipments.v1 next to /api/shipments (ARCH-V2 §7.2:
// both APIs serve until the web app has moved over), and the ShipmentsAgentService
// (shipments_plan_change) on the in-process Agent server only. The tool itself is generated
// (gen/go/lhtools) and wired by the composition root.
func (m *Module) RPC(s *rpc.Servers) {
	NewRPCServer(m.svc).Register(s.Public)
	shipmentsv1connect.RegisterShipmentsAgentServiceHandler(s.Agent, &AgentServer{svc: m.svc,
		planner: func() agenttools.Planner { return m.planner }})
}

// BindPlanner gives shipments_plan_change the proposals engine: the module is built before the
// planner exists (main hands the service to the mail module first).
func (m *Module) BindPlanner(p agenttools.Planner) { m.planner = p }

// Actions implements module.Module: shipments_plan_change's parcel changes.
func (m *Module) Actions() []actions.Action { return []actions.Action{ChangeAction{svc: m.svc}} }

// Jobs implements module.Module.
func (m *Module) Jobs(r jobs.Registry) error {
	if err := jobs.AddWorker(r, NewTrackWorker(m.deps.DB, m.svc, m.logger)); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, NewPollWorker(m.deps.DB, m.deps.Jobs)); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, NewPollUserWorker(m.deps.DB, m.svc, m.deps.Jobs)); err != nil {
		return err
	}
	r.AddPeriodic(PeriodicPoll())
	if err := jobs.AddWorker(r, NewExpireWorker(m.deps.DB, m.deps.Jobs)); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, NewExpireUserWorker(m.svc, m.logger)); err != nil {
		return err
	}
	r.AddPeriodic(PeriodicExpire(m.svc.loc()))
	if !m.svc.PurchasesBound() {
		return nil
	}
	if err := jobs.AddWorker(r, &PurchaseSyncWorker{svc: m.svc, logger: m.logger}); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, &PurchasePeriodicWorker{db: m.deps.DB, ins: m.deps.Jobs}); err != nil {
		return err
	}
	r.AddPeriodic(purchasePeriodic(m.svc.loc()))
	return nil
}

// BindPurchases connects orders, returns and warranties to the mail, finance and tasks ports once
// those modules are built (server/wire_modules.go); before Jobs is called.
func (m *Module) BindPurchases(p PurchaseSources) {
	if p.RefundAlertDays == 0 {
		p.RefundAlertDays = m.cfg.RefundAlertDays
	}
	m.svc.BindPurchases(p)
}

// EventHandler is the dispatcher handler of the purchases: mail, bookings and parcels sent back
// queue the owner's purchases sync.
func (m *Module) EventHandler() events.Handler {
	return PurchaseHandler{svc: m.svc, db: m.deps.DB, ins: m.deps.Jobs, now: m.svc.clock.Now}
}

// EventKinds implements module.Module.
func (m *Module) EventKinds() []events.KindSpec { return KindSpecs() }

// Tools implements module.Module.
func (m *Module) Tools() []agenttools.Tool { return []agenttools.Tool{m.tool} }

// CarrierStates reports each carrier API's health and quota use, DHL as not_configured without a
// key (system_status, §9.67).
func (m *Module) CarrierStates() []GateState {
	return withUnused(m.svc.carriers.States(m.deps.Services...), m.deps.Unused)
}

// withUnused marks the not_configured adapters that are configured but carry no carrier.
func withUnused(states []GateState, unused map[string]string) []GateState {
	for i, st := range states {
		if reason, ok := unused[st.Service]; ok && st.State == GateNotConfigured {
			states[i].State, states[i].Reason = GateUnused, reason
		}
	}
	return states
}

// Triggers implements module.TriggerProvider: the expire run on demand.
func (m *Module) Triggers() []jobctl.Trigger {
	return []jobctl.Trigger{{Name: "shipments.expire", Summary: "closes the person's parcels without news for too long now",
		Covers: []string{ExpireArgs{}.Kind(), ExpireUserArgs{}.Kind()},
		Run: func(ctx context.Context, sc scope.Scope, _ jobctl.Args) (jobctl.Result, error) {
			err := m.deps.DB.InScope(ctx, sc, func(tx pgx.Tx) error {
				_, err := m.deps.Jobs.InsertTx(ctx, tx, ExpireUserArgs{ScopedArgs: jobs.Scoped(sc)}, nil)
				return err
			})
			return jobctl.Result{Queued: true}, err
		}}}
}

// Resolvers implements module.Module.
func (m *Module) Resolvers() []refs.Resolver { return []refs.Resolver{Resolver{}, ReturnResolver{}} }
