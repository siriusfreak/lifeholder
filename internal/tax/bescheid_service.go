package tax

import (
	"context"

	"fmt"
	"log/slog"

	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	noticeport "github.com/siriusfreak/lifeholder/internal/taxbescheid/port"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
	"github.com/siriusfreak/lifeholder/sdk/taxsys"
)

// Use cases of the Steuerbescheid check (ARCHITECTURE.md §9.37): the per-owner refresh that reads
// the owner's own notice documents, matches their payments to the owner's bank bookings, re-runs
// the rules for the years concerned and opens the Einspruch to-do with a German draft; the notice
// view with the comparison; the draft; the simulator.

// NoticeDocument is one of the caller's own extracted documents that may be a tax notice.
type NoticeDocument struct {
	ID         uuid.UUID
	Visibility scope.Visibility
	Title      string
	DocType    string
	Date       *time.Time
	Text       string
	// FromMail: the document came as a mail attachment of the caller's mailbox (documents.source
	// gmail); the notice's texts are then the caller's mail (tax_bescheid).
	FromMail bool
}

// NoticeDocumentSource lists the caller's OWN documents that may be tax notices (documents port,
// adapted in main). The spouse's documents are never parsed by the owner's refresh.
type NoticeDocumentSource interface {
	OwnNoticeDocuments(ctx context.Context, s scope.Scope) ([]NoticeDocument, error)
}

// BescheidDeps are the Steuerbescheid check's providers; each may be nil.
type BescheidDeps struct {
	Documents NoticeDocumentSource
	Bookings  finport.Bookings
	Tasks     tasksport.Creator
}

// WithNotices wires taxbescheid's store of the notices; n is required (main wires it).
func (s *Service) WithNotices(n noticeport.Store) *Service {
	if n == nil {
		panic("tax: WithNotices(nil)")
	}
	s.notices = n
	return s
}

// listNotices reads the notices the caller sees through taxbescheid (none when not wired).
func (s *Service) listNotices(ctx context.Context, tx pgx.Tx, year int) ([]TaxNotice, error) {
	if s.notices == nil {
		return nil, nil
	}
	return s.notices.List(ctx, tx, year)
}

// WithBescheid wires the Steuerbescheid check's providers.
func (s *Service) WithBescheid(d BescheidDeps) *Service {
	s.bescheid = d
	return s
}

// NoticeRefreshStats is what a refresh did.
type NoticeRefreshStats struct {
	Notices   int
	Removed   int64
	Payments  int
	Evaluated []int
	Tasks     int
}

// noticeLookback is how far back bookings are read before the oldest notice.
const noticeLookback = 20 * 24 * time.Hour

// RefreshNotices re-reads the caller's own notice documents, rematches their payments and
// re-evaluates the years the caller's visible notices concern.
func (s *Service) RefreshNotices(ctx context.Context, sc scope.Scope) (NoticeRefreshStats, error) {
	var st NoticeRefreshStats
	if s.notices == nil {
		return st, nil // taxbescheid not wired: no notices to refresh
	}
	today := s.clock.Now()
	if src := s.bescheid.Documents; src != nil {
		docs, err := src.OwnNoticeDocuments(ctx, sc)
		if err != nil {
			return st, fmt.Errorf("tax: notice documents: %w", err)
		}
		var parsed []TaxNotice
		keep := []uuid.UUID{}
		rules := s.DeadlineRules(ctx, sc)
		for _, d := range docs {
			p, ok := ParseNotice(d.Text, d.Date)
			if !ok {
				continue
			}
			n := NoticeFromParsed(d.ID, d.Title, d.Visibility, p, rules)
			n.FromMail = d.FromMail
			parsed = append(parsed, n)
			keep = append(keep, d.ID)
		}
		if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
			for _, n := range parsed {
				if _, err := s.notices.Upsert(ctx, tx, sc, n); err != nil {
					return err
				}
			}
			st.Notices = len(parsed)
			var err error
			st.Removed, err = s.notices.DeleteExcept(ctx, tx, keep)
			return err
		}); err != nil {
			return st, err
		}
	}
	var all []TaxNotice
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		all, err = s.listNotices(ctx, tx, 0)
		return err
	}); err != nil {
		return st, err
	}
	var own []TaxNotice
	for _, n := range all {
		if n.OwnerID == sc.UserID {
			own = append(own, n)
		}
	}
	n, err := s.matchNoticePayments(ctx, sc, own, today)
	if err != nil {
		return st, err
	}
	st.Payments = n
	years := map[int]bool{}
	for _, n := range all {
		if n.Kind == NoticeAssessment && n.TaxYear > 0 {
			years[n.TaxYear] = true
		}
		for _, p := range n.Prepayments {
			years[p.Due.Year()] = true
		}
	}
	for _, y := range SupportedYears() {
		if !years[y] {
			continue
		}
		if _, err := s.Evaluate(ctx, sc, y, "system"); err != nil {
			return st, err
		}
		st.Evaluated = append(st.Evaluated, y)
	}
	st.Tasks, err = s.einspruchTasks(ctx, sc, all, today)
	if err == nil {
		// A downloaded Bescheid closes its ELSTER to-do at once (§9.64); a mail failure is not the
		// notices' failure.
		if _, eerr := s.RefreshElster(ctx, sc); eerr != nil && s.logger != nil {
			s.logger.WarnContext(ctx, "tax: elster notices failed", "error", eerr)
		}
	}
	return st, err
}

