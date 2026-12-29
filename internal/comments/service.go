package comments

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
	"github.com/siriusfreak/lifeholder/sdk/vocab"
)

// Service holds the use cases. Everything runs in the caller's scope; the to-do of the person asked
// is made and closed by a job in that person's scope.
type Service struct {
	db        DB
	publisher events.Publisher
	jobs      Inserter
	refs      Refs
	tasks     Tasks
	clock     clock.Clock
	logger    *slog.Logger
	// vocab knows the composition's record kinds and their rules (ADR 0002 §5a; Module.UseVocabulary).
	vocab *vocab.Holder
}

func (s *Service) now() time.Time { return s.clock.Now().UTC().Truncate(time.Microsecond) }

// subjectVisibility is the record's visibility as the caller sees it — the same function the
// restrictive policies use; "" when the caller cannot see it.
func subjectVisibility(ctx context.Context, tx pgx.Tx, kind string, id uuid.UUID) (scope.Visibility, error) {
	var v *string
	if err := tx.QueryRow(ctx, `SELECT lh_comment_subject_vis($1, $2)`, kind, id).Scan(&v); err != nil {
		return "", err
	}
	if v == nil {
		return "", nil
	}
	return scope.Visibility(*v), nil
}

// subject reads the record in the caller's scope: ErrNotFound when the caller cannot see it (a
// spouse's private booking is indistinguishable from a missing one).
func (s *Service) subject(ctx context.Context, tx pgx.Tx, kind string, id uuid.UUID) (Subject, error) {
	if !ValidKind(kind) {
		return Subject{}, fmt.Errorf("%w: kind", ErrInvalid)
	}
	v, err := subjectVisibility(ctx, tx, kind, id)
	if err != nil {
		return Subject{}, err
	}
	if v == "" {
		return Subject{}, ErrNotFound
	}
	if err := s.checkSubject(kind, v); err != nil {
		return Subject{}, err
	}
	sub := Subject{Kind: kind, ID: id, Visibility: v, URL: subjectURL(kind, id)}
	if s.refs != nil {
		rs, err := s.refs.Resolve(ctx, tx, []refs.Key{{Kind: kind, ID: id}})
		if err != nil {
			return Subject{}, err
		}
		if len(rs) == 1 {
			sub.Title, sub.URL = rs[0].Title, rs[0].URL
		}
	}
	return sub, nil
}

// subjectURL is the record's page (the same links the records' refs resolvers give).
func subjectURL(kind string, id uuid.UUID) string {
	switch kind {
	case KindTransaction:
		return "/money?tx=" + id.String()
	case KindDocument:
		return "/documents/" + id.String()
	case KindSubscription:
		return "/subscriptions?sub=" + id.String()
	}
	return ""
}

func (s *Service) publish(ctx context.Context, tx pgx.Tx, sc scope.Scope, kind string, t Thread) error {
	if s.publisher == nil {
		return nil
	}
	return s.publisher.Publish(ctx, tx, events.Event{Kind: kind, SubjectKind: SubjectThread, SubjectID: t.ID,
		OwnerID: sc.UserID, HouseholdID: sc.HouseholdID, Visibility: t.Visibility, Origin: "user"})
}

// ---- reading ----

// View is a record's comments panel: its threads with comments, requests and unread counts, and the
// audience a new comment goes to.
func (s *Service) View(ctx context.Context, sc scope.Scope, kind string, id uuid.UUID) (SubjectView, error) {
	var v SubjectView
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if v.Subject, err = s.subject(ctx, tx, kind, id); err != nil {
			return err
		}
		v.Audience = v.Subject.Visibility
		if v.Members, err = householdMembers(ctx, tx); err != nil {
			return err
		}
		ts, err := subjectThreads(ctx, tx, kind, id)
		if err != nil {
			return err
		}
		if v.Threads, err = fill(ctx, tx, sc, ts); err != nil {
			return err
		}
		// The thread new comments go to first.
		slices.SortStableFunc(v.Threads, func(a, b Thread) int {
			ak, bk := a.Visibility == v.Audience, b.Visibility == v.Audience
			switch {
			case ak && !bk:
				return -1
			case bk && !ak:
				return 1
			}
			return 0
		})
		return nil
	})
	return v, err
}

