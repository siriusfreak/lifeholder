package tasks

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// DB is the scoped database port.
type DB interface {
	InScope(ctx context.Context, s scope.Scope, fn func(pgx.Tx) error) error
}

// Event kinds this module publishes. task.completed is the one rules react to; the others keep the
// UI in sync.
const (
	KindCreated   = "task.created"
	KindUpdated   = "task.updated"
	KindCompleted = "task.completed"
	KindDeleted   = "task.deleted"
)

// KindSpecs declares the kinds for the event catalog.
func KindSpecs() []events.KindSpec {
	return []events.KindSpec{
		{Kind: KindCreated, SubjectKind: SubjectKind, Description: "a task was created (by hand, by an action or by a module)"},
		{Kind: KindUpdated, SubjectKind: SubjectKind, Description: "title, due date, visibility changed or a task was reopened or dismissed"},
		{Kind: KindCompleted, SubjectKind: SubjectKind, Description: "a task was marked done"},
		{Kind: KindDeleted, SubjectKind: SubjectKind, Description: "a task was deleted"},
	}
}

// Service holds the task use cases.
type Service struct {
	db        DB
	publisher events.Publisher
	clock     clock.Clock
	logger    *slog.Logger
	// documents feeds the documents → tasks sync; nil = no sync.
	documents DocumentSource
	// upcoming are the deadline sources of the deadlines list besides the tasks.
	upcoming []UpcomingSource
	// loc is the household's zone: the day an occurrence was done, the months of «who did what».
	loc *time.Location
	// bookings feeds the Rundfunkbeitrag check (finance/port); nil = no check.
	bookings Bookings
	// regions gives the household's calendar and deadline rules (ADR 0005); nil = the
	// installation default (region.Resolve).
	regions region.Resolver
}

// law is the calendar and the deadline rules of a household's region: the days a module's
// deadline moves off, the month arithmetic of a series, a Bescheid's appeal period.
type law struct {
	cal   region.Calendar
	rules region.DeadlineRules
}

// law is sc's household's region (the installation default while the resolver is unset).
func (s *Service) law(ctx context.Context, sc scope.Scope) law {
	cal, rules := region.Resolve(ctx, s.regions, sc)
	return law{cal: cal, rules: rules}
}

var _ port.Creator = (*Service)(nil)

// NewService builds the service.
func NewService(db DB, pub events.Publisher, c clock.Clock, logger *slog.Logger) *Service {
	return &Service{db: db, publisher: pub, clock: c, logger: logger, loc: time.UTC}
}

// today is the calendar day in the household's zone (UTC midnight, the form of due days).
func (s *Service) today() time.Time { return dateOnly(s.clock.Now().In(s.loc)) }

// Create adds a task for s; created is false when the dedupe key already had one.
func (s *Service) Create(ctx context.Context, sc scope.Scope, n NewTask) (Task, bool, error) {
	var out Task
	var created bool
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		out, created, err = s.createTx(ctx, tx, sc, n, nil)
		return err
	})
	return out, created, err
}

// createTx inserts in tx and publishes task.created; cause (may be nil) links the event of an
// action-created task to the event that triggered the rule.
func (s *Service) createTx(ctx context.Context, tx pgx.Tx, sc scope.Scope, n NewTask, cause func(events.Event) events.Event) (Task, bool, error) {
	n, err := n.normalize()
	if err != nil {
		return Task{}, false, err
	}
	if n.AssigneeID == uuid.Nil && n.Assign != "" && n.Assign != AssignNone {
		if n.AssigneeID, err = resolveAssign(ctx, tx, sc, n.Assign, n.AssignMemberID); err != nil {
			return Task{}, false, err
		}
	}
	if n.RotationMembers != nil {
		if err := checkMembersIn(ctx, tx, n.RotationMembers); err != nil {
			return Task{}, false, err
		}
	}
	t, outcome, err := insertTask(ctx, tx, sc, n, s.clock.Now())
	if err != nil || outcome != inserted {
		return t, outcome == sameProposal, err
	}
	e := s.event(t, KindCreated, sc, t.Visibility, "user")
	if n.Origin == OriginModule {
		e.Origin = "system"
	}
	if cause != nil {
		e = cause(e)
	}
	return t, true, s.publisher.Publish(ctx, tx, e)
}

