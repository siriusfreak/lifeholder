package agent

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/adk/model"
	"google.golang.org/adk/tool"

	identport "github.com/siriusfreak/lifeholder/internal/identity/port"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// DB is the part of db.DB the module uses: scoped transactions only.
type DB interface {
	InScope(ctx context.Context, s scope.Scope, fn func(pgx.Tx) error) error
}

// Models hands out the chat model; *llm.Provider satisfies it.
type Models interface {
	Model(modelID string, pol llm.Policy) model.LLM
}

// Tools builds every module's agent tools bound to a scope; *agenttools.Registry satisfies it.
type Tools interface {
	BuildWhere(s scope.Scope, keep func(agenttools.Tool) bool) []tool.Tool
}

// RefResolver turns citation keys into refs in the viewer's scope; *refs.Registry satisfies it.
type RefResolver interface {
	Kinds() []string
	Resolve(ctx context.Context, tx pgx.Tx, keys []refs.Key) ([]refs.Ref, error)
}

// Proposer records proposed actions; *actions.Proposals satisfies it.
type Proposer interface {
	Propose(ctx context.Context, s scope.Scope, in actions.NewProposal) (actions.Proposal, error)
}

// Superseder withdraws the open plans of a schedule's earlier runs; *actions.Proposals satisfies it.
type Superseder interface {
	SupersedeSchedule(ctx context.Context, s scope.Scope, ref string, before time.Time) ([]uuid.UUID, error)
}

// Budget is the daily LLM budget; *llm.Accountant satisfies it.
type Budget interface {
	Allow(ctx context.Context) error
}

// Config tunes the service.
type Config struct {
	ModelID  string // default DefaultModel
	MaxSteps int    // model calls per turn, default DefaultMaxSteps
}

// Defaults.
const (
	DefaultModel    = "claude-sonnet-5-5"
	DefaultMaxSteps = 10
	maxSessions     = 200
)

// Service holds the chat use cases.
type Service struct {
	sessions  agenttools.SessionTracker
	calls     agenttools.CallLog
	sources   agenttools.SourceTable
	codes     []agenttools.CodeRule
	limiter   agenttools.Limiter
	supersede Superseder
	rates     agenttools.RateLimits
	db        DB
	models    Models // nil = no LLM configured
	tools     Tools
	refs      RefResolver
	proposals Proposer
	budget    Budget
	publisher events.Publisher
	web       WebSearcher // nil = no web search
	cfg       Config
	now       func() time.Time
	logger    *slog.Logger
	own       []agenttools.Tool // the agent's own tools (web search)
	persons   identport.Persons // nil: userPrefs' own counts

	mu      sync.Mutex
	running map[uuid.UUID]bool
}

// ServiceDeps are the ports the service is built from.
type ServiceDeps struct {
	DB        DB
	Models    Models
	Tools     Tools
	Refs      RefResolver
	Proposals Proposer
	Budget    Budget
	Publisher events.Publisher
	WebSearch WebSearcher
	// Sessions tracks the conversation as an agent session (agent_sessions) and marks it with what
	// its tools read (Sources); nil leaves turns untracked.
	Sessions agenttools.SessionTracker
	// Calls is the call journal every tool call goes into (actions.CallLog); nil keeps none.
	Calls   agenttools.CallLog
	Sources agenttools.SourceTable
	// Codes map the modules' sentinel errors to the envelope's error codes.
	Codes []agenttools.CodeRule
	// System and Jobs run the schedules (agent.schedule_tick's fan-out); nil leaves schedules
	// without runs.
	System jobs.SystemDB
	Jobs   jobs.ManyInserter
	// Supersede withdraws a schedule's older open plans after a run (actions.Proposals); nil
	// keeps them.
	Supersede Superseder
	// Limiter spends the member's call budget (Rates) per tool call; nil applies none.
	Limiter agenttools.Limiter
	Rates   agenttools.RateLimits
	// Persons are identity's published persons port: the prompt's household sentence counts the
	// adults and children from it; nil counts them in the turn's own query.
	Persons identport.Persons
	Now     func() time.Time
	Logger  *slog.Logger
}

// NewService builds the service.
func NewService(d ServiceDeps, cfg Config) (*Service, error) {
	if cfg.ModelID == "" {
		cfg.ModelID = DefaultModel
	}
	if cfg.MaxSteps <= 0 {
		cfg.MaxSteps = DefaultMaxSteps
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	s := &Service{persons: d.Persons, db: d.DB, models: d.Models, tools: d.Tools, refs: d.Refs, proposals: d.Proposals, budget: d.Budget,
		publisher: d.Publisher, web: d.WebSearch, sessions: d.Sessions, calls: d.Calls, sources: d.Sources, codes: d.Codes, limiter: d.Limiter, supersede: d.Supersede, rates: d.Rates.WithDefaults(), cfg: cfg, now: d.Now, logger: d.Logger,
		running: map[uuid.UUID]bool{}}
	if s.web != nil {
		t, err := newWebSearchTool(s)
		if err != nil {
			return nil, err
		}
		s.own = append(s.own, t)
	}
	return s, nil
}

// Available tells whether a language model is configured.
func (s *Service) Available() bool { return s.models != nil }

// ModelID is the configured chat model.
func (s *Service) ModelID() string { return s.cfg.ModelID }

// WebSearchEnabled tells whether the web search tool is available.
func (s *Service) WebSearchEnabled() bool { return s.web != nil }

// CreateSession starts an empty conversation.
func (s *Service) CreateSession(ctx context.Context, sc scope.Scope, title string) (Session, error) {
	title, err := cleanTitle(title)
	if err != nil {
		return Session{}, err
	}
	var out Session
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		out, err = insertSession(ctx, tx, sc, title)
		return err
	})
	return out, err
}