// fill loads comments, requests and the caller's read marks of threads.
func fill(ctx context.Context, tx pgx.Tx, sc scope.Scope, ts []Thread) ([]Thread, error) {
	if len(ts) == 0 {
		return []Thread{}, nil
	}
	ids := make([]uuid.UUID, len(ts))
	for i, t := range ts {
		ids[i] = t.ID
	}
	cs, err := threadComments(ctx, tx, ids)
	if err != nil {
		return nil, err
	}
	qs, err := threadRequests(ctx, tx, ids)
	if err != nil {
		return nil, err
	}
	reads, err := threadReads(ctx, tx, ids)
	if err != nil {
		return nil, err
	}
	for i := range ts {
		t := &ts[i]
		t.Comments, t.Requests = cs[t.ID], qs[t.ID]
		if at, ok := reads[t.ID]; ok {
			t.ReadAt = &at
		}
		for _, c := range t.Comments {
			if c.AuthorID != sc.UserID && (t.ReadAt == nil || c.CreatedAt.After(*t.ReadAt)) {
				t.Unread++
			}
		}
	}
	return ts, nil
}

// Inbox lists the caller's visible threads with activity, unread first.
func (s *Service) Inbox(ctx context.Context, sc scope.Scope) (Inbox, error) {
	var out Inbox
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if out.Members, err = householdMembers(ctx, tx); err != nil {
			return err
		}
		stats, err := threadStats(ctx, tx, maxInbox)
		if err != nil {
			return err
		}
		ts := make([]Thread, len(stats))
		keys := make([]refs.Key, 0, len(stats))
		for i, st := range stats {
			ts[i] = st.Thread
			keys = append(keys, refs.Key{Kind: st.Thread.SubjectKind, ID: st.Thread.SubjectID})
		}
		if ts, err = fill(ctx, tx, sc, ts); err != nil {
			return err
		}
		resolved := map[refs.Key]refs.Ref{}
		if s.refs != nil && len(keys) > 0 {
			rs, err := s.refs.Resolve(ctx, tx, keys)
			if err != nil {
				return err
			}
			for _, r := range rs {
				resolved[r.Key()] = r
			}
		}
		out.Items = make([]InboxItem, 0, len(ts))
		for i, t := range ts {
			sub := Subject{Kind: t.SubjectKind, ID: t.SubjectID, URL: subjectURL(t.SubjectKind, t.SubjectID)}
			if r, ok := resolved[refs.Key{Kind: t.SubjectKind, ID: t.SubjectID}]; ok {
				sub.Title, sub.URL, sub.Visibility = r.Title, r.URL, r.Visibility
			} else if s.refs != nil {
				continue // the record went out of sight between the two reads
			}
			it := InboxItem{Thread: t, Subject: sub, Count: stats[i].Count, Unread: t.Unread, Mentioned: stats[i].Mentioned}
			if n := len(t.Comments); n > 0 {
				c := t.Comments[n-1]
				it.Last = &c
			}
			for _, q := range t.Requests {
				if q.Status != StatusOpen {
					continue
				}
				if q.AssigneeID == sc.UserID {
					it.ForMe = append(it.ForMe, q)
				} else if q.AskerID == sc.UserID {
					it.ByMe = append(it.ByMe, q)
				}
			}
			it.Thread.Comments, it.Thread.Requests = nil, nil
			out.Items = append(out.Items, it)
		}
		return nil
	})
	return out, err
}

// Summary is the sidebar badge.
func (s *Service) Summary(ctx context.Context, sc scope.Scope) (Summary, error) {
	var out Summary
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		out, err = summary(ctx, tx)
		return err
	})
	return out, err
}

// MarkRead marks the record's visible threads read up to now.
func (s *Service) MarkRead(ctx context.Context, sc scope.Scope, kind string, id uuid.UUID) error {
	now := s.now()
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if _, err := s.subject(ctx, tx, kind, id); err != nil {
			return err
		}
		ts, err := subjectThreads(ctx, tx, kind, id)
		if err != nil {
			return err
		}
		for _, t := range ts {
			if err := markRead(ctx, tx, sc, t.ID, now); err != nil {
				return err
			}
		}
		return nil
	})
}

// ---- writing ----