// CreateTask implements port.Creator for other modules.
func (s *Service) CreateTask(ctx context.Context, sc scope.Scope, in port.NewTask) (uuid.UUID, bool, error) {
	t, created, err := s.Create(ctx, sc, NewTask{Title: in.Title, Notes: in.Notes, Due: in.Due, SourceKind: in.SourceKind,
		SourceID: in.SourceID, DedupeKey: in.DedupeKey, Visibility: in.Visibility, Origin: OriginModule,
		Recurrence: Recurrence(in.Recurrence)})
	return t.ID, created, err
}

// CloseTask implements port.Closer: the caller's own open task with dedupeKey becomes done.
func (s *Service) CloseTask(ctx context.Context, sc scope.Scope, dedupeKey string) (bool, error) {
	if dedupeKey == "" {
		return false, fmt.Errorf("%w: dedupe key", ErrInvalid)
	}
	closed := false
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		t, err := scanTask(tx.QueryRow(ctx, `SELECT `+taskColumns+` FROM tasks
			WHERE owner_id = lh_user_id() AND dedupe_key = $1 FOR UPDATE`, dedupeKey))
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil || t.Status != StatusOpen {
			return err
		}
		done := StatusDone
		if t, err = updateTask(ctx, tx, t.ID, Patch{Status: &done, actor: sc.UserID}, s.clock.Now()); err != nil {
			return err
		}
		closed = true
		return s.publisher.Publish(ctx, tx, s.event(t, KindCompleted, sc, t.Visibility, "system"))
	})
	return closed, err
}

// List returns tasks visible in sc.
func (s *Service) List(ctx context.Context, sc scope.Scope, f ListFilter) ([]Task, error) {
	f, err := f.normalize()
	if err != nil {
		return nil, err
	}
	var out []Task
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		out, err = listTasks(ctx, tx, f, s.clock.Now())
		return err
	})
	return out, err
}

// Get returns one task visible in sc.
func (s *Service) Get(ctx context.Context, sc scope.Scope, id uuid.UUID) (Task, error) {
	var out Task
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		out, err = getTask(ctx, tx, id)
		return err
	})
	return out, err
}

// Update changes a task. Its owner may change anything; the other members may edit and complete
// a shared task but not change who sees it. Skip dismisses a recurring task's occurrence and makes
// the next one; Swap hands a shared chore to the next member of its turn order (for two members
// the other one).
func (s *Service) Update(ctx context.Context, sc scope.Scope, id uuid.UUID, p Patch) (Task, error) {
	p.names()
	if err := p.validate(); err != nil {
		return Task{}, err
	}
	if err := p.interval(); err != nil {
		return Task{}, err
	}
	var out Task
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		out, err = s.updateTx(ctx, tx, sc, id, p)
		return err
	})
	return out, err
}

// updateTx is Update inside tx (the tasks.update action runs it in the proposal's transaction).
func (s *Service) updateTx(ctx context.Context, tx pgx.Tx, sc scope.Scope, id uuid.UUID, p Patch) (Task, error) {
	var out Task
	err := func() error {
		before, err := getTask(ctx, tx, id)
		if err != nil {
			return err
		}
		if before.OwnerID != sc.UserID && before.Visibility != scope.Household {
			return ErrForbidden
		}
		if err := s.resolvePatch(ctx, tx, sc, before, &p); err != nil {
			return err
		}
		p.byPerson, p.actor = true, sc.UserID
		if out, err = updateTask(ctx, tx, id, p, s.clock.Now()); err != nil {
			return err
		}
		kind := KindUpdated
		switch {
		case out.Status == StatusDone && before.Status != StatusDone:
			kind = KindCompleted
			if err := s.nextOccurrence(ctx, tx, sc, out); err != nil {
				return err
			}
		case p.Skip:
			if _, err := s.nextOccurrenceCreated(ctx, tx, sc, out, true); err != nil {
				return err
			}
		}
		// A task going private still tells the household (with the old visibility) that it left.
		vis := out.Visibility
		if before.Visibility == scope.Household {
			vis = scope.Household
		}
		return s.publisher.Publish(ctx, tx, s.event(out, kind, sc, vis, "user"))
	}()
	return out, err
}

