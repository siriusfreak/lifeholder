package syshealth

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/jobctl"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
	"github.com/siriusfreak/lifeholder/sdk/vocab"
)

// DB runs work in a member's scope.
type DB interface {
	InScope(ctx context.Context, s scope.Scope, fn func(pgx.Tx) error) error
}

// ModuleDB adds the system path for the fan-out.
type ModuleDB interface {
	DB
	AsSystem(ctx context.Context, reason string, fn func(pgx.Tx) error) error
}

// JobClient enqueues single jobs and fan-out batches.
type JobClient interface {
	InsertTx(ctx context.Context, tx pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error)
	InsertManyTx(ctx context.Context, tx pgx.Tx, params []river.InsertManyParams) ([]*rivertype.JobInsertResult, error)
}

// Tasks opens and closes the «source failing» to-dos (tasks/port), so notify pushes them.
type Tasks interface {
	tasksport.Creator
	tasksport.Closer
}

// LLMUsage is the household's LLM spend (platform/llm's accountant and its daily store, adapted in
// server): household-wide bookkeeping without owner or content.
type LLMUsage interface {
	SpentToday(ctx context.Context) float64
	LimitUSD() float64
	// SpentOn is the stored spend of one day ("2006-01-02").
	SpentOn(ctx context.Context, day string) (float64, error)
}

// Errors.
var (
	ErrNotFound = errors.New("syshealth: not found")
	ErrInvalid  = errors.New("syshealth: invalid input")
)

// Service holds the use cases.
type Service struct {
	db        ModuleDB
	publisher events.Publisher
	jobs      JobClient
	tasks     Tasks
	feed      finport.FeedHealth
	llm       LLMUsage
	clock     clock.Clock
	loc       *time.Location
	logger    *slog.Logger
	// mailKind tells mail job kinds (nil: mail.* and gmail.*); triggers is the run_job allow-list
	// (late-bound, nil: no run_job hints); build is the deployed commit.
	mailKind func(string) bool
	triggers func() *jobctl.Set
	build    string
	// integrations are outbound APIs that are not River jobs (nil: none reported).
	integrations func() []Integration
	// vocab is the composition's vocabulary (Module.UseVocabulary; unset: no orphan check).
	vocab atomic.Pointer[vocab.Registry]
}

func (s *Service) now() time.Time { return s.clock.Now() }

// maxSubjects bounds the subjects remembered per kind (the newest by activity stay).
const maxSubjects = 50

