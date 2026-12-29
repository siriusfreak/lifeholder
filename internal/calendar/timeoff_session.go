package calendar

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Time-off session sync (ARCHITECTURE.md §9.73): an adapter that is not part of the public build
// (an overlay's, EvidenceDeps.Session) reads the person's time off from their HR system through a
// browser session they paste in the workday settings. The calendar parses nothing of it: the
// adapter turns the pasted text into a session (Parse, no network), and the session into Leave rows
// with the export's refs (HiBobRef, SplitHalfDays) — itself, or, when Parse answers an APISession,
// through the contributed time-off source the session names (timeoff_source.go: the public hibob
// plugin reads HiBob's API); the calendar stores them like an export (origin
// file), so an export and a sync upsert onto each other and never count a day twice. The pasted
// session lives only in this call: never stored, logged or returned. Without an adapter the import
// answers not_configured and Sources says so (SessionSync), so the web hides it.

// ErrRateLimited: too many syncs in a short time.
var ErrRateLimited = errors.New("calendar: too many time-off session syncs; wait a minute")

// ErrSessionSyncOff: this build has no time-off session adapter.
var ErrSessionSyncOff = errors.New("calendar: no time-off session adapter in this build")

// Session sync limits: sessionMinInterval between two syncs of one person, sessionPerHour in a
// rolling hour.
const (
	sessionMinInterval = 20 * time.Second
	sessionPerHour     = 20
)

// sessionLimiter allows sessionPerHour syncs per person per rolling hour, sessionMinInterval apart.
type sessionLimiter struct {
	mu   sync.Mutex
	runs map[uuid.UUID][]time.Time
}

func (l *sessionLimiter) allow(user uuid.UUID, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.runs == nil {
		l.runs = map[uuid.UUID][]time.Time{}
	}
	keep := l.runs[user][:0]
	for _, t := range l.runs[user] {
		if now.Sub(t) < time.Hour {
			keep = append(keep, t)
		}
	}
	if len(keep) >= sessionPerHour || len(keep) > 0 && now.Sub(keep[len(keep)-1]) < sessionMinInterval {
		l.runs[user] = keep
		return false
	}
	l.runs[user] = append(keep, now)
	return true
}

// SessionImportResult reports one sync.
type SessionImportResult struct {
	Pages    int
	Policies []string
	// Requests are distinct requests read; Imported the approved leave rows stored (new or
	// unchanged); Removed earlier rows of now cancelled or declined requests; Skipped the rest.
	Requests, Imported, Removed, Skipped int
	Years                                []int
	From, To                             *time.Time
}

// SessionSync reports whether this build has a time-off session adapter.
func (s *Service) SessionSync() bool { return s.evidence.Session != nil }

// UseTimeOffSession sets the time-off session adapter a plugin contributed (the composition root's
// Bind, before the module starts; ADR 0001 §4). nil leaves the one of EvidenceDeps.
func (s *Service) UseTimeOffSession(t TimeOffSession) {
	if t != nil {
		s.evidence.Session = t
	}
}

// ImportSession reads the person's time off through the pasted session and stores it like an
// export (origin file, same refs). The pasted session lives only in this call.
func (s *Service) ImportSession(ctx context.Context, sc scope.Scope, text string) (SessionImportResult, error) {
	if s.evidence.Session == nil {
		return SessionImportResult{}, ErrSessionSyncOff
	}
	rd, err := s.evidence.Session.Parse(text)
	if err != nil {
		return SessionImportResult{}, err
	}
	// A session for a contributed source's API (APISession) is read by that source; an adapter's
	// own reader stores its rows as HiBob's, as before sources existed.
	source, read := SourceHiBob, rd.Read
	if cred, ok := APISessionCredentials(rd); ok {
		src, found := s.timeOffSource(cred.Provider)
		if !found || src.ReadAPI == nil {
			return SessionImportResult{}, ErrSourceOff
		}
		source = src.Source
		read = func(ctx context.Context, now time.Time) (TimeOffSync, error) { return src.ReadAPI(ctx, cred, now) }
	}
	if !s.sessionLimiter.allow(sc.UserID, s.clock.Now()) {
		return SessionImportResult{}, ErrRateLimited
	}
	got, err := read(ctx, s.clock.Now())
	if err != nil {
		return SessionImportResult{}, err
	}
	res := SessionImportResult{Pages: got.Pages, Requests: got.Requests, Imported: len(got.Leaves), Skipped: got.Skipped,
		Policies: make([]string, 0, len(got.Policies))}
	for _, p := range got.Policies {
		res.Policies = append(res.Policies, truncate(p, 80))
	}
	years := map[int]bool{}
	for _, l := range got.Leaves {
		for y := l.From.Year(); y <= l.To.Year(); y++ {
			years[y] = true
		}
		if res.From == nil || l.From.Before(*res.From) {
			f := l.From
			res.From = &f
		}
		if res.To == nil || l.To.After(*res.To) {
			t := l.To
			res.To = &t
		}
	}
	for y := range years {
		res.Years = append(res.Years, y)
	}
	slices.Sort(res.Years)
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		row, err := ensureSources(ctx, tx, sc)
		if err != nil {
			return err
		}
		have, err := listEvidence(ctx, tx, OriginFile)
		if err != nil {
			return err
		}
		// Upsert onto the stored row: under the alias when an export wrote that one (a row under the
		// primary key as well is a duplicate and goes), keeping the stored label.
		leaves := make([]Leave, 0, len(got.Leaves))
		used := map[string]bool{}
		var dups []string
		for _, l := range got.Leaves {
			if a, ok := got.Alias[l.Ref]; ok {
				if _, stored := have[a.Ref]; stored {
					if _, dup := have[l.Ref]; dup {
						dups = append(dups, l.Ref)
					}
					l = a
				}
			}
			if h, ok := have[l.Ref]; ok {
				l.Label = h.Label
			}
			used[l.Ref] = true
			leaves = append(leaves, l)
		}
		changed, err := s.applyLeaves(ctx, tx, sc, OriginFile, source, leaves, false)
		if err != nil {
			return err
		}
		var gone []string
		for _, r := range got.Gone {
			if _, ok := have[r]; ok && !used[r] {
				gone = append(gone, r)
			}
		}
		res.Removed = len(gone)
		for _, r := range dups {
			if !used[r] {
				gone = append(gone, r)
			}
		}
		if len(gone) > 0 {
			if err := deleteEvidence(ctx, tx, OriginFile, gone); err != nil {
				return err
			}
			changed = true
		}
		if _, err := tx.Exec(ctx, `UPDATE workday_sources SET hibob_api_at = $2 WHERE id = $1`, row.ID, s.clock.Now()); err != nil {
			return err
		}
		if !changed {
			return nil
		}
		return s.afterEvidence(ctx, tx, sc, row.ID)
	})
	if err != nil {
		return SessionImportResult{}, err
	}
	if s.logger != nil {
		s.logger.InfoContext(ctx, "calendar: time-off session sync", "pages", res.Pages, "requests", res.Requests,
			"imported", res.Imported, "removed", res.Removed)
	}
	return res, nil
}
