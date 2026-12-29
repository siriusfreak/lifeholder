package tax

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The ELSTER notice watcher (ARCHITECTURE.md §9.64, research3 backlog «For later» item 11): from 2026
// the Finanzamt makes Bescheide available in the ELSTER postbox and e-mails a notice on the day of
// the provision (§122a Abs. 1 Satz 2 AO). The Bescheid counts as received on the fourth day after
// the provision whether or not anyone opens it (§122a Abs. 4 Satz 1 AO); the Einspruch month runs
// from then (§355 AO). The owner's own notice mails (mail/port.ElsterNotices, deterministic, private
// per §9.11) become the owner's private to-do «download the Bescheid» due on the Bekanntgabe, with
// the Einspruch deadline in its notes; once the downloaded PDF is a parsed notice (the Bescheid
// check, §9.37) the to-do is closed. Nothing of the mail is stored: the tasks' dedupe key carries the
// email id, and the checks view reads the mails again in the owner's scope.

// ElsterMailSource is the mail port the watcher reads (nil = not connected).
type ElsterMailSource = mailport.ElsterNotices

// WithElster wires the mail port and the household's zone (main).
func (s *Service) WithElster(src ElsterMailSource, loc *time.Location) *Service {
	s.elster, s.elsterLoc = src, loc
	return s
}

// elsterLookback is how far back notice mails count: past the Einspruch month of the oldest.
const elsterLookback = 75 * 24 * time.Hour

// elsterMatchWindow: a parsed notice dated up to this long before the mail is the notified one.
const elsterMatchWindow = 21 * 24 * time.Hour

// ElsterNotice is one notice mail as the watcher reads it.
type ElsterNotice struct {
	EmailID     uuid.UUID
	ProvidedOn  time.Time  // the mail's day: the day of the provision (§122a Abs. 1 Satz 2 AO)
	TaxYear     int        // from the subject («EStB 2025»), 0 = not said
	IssuedOn    *time.Time // the Bescheid's date from the subject («vom 12.11.2026»)
	Bekanntgabe time.Time
	AppealUntil time.Time
	NoticeID    *uuid.UUID // the parsed Bescheid it was matched to
}

var (
	elsterYearRe = regexp.MustCompile(`(?i)\b(?:ESt|EStB|Einkommensteuer\w*)\s*(?:B\s*)?(20\d{2})\b`)
	elsterDateRe = regexp.MustCompile(`(?i)\bvom\s+(\d{1,2})\.(\d{1,2})\.(20\d{2})\b`)
)

// ParseElsterNotice reads a notice mail's subject; the dates follow from the mail's day, under the
// household's deadline rules (nil = the installation default).
func ParseElsterNotice(id uuid.UUID, receivedAt time.Time, subject string, loc *time.Location, rules region.DeadlineRules) ElsterNotice {
	rules = rulesOr(rules)
	day := localDay(receivedAt, loc)
	n := ElsterNotice{EmailID: id, ProvidedOn: day}
	if m := elsterYearRe.FindStringSubmatch(subject); m != nil {
		n.TaxYear, _ = strconv.Atoi(m[1])
	}
	if m := elsterDateRe.FindStringSubmatch(subject); m != nil {
		d, _ := strconv.Atoi(m[1])
		mo, _ := strconv.Atoi(m[2])
		y, _ := strconv.Atoi(m[3])
		if t := time.Date(y, time.Month(mo), d, 0, 0, 0, 0, time.UTC); t.Day() == d && !t.After(day) {
			n.IssuedOn = &t
		}
	}
	// §122a Abs. 4: the fourth day after the provision, moved off weekends and holidays like the
	// postal fiction, then one month (§355 AO).
	n.Bekanntgabe = rules.Roll(day, day.AddDate(0, 0, 4), region.Term{Kind: region.Procedural, Length: region.Duration{Days: 4}})
	n.AppealUntil = afterMonths(rules, n.Bekanntgabe, 1, region.Procedural)
	return n
}

// localDay is t's calendar day in loc, as a UTC midnight (the form ProvidedOn has).
func localDay(t time.Time, loc *time.Location) time.Time {
	if loc == nil {
		loc = time.UTC
	}
	l := t.In(loc)
	return time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, time.UTC)
}