// mergeKinds folds the visible river_job rows into the remembered kinds, per subject (account):
// the last success and failure, the failed attempts since that subject's last success and the
// latest error class. A subject without a job in view whose last activity is older than the scan
// window is forgotten (its jobs left River; an account that stopped syncing is the feed health's
// and staleness's business). The kind's fields are then derived from its subjects.
func mergeKinds(stored map[string]KindHealth, rows []jobRow, now time.Time) map[string]KindHealth {
	out := make(map[string]KindHealth, len(stored))
	for k, v := range stored {
		v.Subjects = maps.Clone(v.Subjects)
		out[k] = v
	}
	type subScan struct {
		success *time.Time
		errs    []attemptError
	}
	type scanned struct {
		queue    string
		system   bool
		subjects map[string]*subScan
	}
	by := map[string]*scanned{}
	for _, j := range rows {
		sc := by[j.Kind]
		if sc == nil {
			sc = &scanned{queue: j.Queue, subjects: map[string]*subScan{}}
			by[j.Kind] = sc
		}
		sc.system = sc.system || j.System
		ss := sc.subjects[j.Subject]
		if ss == nil {
			ss = &subScan{}
			sc.subjects[j.Subject] = ss
		}
		if j.State == string(rivertype.JobStateCompleted) && j.FinalizedAt != nil &&
			(ss.success == nil || j.FinalizedAt.After(*ss.success)) {
			t := *j.FinalizedAt
			ss.success = &t
		}
		ss.errs = append(ss.errs, j.Errors...)
	}
	seen := map[string]map[string]bool{}
	for kind, sc := range by {
		k, ok := out[kind]
		if !ok {
			k = KindHealth{Kind: kind}
		}
		if k.Subjects == nil {
			k.Subjects = map[string]SubjectHealth{}
		}
		k.Source, k.System = SourceOf(kind, sc.queue), k.System || sc.system
		seen[kind] = map[string]bool{}
		for subj, ss := range sc.subjects {
			seen[kind][subj] = true
			sh := k.Subjects[subj]
			advanced := false
			if ss.success != nil && (sh.LastSuccessAt == nil || ss.success.After(*sh.LastSuccessAt)) {
				sh.LastSuccessAt, advanced = ss.success, true
			}
			n := 0
			var last *attemptError
			for i, e := range ss.errs {
				if sh.LastSuccessAt == nil || e.At.After(*sh.LastSuccessAt) {
					n++
				}
				if last == nil || e.At.After(last.At) {
					last = &ss.errs[i]
				}
			}
			if last != nil && (sh.LastFailureAt == nil || !last.At.Before(*sh.LastFailureAt)) {
				t := last.At
				sh.LastFailureAt, sh.LastError = &t, clip(last.Error)
			}
			// The remembered count holds while no success came, even when River forgot older attempts.
			if advanced || !sh.failing() {
				sh.Failures = n
			} else {
				sh.Failures = max(sh.Failures, n)
			}
			k.Subjects[subj] = sh
		}
		out[kind] = k
	}
	horizon := now.Add(-scanWindow)
	for kind, k := range out {
		for subj, sh := range k.Subjects {
			if !seen[kind][subj] && !activeSince(sh, horizon) {
				delete(k.Subjects, subj)
			}
		}
		if len(k.Subjects) > maxSubjects {
			keys := slices.Collect(maps.Keys(k.Subjects))
			slices.SortFunc(keys, func(a, b string) int {
				return cmp.Or(compareTime(activity(k.Subjects[b]), activity(k.Subjects[a])), cmp.Compare(a, b))
			})
			for _, subj := range keys[maxSubjects:] {
				delete(k.Subjects, subj)
			}
		}
		out[kind] = derive(k)
	}
	return out
}

// derive sets the kind's fields from its subjects (the kind's own last success and failure stay as
// a floor: they outlive forgotten subjects) and classifies it.
func derive(k KindHealth) KindHealth {
	k.Failures = 0
	var lastFail, lastAny *SubjectHealth
	for _, sh := range k.Subjects {
		k.LastSuccessAt = latest(k.LastSuccessAt, sh.LastSuccessAt)
		k.LastFailureAt = latest(k.LastFailureAt, sh.LastFailureAt)
		if sh.LastFailureAt != nil && (lastAny == nil || sh.LastFailureAt.After(*lastAny.LastFailureAt)) {
			lastAny = &sh
		}
		if sh.failing() {
			k.Failures += sh.Failures
			if lastFail == nil || sh.LastFailureAt.After(*lastFail.LastFailureAt) {
				lastFail = &sh
			}
		}
	}
	switch {
	case lastFail != nil:
		k.LastError = lastFail.LastError
	case lastAny != nil:
		k.LastError = lastAny.LastError
	}
	if k.System && defOf(k.Source).PerMember {
		k.Source = SourceJobs
	}
	return k
}

func activity(sh SubjectHealth) *time.Time { return latest(sh.LastSuccessAt, sh.LastFailureAt) }

func activeSince(sh SubjectHealth, t time.Time) bool {
	a := activity(sh)
	return a != nil && a.After(t)
}

func compareTime(a, b *time.Time) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return -1
	case b == nil:
		return 1
	}
	return a.Compare(*b)
}

