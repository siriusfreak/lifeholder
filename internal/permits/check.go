package permits

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// CheckResult says what one run did.
type CheckResult struct {
	Proposed      int
	TripsProposed int
	TripsDropped  int
	Tasks         int
	Closed        int
}

// calendarYearsBack bounds the calendar read for trips (the counter looks at least five years back for
// Einbürgerung, the calendar rarely reaches further); planned trips are read a year ahead.
const calendarYearsBack = 6

// calendarChunkYears is the longest span read from the calendar at once: calendar.Service.Events
// refuses a range over 3×366 days, so the window is read in pieces of three years.
const calendarChunkYears = 3

// Check is one member's run (job permits.check, in their scope): proposals from their own documents
// and calendar, then the to-dos. Idempotent: to-dos are made by dedupe key (a deleted one is never made
// again, §9.16) and the key last made is kept on the row, so a to-do no longer due is closed.
func (s *Service) Check(ctx context.Context, sc scope.Scope) (CheckResult, error) {
	var res CheckResult
	today := s.today()
	sn, err := s.load(ctx, sc)
	if err != nil {
		return res, err
	}
	if res.Proposed, err = s.proposeDocuments(ctx, sc, sn); err != nil {
		return res, fmt.Errorf("documents: %w", err)
	}
	if res.TripsProposed, res.TripsDropped, err = s.proposeTrips(ctx, sc, sn, today); err != nil {
		return res, fmt.Errorf("calendar: %w", err)
	}
	if res.Proposed > 0 || res.TripsProposed > 0 {
		if sn, err = s.load(ctx, sc); err != nil {
			return res, err
		}
	}
	if s.tasks != nil {
		rv, err := s.rvMonths(ctx, sc, today)
		if err != nil {
			return res, fmt.Errorf("payslips: %w", err)
		}
		if err := s.syncTasks(ctx, sc, sn, rv, today, &res); err != nil {
			return res, fmt.Errorf("to-dos: %w", err)
		}
	}
	if res.Proposed > 0 || res.TripsProposed > 0 || res.TripsDropped > 0 || res.Tasks > 0 || res.Closed > 0 {
		err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error { return s.publish(ctx, tx, sc, "system") })
	}
	return res, err
}

// matchHolder finds the person a name read from a document belongs to (exactly one), by their name and
// the names assigned to them before.
func matchHolder(hint string, holders []holderRow) *holderRow {
	if hint == "" {
		return nil
	}
	var found *holderRow
	for i := range holders {
		h := holders[i]
		ok := sameName(h.Name, hint)
		for _, a := range h.Aliases {
			ok = ok || sameName(a, hint)
		}
		if !ok {
			continue
		}
		if found != nil {
			return nil
		}
		found = &holders[i]
	}
	return found
}

func (s *Service) proposeDocuments(ctx context.Context, sc scope.Scope, sn snapshot) (int, error) {
	if s.docs == nil {
		return 0, nil
	}
	src, err := s.docs.IdentityDocuments(ctx, sc)
	if err != nil {
		return 0, err
	}
	var found []Found
	for _, d := range src {
		for _, c := range sn.legal.of().Parse(d) {
			found = append(found, Found{Candidate: c, Document: d.ID})
		}
	}
	n := 0
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		for _, f := range Merge(found) {
			created, err := insertProposal(ctx, tx, sc, f.Candidate, f.Document, matchHolder(f.HolderHint, sn.holders))
			if err != nil {
				return err
			}
			if created {
				n++
			}
		}
		return nil
	})
	return n, err
}

func (s *Service) proposeTrips(ctx context.Context, sc scope.Scope, sn snapshot, today time.Time) (proposed, dropped int, err error) {
	if s.calendar == nil {
		return 0, 0, nil
	}
	from, to := today.AddDate(-calendarYearsBack, 0, 0), today.AddDate(1, 0, 0)
	evs, err := s.calendarEvents(ctx, sc, from, to)
	if err != nil {
		return 0, 0, err
	}
	props := sn.legal.of().ProposeTrips(evs)
	keep := []string{}
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		for _, p := range props {
			keep = append(keep, p.Ref)
			if coveredByDecided(p, sn.trips, sn.self.ID) {
				continue
			}
			created, err := insertTripProposal(ctx, tx, sc, sn.self.ID, p)
			if err != nil {
				return err
			}
			if created {
				proposed++
			} else if err := updateTripProposal(ctx, tx, p); err != nil {
				return err
			}
		}
		dropped, err = dropTripProposals(ctx, tx, keep, from)
		return err
	})
	return proposed, dropped, err
}

// calendarEvents reads [from, to) in pieces the calendar accepts; an event overlapping two pieces
// comes once.
func (s *Service) calendarEvents(ctx context.Context, sc scope.Scope, from, to time.Time) ([]CalendarEvent, error) {
	var out []CalendarEvent
	seen := map[string]bool{}
	for start := from; start.Before(to); start = start.AddDate(calendarChunkYears, 0, 0) {
		end := start.AddDate(calendarChunkYears, 0, 0)
		if end.After(to) {
			end = to
		}
		evs, err := s.calendar.CalendarEvents(ctx, sc, start, end)
		if err != nil {
			return nil, err
		}
		for _, e := range evs {
			if !seen[e.Ref] {
				seen[e.Ref] = true
				out = append(out, e)
			}
		}
	}
	return out, nil
}