// ListSessions returns the caller's conversations, most recent first.
func (s *Service) ListSessions(ctx context.Context, sc scope.Scope) ([]Session, error) {
	var out []Session
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		out, err = listSessions(ctx, tx, maxSessions)
		return err
	})
	return out, err
}

// RenameSession sets a conversation's title.
func (s *Service) RenameSession(ctx context.Context, sc scope.Scope, id uuid.UUID, title string) (Session, error) {
	title, err := cleanTitle(title)
	if err != nil {
		return Session{}, err
	}
	if title == "" {
		return Session{}, fmt.Errorf("%w: title", ErrInvalid)
	}
	var out Session
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		out, err = renameSession(ctx, tx, id, title)
		return err
	})
	return out, err
}

// DeleteSession deletes a conversation with its messages. Proposals it created stay in the
// mutation log (§9.3).
func (s *Service) DeleteSession(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	if s.isRunning(id) {
		return ErrBusy
	}
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error { return deleteSession(ctx, tx, id) })
}

// Messages returns a conversation's messages with citations and proposals resolved for the caller.
func (s *Service) Messages(ctx context.Context, sc scope.Scope, id uuid.UUID) (Session, []View, error) {
	var sess Session
	var views []View
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if sess, err = getSession(ctx, tx, id, false); err != nil {
			return err
		}
		msgs, err := listMessages(ctx, tx, id, 0, 0)
		if err != nil {
			return err
		}
		views, err = s.views(ctx, tx, msgs)
		return err
	})
	return sess, views, err
}

// views resolves citations and proposal states of msgs in one pass.
func (s *Service) views(ctx context.Context, tx pgx.Tx, msgs []Message) ([]View, error) {
	known := s.refs.Kinds()
	var keys []refs.Key
	var pids []uuid.UUID
	for _, m := range msgs {
		for _, c := range m.Citations {
			if k, err := refs.ParseKey(c); err == nil && slices.Contains(known, k.Kind) {
				keys = append(keys, k)
			}
		}
		for _, p := range m.Proposals {
			pids = append(pids, p.ID)
		}
	}
	byKey := map[refs.Key]refs.Ref{}
	if len(keys) > 0 {
		resolved, err := s.refs.Resolve(ctx, tx, keys)
		if err != nil {
			return nil, err
		}
		for _, r := range resolved {
			byKey[r.Key()] = r
		}
	}
	states, err := proposalStates(ctx, tx, pids)
	if err != nil {
		return nil, err
	}
	out := make([]View, len(msgs))
	for i, m := range msgs {
		v := View{Message: m, Refs: []refs.Ref{}, Proposals: []Proposal{}}
		for _, c := range m.Citations {
			if k, err := refs.ParseKey(c); err == nil {
				if r, ok := byKey[k]; ok {
					v.Refs = append(v.Refs, r)
				}
			}
		}
		for _, p := range m.Proposals {
			st := states[p.ID]
			v.Proposals = append(v.Proposals, Proposal{ProposalRef: p, Kind: st.Kind, Params: st.Params, Status: st.Status})
		}
		out[i] = v
	}
	return out, nil
}

func (s *Service) isRunning(id uuid.UUID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running[id]
}

// claim marks a session busy for one turn; the returned func releases it.
func (s *Service) claim(id uuid.UUID) (func(), bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running[id] {
		return nil, false
	}
	s.running[id] = true
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.running, id)
	}, true
}

func cleanTitle(t string) (string, error) {
	t = strings.Join(strings.Fields(t), " ")
	if utf8.RuneCountInString(t) > MaxTitleRunes {
		return "", fmt.Errorf("%w: title longer than %d characters", ErrInvalid, MaxTitleRunes)
	}
	return t, nil
}

// titleFrom derives a session title from its first message.
func titleFrom(text string) string {
	t := strings.Join(strings.Fields(text), " ")
	const limit = 60
	if utf8.RuneCountInString(t) <= limit {
		return t
	}
	r := []rune(t)[:limit]
	if i := strings.LastIndexByte(string(r), ' '); i > limit/2 {
		return string(r)[:i] + "…"
	}
	return string(r) + "…"
}