// aggregate builds the sources from the kinds, in display order; a source without any job in view
// is left out (the bank source stays while accounts are in view).
func aggregate(kinds map[string]KindHealth, alerts map[string]alert, feed []finport.AccountHealth, now time.Time) []SourceHealth {
	var out []SourceHealth
	for _, def := range sources {
		sh := SourceHealth{Key: def.Key, Integration: def.Integration, Status: StatusIdle}
		var latestFail *time.Time
		for _, k := range kinds {
			if k.Source != def.Key {
				continue
			}
			sh.Kinds = append(sh.Kinds, k)
			sh.LastSuccessAt = latest(sh.LastSuccessAt, k.LastSuccessAt)
			sh.LastFailureAt = latest(sh.LastFailureAt, k.LastFailureAt)
			if k.failing() {
				sh.Failures += k.Failures
				if latestFail == nil || k.LastFailureAt.After(*latestFail) {
					latestFail, sh.LastError = k.LastFailureAt, k.LastError
				}
			}
		}
		if def.Key == SourceBank {
			for _, h := range feed {
				sh.Accounts++
				if h.Status == finport.HealthStale {
					sh.StaleAccounts++
				}
				sh.LastSuccessAt = latest(sh.LastSuccessAt, h.LastSyncedAt)
			}
		}
		if len(sh.Kinds) == 0 && sh.Accounts == 0 {
			continue
		}
		slices.SortFunc(sh.Kinds, func(a, b KindHealth) int { return cmp.Compare(a.Kind, b.Kind) })
		switch {
		case sh.Failures > 0:
			sh.Status = StatusFailing
		case sh.StaleAccounts > 0 || (def.StaleAfter > 0 && sh.LastSuccessAt != nil && now.Sub(*sh.LastSuccessAt) > def.StaleAfter):
			sh.Status = StatusStale
		case sh.LastSuccessAt != nil:
			sh.Status = StatusOK
		}
		_, sh.Alerted = alerts[def.Key]
		out = append(out, sh)
	}
	return out
}

func latest(a, b *time.Time) *time.Time {
	switch {
	case b == nil:
		return a
	case a == nil || b.After(*a):
		t := *b
		return &t
	}
	return a
}

// maxFailedJobs bounds the list of failed jobs.
const maxFailedJobs = 50

// failedJobs lists the visible jobs whose last attempt failed and that may be retried, newest first.
func failedJobs(rows []jobRow) []FailedJob {
	var out []FailedJob
	for _, j := range rows {
		retryable := j.State == string(rivertype.JobStateDiscarded) || j.State == string(rivertype.JobStateCancelled) ||
			j.State == string(rivertype.JobStateRetryable)
		if !retryable || len(j.Errors) == 0 {
			continue
		}
		last := slices.MaxFunc(j.Errors, func(a, b attemptError) int { return a.At.Compare(b.At) })
		out = append(out, FailedJob{ID: j.ID, Kind: j.Kind, Source: sourceFor(j.Kind, j.Queue, j.System), State: j.State, Attempt: j.Attempt,
			MaxAttempts: j.MaxAttempts, Error: clip(last.Error), At: last.At, System: j.System})
	}
	slices.SortFunc(out, func(a, b FailedJob) int { return cmp.Or(b.At.Compare(a.At), cmp.Compare(b.ID, a.ID)) })
	if len(out) > maxFailedJobs {
		out = out[:maxFailedJobs]
	}
	return out
}

// llmDays is how many days of spend the page shows.
const llmDays = 7

// llmHealth: calls are counted in SQL over every visible LLM-queue job of the last 24 h (not the
// bounded per-kind sample the sources read), completed jobs plus failed attempts.
func (s *Service) llmHealth(ctx context.Context, counts llmCounts, now time.Time) LLMHealth {
	h := LLMHealth{Calls: counts.completed + counts.errors, Errors: counts.errors}
	if s.llm == nil {
		return h
	}
	h.Configured = true
	h.SpentToday, h.LimitUSD = s.llm.SpentToday(ctx), s.llm.LimitUSD()
	local := now.In(s.loc)
	for i := llmDays - 1; i >= 0; i-- {
		d := local.AddDate(0, 0, -i).Format(time.DateOnly)
		usd := h.SpentToday
		if i > 0 {
			var err error
			if usd, err = s.llm.SpentOn(ctx, d); err != nil {
				s.logger.WarnContext(ctx, "syshealth: llm spend", "err", err)
				continue
			}
		}
		h.Days = append(h.Days, DaySpend{Day: d, USD: usd})
	}
	return h
}

// read is one consistent read of the caller's view.
type read struct {
	rows   []jobRow
	llm    llmCounts
	kinds  map[string]KindHealth
	alerts map[string]alert
	locale string
	// stored: the kinds as the last scan wrote them (before this read's rows).
	stored map[string]KindHealth
}

