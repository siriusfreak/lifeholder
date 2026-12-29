package llmlog

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// DB is the scoped database path; the module never needs the system path.
type DB interface {
	InScope(ctx context.Context, s scope.Scope, fn func(pgx.Tx) error) error
}

// Errors the HTTP layer maps.
var (
	ErrInvalid = errors.New("llmlog: invalid input")
)

const (
	// retention is how long a call stays in the log.
	retention = 400 * 24 * time.Hour
	// summaryDays is the window of the page's summary.
	summaryDays = 30
	// prefsTTL bounds how stale a member's switches may be on the LLM path.
	prefsTTL = 30 * time.Second
	// writeTimeout bounds one log write: the LLM call is never held up by the log for long.
	writeTimeout = 5 * time.Second
	maxLimit     = 200
	defaultLimit = 50
)

// Call is one logged call as the page shows it.
type Call struct {
	ID          uuid.UUID
	Task        string
	Provider    string
	Model       string
	StartedAt   time.Time
	DurationMS  int
	Outcome     string
	Usage       llm.Usage
	Masked      map[llm.Class]int
	Kept        map[llm.Class]llm.Kept
	Attachments int
}

// ModelUse is the calls and tokens of one provider and model in the summary window.
type ModelUse struct {
	Provider, Model string
	Calls           int
	Input, Output   int64
}

// Summary is the last summaryDays days of the member's log.
type Summary struct {
	Days        int
	Calls       int
	Models      []ModelUse
	Masked      map[llm.Class]int
	Kept        map[llm.Class]llm.Kept
	Attachments int
}

// Page is one page of the log plus the summary.
type Page struct {
	Items      []Call
	NextCursor string
	Summary    Summary
}

// Settings are the member's switches and the fixed per-task keeps.
type Settings struct {
	Disabled  []llm.Class
	TaskKeeps map[string][]llm.Class
}

// Service holds the use cases.
type Service struct {
	db     DB
	clock  clock.Clock
	logger *slog.Logger

	mu      sync.Mutex
	prefs   map[uuid.UUID]cachedPrefs
	pruned  map[uuid.UUID]string // member → day of the last prune
	dropped int
}

type cachedPrefs struct {
	disabled []llm.Class
	at       time.Time
}

var (
	_ llm.CallLog        = (*Service)(nil)
	_ llm.RedactionPrefs = (*Service)(nil)
)

// LogCall implements llm.CallLog: it stores c in the member's log. A failure is logged and never
// reaches the LLM caller.
func (s *Service) LogCall(ctx context.Context, c llm.Call) {
	if err := c.Scope.Validate(); err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, writeTimeout)
	defer cancel()
	prune := s.shouldPrune(c.Scope.UserID)
	err := s.db.InScope(ctx, c.Scope, func(tx pgx.Tx) error {
		if err := insertCall(ctx, tx, c); err != nil {
			return err
		}
		if prune {
			return pruneCalls(ctx, tx, c.Scope.UserID, s.clock.Now().Add(-retention))
		}
		return nil
	})
	if err != nil {
		s.mu.Lock()
		s.dropped++
		n := s.dropped
		s.mu.Unlock()
		s.logger.WarnContext(ctx, "llmlog: call not recorded", "task", c.Task, "provider", c.Provider, "dropped_total", n, "error", err)
	}
}

func (s *Service) shouldPrune(user uuid.UUID) bool {
	day := s.clock.Now().Format(time.DateOnly)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pruned[user] == day {
		return false
	}
	s.pruned[user] = day
	return true
}

// DisabledClasses implements llm.RedactionPrefs.
func (s *Service) DisabledClasses(ctx context.Context, sc scope.Scope) ([]llm.Class, error) {
	now := s.clock.Now()
	s.mu.Lock()
	if p, ok := s.prefs[sc.UserID]; ok && now.Sub(p.at) < prefsTTL {
		s.mu.Unlock()
		return p.disabled, nil
	}
	s.mu.Unlock()
	var disabled []llm.Class
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		disabled, err = loadDisabled(ctx, tx)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.prefs[sc.UserID] = cachedPrefs{disabled: disabled, at: now}
	s.mu.Unlock()
	return disabled, nil
}

