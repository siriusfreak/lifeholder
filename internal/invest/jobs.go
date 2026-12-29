package invest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	fxport "github.com/siriusfreak/lifeholder/internal/fx/port"
	identport "github.com/siriusfreak/lifeholder/internal/identity/port"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// ---- IBKR Flex sync ----

// IBKRSyncArgs syncs one person's Flex statement into an import run. Ids only (§9.2).
type IBKRSyncArgs struct {
	jobs.ScopedArgs
	ConnectionID uuid.UUID `json:"connection_id"`
	// ImportID is the run the UI already shows (manual sync); uuid.Nil = the job creates one.
	ImportID uuid.UUID `json:"import_id"`
}

// Kind implements river.JobArgs.
func (IBKRSyncArgs) Kind() string { return "invest.ibkr_sync" }

// InsertOpts implements river.JobArgsWithInsertOpts. A statement that is still being generated is
// retried by River with backoff (attempts 2..5) after the in-run polls.
func (IBKRSyncArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueBank, MaxAttempts: 5,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: 10 * time.Minute}}
}

// IBKRSyncWorker runs IBKRSyncArgs: it requests the planned date ranges one after another,
// stores each before asking for the next, then reconciles holdings with IBKR's open positions.
type IBKRSyncWorker struct {
	river.WorkerDefaults[IBKRSyncArgs]
	db      DB
	svc     *Service
	flex    FlexFetcher
	history identport.HistoryStart
	logger  *slog.Logger
	// budget is how long a run keeps starting new windows; the rest continues after a snooze.
	budget time.Duration
}

// NewIBKRSyncWorker builds the worker; the history start defaults to identport.DefaultHistoryStart.
// A nil flex reads the ibkr plugin's feed (Service.UseBrokerSources) at every run.
func NewIBKRSyncWorker(db DB, svc *Service, flex FlexFetcher, logger *slog.Logger) *IBKRSyncWorker {
	return &IBKRSyncWorker{db: db, svc: svc, flex: flex, logger: logger,
		history: identport.Fixed(identport.DefaultHistoryStart), budget: 8 * time.Minute}
}

// withFlex is the worker with the feed of this run.
func (w *IBKRSyncWorker) withFlex(f FlexFetcher) *IBKRSyncWorker {
	c := *w
	c.flex = f
	return &c
}

// WithHistoryStart sets where the household's "load data since" date is read (identity port).
func (w *IBKRSyncWorker) WithHistoryStart(h identport.HistoryStart) *IBKRSyncWorker {
	if h != nil {
		w.history = h
	}
	return w
}

// Timeout implements river.Worker: windows are started for budget, each may poll ~3 minutes.
func (w *IBKRSyncWorker) Timeout(*river.Job[IBKRSyncArgs]) time.Duration {
	return w.budget + 6*time.Minute
}

// NextRetry implements river.Worker: IBKR generates big statements in minutes, not seconds.
func (w *IBKRSyncWorker) NextRetry(job *river.Job[IBKRSyncArgs]) time.Time {
	return time.Now().Add(time.Duration(job.Attempt*5) * time.Minute)
}

// continued reports whether this job ran before (a retry, or a snoozed continuation).
func continued(job *river.Job[IBKRSyncArgs]) bool {
	if job.Attempt > 1 {
		return true
	}
	var meta struct {
		Snoozes int `json:"snoozes"`
	}
	_ = json.Unmarshal(job.Metadata, &meta)
	return meta.Snoozes > 0
}

// Work implements river.Worker. When River gives up on the job (cancelled, or the last attempt
// failed in a way sync did not record), the run it opened is closed as failed: otherwise the
// import list would show it "running" for ever.
func (w *IBKRSyncWorker) Work(ctx context.Context, job *river.Job[IBKRSyncArgs]) error {
	importID := job.Args.ImportID
	if w.flex == nil {
		// The ibkr plugin's feed (BrokerSource.Feed); without the plugin the job ends without doing
		// anything, the run it was queued with included (it is closed as failed).
		feed := w.svc.flexFeed()
		if feed == nil {
			w.logger.InfoContext(ctx, "ibkr sync skipped: the ibkr plugin is not enabled", "connection_id", job.Args.ConnectionID)
			if importID != uuid.Nil {
				w.abandon(ctx, importID)
			}
			return nil
		}
		return w.withFlex(feed).Work(ctx, job)
	}
	err := w.sync(ctx, job, &importID)
	if err != nil && importID != uuid.Nil && givesUp(job, err) {
		w.abandon(ctx, importID)
	}
	return err
}