func (s *Service) read(ctx context.Context, tx pgx.Tx, sc scope.Scope, now time.Time) (read, error) {
	var r read
	var err error
	if r.rows, err = visibleJobs(ctx, tx, sc.UserID.String(), now.Add(-scanWindow)); err != nil {
		return r, err
	}
	if r.llm, err = countLLM(ctx, tx, sc.UserID.String(), now.Add(-24*time.Hour)); err != nil {
		return r, err
	}
	stored, err := listKinds(ctx, tx)
	if err != nil {
		return r, err
	}
	if r.alerts, err = listAlerts(ctx, tx); err != nil {
		return r, err
	}
	if r.locale, err = userLocale(ctx, tx); err != nil {
		return r, err
	}
	r.stored = stored
	r.kinds = mergeKinds(stored, r.rows, now)
	return r, nil
}

func (s *Service) feedHealth(ctx context.Context, sc scope.Scope) ([]finport.AccountHealth, error) {
	if s.feed == nil {
		return nil, nil
	}
	return s.feed.AccountHealth(ctx, sc)
}

// Overview is the page, read live: a failure shows as soon as River recorded it.
func (s *Service) Overview(ctx context.Context, sc scope.Scope) (Overview, error) {
	now := s.now()
	var r read
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		r, err = s.read(ctx, tx, sc, now)
		return err
	}); err != nil {
		return Overview{}, err
	}
	feed, err := s.feedHealth(ctx, sc)
	if err != nil {
		return Overview{}, err
	}
	return Overview{CheckedAt: now, Sources: aggregate(r.kinds, r.alerts, feed, now), FailedJobs: failedJobs(r.rows),
		LLM: s.llmHealth(ctx, r.llm, now)}, nil
}

// Freshness are the stamps of the sources in view («IBKR: 3 days ago»).
func (s *Service) Freshness(ctx context.Context, sc scope.Scope) ([]Freshness, error) {
	o, err := s.Overview(ctx, sc)
	if err != nil {
		return nil, err
	}
	out := make([]Freshness, 0, len(o.Sources))
	for _, src := range o.Sources {
		if src.Integration {
			out = append(out, Freshness{Source: src.Key, Status: src.Status, LastSuccessAt: src.LastSuccessAt})
		}
	}
	return out, nil
}

// Retry makes a failed job of the caller (or a system job) available again.
func (s *Service) Retry(ctx context.Context, sc scope.Scope, id int64) error {
	if id <= 0 {
		return fmt.Errorf("%w: id", ErrInvalid)
	}
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error { return retryJob(ctx, tx, sc.UserID.String(), id) })
	if errors.Is(err, errNoRetry) || errors.Is(err, errAlreadyQueued) {
		return ErrNotFound
	}
	return err
}

// RequestScan queues the caller's scan now.
func (s *Service) RequestScan(ctx context.Context, sc scope.Scope) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		_, err := s.jobs.InsertTx(ctx, tx, ScanArgs{ScopedArgs: jobs.Scoped(sc)}, nil)
		return err
	})
}

// ScanResult is what one scan changed.
type ScanResult struct {
	Kinds   int
	Changed int
	Alerted int
	Cleared int
}

// alertKey is the to-do's dedupe key: one per failing episode (a later episode, after a success,
// gets a new to-do).
func alertKey(source string, lastSuccess *time.Time) string {
	since := "never"
	if lastSuccess != nil {
		since = lastSuccess.UTC().Format("20060102T150405")
	}
	return "syshealth.failing:" + source + ":" + since
}