// normalizeBody trims a comment and checks its length.
func normalizeBody(body string, required bool) (string, error) {
	b := strings.TrimSpace(strings.ReplaceAll(body, "\r\n", "\n"))
	if b == "" {
		if required {
			return "", fmt.Errorf("%w: empty comment", ErrInvalid)
		}
		return "", nil
	}
	if utf8.RuneCountInString(b) > MaxBody || len(b) > 4*MaxBody {
		return "", fmt.Errorf("%w: comment longer than %d characters", ErrInvalid, MaxBody)
	}
	if !utf8.ValidString(b) || strings.ContainsRune(b, 0) {
		return "", fmt.Errorf("%w: comment text", ErrInvalid)
	}
	return b, nil
}

// Mentions finds the household members a comment names with «@»: the full display name or its first
// word, case-insensitively, not followed by a letter or digit; explicit ids are added when they are
// members. The author and duplicates are left out; at most maxMentions.
func Mentions(body string, members []Member, author uuid.UUID, explicit []uuid.UUID) []uuid.UUID {
	lower := strings.ToLower(body)
	var out []uuid.UUID
	add := func(id uuid.UUID) {
		if id != author && !slices.Contains(out, id) && len(out) < maxMentions {
			out = append(out, id)
		}
	}
	for _, m := range members {
		name := strings.ToLower(strings.TrimSpace(m.Name))
		if name == "" {
			continue
		}
		cands := []string{name}
		if first, _, ok := strings.Cut(name, " "); ok && first != "" {
			cands = append(cands, first)
		}
		for _, c := range cands {
			if mentioned(lower, "@"+c) {
				add(m.ID)
				break
			}
		}
	}
	for _, id := range explicit {
		if slices.ContainsFunc(members, func(m Member) bool { return m.ID == id }) {
			add(id)
		}
	}
	return out
}

func mentioned(text, tag string) bool {
	for i := 0; ; {
		j := strings.Index(text[i:], tag)
		if j < 0 {
			return false
		}
		end := i + j + len(tag)
		if end == len(text) {
			return true
		}
		r, _ := utf8.DecodeRuneInString(text[end:])
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			return true
		}
		i = end
	}
}

// PostInput is a new comment.
type PostInput struct {
	Body     string
	Mentions []uuid.UUID
}

// Post adds a comment to the record's thread for its current audience (household on a shared
// record, private on the caller's own private one), creating the thread. A comment reopens a
// resolved thread, and the caller's comment answers the questions put to them there.
func (s *Service) Post(ctx context.Context, sc scope.Scope, kind string, id uuid.UUID, in PostInput) (Comment, error) {
	body, err := normalizeBody(in.Body, true)
	if err != nil {
		return Comment{}, err
	}
	now := s.now()
	var c Comment
	var answered []Request
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		sub, err := s.subject(ctx, tx, kind, id)
		if err != nil {
			return err
		}
		t, _, err := ensureThread(ctx, tx, sc, kind, id, sub.Visibility)
		if err != nil {
			return err
		}
		var mentions []uuid.UUID
		if t.Visibility == scope.Household {
			members, err := householdMembers(ctx, tx)
			if err != nil {
				return err
			}
			mentions = Mentions(body, members, sc.UserID, in.Mentions)
		}
		if c, err = insertComment(ctx, tx, sc, t.ID, body, mentions, now); err != nil {
			return err
		}
		if err := markRead(ctx, tx, sc, t.ID, now); err != nil {
			return err
		}
		if t.ResolvedAt != nil {
			if _, err := setResolved(ctx, tx, t.ID, uuid.Nil, nil); err != nil {
				return err
			}
		}
		if t.Visibility == scope.Household {
			if answered, err = closeRequests(ctx, tx, t.ID, sc.UserID, RequestQuestion, StatusDone, sc.UserID, now); err != nil {
				return err
			}
		}
		if err := s.publish(ctx, tx, sc, KindPosted, t); err != nil {
			return err
		}
		if len(answered) > 0 {
			return s.publish(ctx, tx, sc, KindRequested, t)
		}
		return nil
	})
	if err != nil {
		return Comment{}, err
	}
	s.closeOwnTasks(ctx, sc, answered)
	return c, nil
}

