package actions

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Feed events: what happened to a plan, one per timestamp it carries.
const (
	EventProposed = "proposed"
	EventDecided  = "decided"
	EventExecuted = "executed"
	EventReverted = "reverted"
	EventFailed   = "failed"
)

// Change is one entry of the activity feed (home_changes_since): the caller's plans and the
// spouse's shared ones (their shared view only).
type Change struct {
	ID           uuid.UUID
	Event        string
	At           time.Time
	Kind         string
	Risk         Risk
	Mine         bool
	Surface      string
	SessionID    *uuid.UUID // own plans only
	ClientLabel  string     // own plans only
	Records      int
	Shared       bool
	Private      bool // the spouse's plan rests on the author's mail
	Status       Status
	DecidedByMe  bool
	RevertedByMe bool
	Reverted     int
	Skipped      int
}

// FeedCursor is a position in the feed: changes strictly after (At, ID, Event).
type FeedCursor struct {
	At    time.Time
	ID    uuid.UUID
	Event string
}

func (c Change) after(cur FeedCursor) bool {
	if !c.At.Equal(cur.At) {
		return c.At.After(cur.At)
	}
	if c.ID != cur.ID {
		return strings.Compare(c.ID.String(), cur.ID.String()) > 0
	}
	return c.Event > cur.Event
}

// FeedQuery selects feed entries: after Cursor, oldest first, or (NewestFirst) the latest ones
// after Cursor; Events keeps only those events (all when empty).
type FeedQuery struct {
	Cursor      FeedCursor
	Limit       int
	NewestFirst bool
	Events      []string
}

// ChangesSince is the feed after cur, oldest first, at most limit entries; more says whether the
// feed goes on.
func (p *Proposals) ChangesSince(ctx context.Context, s scope.Scope, cur FeedCursor, limit int) (out []Change, more bool, err error) {
	return p.Changes(ctx, s, FeedQuery{Cursor: cur, Limit: limit})
}

// Changes is the feed as q selects it, at most q.Limit entries; more says whether there are more
// (older ones for NewestFirst). Rows are read in the order of their last change, so the entries a
// page leaves out are always the ones after it (or before it, newest first).
func (p *Proposals) Changes(ctx context.Context, s scope.Scope, q FeedQuery) (out []Change, more bool, err error) {
	cur, limit := q.Cursor, q.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	order := "ASC"
	if q.NewestFirst {
		order = "DESC"
	}
	err = p.db.InScope(ctx, s, func(tx pgx.Tx) error {
		if err := p.expirePlans(ctx, tx); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT `+columns+` FROM proposed_actions WHERE owner_id = lh_user_id()
			AND GREATEST(created_at, COALESCE(decided_at, created_at), COALESCE(executed_at, created_at),
			             COALESCE(reverted_at, created_at), updated_at) >= $1
			ORDER BY GREATEST(created_at, COALESCE(decided_at, created_at), COALESCE(executed_at, created_at),
			             COALESCE(reverted_at, created_at), updated_at) `+order+`, id LIMIT 2000`, cur.At)
		if err != nil {
			return err
		}
		own, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Proposal, error) { return scan(r) })
		if err != nil {
			return err
		}
		labels, err := sessionLabels(ctx, tx, own)
		if err != nil {
			return err
		}
		for _, pr := range own {
			d := p.ownDecision(pr)
			if info, ok := labels[*sessionKey(pr)]; ok {
				d.ClientLabel, d.Surface = info.label, info.surface
			}
			out = append(out, feedEntries(d, s, pr.UpdatedAt)...)
		}
		srows, err := tx.Query(ctx, `SELECT `+sharedColumns+` FROM action_shared WHERE owner_id <> lh_user_id()
			AND updated_at >= $1 ORDER BY updated_at `+order+`, id LIMIT 2000`, cur.At)
		if err != nil {
			return err
		}
		theirs, err := pgx.CollectRows(srows, func(r pgx.CollectableRow) (sharedView, error) { return scanShared(r) })
		if err != nil {
			return err
		}
		for _, sh := range theirs {
			out = append(out, feedEntries(spouseDecision(sh), s, sh.lastDecision())...)
		}
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	out = slices.DeleteFunc(out, func(c Change) bool {
		return !c.after(cur) || (len(q.Events) > 0 && !slices.Contains(q.Events, c.Event))
	})
	slices.SortFunc(out, func(a, b Change) int {
		return cmp.Or(a.At.Compare(b.At), strings.Compare(a.ID.String(), b.ID.String()), strings.Compare(a.Event, b.Event))
	})
	if q.NewestFirst {
		slices.Reverse(out)
	}
	if len(out) > limit {
		return out[:limit], true, nil
	}
	return out, false, nil
}

// lastDecision is the time a failure is dated at for the spouse's view (it has no updated time of
// the failure itself).
func (v sharedView) lastDecision() time.Time {
	if v.DecidedAt != nil {
		return *v.DecidedAt
	}
	return v.CreatedAt
}

// feedEntries are the timestamped events of one decision. failedAt dates a failure (the row's
// last update).
func feedEntries(d Decision, s scope.Scope, failedAt time.Time) []Change {
	base := Change{ID: d.ID, Kind: d.Kind, Risk: d.Risk, Mine: d.Mine, Surface: d.Surface, SessionID: d.SessionID,
		ClientLabel: d.ClientLabel, Records: d.DiffRecords, Shared: d.Shared, Private: d.PrivateSource, Status: d.Status,
		DecidedByMe: d.DecidedBy != nil && *d.DecidedBy == s.UserID, RevertedByMe: d.RevertedBy != nil && *d.RevertedBy == s.UserID}
	at := func(ev string, t time.Time) Change {
		c := base
		c.Event, c.At = ev, t
		return c
	}
	out := []Change{at(EventProposed, d.CreatedAt)}
	if d.DecidedAt != nil {
		out = append(out, at(EventDecided, *d.DecidedAt))
	}
	if d.ExecutedAt != nil {
		out = append(out, at(EventExecuted, *d.ExecutedAt))
	}
	if d.RevertedAt != nil {
		c := at(EventReverted, *d.RevertedAt)
		if d.RevertReport != nil {
			c.Reverted, c.Skipped = d.RevertReport.Reverted, len(d.RevertReport.Skipped)
		}
		out = append(out, c)
	}
	if d.Status == StatusFailed {
		out = append(out, at(EventFailed, failedAt))
	}
	return out
}

// SpouseSharedChanges counts the shared records the spouse's agents changed since t (the template
// line «агент Анны изменил N общих записей»).
func (p *Proposals) SpouseSharedChanges(ctx context.Context, s scope.Scope, since time.Time) (int, error) {
	n := 0
	err := p.db.InScope(ctx, s, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+sharedColumns+` FROM action_shared WHERE owner_id <> lh_user_id()
			AND origin <> 'user' AND executed_at >= $1`, since)
		if err != nil {
			return err
		}
		theirs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (sharedView, error) { return scanShared(r) })
		if err != nil {
			return err
		}
		for _, sh := range theirs {
			n += recordCount(sh.Diff)
		}
		return nil
	})
	return n, err
}