// readFeed reads one response of the feed with the ibkr plugin's reader and merges its statements.
func (w *IBKRSyncWorker) readFeed(data []byte) (FlexReport, error) {
	read := w.svc.flexReader()
	if read == nil {
		return FlexReport{}, fmt.Errorf("%w: no reader of IBKR's statements", ErrBrokerOff)
	}
	sts, err := read(data)
	if err != nil {
		return FlexReport{}, err
	}
	return MergeFlexStatements(sts), nil
}

// abandonWrite bounds the write that closes an abandoned run.
const abandonWrite = 10 * time.Second

// abandon closes the run as failed. ctx is often already done here (River's Timeout fired, the
// most common way a sync ends without recording why), so the write runs detached from its
// cancellation with a short deadline of its own; the scope it carries stays.
func (w *IBKRSyncWorker) abandon(ctx context.Context, importID uuid.UUID) {
	actx, cancel := context.WithTimeout(context.WithoutCancel(ctx), abandonWrite)
	defer cancel()
	if err := jobs.InJobScope(actx, w.db, func(tx pgx.Tx) error {
		return abandonImport(actx, tx, importID, w.svc.clock.Now())
	}); err != nil {
		w.logger.WarnContext(actx, "ibkr sync: closing the abandoned run failed", "import_id", importID, "error", err)
	}
}

// givesUp reports whether River will not run the job again after it returned err.
func givesUp(job *river.Job[IBKRSyncArgs], err error) bool {
	var snooze *rivertype.JobSnoozeError
	if errors.As(err, &snooze) {
		return false
	}
	var cancel *rivertype.JobCancelError
	return errors.As(err, &cancel) || job.Attempt >= job.MaxAttempts
}

