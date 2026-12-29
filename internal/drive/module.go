package drive

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
)

// Config is the module's own configuration.
type Config struct {
	// PollInterval between two looks at every enabled folder (§5.2: 2–5 min).
	PollInterval time.Duration
	// DefaultFolder is the folder name a watch starts with (DefaultFolderName when empty).
	DefaultFolder string
}

// DefaultPollInterval is how often folders are checked.
const DefaultPollInterval = 3 * time.Minute

// LoadConfig reads DRIVE_POLL_INTERVAL (1m..1h, default 3m) and DRIVE_DEFAULT_FOLDER (the folder
// name a watch starts with, default DefaultFolderName).
func LoadConfig(getenv func(string) string) (Config, error) {
	cfg := Config{PollInterval: DefaultPollInterval, DefaultFolder: DefaultFolderName}
	if v := strings.TrimSpace(getenv("DRIVE_POLL_INTERVAL")); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < time.Minute || d > time.Hour {
			return Config{}, errors.New("drive: DRIVE_POLL_INTERVAL must be a duration from 1m to 1h")
		}
		cfg.PollInterval = d
	}
	if v := strings.TrimSpace(getenv("DRIVE_DEFAULT_FOLDER")); v != "" {
		if !validFolderName(v) {
			return Config{}, errors.New("drive: DRIVE_DEFAULT_FOLDER must be a folder name of at most 200 characters on one line")
		}
		cfg.DefaultFolder = v
	}
	return cfg, nil
}

// ModuleDB is what the module needs from db.DB: scoped transactions plus the fan-out path.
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
	Tokens TokenProvider
	// Clients builds Drive clients; nil = the one a plugin contributes (UseFolders; tests set
	// their own).
	Clients ClientFactory
	Sink    DocumentSink
	Clock   clock.Clock
	Logger  *slog.Logger
}

// Module is the drive bounded context.
type Module struct {
	module.Base
	cfg  Config
	deps Deps
	svc  *Service
	// folders is the storage API a plugin contributes (UseFolders); nil when Deps.Clients was set.
	folders *folders
	logger  *slog.Logger
}

var _ module.Module = (*Module)(nil)

// New wires the module (server/wire_drive.go).
func New(cfg Config, d Deps) (*Module, error) {
	if d.DB == nil || d.Publisher == nil || d.Jobs == nil || d.Tokens == nil || d.Sink == nil {
		return nil, errors.New("drive: missing dependency")
	}
	var late *folders
	if d.Clients == nil {
		late = &folders{}
		d.Clients = late
	}
	if d.Clock == nil {
		d.Clock = clock.System{}
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = DefaultPollInterval
	}
	svc := NewService(d.DB, d.Publisher, d.Jobs, d.Tokens, d.Clients, d.Sink, d.Clock, d.Logger)
	if cfg.DefaultFolder != "" {
		svc.defaultFolder = cfg.DefaultFolder
	}
	return &Module{cfg: cfg, deps: d, svc: svc, folders: late, logger: d.Logger}, nil
}

// Service returns the use cases.
func (m *Module) Service() *Service { return m.svc }

// Name implements module.Module.
func (m *Module) Name() string { return "drive" }

// Routes implements module.Module.
func (m *Module) Routes(mux *http.ServeMux, mw httpx.Chain) {
	Mount(mux, mw, NewServer(m.svc), m.logger)
}

// RPC implements module.Module: lifeholder.drive.v1 next to /api/drive (ARCH-V2 §7.2: both APIs
// serve until the web app has moved over).
func (m *Module) RPC(s *rpc.Servers) { NewRPCServer(m.svc).Register(s.Public) }

// Jobs implements module.Module.
func (m *Module) Jobs(r jobs.Registry) error {
	if err := jobs.AddWorker(r, NewSyncWorker(m.svc)); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, NewPollWorker(m.deps.DB, m.deps.Jobs)); err != nil {
		return err
	}
	r.AddPeriodic(PeriodicPoll(m.cfg.PollInterval))
	return nil
}

// EventKinds implements module.Module.
func (m *Module) EventKinds() []events.KindSpec { return KindSpecs() }