// Delete removes a task (owner only).
func (s *Service) Delete(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		t, err := getTask(ctx, tx, id)
		if err != nil {
			return err
		}
		if t.OwnerID != sc.UserID {
			return ErrForbidden
		}
		if _, err := deleteTask(ctx, tx, id); err != nil {
			return err
		}
		if err := tombstone(ctx, tx, sc, t.DedupeKey); err != nil {
			return err
		}
		return s.publisher.Publish(ctx, tx, s.event(t, KindDeleted, sc, t.Visibility, "user"))
	})
}

// nextOccurrence creates the next task of a recurring series when one is done: due one period
// later, same title, notes, source, priority and visibility, in the actor's scope (the other
// member completing a shared recurring task carries the series on). Idempotent per series and
// due day, so done → reopen → done does not make a second one. A document to-do the other member
// completes is carried on by its owner's sync instead (CarryDocumentSeries): the next occurrence
// must stay the document owner's, so a document going private or deleted takes it along.
func (s *Service) nextOccurrence(ctx context.Context, tx pgx.Tx, sc scope.Scope, t Task) error {
	_, err := s.nextOccurrenceCreated(ctx, tx, sc, t, false)
	return err
}

// nextOccurrenceCreated is nextOccurrence; created reports whether it made a task. skipped says
// t was skipped, not done: a rotating chore then stays with the same member (the turn is not
// used up). A series counted from completion starts one period after today; its key names the
// occurrence it follows, so done → reopen → done on another day still makes only one.
func (s *Service) nextOccurrenceCreated(ctx context.Context, tx pgx.Tx, sc scope.Scope, t Task, skipped bool) (bool, error) {
	if t.Recurrence == RecurNone || t.Due == nil {
		return false, nil
	}
	if t.OwnerID != sc.UserID && t.SourceKind == SourceDocument {
		return false, nil
	}
	series := t.SeriesID
	if series == uuid.Nil {
		series = t.ID
	}
	l := s.law(ctx, sc)
	var due, anchor time.Time
	var tail string
	if t.RecurFrom == FromCompletion {
		n, u := t.period()
		due = addPeriods(l.rules, s.today(), 1, n, u)
		anchor, tail = due, "after:"+t.ID.String()
	} else {
		due, anchor = nextDue(t, l)
		tail = due.Format(time.DateOnly)
	}
	base, _, _ := strings.Cut(t.DedupeKey, "#")
	if base == "" {
		base = "series:" + series.String()
	}
	key := base + "#" + tail
	if len(key) > maxKey {
		key = "series:" + series.String() + "#" + tail
	}
	// Dedupe keys are per owner: when the other member already carried a shared series on from
	// this occurrence (done, reopened, done by the other one), there is nothing to make.
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tasks WHERE series_id = $1 AND dedupe_key LIKE $2)`,
		series, "%#"+tail).Scan(&exists); err != nil || exists {
		return false, err
	}
	vis := t.Visibility
	if t.OwnerID != sc.UserID {
		vis = scope.Household // only a shared task can be completed by the other member
	}
	assignee, rotation := uuid.Nil, RotationNone
	var members []uuid.UUID
	if vis == scope.Household && t.AssigneeID != uuid.Nil {
		assignee, rotation = t.AssigneeID, t.Rotation
		if t.RotationMembers != nil {
			// The turn order goes on with the members still in the household (every adult when
			// none is left), so the next occurrence never fails on the list's check.
			order, err := turnOrder(ctx, tx, t.RotationMembers)
			if err != nil {
				return false, err
			}
			if len(order) > 0 {
				members = order
			}
		}
		if rotation == RotationRoundRobin && !skipped {
			next, err := nextAssignee(ctx, tx, t.AssigneeID, members)
			if err != nil {
				return false, err
			}
			assignee = next
		}
	}
	_, created, err := s.createTx(ctx, tx, sc, NewTask{Title: t.Title, Notes: t.Notes, Due: &due, SourceKind: t.SourceKind,
		SourceID: t.SourceID, DedupeKey: key, Visibility: vis, Origin: t.Origin, Recurrence: t.Recurrence,
		RecurEvery: t.RecurEvery, RecurUnit: t.RecurUnit, RecurFrom: t.RecurFrom, AssigneeID: assignee, Rotation: rotation,
		RotationMembers: members, Priority: PriorityNormal, SeriesID: series, RecurAnchor: &anchor}, nil)
	return created, err
}

// nextDue is the first occurrence of t's series after t's due day, counted in whole periods from
// the series' anchor (so a weekend/holiday shift and a short month do not drift the series); a
// module's deadline is moved off weekends and the region's holidays (DE §108 Abs. 3 AO), a
// person's own reminder is not. It returns the anchor the next occurrence keeps.
func nextDue(t Task, l law) (due, anchor time.Time) {
	anchor = dateOnly(*t.Due)
	if t.RecurAnchor != nil {
		anchor = dateOnly(*t.RecurAnchor)
	}
	cur := dateOnly(*t.Due)
	n, u := t.period()
	for k := 1; ; k++ {
		due = addPeriods(l.rules, anchor, k, n, u)
		if t.Origin == OriginModule {
			due = l.cal.NextWorkday(due, region.ForDeadline)
		}
		if due.After(cur) {
			return due, anchor
		}
	}
}

// resolvePatch checks and resolves the chore fields of p against the task before the change:
// Assign/Swap become a member id, a skip becomes a dismissal, an assignee or a rotation needs a
// household task, and a rotation's members must be members of the household.
func (s *Service) resolvePatch(ctx context.Context, tx pgx.Tx, sc scope.Scope, before Task, p *Patch) error {
	if p.Skip {
		if before.Recurrence == RecurNone || before.Due == nil || before.Status != StatusOpen {
			return fmt.Errorf("%w: only an open recurring task can be skipped", ErrInvalid)
		}
		// A document's series is carried on by its owner's sync, which follows done occurrences
		// only: a skip by the other member would end it silently.
		if before.SourceKind == SourceDocument && before.OwnerID != sc.UserID {
			return fmt.Errorf("%w: only its owner can skip a document's to-do", ErrInvalid)
		}
		dismissed := StatusDismissed
		p.Status = &dismissed
	}
	vis := before.Visibility
	if p.Visibility != nil {
		vis = *p.Visibility
	}
	// A household template's to-do belongs to the household: made private, the other member would
	// see the template on with nothing open and switching it on again would make a second one.
	if before.SourceKind == SourceTemplate && before.Visibility == scope.Household && vis != scope.Household {
		return fmt.Errorf("%w: a household template's to-do stays shared", ErrInvalid)
	}
	switch {
	case p.Swap:
		if before.AssigneeID == uuid.Nil || vis != scope.Household {
			return fmt.Errorf("%w: only an assigned household task can be swapped", ErrInvalid)
		}
		next, err := nextAssignee(ctx, tx, before.AssigneeID, before.RotationMembers)
		if err != nil {
			return err
		}
		if next == before.AssigneeID {
			return fmt.Errorf("%w: nobody to swap with", ErrInvalid)
		}
		p.assignee = &next
	case p.Assign != nil && *p.Assign == AssignNone:
		p.clearAssignee = true
	case p.Assign != nil:
		if vis != scope.Household {
			return fmt.Errorf("%w: only a household task has an assignee", ErrInvalid)
		}
		id, err := resolveAssign(ctx, tx, sc, *p.Assign, p.AssignMemberID)
		if err != nil {
			return err
		}
		p.assignee = &id
	}
	rotation := before.Rotation
	if p.Rotation != nil {
		rotation = *p.Rotation
	}
	if (p.Rotation != nil && *p.Rotation == RotationRoundRobin) || p.RotationMembers != nil {
		assigned := p.assignee != nil || (before.AssigneeID != uuid.Nil && !p.clearAssignee)
		if !assigned || vis != scope.Household || rotation != RotationRoundRobin {
			return fmt.Errorf("%w: a rotation needs a household task with an assignee", ErrInvalid)
		}
	}
	if p.RotationMembers != nil {
		return checkMembersIn(ctx, tx, p.RotationMembers)
	}
	return nil
}

// resolveAssign is the member a names, seen from sc: the caller, the member a member id names
// (any member of the household, the caller too), or the household's only other adult; more than
// one is ErrAmbiguousMember. The deprecated AssignPartner takes the first other member instead.
func resolveAssign(ctx context.Context, tx pgx.Tx, sc scope.Scope, a AssignTo, member uuid.UUID) (uuid.UUID, error) {
	switch {
	case a == AssignMe:
		return sc.UserID, nil
	case member != uuid.Nil:
		return member, checkMembersIn(ctx, tx, []uuid.UUID{member})
	}
	limit := 2 // a second one makes "the other member" ambiguous
	if a == AssignPartner {
		limit = 1
	}
	others, err := otherMembers(ctx, tx, sc.UserID, limit)
	switch {
	case err != nil:
		return uuid.Nil, err
	case len(others) == 0:
		return uuid.Nil, fmt.Errorf("%w: the household has no other member", ErrInvalid)
	case len(others) > 1:
		return uuid.Nil, ErrAmbiguousMember
	}
	return others[0], nil
}

// otherMembers are up to limit adults of the caller's household other than member, in member
// order (users.created_at, id); users' RLS limits the read to the household.
func otherMembers(ctx context.Context, tx pgx.Tx, member uuid.UUID, limit int) ([]uuid.UUID, error) {
	rows, err := tx.Query(ctx, `SELECT id FROM users WHERE household_id = lh_household_id() AND id <> $1
		ORDER BY created_at, id LIMIT $2`, member, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

// checkMembersIn fails with ErrInvalid unless every id is a member of the caller's household.
func checkMembersIn(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) error {
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM users WHERE household_id = lh_household_id() AND id = ANY($1)`,
		ids).Scan(&n); err != nil {
		return err
	}
	if n != len(ids) {
		return fmt.Errorf("%w: not a member of the household", ErrInvalid)
	}
	return nil
}