// coveredByDecided says whether the member already typed or confirmed a trip over the proposal's start.
func coveredByDecided(p TripProposal, trips []Trip, holder uuid.UUID) bool {
	for _, t := range trips {
		if t.HolderID != holder || t.CalendarRef == p.Ref || t.Status == StatusProposed {
			continue
		}
		end := t.LeftOn
		if t.ReturnedOn != nil {
			end = *t.ReturnedOn
		}
		if !p.LeftOn.Before(t.LeftOn) && !p.LeftOn.After(end) {
			return true
		}
	}
	return false
}

// syncTasks makes the to-dos that are due and closes those that are no longer.
func (s *Service) syncTasks(ctx context.Context, sc scope.Scope, sn snapshot, rv []time.Time, today time.Time, res *CheckResult) error {
	names := map[uuid.UUID]string{}
	for _, h := range sn.holders {
		names[h.ID] = h.Name
	}
	// Documents.
	for _, d := range sn.docs {
		key := sn.legal.renewalKey(d, sn.docs, today)
		if key == d.TaskKey {
			continue
		}
		var name string
		if d.HolderID != nil {
			name = names[*d.HolderID]
		}
		if err := s.switchTask(ctx, sc, d.TaskKey, key, res, func() tasksport.NewTask {
			title, notes := sn.legal.of().RenewalText(d, *docEnd(d), name, today, sn.locale)
			due := *sn.legal.dueOn(d)
			if due.Before(today) {
				due = today
			}
			return tasksport.NewTask{Title: title, Notes: notes, Due: &due, SourceKind: SourceKindDocument, SourceID: d.ID}
		}, func(tx pgx.Tx) error { return setDocumentTaskKey(ctx, tx, d.ID, key) }); err != nil {
			return err
		}
	}
	// Long stays abroad.
	readiness := map[uuid.UUID]Readiness{}
	for _, h := range sn.holders {
		readiness[h.ID] = sn.assess(h, rv, today)
	}
	for _, t := range sn.trips {
		key, by := sn.legal.absenceKey(t, today)
		if key == t.TaskKey {
			continue
		}
		ab := readiness[t.HolderID].Abroad
		if err := s.switchTask(ctx, sc, t.TaskKey, key, res, func() tasksport.NewTask {
			title, notes := sn.legal.of().AbsenceText(names[t.HolderID], by, ab.LimitMonths, ab.LimitBasis, sn.locale)
			due := by.AddDate(0, 0, -7)
			if due.Before(today) {
				due = today
			}
			return tasksport.NewTask{Title: title, Notes: notes, Due: &due, SourceKind: SourceKindTrip, SourceID: t.ID}
		}, func(tx pgx.Tx) error { return setTripTaskKey(ctx, tx, t.ID, key) }); err != nil {
			return err
		}
	}
	// Niederlassungserlaubnis readiness, and the review of proposals (on the member's own entry).
	pending := 0
	for _, d := range sn.docs {
		if d.Status == StatusProposed {
			pending++
		}
	}
	for _, h := range sn.holders {
		r := readiness[h.ID]
		ne := sn.legal.neKey(h.Holder, r, today)
		review := h.ReviewTaskKey
		if h.IsSelf {
			// One to-do per batch of proposals: it stays while any proposal waits (deciding one must not
			// close it and make another, each with its own notification) and closes when none is left.
			review = ""
			if pending > 0 {
				review = h.ReviewTaskKey
				if review == "" {
					// A new batch gets a key of its own (a closed one is never made again).
					review = "permits.review:" + uuid.NewString()
				}
			}
		}
		if ne == h.NETaskKey && review == h.ReviewTaskKey {
			continue
		}
		if ne != h.NETaskKey {
			if err := s.switchTask(ctx, sc, h.NETaskKey, ne, res, func() tasksport.NewTask {
				title, notes := sn.legal.of().SettlementText(h.Name, r.NE, sn.locale)
				due := *r.NE.ReadyOn
				if due.Before(today) {
					due = today
				}
				return tasksport.NewTask{Title: title, Notes: notes, Due: &due, SourceKind: SourceKindHolder, SourceID: h.ID}
			}, nil); err != nil {
				return err
			}
		}
		if review != h.ReviewTaskKey {
			if err := s.switchTask(ctx, sc, h.ReviewTaskKey, review, res, func() tasksport.NewTask {
				return tasksport.NewTask{Title: reviewText(sn.locale), SourceKind: SourceKindHolder, SourceID: h.ID}
			}, nil); err != nil {
				return err
			}
		}
		if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error { return setHolderTaskKeys(ctx, tx, h.ID, ne, review) }); err != nil {
			return err
		}
	}
	return nil
}

// switchTask closes the to-do of the old key and makes the one of the new key (private, the owner's),
// then stores the new key (store may be nil when the caller stores it).
func (s *Service) switchTask(ctx context.Context, sc scope.Scope, old, key string, res *CheckResult, build func() tasksport.NewTask,
	store func(pgx.Tx) error) error {
	if old != "" {
		closed, err := s.tasks.CloseTask(ctx, sc, old)
		if err != nil {
			return err
		}
		if closed {
			res.Closed++
		}
	}
	if key != "" {
		t := build()
		t.DedupeKey, t.Visibility = key, scope.Private
		_, created, err := s.tasks.CreateTask(ctx, sc, t)
		if err != nil {
			return err
		}
		if created {
			res.Tasks++
		}
	}
	if store == nil {
		return nil
	}
	return s.db.InScope(ctx, sc, store)
}