// Scan remembers the caller's kinds beyond River's retention and raises or clears the «source
// failing» to-dos: an integration with alertAfter failed attempts in a row gets one private to-do
// (and the syshealth.source_failing event); it closes once the source succeeds again.
func (s *Service) Scan(ctx context.Context, sc scope.Scope) (ScanResult, error) {
	now := s.now()
	var res ScanResult
	var r read
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		r, err = s.read(ctx, tx, sc, now)
		return err
	}); err != nil {
		return res, err
	}
	stored := r.stored
	feed, err := s.feedHealth(ctx, sc)
	if err != nil {
		return res, err
	}
	srcs := aggregate(r.kinds, r.alerts, feed, now)
	// What the page showed by the remembered rows: the page is refreshed only when a source's
	// status changes, not each time a periodic job moves a last success forward.
	before := aggregate(mergeKinds(stored, nil, now), r.alerts, feed, now)
	type raise struct {
		source string
		key    string
	}
	var raises []raise
	var clears []alert
	for _, src := range srcs {
		_, open := r.alerts[src.Key]
		switch {
		case src.Integration && src.Status == StatusFailing && src.Failures >= alertAfter && !open:
			key := alertKey(src.Key, src.LastSuccessAt)
			if s.tasks != nil {
				title, notes := alertTexts(r.locale, src)
				if _, _, err := s.tasks.CreateTask(ctx, sc, tasksport.NewTask{Title: title, Notes: notes, DedupeKey: key,
					Visibility: scope.Private}); err != nil {
					return res, err
				}
			}
			raises = append(raises, raise{source: src.Key, key: key})
		case open && src.Status != StatusFailing:
			clears = append(clears, r.alerts[src.Key])
		}
	}
	// An alert whose source left the view entirely (no jobs any more) clears too.
	for k, a := range r.alerts {
		if !slices.ContainsFunc(srcs, func(x SourceHealth) bool { return x.Key == k }) {
			clears = append(clears, a)
		}
	}
	for _, a := range clears {
		if s.tasks != nil {
			if _, err := s.tasks.CloseTask(ctx, sc, a.TaskKey); err != nil {
				return res, err
			}
		}
	}
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		for kind, k := range r.kinds {
			res.Kinds++
			if old, ok := stored[kind]; ok && !needsWrite(old, k) {
				continue
			}
			if err := upsertKind(ctx, tx, k); err != nil {
				return err
			}
			res.Changed++
		}
		for _, x := range raises {
			if err := insertAlert(ctx, tx, alert{Source: x.source, TaskKey: x.key}); err != nil {
				return err
			}
			payload, _ := json.Marshal(map[string]string{"source": x.source})
			if err := s.publisher.Publish(ctx, tx, events.Event{Kind: KindSourceFailing, SubjectKind: SubjectSource,
				SubjectID: uuid.NewSHA1(sc.UserID, []byte(x.source)), OwnerID: sc.UserID, HouseholdID: sc.HouseholdID,
				Visibility: scope.Private, Payload: payload, Origin: "system"}); err != nil {
				return err
			}
			res.Alerted++
		}
		for _, a := range clears {
			if err := deleteAlert(ctx, tx, a.Source); err != nil {
				return err
			}
			res.Cleared++
		}
		if res.Alerted+res.Cleared == 0 && sameStatus(before, srcs) {
			return nil
		}
		return s.publisher.Publish(ctx, tx, events.Event{Kind: KindUpdated, SubjectKind: SubjectMember, SubjectID: sc.UserID,
			OwnerID: sc.UserID, HouseholdID: sc.HouseholdID, Visibility: scope.Private, Origin: "system"})
	})
	return res, err
}

// persistStep: a last success that moved by less is not rewritten (the stale thresholds are hours
// to days; the live read shows the exact time anyway).
const persistStep = time.Hour

// needsWrite reports whether the remembered row must be rewritten: anything about failures changed,
// a subject came or went, or a last success moved by persistStep or more.
func needsWrite(old, k KindHealth) bool {
	eqT := func(x, y *time.Time) bool { return (x == nil) == (y == nil) && (x == nil || x.Equal(*y)) }
	moved := func(x, y *time.Time) bool {
		return (x == nil) != (y == nil) || (x != nil && y.Sub(*x).Abs() >= persistStep)
	}
	if old.Source != k.Source || old.System != k.System || old.Failures != k.Failures || clip(old.LastError) != clip(k.LastError) ||
		!eqT(old.LastFailureAt, k.LastFailureAt) || moved(old.LastSuccessAt, k.LastSuccessAt) || len(old.Subjects) != len(k.Subjects) {
		return true
	}
	for subj, n := range k.Subjects {
		o, ok := old.Subjects[subj]
		if !ok || o.Failures != n.Failures || o.LastError != n.LastError || !eqT(o.LastFailureAt, n.LastFailureAt) ||
			moved(o.LastSuccessAt, n.LastSuccessAt) {
			return true
		}
	}
	return false
}

// sameStatus compares what the page shows of each source (not the exact last-success times).
func sameStatus(a, b []SourceHealth) bool {
	return slices.EqualFunc(a, b, func(x, y SourceHealth) bool {
		return x.Key == y.Key && x.Status == y.Status && x.Failures == y.Failures && x.LastError == y.LastError &&
			x.Accounts == y.Accounts && x.StaleAccounts == y.StaleAccounts && len(x.Kinds) == len(y.Kinds)
	})
}