// sync is one attempt; it sets *opened to the run it works on as soon as that run exists.
func (w *IBKRSyncWorker) sync(ctx context.Context, job *river.Job[IBKRSyncArgs], opened *uuid.UUID) error {
	started := time.Now()
	sc := job.Args.Scope()
	var conn IBKRConnection
	var sealed string
	var details ImportDetails
	importID := job.Args.ImportID
	err := jobs.InJobScope(ctx, w.db, func(tx pgx.Tx) error {
		var err error
		conn, sealed, err = connectionByID(ctx, tx, job.Args.ConnectionID)
		if err != nil {
			return err
		}
		if importID == uuid.Nil {
			// A scheduled run: retries and continuations of the same job keep the run it opened.
			if importID, err = openIBKRImport(ctx, tx, sc, conn.ID, continued(job)); err != nil {
				return err
			}
		}
		im, err := getImport(ctx, tx, importID)
		if err != nil {
			return err
		}
		details = im.Details
		return finishImport(ctx, tx, importID, importResult{status: ImportRunning, added: im.Added,
			duplicates: im.Duplicates, skipped: im.Skipped}, w.svc.clock.Now())
	})
	if err == nil {
		*opened = importID
	}
	if errors.Is(err, ErrNoIBKR) || errors.Is(err, ErrNotFound) {
		return river.JobCancel(jobs.Safe("ibkr connection or run removed", err))
	}
	if err != nil {
		return err
	}
	if w.svc.sealer == nil {
		return w.fail(ctx, sc, conn, importID, IBKRError, "sealer_missing", river.JobCancel(ErrNoSealer))
	}
	token, err := w.svc.sealer.Open(sealed, tokenAD(conn.ID, conn.OwnerID))
	if err != nil {
		return w.fail(ctx, sc, conn, importID, IBKRNeedsToken, "token_unreadable", river.JobCancel(jobs.Safe("open ibkr token", err)))
	}
	hs, err := w.history.HistoryStart(ctx, sc)
	if err != nil {
		return jobs.Safe("read history start", err)
	}
	// The covered range belongs to the connection, not to an account: when its query starts
	// returning another account (linked to the login later, or added to the query), that account's
	// days before the range were never asked for, so the connection starts over from history_start.
	hadCoverage := conn.CoveredFrom != nil
	windows := planWindows(hs, conn.CoveredFrom, conn.CoveredTo, w.svc.clock.Now())
	last := job.Attempt >= job.MaxAttempts
	snaps := map[string]map[time.Time]HoldingSnapshot{} // by account ref, then day
	accounts := map[string]Account{}
	latestUnavailable := false
	for i, win := range windows {
		if i > 0 && time.Since(started) > w.budget {
			// Everything so far is stored and covered; the next run plans from there.
			return river.JobSnooze(10 * time.Second)
		}
		final := i == len(windows)-1
		data, ferr := w.flex.Fetch(ctx, string(token), conn.QueryID, win)
		var fe *FlexError
		if ferr != nil {
			w.noteFlexError(ctx, job, conn, importID, &details, win, ferr)
		}
		switch {
		case errors.As(ferr, &fe) && fe.TokenProblem():
			return w.fail(ctx, sc, conn, importID, IBKRNeedsToken, "token_invalid", river.JobCancel(jobs.Safe(flexMsg("ibkr token rejected", ferr), ferr)))
		case errors.As(ferr, &fe) && fe.QueryProblem():
			return w.fail(ctx, sc, conn, importID, IBKRError, "query_invalid", river.JobCancel(jobs.Safe(flexMsg("ibkr query rejected", ferr), ferr)))
		case errors.As(ferr, &fe) && fe.NotAvailable():
			// Days before the account existed: nothing to import there. Coverage moves on, except
			// for the most recent range, which the next sync must ask for again.
			details.Windows++
			details.Unavailable++
			if final {
				latestUnavailable = true
				continue
			}
			if err := jobs.InJobScope(ctx, w.db, func(tx pgx.Tx) error {
				if err := progressImport(ctx, tx, importID, importResult{}, details, nil); err != nil {
					return err
				}
				return extendCoverage(ctx, tx, conn.ID, win.From, win.To)
			}); err != nil {
				return err
			}
			continue
		case errors.Is(ferr, ErrFlexPending) && last:
			return w.fail(ctx, sc, conn, importID, IBKRActive, "statement_pending", jobs.Safe("ibkr statement not ready", ferr))
		case ferr != nil && last:
			return w.fail(ctx, sc, conn, importID, IBKRError, "ibkr_unavailable", jobs.Safe(flexMsg("ibkr flex failed", ferr), ferr))
		case ferr != nil:
			// Pending or a transient HTTP problem: the run stays "running" and River retries;
			// the windows already stored are not asked for again.
			return jobs.Safe(flexMsg("ibkr flex failed", ferr), ferr)
		}
		report, perr := w.readFeed(data)
		if perr != nil {
			code := "bad_file"
			switch {
			case errors.Is(perr, ErrBaseCurrency):
				code = "base_currency_not_eur"
			case errors.Is(perr, ErrMissingFX):
				code = "fx_rate_missing"
			}
			return w.fail(ctx, sc, conn, importID, IBKRError, code, river.JobCancel(jobs.Safe("ibkr statement unreadable", perr)))
		}
		details.Windows++
		details.addStats(report.Stats)
		for ref, ss := range report.Holdings {
			if snaps[ref] == nil {
				snaps[ref] = map[time.Time]HoldingSnapshot{}
			}
			for _, sn := range ss {
				snaps[ref][sn.Day] = sn
			}
		}
		// Accounts in a fixed order: two connections that share accounts lock them alike.
		batches := slices.Clone(report.Batches)
		slices.SortFunc(batches, func(a, b Batch) int { return strings.Compare(a.AccountRef, b.AccountRef) })
		newAccount := false
		if err := jobs.InJobScope(ctx, w.db, func(tx pgx.Tx) error {
			// All the owner's IBKR accounts in id order before any one of them (as every other
			// path does): two connections, or a lot edit, never wait on each other in a cycle.
			if err := lockIBKRAccounts(ctx, tx); err != nil {
				return err
			}
			var total importResult
			refs := make([]string, 0, len(batches))
			for _, b := range batches {
				a, err := w.account(ctx, tx, sc, b.AccountRef)
				if err != nil {
					return err
				}
				accounts[b.AccountRef] = a
				refs = append(refs, b.AccountRef)
				r, err := w.svc.apply(ctx, tx, sc, a, b, importID, SourceIBKR, nil, "ingest")
				if err != nil {
					return err
				}
				total.added, total.duplicates, total.skipped = total.added+r.added, total.duplicates+r.duplicates, total.skipped+r.skipped
			}
			added, err := addAccountRefs(ctx, tx, conn.ID, refs)
			if err != nil {
				return err
			}
			if err := extendCoverage(ctx, tx, conn.ID, win.From, win.To); err != nil {
				return err
			}
			if hadCoverage && len(added) > 0 {
				newAccount = true
				details.Notice = "new_account"
				if err := resetCoverage(ctx, tx, conn.ID); err != nil {
					return err
				}
			}
			// IBKR runs stay private while they run: one may cover several accounts (finish decides).
			return progressImport(ctx, tx, importID, total, details, nil)
		}); err != nil {
			return err
		}
		if newAccount {
			// Everything stored so far stays; the continuation re-plans from history_start.
			return river.JobSnooze(10 * time.Second)
		}
	}
	now := w.svc.clock.Now()
	// The first day any account of the query had a statement in this run.
	var firstDay time.Time
	for _, byDay := range snaps {
		for d := range byDay {
			if firstDay.IsZero() || d.Before(firstDay) {
				firstDay = d
			}
		}
	}
	unchecked := false
	for ref := range accounts {
		if len(snaps[ref]) == 0 {
			unchecked = true // the query has no Open Positions section
		}
	}
	return jobs.InJobScope(ctx, w.db, func(tx pgx.Tx) error {
		if err := lockIBKRAccounts(ctx, tx); err != nil {
			return err
		}
		refs := make([]string, 0, len(snaps))
		for ref := range snaps {
			refs = append(refs, ref)
		}
		slices.Sort(refs)
		// Each account is reconciled against its own Open Positions: holdings are never netted
		// across accounts (an internal transfer is out on one and in on the other).
		for _, ref := range refs {
			byDay := snaps[ref]
			a, ok := accounts[ref]
			if !ok {
				continue
			}
			ss := make([]HoldingSnapshot, 0, len(byDay))
			for _, sn := range byDay {
				ss = append(ss, sn)
			}
			sort.Slice(ss, func(i, j int) bool { return ss[i].Day.Before(ss[j].Day) })
			// Only today's picture of the account may change holdings: not when IBKR had no
			// statement for the latest range, nor when the newest list is older than that range
			// (a backfilled year) or could not be read completely.
			newest := ss[len(ss)-1]
			if latestUnavailable || newest.Unreadable || newest.Day.Before(windows[len(windows)-1].From) {
				unchecked = true
				continue
			}
			// An account whose statements begin well after another account's of the same query
			// did not exist (or was not in the query) before: what it holds on its first day
			// arrived then, not at IBKR's carried-over open date (a move from a sibling account).
			lateStart := ss[0].Day.After(addDays(firstDay, lateStartSlack))
			readable := make([]HoldingSnapshot, 0, len(ss))
			for _, sn := range ss {
				if !sn.Unreadable {
					readable = append(readable, sn)
				}
			}
			n, err := w.svc.reconcile(ctx, tx, sc, a, readable, lateStart, importID)
			if err != nil {
				return err
			}
			details.Reconciled += n
			if n > 0 {
				details.account(ref).Reconciled += n
			}
		}
		// Transfers between the owner's IBKR accounts (this connection's or another's).
		if _, err := w.svc.syncInternal(ctx, tx, sc, "ingest"); err != nil {
			return err
		}
		im, err := getImport(ctx, tx, importID)
		if err != nil {
			return err
		}
		status, code := IBKRActive, ""
		switch {
		case latestUnavailable:
			details.Notice, status, code = "statement_unavailable", IBKRError, "statement_unavailable"
		case unchecked && !latestUnavailable:
			details.Notice = "positions_unchecked"
		case im.Added == 0 && details.Reconciled == 0 && details.Trades.Read+details.Cash.Read+details.Corporate.Read == 0:
			details.Notice = "no_activity"
		default:
			details.Notice = ""
		}
		if err := progressImport(ctx, tx, importID, importResult{}, details, nil); err != nil {
			return err
		}
		var synced *time.Time
		if !latestUnavailable {
			synced = &now
		}
		if err := setConnectionState(ctx, tx, conn.ID, status, code, synced); err != nil {
			return err
		}
		if err := w.svc.publish(ctx, tx, KindConnectionUpdated, SubjectIBKR, conn.ID, sc.UserID, sc.HouseholdID, scope.Private, "ingest", nil); err != nil {
			return err
		}
		r := importResult{status: ImportDone, added: im.Added, duplicates: im.Duplicates, skipped: im.Skipped, errorCode: code}
		// A run of exactly one account belongs to it (and is shared with it); a run over several
		// accounts stays private, so a shared account never shows the counts of a private one.
		if len(details.Accounts) == 1 {
			if a, err := ensureIBKRAccount(ctx, tx, details.Accounts[0].Ref); err == nil {
				r.account = &a
			}
		}
		return w.svc.finish(ctx, tx, sc, importID, scope.Private, r, "ingest")
	})
}