// closeOwnTasks closes the caller's to-dos of requests that are closed now (best effort: a to-do
// left open is closed by the person, and the request's state is what counts).
func (s *Service) closeOwnTasks(ctx context.Context, sc scope.Scope, qs []Request) {
	if s.tasks == nil {
		return
	}
	for _, q := range qs {
		if q.AssigneeID != sc.UserID || q.AskerID == sc.UserID {
			continue
		}
		if _, err := s.CloseRequestTask(ctx, sc, q.ID); err != nil {
			s.logger.WarnContext(ctx, "comments: closing a request's to-do failed", "request", q.ID, "error", err)
		}
	}
}

// queueCloses asks the other member's job to close their to-dos of requests closed by the caller.
func (s *Service) queueCloses(ctx context.Context, tx pgx.Tx, sc scope.Scope, qs []Request) error {
	if s.jobs == nil {
		return nil
	}
	for _, q := range qs {
		if q.AssigneeID == sc.UserID || q.AssigneeID == q.AskerID {
			continue // the caller's own to-do (closed directly) or a self-assigned review (no to-do)
		}
		if _, err := s.jobs.InsertTx(ctx, tx, CloseTaskArgs{ScopedArgs: scopedFor(sc, q.AssigneeID), RequestID: q.ID}, nil); err != nil {
			return err
		}
	}
	return nil
}

// EditComment changes the caller's own comment.
func (s *Service) EditComment(ctx context.Context, sc scope.Scope, id uuid.UUID, in PostInput) (Comment, error) {
	body, err := normalizeBody(in.Body, true)
	if err != nil {
		return Comment{}, err
	}
	now := s.now()
	var c Comment
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		cur, err := getComment(ctx, tx, id)
		if err != nil {
			return err
		}
		if cur.AuthorID != sc.UserID {
			return ErrForbidden
		}
		t, err := getThread(ctx, tx, cur.ThreadID, false)
		if err != nil {
			return err
		}
		var mentions []uuid.UUID
		if t.Visibility == scope.Household {
			members, err := householdMembers(ctx, tx)
			if err != nil {
				return err
			}
			mentions = Mentions(body, members, sc.UserID, in.Mentions)
		}
		if c, err = updateComment(ctx, tx, id, body, mentions, now); err != nil {
			return err
		}
		return s.publish(ctx, tx, sc, KindUpdated, t)
	})
	return c, err
}

// DeleteComment removes the caller's own comment.
func (s *Service) DeleteComment(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		cur, err := getComment(ctx, tx, id)
		if err != nil {
			return err
		}
		if cur.AuthorID != sc.UserID {
			return ErrForbidden
		}
		t, err := getThread(ctx, tx, cur.ThreadID, false)
		if err != nil {
			return err
		}
		if ok, err := deleteComment(ctx, tx, id); err != nil || !ok {
			if err == nil {
				err = ErrNotFound
			}
			return err
		}
		return s.publish(ctx, tx, sc, KindUpdated, t)
	})
}

// RequestInput asks a member about a shared record or assigns its review.
type RequestInput struct {
	Kind       string
	AssigneeID uuid.UUID
	Body       string
}