// matchNoticePayments matches every own notice's expected payments to the caller's bookings.
func (s *Service) matchNoticePayments(ctx context.Context, sc scope.Scope, own []TaxNotice, today time.Time) (int, error) {
	if len(own) == 0 {
		return 0, nil
	}
	rules := s.DeadlineRules(ctx, sc)
	plan := PrepaymentPlan(own, rules)
	// A second copy of the same assessment expects no second refund (one booking per payment).
	settles := noticeIDs(distinctAssessments(own, 0, sc.UserID))
	since := today
	expected := make([][]NoticePayment, len(own))
	for i, n := range own {
		var ps []NoticePayment
		for _, p := range ExpectedPayments(n, rules) {
			if p.Kind == PaySettlement && settles[n.ID] {
				ps = append(ps, p)
			}
		}
		for _, p := range append(ps, plan[n.DocumentID]...) {
			expected[i] = append(expected[i], p)
			if p.Due.Before(since) {
				since = p.Due
			}
		}
	}
	var bookings []finport.Booking
	if s.bescheid.Bookings != nil {
		var err error
		bookings, err = s.bescheid.Bookings.Bookings(ctx, sc, finport.BookingFilter{Since: since.Add(-noticeLookback)})
		if err != nil {
			return 0, fmt.Errorf("tax: bookings: %w", err)
		}
	}
	shared := map[uuid.UUID]bool{}
	for _, b := range bookings {
		shared[b.ID] = b.Shared
	}
	used := map[uuid.UUID]bool{}
	total := 0
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		for i, n := range own {
			ps := expected[i]
			if s.bescheid.Bookings != nil {
				ps = MatchPayments(n, ps, bookings, today, used)
			} else {
				for j := range ps {
					ps[j].Status = PayPending
				}
			}
			if err := s.notices.ReplacePayments(ctx, tx, sc, n, ps, shared); err != nil {
				return err
			}
			total += len(ps)
		}
		return nil
	})
	return total, err
}