// ensureIBKRAccount reads the caller's IBKR account with that number.
func ensureIBKRAccount(ctx context.Context, tx pgx.Tx, ref string) (Account, error) {
	return scanAccount(tx.QueryRow(ctx, `SELECT `+accountColumns+` FROM broker_accounts a
		WHERE a.owner_id = lh_user_id() AND a.broker = 'ibkr' AND a.account_ref = $1`, ref))
}

// account returns (creating on first sight) the caller's IBKR account with that number.
func (w *IBKRSyncWorker) account(ctx context.Context, tx pgx.Tx, sc scope.Scope, ref string) (Account, error) {
	a, created, err := ensureAccount(ctx, tx, sc, newAccount{broker: BrokerIBKR, ref: ref, label: "IBKR " + ref, domestic: false})
	if err != nil || !created {
		return a, err
	}
	return a, w.svc.publish(ctx, tx, KindAccountUpdated, SubjectAccount, a.ID, a.OwnerID, a.HouseholdID, a.Visibility, "ingest", nil)
}

// fail records a failed run and the connection state, then returns ret to River.
func (w *IBKRSyncWorker) fail(ctx context.Context, sc scope.Scope, conn IBKRConnection, importID uuid.UUID,
	status IBKRStatus, code string, ret error) error {
	err := jobs.InJobScope(ctx, w.db, func(tx pgx.Tx) error {
		if err := setConnectionState(ctx, tx, conn.ID, status, code, nil); err != nil {
			return err
		}
		if err := w.svc.publish(ctx, tx, KindConnectionUpdated, SubjectIBKR, conn.ID, sc.UserID, sc.HouseholdID, scope.Private, "ingest", nil); err != nil {
			return err
		}
		// Windows stored before the failure stay imported; the run keeps their counts.
		r := importResult{status: ImportFailed, errorCode: code}
		if im, err := getImport(ctx, tx, importID); err == nil {
			r.added, r.duplicates, r.skipped = im.Added, im.Duplicates, im.Skipped
		}
		return w.svc.finish(ctx, tx, sc, importID, scope.Private, r, "ingest")
	})
	if err != nil {
		return errors.Join(ret, err)
	}
	w.logger.WarnContext(ctx, "ibkr sync failed", "connection_id", conn.ID, "code", code)
	return ret
}