// Request opens a question («спросить супруга») or a review request on a shared record. A question
// goes to the other member and needs a text; a review may go to either member (the caller too) and
// may carry a note. The person asked gets a private to-do in their locale (and through it a push),
// made by a job in their scope; an equal open request is returned instead of a second one.
func (s *Service) Request(ctx context.Context, sc scope.Scope, kind string, id uuid.UUID, in RequestInput) (Request, error) {
	if in.Kind != RequestQuestion && in.Kind != RequestReview {
		return Request{}, fmt.Errorf("%w: request kind", ErrInvalid)
	}
	if in.Kind == RequestQuestion && in.AssigneeID == sc.UserID {
		return Request{}, fmt.Errorf("%w: a question goes to the other member", ErrInvalid)
	}
	body, err := normalizeBody(in.Body, in.Kind == RequestQuestion)
	if err != nil {
		return Request{}, err
	}
	now := s.now()
	var q Request
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		sub, err := s.subject(ctx, tx, kind, id)
		if err != nil {
			return err
		}
		if sub.Visibility != scope.Household {
			return fmt.Errorf("%w: only a shared record can be asked about or assigned", ErrInvalid)
		}
		members, err := householdMembers(ctx, tx)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(members, func(m Member) bool { return m.ID == in.AssigneeID }) {
			return fmt.Errorf("%w: assignee", ErrInvalid)
		}
		t, _, err := ensureThread(ctx, tx, sc, kind, id, scope.Household)
		if err != nil {
			return err
		}
		var commentID uuid.UUID
		if body != "" {
			mentions := Mentions(body, members, sc.UserID, []uuid.UUID{in.AssigneeID})
			c, err := insertComment(ctx, tx, sc, t.ID, body, mentions, now)
			if err != nil {
				return err
			}
			commentID = c.ID
			if err := markRead(ctx, tx, sc, t.ID, now); err != nil {
				return err
			}
			if err := s.publish(ctx, tx, sc, KindPosted, t); err != nil {
				return err
			}
		}
		if t.ResolvedAt != nil {
			if _, err := setResolved(ctx, tx, t.ID, uuid.Nil, nil); err != nil {
				return err
			}
		}
		existing, err := openRequest(ctx, tx, t.ID, in.AssigneeID, in.Kind)
		if err == nil {
			q = existing
			return nil
		}
		if !errors.Is(err, ErrNotFound) {
			return err
		}
		if q, err = insertRequest(ctx, tx, sc, t.ID, in.Kind, in.AssigneeID, commentID, now); err != nil {
			return err
		}
		if in.AssigneeID != sc.UserID && s.jobs != nil {
			if _, err := s.jobs.InsertTx(ctx, tx, RequestTaskArgs{ScopedArgs: scopedFor(sc, in.AssigneeID), RequestID: q.ID}, nil); err != nil {
				return err
			}
		}
		return s.publish(ctx, tx, sc, KindRequested, t)
	})
	return q, err
}

// CloseRequest marks a request done (either member: answered, reviewed, settled in person) or
// withdraws it (only the asker). The to-do of the person asked closes with it.
func (s *Service) CloseRequest(ctx context.Context, sc scope.Scope, id uuid.UUID, status string) (Request, error) {
	if status != StatusDone && status != StatusWithdrawn {
		return Request{}, fmt.Errorf("%w: status", ErrInvalid)
	}
	now := s.now()
	var q Request
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		cur, err := getRequest(ctx, tx, id)
		if err != nil {
			return err
		}
		if status == StatusWithdrawn && cur.AskerID != sc.UserID {
			return ErrForbidden
		}
		if cur.Status != StatusOpen {
			q = cur
			return nil
		}
		if q, err = closeRequest(ctx, tx, id, status, sc.UserID, now); err != nil {
			return err
		}
		if err := s.queueCloses(ctx, tx, sc, []Request{q}); err != nil {
			return err
		}
		t, err := getThread(ctx, tx, q.ThreadID, false)
		if err != nil {
			return err
		}
		return s.publish(ctx, tx, sc, KindRequested, t)
	})
	if err != nil {
		return Request{}, err
	}
	s.closeOwnTasks(ctx, sc, []Request{q})
	return q, nil
}

// Resolve marks a thread resolved («разобрались», closing its open requests as done) or reopens it.
// Either member resolves a household thread; a private thread is its owner's.
func (s *Service) Resolve(ctx context.Context, sc scope.Scope, threadID uuid.UUID, resolved bool) (Thread, error) {
	now := s.now()
	var t Thread
	var closed []Request
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if t, err = getThread(ctx, tx, threadID, false); err != nil {
			return err
		}
		if t.Visibility == scope.Private && t.OwnerID != sc.UserID {
			return ErrNotFound
		}
		var at *time.Time
		if resolved {
			at = &now
		}
		changed, err := setResolved(ctx, tx, t.ID, sc.UserID, at)
		if err != nil {
			return err
		}
		if resolved {
			if closed, err = closeRequests(ctx, tx, t.ID, uuid.Nil, "", StatusDone, sc.UserID, now); err != nil {
				return err
			}
			if err := s.queueCloses(ctx, tx, sc, closed); err != nil {
				return err
			}
		}
		if t, err = getThread(ctx, tx, threadID, false); err != nil {
			return err
		}
		if !changed && len(closed) == 0 {
			return nil
		}
		return s.publish(ctx, tx, sc, KindUpdated, t)
	})
	if err != nil {
		return Thread{}, err
	}
	s.closeOwnTasks(ctx, sc, closed)
	return t, nil
}