// turnOrder is a rotation's turn order: members (nil: every adult of the household in member
// order, users.created_at then id), keeping only the household's members; users' RLS limits the
// read to the household.
func turnOrder(ctx context.Context, tx pgx.Tx, members []uuid.UUID) ([]uuid.UUID, error) {
	var rows pgx.Rows
	var err error
	if members == nil {
		rows, err = tx.Query(ctx, `SELECT id FROM users WHERE household_id = lh_household_id() ORDER BY created_at, id`)
	} else {
		rows, err = tx.Query(ctx, `SELECT u.id FROM unnest($1::uuid[]) WITH ORDINALITY AS m (id, n)
			JOIN users u ON u.id = m.id AND u.household_id = lh_household_id() ORDER BY m.n`, members)
	}
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

// nextAssignee is who has the turn after current in a round robin over members (nil: every adult
// in member order; also when none of members is left in the household, as for the next
// occurrence): the member after current, the first one after the last, and the first one when
// current does not take turns. For two members that is the other one; current itself when nobody
// else takes turns (a household of one).
func nextAssignee(ctx context.Context, tx pgx.Tx, current uuid.UUID, members []uuid.UUID) (uuid.UUID, error) {
	order, err := turnOrder(ctx, tx, members)
	if err == nil && len(order) == 0 && members != nil {
		order, err = turnOrder(ctx, tx, nil)
	}
	if err != nil || len(order) == 0 {
		return current, err
	}
	return order[(slices.Index(order, current)+1)%len(order)], nil
}

// event is published by the actor (events_insert policy: owner = actor), with the task's visibility.
func (s *Service) event(t Task, kind string, actor scope.Scope, v scope.Visibility, origin string) events.Event {
	return events.Event{Kind: kind, SubjectKind: SubjectKind, SubjectID: t.ID, OwnerID: actor.UserID,
		HouseholdID: actor.HouseholdID, Visibility: v, Origin: origin}
}