// flexMsg adds IBKR's call and code to a job error's message («ibkr flex failed: GetStatement
// 1017»): both are content-free, so River stores them and system_status shows them.
func flexMsg(msg string, err error) string {
	var fe *FlexError
	if errors.As(err, &fe) {
		return msg + ": " + fe.Class()
	}
	return msg
}

// noteFlexError logs one failed Flex call of a run with what IBKR answered and keeps it in the
// run's details, so a failing sync says why while River still retries it. The token and the
// reference code are in no error of the client, so nothing secret reaches the log.
func (w *IBKRSyncWorker) noteFlexError(ctx context.Context, job *river.Job[IBKRSyncArgs], conn IBKRConnection,
	importID uuid.UUID, details *ImportDetails, win FlexRange, err error) {
	window := ""
	if !win.IsZero() {
		window = win.From.Format(time.DateOnly) + ".." + win.To.Format(time.DateOnly)
	}
	attrs := []any{"connection_id", conn.ID, "import_id", importID, "job_id", job.ID, "attempt", job.Attempt,
		"window", window}
	var fe *FlexError
	if !errors.As(err, &fe) {
		// A transport problem (timeout, TLS, DNS): its class only.
		w.logger.WarnContext(ctx, "ibkr flex call failed", append(attrs, "error", jobs.Redact(err).Error())...)
		return
	}
	if fe.NotAvailable() {
		return // days before the account existed: an ordinary answer
	}
	w.logger.WarnContext(ctx, "ibkr flex error", append(attrs, "op", fe.Op, "code", fe.Code, "message", fe.Message)...)
	details.FlexError = &FlexIssue{Op: fe.Op, Code: fe.Code, Message: fe.Message,
		At: w.svc.clock.Now().UTC().Format(time.RFC3339), Window: window, Attempt: job.Attempt}
	if werr := jobs.InJobScope(ctx, w.db, func(tx pgx.Tx) error {
		return setImportDetails(ctx, tx, importID, *details)
	}); werr != nil {
		w.logger.WarnContext(ctx, "ibkr sync: storing the flex error failed", "import_id", importID, "error", jobs.Redact(werr).Error())
	}
}