// Settings returns the member's switches.
func (s *Service) Settings(ctx context.Context, sc scope.Scope) (Settings, error) {
	var out Settings
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		out.Disabled, err = loadDisabled(ctx, tx)
		return err
	})
	out.TaskKeeps = llm.TaskKeeps()
	return out, err
}

// SetDisabled stores the classes masking is switched off for (every other class is masked).
func (s *Service) SetDisabled(ctx context.Context, sc scope.Scope, disabled []llm.Class) (Settings, error) {
	clean := make([]llm.Class, 0, len(disabled))
	for _, c := range disabled {
		if !c.Valid() {
			return Settings{}, fmt.Errorf("%w: unknown class %q", ErrInvalid, c)
		}
		if !slices.Contains(clean, c) {
			clean = append(clean, c)
		}
	}
	slices.Sort(clean)
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error { return saveDisabled(ctx, tx, sc, clean) })
	if err != nil {
		return Settings{}, err
	}
	s.mu.Lock()
	s.prefs[sc.UserID] = cachedPrefs{disabled: clean, at: s.clock.Now()}
	s.mu.Unlock()
	return Settings{Disabled: clean, TaskKeeps: llm.TaskKeeps()}, nil
}

// List returns one page of the member's log, newest first, with the summary.
func (s *Service) List(ctx context.Context, sc scope.Scope, cursor string, limit int, task string) (Page, error) {
	if limit <= 0 {
		limit = defaultLimit
	}
	limit = min(limit, maxLimit)
	task = strings.TrimSpace(task)
	var after *cursorKey
	if cursor != "" {
		k, err := decodeCursor(cursor)
		if err != nil {
			return Page{}, err
		}
		after = &k
	}
	var out Page
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		items, err := listCalls(ctx, tx, after, limit+1, task)
		if err != nil {
			return err
		}
		if len(items) > limit {
			last := items[limit-1]
			out.NextCursor = encodeCursor(cursorKey{at: last.StartedAt, id: last.ID})
			items = items[:limit]
		}
		out.Items = items
		out.Summary, err = summarize(ctx, tx, s.clock.Now().AddDate(0, 0, -summaryDays))
		return err
	})
	out.Summary.Days = summaryDays
	return out, err
}

// Clear deletes the member's whole log.
func (s *Service) Clear(ctx context.Context, sc scope.Scope) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM llm_calls WHERE owner_id = $1`, sc.UserID)
		return err
	})
}

type cursorKey struct {
	at time.Time
	id uuid.UUID
}

func encodeCursor(k cursorKey) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(k.at.UnixMicro(), 10) + ":" + k.id.String()))
}

func decodeCursor(s string) (cursorKey, error) {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return cursorKey{}, fmt.Errorf("%w: cursor", ErrInvalid)
	}
	ts, id, ok := strings.Cut(string(raw), ":")
	if !ok {
		return cursorKey{}, fmt.Errorf("%w: cursor", ErrInvalid)
	}
	us, err := strconv.ParseInt(ts, 10, 64)
	if err != nil {
		return cursorKey{}, fmt.Errorf("%w: cursor", ErrInvalid)
	}
	u, err := uuid.Parse(id)
	if err != nil {
		return cursorKey{}, fmt.Errorf("%w: cursor", ErrInvalid)
	}
	return cursorKey{at: time.UnixMicro(us), id: u}, nil
}

// sortedClasses lists the classes of m in the platform's order, so the API is stable.
func sortedClasses[V any](m map[llm.Class]V) []llm.Class {
	out := make([]llm.Class, 0, len(m))
	for c := range m {
		if c.Valid() {
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return slices.Index(llm.Classes, out[i]) < slices.Index(llm.Classes, out[j])
	})
	return out
}