// einspruchTasks opens one private-or-shared to-do per own current assessment (an
// Änderungsbescheid or a copy replaces the one it changes, currentAssessments) that departs from
// the return to the household's disadvantage while the Einspruch period runs, with the German
// draft in its notes. The draft prints the owner's view of the year, so the to-do is shared only
// when the notice is and every fact of that view is household-visible (Snapshot.Shared); it follows
// its document's visibility and deletion (tasks.DocumentDerived, key prefix tax.einspruch:). The
// dedupe key keeps it single; a to-do the owner deleted is not recreated.
func (s *Service) einspruchTasks(ctx context.Context, sc scope.Scope, all []TaxNotice, today time.Time) (int, error) {
	if s.bescheid.Tasks == nil {
		return 0, nil
	}
	day := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, time.UTC)
	created := 0
	snaps := map[int]*RuleContext{}
	var loc Locale
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		loc, err = callerLocale(ctx, tx)
		return err
	}); err != nil {
		return 0, err
	}
	current := currentAssessments(all, 0, sc.UserID)
	// The to-do of an own assessment an Änderungsbescheid (or a newer copy) replaced is done.
	if closer, ok := s.bescheid.Tasks.(tasksport.Closer); ok {
		cur := noticeIDs(current)
		for _, n := range all {
			if n.Kind == NoticeAssessment && n.OwnerID == sc.UserID && !cur[n.ID] {
				if _, err := closer.CloseTask(ctx, sc, "tax.einspruch:"+n.DocumentID.String()); err != nil {
					return 0, err
				}
			}
		}
	}
	for _, n := range current {
		if n.OwnerID != sc.UserID || n.AppealUntil == nil || day.After(*n.AppealUntil) {
			continue
		}
		if _, ok := ParamsFor(n.TaxYear); !ok {
			continue
		}
		rc, ok := snaps[n.TaxYear]
		if !ok {
			snap, err := s.Snapshot(ctx, sc, n.TaxYear)
			if err != nil {
				return created, err
			}
			rc = NewRuleContext(snap)
			snaps[n.TaxYear] = rc
		}
		cmp := CompareNotice(n, rc)
		if len(cmp.Unfavourable()) == 0 && !cmp.TaxDiff().GreaterThan(taxTolerance) {
			continue
		}
		vis := scope.Private
		if n.Visibility == scope.Household && rc.shared {
			vis = scope.Household
		}
		draft := EinspruchDraft(n, cmp, personNames(rc.Persons))
		title := say(loc, "einspruch_task.title", n.TaxYear, n.AppealUntil.Format("02.01.2006"))
		intro := say(loc, "einspruch_task.intro")
		_, isNew, err := s.bescheid.Tasks.CreateTask(ctx, sc, tasksport.NewTask{Title: title, Notes: intro + draft,
			Due: n.AppealUntil, SourceKind: "document", SourceID: n.DocumentID, DedupeKey: "tax.einspruch:" + n.DocumentID.String(),
			Visibility: vis})
		if err != nil {
			return created, err
		}
		if isNew {
			created++
		}
	}
	return created, nil
}

func personNames(ps []Person) map[uuid.UUID]string {
	out := make(map[uuid.UUID]string, len(ps))
	for _, p := range ps {
		out[p.UserID] = p.DisplayName
	}
	return out
}

// NoticeView is a notice as the caller sees it, with the comparison for an assessment of a
// supported year.
type NoticeView struct {
	Notice     TaxNotice
	Comparison *Comparison
	Mine       bool
}

// NoticesOfYear lists the notices of a tax year visible to the caller, each assessment compared
// with the caller's view of the year.
func (s *Service) NoticesOfYear(ctx context.Context, sc scope.Scope, year int) ([]NoticeView, Snapshot, error) {
	snap, err := s.Snapshot(ctx, sc, year)
	if err != nil {
		return nil, Snapshot{}, err
	}
	rc := NewRuleContext(snap)
	out := make([]NoticeView, 0, len(snap.Notices))
	for _, n := range snap.Notices {
		v := NoticeView{Notice: n, Mine: n.OwnerID == sc.UserID}
		if n.Kind == NoticeAssessment && n.TaxYear == year {
			cmp := CompareNotice(n, rc)
			v.Comparison = &cmp
		}
		out = append(out, v)
	}
	return out, snap, nil
}

// EinspruchText returns the German draft for a visible assessment and its deadline.
func (s *Service) EinspruchText(ctx context.Context, sc scope.Scope, id uuid.UUID) (string, *time.Time, error) {
	var n TaxNotice
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		n, err = s.notices.Get(ctx, tx, id)
		return err
	}); err != nil {
		return "", nil, err
	}
	if n.Kind != NoticeAssessment {
		return "", nil, fmt.Errorf("%w: not an assessment", ErrInvalid)
	}
	snap, err := s.Snapshot(ctx, sc, n.TaxYear)
	if err != nil {
		return "", nil, err
	}
	rc := NewRuleContext(snap)
	return EinspruchDraft(n, CompareNotice(n, rc), personNames(snap.Persons)), n.AppealUntil, nil
}