// SystemDB is the part of db.DB the fan-out needs.
type SystemDB interface {
	AsSystem(ctx context.Context, reason string, fn func(pgx.Tx) error) error
}

// IBKRDailyArgs is the periodic job: one IBKRSyncArgs per active connection.
type IBKRDailyArgs struct{}

// Kind implements river.JobArgs.
func (IBKRDailyArgs) Kind() string { return "invest.ibkr_daily" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (IBKRDailyArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 3,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: time.Hour}}
}

// IBKRDailyWorker enumerates connections on the system path (ids only) and queues one sync per
// connection in its owner's scope.
type IBKRDailyWorker struct {
	river.WorkerDefaults[IBKRDailyArgs]
	db  SystemDB
	ins jobs.ManyInserter
	// on reports whether the ibkr plugin brings its feed; nil = always (tests).
	on func() bool
}

// WithEnabled makes the fan-out queue nothing while on answers false (the ibkr plugin is off).
func (w *IBKRDailyWorker) WithEnabled(on func() bool) *IBKRDailyWorker {
	w.on = on
	return w
}

// NewIBKRDailyWorker builds the worker.
func NewIBKRDailyWorker(db SystemDB, ins jobs.ManyInserter) *IBKRDailyWorker {
	return &IBKRDailyWorker{db: db, ins: ins}
}

// Work implements river.Worker.
func (w *IBKRDailyWorker) Work(ctx context.Context, _ *river.Job[IBKRDailyArgs]) error {
	if w.on != nil && !w.on() {
		return nil
	}
	_, err := jobs.FanOut(ctx, w.db, w.ins, "invest: daily IBKR Flex sync per connection",
		`SELECT id, owner_id, household_id FROM ibkr_connections WHERE status <> 'needs_token'`,
		func(t jobs.Target) (river.JobArgs, *river.InsertOpts) {
			return IBKRSyncArgs{ScopedArgs: jobs.Scoped(t.Scope), ConnectionID: t.ID}, nil
		})
	return err
}

// DailyAt is a river.PeriodicSchedule firing once a day at a wall-clock time in loc.
type DailyAt struct {
	Hour, Minute int
	Loc          *time.Location
}

// Next implements river.PeriodicSchedule.
func (d DailyAt) Next(current time.Time) time.Time {
	t := current.In(d.Loc)
	next := time.Date(t.Year(), t.Month(), t.Day(), d.Hour, d.Minute, 0, 0, d.Loc)
	if !next.After(t) {
		next = time.Date(t.Year(), t.Month(), t.Day()+1, d.Hour, d.Minute, 0, 0, d.Loc)
	}
	return next
}