// ---- jobs' use cases ----

// SweepResult counts what a sweep withdrew and which of the caller's to-dos it closed.
type SweepResult struct{ Withdrawn, TodosClosed int }

// Sweep withdraws the open requests on records the caller made private again (only the owner of a
// private record still sees it): the person asked can no longer open it, so their to-do closes. It
// also closes the caller's own to-dos whose request is gone (deleted with its record) or out of
// their sight.
func (s *Service) Sweep(ctx context.Context, sc scope.Scope) (SweepResult, error) {
	now := s.now()
	var res SweepResult
	var closed []Request
	var orphans []uuid.UUID
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if orphans, err = orphanTodos(ctx, tx); err != nil {
			return err
		}
		stale, err := staleRequests(ctx, tx)
		if err != nil {
			return err
		}
		for _, q := range stale {
			c, err := closeRequest(ctx, tx, q.ID, StatusWithdrawn, sc.UserID, now)
			if errors.Is(err, ErrNotFound) {
				continue
			}
			if err != nil {
				return err
			}
			closed = append(closed, c)
		}
		res.Withdrawn = len(closed)
		return s.queueCloses(ctx, tx, sc, closed)
	})
	if err != nil {
		return res, err
	}
	s.closeOwnTasks(ctx, sc, closed)
	for _, id := range orphans {
		if _, err := s.CloseRequestTask(ctx, sc, id); err != nil {
			return res, err
		}
		res.TodosClosed++
	}
	return res, nil
}

// CreateRequestTask makes the to-do of the person asked, in their scope (sc = the assignee). The
// title names the asker and the kind of record only — no merchant, amount or question text — so a
// to-do kept after the record went private again tells nothing about it. A request that is closed
// or out of sight by now makes none.
func (s *Service) CreateRequestTask(ctx context.Context, sc scope.Scope, requestID uuid.UUID) (bool, error) {
	if s.tasks == nil {
		return false, nil
	}
	var q Request
	var t Thread
	var locale, asker string
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if q, err = getRequest(ctx, tx, requestID); err != nil {
			return err
		}
		if t, err = getThread(ctx, tx, q.ThreadID, false); err != nil {
			return err
		}
		if locale, err = userLocale(ctx, tx); err != nil {
			return err
		}
		members, err := householdMembers(ctx, tx)
		if err != nil {
			return err
		}
		for _, m := range members {
			if m.ID == q.AskerID {
				asker = m.Name
			}
		}
		if q.Status != StatusOpen || q.AssigneeID != sc.UserID {
			return nil
		}
		// Noted before the to-do exists: a request gone with its record later still finds it.
		return trackTodo(ctx, tx, sc, q.ID)
	})
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil || q.Status != StatusOpen || q.AssigneeID != sc.UserID {
		return false, err
	}
	title, notes := requestTaskText(locale, q.Kind, t.SubjectKind, asker, subjectURL(t.SubjectKind, t.SubjectID))
	_, created, err := s.tasks.CreateTask(ctx, sc, tasksport.NewTask{Title: title, Notes: notes, SourceKind: SubjectThread,
		SourceID: t.ID, DedupeKey: taskKey(q.ID), Visibility: scope.Private})
	if err != nil || !created {
		return created, err
	}
	// The request may have closed (or gone with its record) while the to-do was being made: its close
	// job found nothing to close then, so close it now.
	var open bool
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM comment_requests WHERE id = $1 AND status = 'open')`, q.ID).Scan(&open)
	}); err != nil {
		return created, err
	}
	if !open {
		_, err = s.CloseRequestTask(ctx, sc, q.ID)
	}
	return created, err
}

// CloseRequestTask closes the caller's to-do of a request (sc = the assignee).
func (s *Service) CloseRequestTask(ctx context.Context, sc scope.Scope, requestID uuid.UUID) (bool, error) {
	if s.tasks == nil {
		return false, nil
	}
	closed, err := s.tasks.CloseTask(ctx, sc, taskKey(requestID))
	if err != nil {
		return closed, err
	}
	return closed, s.db.InScope(ctx, sc, func(tx pgx.Tx) error { return untrackTodos(ctx, tx, []uuid.UUID{requestID}) })
}

func taskKey(request uuid.UUID) string { return "comments.request:" + request.String() }