// elsterCandidate reports whether the owner's parsed Bescheid t can be the one notice mail n
// announced: dated within three weeks before the mail (the subject's year and date when it names
// them), and read into documents no earlier than the mail's day — a Bescheid uploaded before the
// mail came is an older one, not the notified one.
func elsterCandidate(n ElsterNotice, t TaxNotice, loc *time.Location) bool {
	switch {
	case t.IssuedOn == nil:
		return false
	case n.TaxYear > 0 && t.TaxYear > 0 && t.TaxYear != n.TaxYear:
		return false
	case n.IssuedOn != nil && !t.IssuedOn.Equal(*n.IssuedOn):
		return false
	case t.IssuedOn.After(n.ProvidedOn) || n.ProvidedOn.Sub(*t.IssuedOn) > elsterMatchWindow:
		return false
	}
	return !localDay(t.CreatedAt, loc).Before(n.ProvidedOn)
}

// matchElster links each notice mail to the owner's parsed Bescheid it announced, one Bescheid per
// mail at most: mails naming the year or the date first (their match is surest), then the others,
// each oldest first, each taking the earliest-read Bescheid still free. Two mails and one upload
// close one to-do, not both.
func matchElster(ns []ElsterNotice, own []TaxNotice, loc *time.Location) {
	order := make([]int, len(ns))
	for i := range order {
		order[i] = i
	}
	specific := func(n ElsterNotice) bool { return n.TaxYear > 0 || n.IssuedOn != nil }
	slices.SortStableFunc(order, func(a, b int) int {
		sa, sb := specific(ns[a]), specific(ns[b])
		if sa != sb {
			if sa {
				return -1
			}
			return 1
		}
		return ns[a].ProvidedOn.Compare(ns[b].ProvidedOn)
	})
	used := map[uuid.UUID]bool{}
	for _, i := range order {
		ns[i].NoticeID = nil
		best := -1
		for j, t := range own {
			if used[t.ID] || !elsterCandidate(ns[i], t, loc) {
				continue
			}
			if best < 0 || t.CreatedAt.Before(own[best].CreatedAt) {
				best = j
			}
		}
		if best >= 0 {
			id := own[best].ID
			used[id], ns[i].NoticeID = true, &id
		}
	}
}

func elsterTaskKey(emailID uuid.UUID) string { return "tax.elster:" + emailID.String() }

// ElsterNotices lists the caller's own notice mails of the last weeks with their dates, each matched
// to the caller's own parsed Bescheid when there is one. Only the caller's own mailbox is read.
func (s *Service) ElsterNotices(ctx context.Context, sc scope.Scope) ([]ElsterNotice, error) {
	if s.elster == nil {
		return nil, nil
	}
	today := s.clock.Now()
	items, err := s.elster.ElsterNotices(ctx, sc, today.Add(-elsterLookback))
	if err != nil {
		return nil, fmt.Errorf("tax: elster mail: %w", err)
	}
	if len(items) == 0 {
		return nil, nil
	}
	var own []TaxNotice
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		all, err := s.listNotices(ctx, tx, 0)
		for _, n := range all {
			if n.OwnerID == sc.UserID {
				own = append(own, n)
			}
		}
		return err
	}); err != nil {
		return nil, err
	}
	out := make([]ElsterNotice, 0, len(items))
	rules := s.DeadlineRules(ctx, sc)
	for _, it := range items {
		out = append(out, ParseElsterNotice(it.EmailID, it.ReceivedAt, it.Subject, s.elsterLoc, rules))
	}
	matchElster(out, own, s.elsterLoc)
	return out, nil
}

// ElsterRefreshStats is what a run did.
type ElsterRefreshStats struct {
	Notices int
	Created int
	Closed  int
}