// PeriodicIBKR is the daily sync (06:05 Europe/Berlin by default): IBKR has the previous day's
// statement ready by then.
func PeriodicIBKR(at DailyAt) *river.PeriodicJob {
	if at.Loc == nil {
		at.Loc = time.UTC
	}
	return river.NewPeriodicJob(at,
		func() (river.JobArgs, *river.InsertOpts) { return IBKRDailyArgs{}, nil }, nil)
}

// ---- broker PDF extraction ----

// PDFArgs extracts one uploaded broker PDF into its import run.
type PDFArgs struct {
	jobs.ScopedArgs
	ImportID uuid.UUID `json:"import_id"`
}

// Kind implements river.JobArgs.
func (PDFArgs) Kind() string { return "invest.pdf_extract" }

// InsertOpts implements river.JobArgsWithInsertOpts: the live LLM queue, a user waits for it.
func (PDFArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueLLMLive, MaxAttempts: 4, UniqueOpts: river.UniqueOpts{ByArgs: true}}
}

// PDFWorker runs PDFArgs.
type PDFWorker struct {
	river.WorkerDefaults[PDFArgs]
	db        DB
	svc       *Service
	extractor Extractor
	logger    *slog.Logger
}

// NewPDFWorker builds the worker.
func NewPDFWorker(db DB, svc *Service, ex Extractor, logger *slog.Logger) *PDFWorker {
	return &PDFWorker{db: db, svc: svc, extractor: ex, logger: logger}
}

// Timeout implements river.Worker.
func (w *PDFWorker) Timeout(*river.Job[PDFArgs]) time.Duration { return 5 * time.Minute }

// Work implements river.Worker.
func (w *PDFWorker) Work(ctx context.Context, job *river.Job[PDFArgs]) error {
	sc := job.Args.Scope()
	var im Import
	var acct Account
	err := jobs.InJobScope(ctx, w.db, func(tx pgx.Tx) error {
		var err error
		if im, err = getImport(ctx, tx, job.Args.ImportID); err != nil {
			return err
		}
		if im.Status == ImportDone || im.AccountID == nil || im.DocumentID == nil {
			return nil
		}
		if acct, err = getAccount(ctx, tx, *im.AccountID, false); err != nil {
			return err
		}
		return finishImport(ctx, tx, im.ID, importResult{status: ImportRunning}, w.svc.clock.Now())
	})
	if errors.Is(err, ErrNotFound) {
		return river.JobCancel(jobs.Safe("import not found", err))
	}
	if err != nil {
		return err
	}
	if im.Status == ImportDone || im.AccountID == nil || im.DocumentID == nil {
		return nil
	}
	fail := func(code string, cause error, permanent bool) error {
		safe := jobs.Safe("broker pdf import failed", cause)
		if !permanent && job.Attempt < job.MaxAttempts {
			return safe
		}
		ferr := jobs.InJobScope(ctx, w.db, func(tx pgx.Tx) error {
			return w.svc.finish(ctx, tx, sc, im.ID, im.Visibility, importResult{status: ImportFailed, errorCode: code}, "system")
		})
		if ferr != nil {
			return errors.Join(safe, ferr)
		}
		return river.JobCancel(safe)
	}
	if w.extractor == nil || w.svc.docs == nil {
		return fail("extraction_unavailable", ErrNoDocument, true)
	}
	data, mime, err := w.svc.docs.OpenBrokerFile(ctx, sc, *im.DocumentID)
	if err != nil {
		return fail("document_missing", err, errors.Is(err, ErrNotFound))
	}
	if acct.Broker == BrokerEquatePlus {
		read, err := w.svc.planReader(BrokerEquatePlus)
		if err != nil {
			// Queued before the equateplus plugin was disabled.
			return fail("extraction_unavailable", err, true)
		}
		return w.workEquatePlus(ctx, sc, im, acct, read, data, mime, fail)
	}
	res, err := w.extractor.Extract(ctx, llm.ExtractRequest{
		Task: PDFExtractionTask, Instructions: pdfInstructions(acct.Broker), Schema: PDFSchema,
		Attachments: []llm.Attachment{{MIMEType: mime, Data: data}},
		// Broker statements are private financial data: never to the fallback provider.
		Policy: llm.Policy{AllowFallback: false},
	})
	if errors.Is(err, llm.ErrBudgetExceeded) {
		return river.JobSnooze(time.Hour)
	}
	if err != nil {
		var verr *llm.ValidationError
		return fail("extraction_failed", err, errors.Is(err, llm.ErrRefused) || errors.As(err, &verr))
	}
	batch, stmt, err := ParsePDFExtraction(res.JSON, acct.Broker, *im.DocumentID)
	if err != nil {
		return fail("bad_file", err, true)
	}
	return jobs.InJobScope(ctx, w.db, func(tx pgx.Tx) error {
		a, err := getAccount(ctx, tx, acct.ID, true)
		if err != nil {
			return err
		}
		r, err := w.svc.apply(ctx, tx, sc, a, batch, im.ID, SourcePDF, im.DocumentID, "ingest")
		if err != nil {
			return err
		}
		if stmt != nil {
			if err := upsertTaxStatement(ctx, tx, sc, a, *stmt, im.DocumentID); err != nil {
				return err
			}
			var id uuid.UUID
			if err := tx.QueryRow(ctx, `SELECT id FROM broker_tax_statements WHERE account_id = $1 AND year = $2`, a.ID, stmt.Year).Scan(&id); err != nil {
				return err
			}
			if err := w.svc.publish(ctx, tx, KindTaxStatementStored, SubjectTaxStatement, id, a.OwnerID, a.HouseholdID, a.Visibility, "ingest", nil); err != nil {
				return err
			}
			r.added++
		}
		r.status, r.account = ImportDone, &a
		return w.svc.finish(ctx, tx, sc, im.ID, a.Visibility, r, "ingest")
	})
}