// QueueNoticeRefresh asks for the caller's refresh now («check now»).
func (s *Service) QueueNoticeRefresh(ctx context.Context, sc scope.Scope) error {
	if s.jobs == nil {
		_, err := s.RefreshNotices(ctx, sc)
		return err
	}
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		return queueDebounced(ctx, s.jobs, tx, NoticesRefreshArgs{ScopedArgs: jobs.Scoped(sc)}, 0, s.clock.Now())
	})
}

// SimulateYear runs the simulator on the caller's view of a year; gross overrides a person's
// annual wage (what-if).
func (s *Service) SimulateYear(ctx context.Context, sc scope.Scope, year int, gross map[uuid.UUID]decimal.Decimal) (Simulation, Snapshot, error) {
	bp, ok := BescheidParamsFor(year)
	if !ok {
		return Simulation{}, Snapshot{}, fmt.Errorf("%w: %d", ErrUnsupported, year)
	}
	snap, err := s.Snapshot(ctx, sc, year)
	if err != nil {
		return Simulation{}, Snapshot{}, err
	}
	for id, g := range gross {
		if _, ok := snap.Person(id); !ok {
			return Simulation{}, Snapshot{}, ErrNotAMember
		}
		if g.IsNegative() || g.GreaterThan(decimal.NewFromInt(10_000_000)) {
			return Simulation{}, Snapshot{}, fmt.Errorf("%w: gross out of range", ErrInvalid)
		}
	}
	rc := NewRuleContext(snap)
	return Simulate(snap.Params, bp, rc.Input, rc.simClasses(), gross), snap, nil
}

// --- jobs ---

// NoticesRefreshArgs refreshes one owner's notices (ids only).
type NoticesRefreshArgs struct {
	jobs.ScopedArgs
	Rerun bool `json:"rerun,omitempty"`
}

// Kind implements river.JobArgs.
func (NoticesRefreshArgs) Kind() string { return "tax.notices_refresh" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (NoticesRefreshArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 5,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: unfinished}}
}

func (a NoticesRefreshArgs) rerun() river.JobArgs { a.Rerun = true; return a }

// NoticeRefresher is the part of Service the worker needs.
type NoticeRefresher interface {
	RefreshNotices(ctx context.Context, sc scope.Scope) (NoticeRefreshStats, error)
}

// NoticesRefreshWorker runs NoticesRefreshArgs.
type NoticesRefreshWorker struct {
	river.WorkerDefaults[NoticesRefreshArgs]
	svc    NoticeRefresher
	logger *slog.Logger
}

// Timeout implements river.Worker.
func (w *NoticesRefreshWorker) Timeout(*river.Job[NoticesRefreshArgs]) time.Duration {
	return 5 * time.Minute
}

// Work implements river.Worker.
func (w *NoticesRefreshWorker) Work(ctx context.Context, job *river.Job[NoticesRefreshArgs]) error {
	st, err := w.svc.RefreshNotices(ctx, job.Args.Scope())
	if err != nil {
		return jobs.Safe("tax: notice refresh failed", err)
	}
	w.logger.InfoContext(ctx, "tax: notices refreshed", "notices", st.Notices, "removed", st.Removed,
		"payments", st.Payments, "years", len(st.Evaluated), "tasks", st.Tasks)
	return nil
}

// NoticesRefreshAllArgs is the daily fan-out (one refresh per household member).
type NoticesRefreshAllArgs struct{}

// Kind implements river.JobArgs.
func (NoticesRefreshAllArgs) Kind() string { return "tax.notices_refresh_all" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (NoticesRefreshAllArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 1,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: time.Hour}}
}

// NoticesRefreshAllWorker enumerates users on the system path (ids only, §9.1).
type NoticesRefreshAllWorker struct {
	river.WorkerDefaults[NoticesRefreshAllArgs]
	db  SystemDB
	ins jobs.ManyInserter
}

// Work implements river.Worker.
func (w *NoticesRefreshAllWorker) Work(ctx context.Context, _ *river.Job[NoticesRefreshAllArgs]) error {
	_, err := jobs.FanOut(ctx, w.db, w.ins, "tax: daily notice refresh per member",
		fanOutMembersSQL,
		func(t jobs.Target) (river.JobArgs, *river.InsertOpts) {
			return NoticesRefreshArgs{ScopedArgs: jobs.Scoped(t.Scope)}, nil
		})
	return err
}