// RefreshElster opens the owner's to-do for every notice mail whose Bescheid is not in documents
// yet, and closes the to-do of one that is. A to-do the owner deleted or dismissed stays so (the
// dedupe key), and a notice past its Einspruch deadline opens nothing.
func (s *Service) RefreshElster(ctx context.Context, sc scope.Scope) (ElsterRefreshStats, error) {
	var st ElsterRefreshStats
	tasks := s.bescheid.Tasks
	if s.elster == nil || tasks == nil {
		return st, nil
	}
	ns, err := s.ElsterNotices(ctx, sc)
	if err != nil || len(ns) == 0 {
		return st, err
	}
	st.Notices = len(ns)
	loc := LocaleEN
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		loc, err = callerLocale(ctx, tx)
		return err
	}); err != nil {
		return st, err
	}
	now := s.clock.Now()
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	closer, _ := tasks.(tasksport.Closer)
	for _, n := range ns {
		key := elsterTaskKey(n.EmailID)
		if n.NoticeID != nil {
			if closer != nil {
				closed, err := closer.CloseTask(ctx, sc, key)
				if err != nil {
					return st, err
				}
				if closed {
					st.Closed++
				}
			}
			continue
		}
		if day.After(n.AppealUntil) {
			continue
		}
		title, notes := elsterTaskText(loc, n.TaxYear, n.Bekanntgabe.Format("02.01.2006"), n.AppealUntil.Format("02.01.2006"))
		due := n.Bekanntgabe
		_, created, err := tasks.CreateTask(ctx, sc, tasksport.NewTask{Title: title, Notes: notes, Due: &due,
			DedupeKey: key, Visibility: scope.Private})
		if err != nil {
			return st, err
		}
		if created {
			st.Created++
		}
	}
	return st, nil
}

// --- jobs ---

// ElsterRefreshArgs runs one member's watcher (ids only).
type ElsterRefreshArgs struct {
	jobs.ScopedArgs
}

// Kind implements river.JobArgs.
func (ElsterRefreshArgs) Kind() string { return "tax.elster_refresh" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (ElsterRefreshArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 3,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: unfinished}}
}

// ElsterRefresher is the part of Service the worker needs.
type ElsterRefresher interface {
	RefreshElster(ctx context.Context, sc scope.Scope) (ElsterRefreshStats, error)
}

// ElsterRefreshWorker runs ElsterRefreshArgs.
type ElsterRefreshWorker struct {
	river.WorkerDefaults[ElsterRefreshArgs]
	svc    ElsterRefresher
	logger *slog.Logger
}

// Timeout implements river.Worker: one bounded mail query and a few to-dos.
func (w *ElsterRefreshWorker) Timeout(*river.Job[ElsterRefreshArgs]) time.Duration {
	return time.Minute
}

// Work implements river.Worker.
func (w *ElsterRefreshWorker) Work(ctx context.Context, job *river.Job[ElsterRefreshArgs]) error {
	st, err := w.svc.RefreshElster(ctx, job.Args.Scope())
	if err != nil {
		return jobs.Safe("tax: elster notices failed", err)
	}
	if w.logger != nil && st.Notices > 0 {
		w.logger.InfoContext(ctx, "tax: elster notices", "notices", st.Notices, "created", st.Created, "closed", st.Closed)
	}
	return nil
}

// ElsterRefreshAllArgs is the periodic fan-out (one run per member).
type ElsterRefreshAllArgs struct{}

// Kind implements river.JobArgs.
func (ElsterRefreshAllArgs) Kind() string { return "tax.elster_refresh_all" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (ElsterRefreshAllArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 1,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: time.Hour}}
}

// ElsterRefreshAllWorker enumerates users on the system path (ids only, §9.1).
type ElsterRefreshAllWorker struct {
	river.WorkerDefaults[ElsterRefreshAllArgs]
	db  SystemDB
	ins jobs.ManyInserter
}

// Work implements river.Worker.
func (w *ElsterRefreshAllWorker) Work(ctx context.Context, _ *river.Job[ElsterRefreshAllArgs]) error {
	_, err := jobs.FanOut(ctx, w.db, w.ins, "tax: elster notice mails per member",
		fanOutMembersSQL,
		func(t jobs.Target) (river.JobArgs, *river.InsertOpts) {
			return ElsterRefreshArgs{ScopedArgs: jobs.Scoped(t.Scope)}, nil
		})
	return err
}

// elsterJobs registers the workers and the run every six hours (also once at start).
func (m *Module) elsterJobs(r jobs.Registry) error {
	if err := jobs.AddWorker(r, &ElsterRefreshWorker{svc: m.svc, logger: m.logger}); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, &ElsterRefreshAllWorker{db: m.deps.DB, ins: m.deps.Jobs}); err != nil {
		return err
	}
	r.AddPeriodic(river.NewPeriodicJob(river.PeriodicInterval(6*time.Hour),
		func() (river.JobArgs, *river.InsertOpts) { return ElsterRefreshAllArgs{}, nil },
		&river.PeriodicJobOpts{RunOnStart: true}))
	return nil
}