// workEquatePlus reads an EquatePlus release or sale confirmation (equateplus_pdf v1) into vest
// lots and sales of the account, converted with the ECB rates of their days.
func (w *PDFWorker) workEquatePlus(ctx context.Context, sc scope.Scope, im Import, acct Account, read PlanReader, data []byte,
	mime string, fail func(code string, cause error, permanent bool) error) error {
	task := read.Extraction()
	res, err := w.extractor.Extract(ctx, llm.ExtractRequest{
		Task: task.Task, Instructions: task.Instructions, Schema: task.Schema,
		Attachments: []llm.Attachment{{MIMEType: mime, Data: data}},
		// Share plan statements are private financial data: never to the fallback provider.
		Policy: llm.Policy{AllowFallback: false},
	})
	if errors.Is(err, llm.ErrBudgetExceeded) {
		return river.JobSnooze(time.Hour)
	}
	if err != nil {
		var verr *llm.ValidationError
		return fail("extraction_failed", err, errors.Is(err, llm.ErrRefused) || errors.As(err, &verr))
	}
	var isin string
	if err := jobs.InJobScope(ctx, w.db, func(tx pgx.Tx) error {
		var err error
		isin, err = accountISIN(ctx, tx, acct.ID)
		return err
	}); err != nil {
		return err
	}
	file, err := read.ReadExtraction(res.JSON, *im.DocumentID, isin)
	if err != nil {
		return fail("bad_file", err, true)
	}
	var rates fxport.Table
	if ccys := file.Currencies(); len(ccys) > 0 {
		from, to := file.Span()
		if rates, err = fxport.Load(ctx, w.svc.fx, sc, ccys, from, to); err != nil {
			return err
		}
	}
	batch, noRate := EquatePlusBatch(file, rates)
	if len(batch.Events) == 0 && noRate > 0 {
		return fail("fx_missing", fmt.Errorf("%w: no ECB rate", ErrBadFile), true)
	}
	return jobs.InJobScope(ctx, w.db, func(tx pgx.Tx) error {
		a, err := getAccount(ctx, tx, acct.ID, true)
		if err != nil {
			return err
		}
		r, err := w.svc.apply(ctx, tx, sc, a, batch, im.ID, SourcePDF, im.DocumentID, "ingest")
		if err != nil {
			return err
		}
		r.status, r.account = ImportDone, &a
		return w.svc.finish(ctx, tx, sc, im.ID, a.Visibility, r, "ingest")
	})
}