// bescheidJobs registers the workers; the daily run is the notice register's unit's
// (PeriodicNotices).
func (m *Module) bescheidJobs(r jobs.Registry) error {
	if err := jobs.AddWorker(r, registerGated[NoticesRefreshArgs](m, taxsys.RegisterNotices, &NoticesRefreshWorker{svc: m.svc, logger: m.logger})); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, registerGated[NoticesRefreshAllArgs](m, taxsys.RegisterNotices, &NoticesRefreshAllWorker{db: m.deps.DB, ins: m.deps.Jobs})); err != nil {
		return err
	}
	return nil
}

// PeriodicNotices is the notice register's daily refresh over the households (also once at start:
// the backfill). The register's unit schedules it (NoticeRPC.PeriodicJobs).
func PeriodicNotices() *river.PeriodicJob {
	return river.NewPeriodicJob(river.PeriodicInterval(24*time.Hour),
		func() (river.JobArgs, *river.InsertOpts) { return NoticesRefreshAllArgs{}, nil },
		&river.PeriodicJobOpts{RunOnStart: true})
}

// UseBescheid wires the Steuerbescheid check's providers (main, after the module is built).
func (m *Module) UseBescheid(d BescheidDeps) { m.svc.WithBescheid(d) }

// --- events ---

// Account events of finance (its contract; ids only cross).
const (
	evFinanceAccountUpdated = "finance.account_updated"
	evFinanceAccountDeleted = "finance.account_deleted"
)

// NoticeEventHandler queues the owner's notice refresh when one of their documents is extracted,
// changed or deleted, or a booking of theirs arrives (a refund or a prepayment may have come).
type NoticeEventHandler struct {
	db      DB
	ins     JobClient
	now     func() time.Time
	notices noticeport.Store
}

var _ events.Handler = (*NoticeEventHandler)(nil)

// BescheidEventHandler is wired into the dispatcher in main.
func (m *Module) BescheidEventHandler() events.Handler {
	return &NoticeEventHandler{db: m.deps.DB, ins: m.deps.Jobs, now: m.deps.Clock.Now, notices: m.svc.notices}
}

// Name implements events.Handler.
func (h *NoticeEventHandler) Name() string { return "tax_notices" }

// HandleEvent implements events.Handler.
func (h *NoticeEventHandler) HandleEvent(ctx context.Context, e events.Event) error {
	if e.Depth >= maxFollowDepth || h.ins == nil || h.notices == nil {
		return nil
	}
	switch e.Kind {
	case evDocumentExtracted, evDocumentUpdated, evDocumentDeleted, evFinanceImported:
	case evFinanceAccountUpdated, evFinanceAccountDeleted:
		return h.accountChanged(ctx, e)
	default:
		return nil
	}
	owner := scope.Scope{UserID: e.OwnerID, HouseholdID: e.HouseholdID}
	return h.db.InScope(ctx, owner, func(tx pgx.Tx) error {
		if e.Kind == evFinanceImported {
			// Only an owner with notices needs a rematch.
			if any, err := h.notices.HasOwn(ctx, tx); err != nil || !any {
				return err
			}
		}
		return queueDebounced(ctx, h.ins, tx, NoticesRefreshArgs{ScopedArgs: jobs.Scoped(owner)}, refreshDebounce, h.now())
	})
}

// accountChanged rematches at once every notice owner with a matched payment row the account's
// owner sees: an account made private or deleted must not leave the spouse's household-visible row
// showing its booking (NoticePaymentDerived handles the account owner's own rows in the same
// transaction; the spouse's rows are theirs to rewrite).
func (h *NoticeEventHandler) accountChanged(ctx context.Context, e events.Event) error {
	sc := scope.Scope{UserID: e.OwnerID, HouseholdID: e.HouseholdID}
	return h.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		owners, err := h.notices.PaymentOwners(ctx, tx)
		if err != nil {
			return err
		}
		for _, o := range owners {
			args := NoticesRefreshArgs{ScopedArgs: jobs.Scoped(scope.Scope{UserID: o, HouseholdID: e.HouseholdID})}
			if err := queueDebounced(ctx, h.ins, tx, args, 0, h.now()); err != nil {
				return err
			}
		}
		return nil
	})
}
