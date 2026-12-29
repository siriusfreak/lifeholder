package mail

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	identport "github.com/siriusfreak/lifeholder/internal/identity/port"
	"github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/blob"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// DB is the part of db.DB the services use: scoped transactions only.
type DB interface {
	InScope(ctx context.Context, s scope.Scope, fn func(pgx.Tx) error) error
}

// SystemDB is the fan-out path of the periodic sync.
type SystemDB interface {
	AsSystem(ctx context.Context, reason string, fn func(pgx.Tx) error) error
}

// Inserter enqueues jobs inside a transaction (River client or jobs.Deferred).
type Inserter interface {
	InsertTx(ctx context.Context, tx pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error)
}

// Blobs is the part of the blob store the module uses (raw .eml objects).
type Blobs interface {
	Put(ctx context.Context, r io.Reader, contentType string) (blob.Object, error)
	Get(ctx context.Context, key uuid.UUID) (io.ReadCloser, blob.Object, error)
	Delete(ctx context.Context, key uuid.UUID) error
}

// ---- jobs ----

// SyncAllArgs is the periodic fan-out over linked accounts.
type SyncAllArgs struct{}

// Kind implements river.JobArgs.
func (SyncAllArgs) Kind() string { return "mail.sync_all" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (SyncAllArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 1, UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: 30 * time.Second}}
}

// SyncAccountArgs runs the backfill start or one history sync of an account, in its owner's scope.
type SyncAccountArgs struct {
	jobs.ScopedArgs
	AccountID uuid.UUID `json:"account_id"`
}

// Kind implements river.JobArgs.
func (SyncAccountArgs) Kind() string { return "mail.sync_account" }

// InsertOpts implements river.JobArgsWithInsertOpts: one pending sync per account at a time.
func (SyncAccountArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueLiveGoogle, MaxAttempts: 3,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: []rivertype.JobState{rivertype.JobStateAvailable,
			rivertype.JobStatePending, rivertype.JobStateRunning, rivertype.JobStateScheduled, rivertype.JobStateRetryable}}}
}

// BackfillArgs ingests one page of the backfill; the cursor lives on the account row. After is
// the run's lower bound (unix seconds, = the account's backfill_after when the run started): a
// page of an older run whose bound no longer matches stops, so a restarted backfill (the "load
// data since" date moved earlier) never runs two chains on one cursor. Jobs queued before After
// existed carry 0 and continue. Before (unix seconds, 0 = none) limits a catch-up to the gap
// below what an earlier, finished backfill covered.
type BackfillArgs struct {
	jobs.ScopedArgs
	AccountID uuid.UUID `json:"account_id"`
	Page      int       `json:"page"`
	After     int64     `json:"after,omitempty"`
	Before    int64     `json:"before,omitempty"`
}

// Kind implements river.JobArgs.
func (BackfillArgs) Kind() string { return "mail.backfill" }

// InsertOpts implements river.JobArgsWithInsertOpts: bulk queue, low priority (§9.2).
func (BackfillArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueBulkGoogle, Priority: 4, MaxAttempts: 10, UniqueOpts: river.UniqueOpts{ByArgs: true}}
}

// ExtendHistoryArgs catches an account up after the household's "load data since" date moved
// earlier: it restarts the backfill from the new date when the account's backfill began later.
type ExtendHistoryArgs struct {
	jobs.ScopedArgs
	AccountID uuid.UUID `json:"account_id"`
}

// Kind implements river.JobArgs.
func (ExtendHistoryArgs) Kind() string { return "mail.extend_history" }

// InsertOpts implements river.JobArgsWithInsertOpts: database only (the backfill it queues talks
// to Gmail); one pending per account.
func (ExtendHistoryArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 5,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: []rivertype.JobState{rivertype.JobStateAvailable,
			rivertype.JobStatePending, rivertype.JobStateRunning, rivertype.JobStateScheduled, rivertype.JobStateRetryable}}}
}

// AttachmentArgs turns one PDF attachment into a private document.
type AttachmentArgs struct {
	jobs.ScopedArgs
	AttachmentID uuid.UUID `json:"attachment_id"`
}

// Kind implements river.JobArgs.
func (AttachmentArgs) Kind() string { return "mail.attachment" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (AttachmentArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueBulkGoogle, MaxAttempts: 5, UniqueOpts: river.UniqueOpts{ByArgs: true}}
}

// backfillPageSize is how many message ids one list call returns.
const backfillPageSize = 100

// Syncer ingests Gmail into emails: backfill pages, incremental history, 404 resync.
type Syncer struct {
	db     DB
	tokens *Google
	gmail  GmailFactory
	// provider is emails.provider of what gmail reads (nil: DefaultMailProvider).
	provider func() string
	blobs    Blobs
	pub      events.Publisher
	jobs     Inserter
	start    identport.HistoryStart
	loc      *time.Location
	now      func() time.Time
	logger   *slog.Logger
}

// SyncerDeps are the syncer's ports.
type SyncerDeps struct {
	DB     DB
	Google *Google
	Gmail  GmailFactory
	// Provider names the mailbox Gmail opens (emails.provider); nil = DefaultMailProvider.
	Provider  func() string
	Blobs     Blobs
	Publisher events.Publisher
	Jobs      Inserter
	// HistoryStart is the household's "load data since" date (identity); nothing older is
	// ingested. Nil = identport.DefaultHistoryStart.
	HistoryStart identport.HistoryStart
	// Location is the household's time zone: mail counts from midnight there (nil = the date as
	// given, UTC midnight).
	Location *time.Location
	Now      func() time.Time
	Logger   *slog.Logger
}

// NewSyncer builds the syncer.
func NewSyncer(d SyncerDeps) *Syncer {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.HistoryStart == nil {
		d.HistoryStart = identport.Fixed(identport.DefaultHistoryStart)
	}
	if d.Provider == nil {
		d.Provider = func() string { return DefaultMailProvider }
	}
	return &Syncer{db: d.DB, tokens: d.Google, gmail: d.Gmail, provider: d.Provider, blobs: d.Blobs, pub: d.Publisher,
		jobs: d.Jobs, start: d.HistoryStart, loc: d.Location, now: d.Now, logger: d.Logger}
}

// historyStart is the household's "load data since" date, as the instant its midnight begins in
// the household's time zone (mail carries instants; a UTC midnight would drop the first hours).
func (y *Syncer) historyStart(ctx context.Context, s scope.Scope) (time.Time, error) {
	t, err := y.start.HistoryStart(ctx, s)
	if err != nil {
		return time.Time{}, jobs.Safe("mail: load data since", err)
	}
	return localMidnight(t, y.loc), nil
}

// localMidnight is the start of t's calendar date in loc; nil loc leaves t as it is.
func localMidnight(t time.Time, loc *time.Location) time.Time {
	if loc == nil {
		return t
	}
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, loc)
}

// gmailQuery lists messages received at or after after and, when before is set, before it.
// Gmail's after:/before: take epoch seconds; after: is exclusive, hence the second off.
func gmailQuery(after time.Time, before int64) string {
	q := "after:" + strconv.FormatInt(after.Unix()-1, 10)
	if before > 0 {
		q += " before:" + strconv.FormatInt(before, 10)
	}
	return q
}

// client opens Gmail for acc, or returns nil when the account cannot sync (needs re-auth, no
// Gmail scope, other account now, no mailbox plugin built): those are not job failures.
func (y *Syncer) client(ctx context.Context, s scope.Scope, acc Account) (Gmail, error) {
	ts, err := y.tokens.sourceFor(s, acc, port.CapGmail)
	if errors.Is(err, port.ErrNeedsReauth) || errors.Is(err, port.ErrMissingScope) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	gm, err := y.gmail(ctx, ts)
	if errors.Is(err, ErrNoMailbox) {
		return nil, nil
	}
	return gm, err
}

// loadAccount reads the job's account in the job scope; ok is false when it is gone or replaced.
func (y *Syncer) loadAccount(ctx context.Context, s scope.Scope, id uuid.UUID) (Account, bool, error) {
	acc, err := y.tokens.Status(ctx, s)
	if errors.Is(err, ErrNotFound) {
		return Account{}, false, nil
	}
	if err != nil {
		return Account{}, false, err
	}
	return acc, acc.ID == id, nil
}

// SyncAccount is the per-account step: start the backfill (recording historyId first, §9.2) or
// pull history since the stored history id; a 404 there resyncs from internalDate > last_seen.
func (y *Syncer) SyncAccount(ctx context.Context, s scope.Scope, id uuid.UUID) error {
	acc, ok, err := y.loadAccount(ctx, s, id)
	if err != nil || !ok {
		return err
	}
	gm, err := y.client(ctx, s, acc)
	if err != nil || gm == nil {
		return y.syncFailed(ctx, s, acc, err)
	}
	start, err := y.historyStart(ctx, s)
	if err != nil {
		return err
	}
	if acc.HistoryID == 0 {
		hid, err := gm.Profile(ctx)
		if err != nil {
			return y.syncFailed(ctx, s, acc, err)
		}
		// The backfill reads from the household's "load data since" date.
		return y.db.InScope(ctx, s, func(tx pgx.Tx) error {
			if err := startBackfill(ctx, tx, acc.ID, hid, start); err != nil {
				return err
			}
			_, err := y.jobs.InsertTx(ctx, tx, BackfillArgs{ScopedArgs: jobs.Scoped(s), AccountID: acc.ID, After: start.Unix()}, nil)
			return err
		})
	}

	var ids []string
	newest := acc.HistoryID
	page := ""
	for {
		added, next, hid, err := gm.History(ctx, acc.HistoryID, page)
		if errors.Is(err, ErrHistoryGone) {
			return y.resync(ctx, s, acc, gm, start)
		}
		if err != nil {
			return y.syncFailed(ctx, s, acc, err)
		}
		ids = append(ids, added...)
		newest = max(newest, hid)
		if next == "" {
			break
		}
		page = next
	}
	// History brings whatever changed, including old messages moved back to the inbox: anything
	// received before the "load data since" date is dropped.
	if _, err := y.ingestIDs(ctx, s, acc, gm, ids, jobs.QueueLLMLive, start); err != nil {
		return y.syncFailed(ctx, s, acc, err)
	}
	return y.db.InScope(ctx, s, func(tx pgx.Tx) error { return setSynced(ctx, tx, acc.ID, newest) })
}

// resync recovers from an expired history id: the current history id is taken first, then every
// message newer than the last one stored is ingested (§9.6), oldest first. Gmail lists newest
// first; ingesting in that order would move last_seen past older messages not stored yet, so a
// failure part-way (retried "after last_seen") would lose them. The history id only moves once
// the whole set is in.
func (y *Syncer) resync(ctx context.Context, s scope.Scope, acc Account, gm Gmail, start time.Time) error {
	hid, err := gm.Profile(ctx)
	if err != nil {
		return y.syncFailed(ctx, s, acc, err)
	}
	since := start
	if acc.LastSeenAt != nil {
		since = *acc.LastSeenAt
	} else if acc.BackfillAfter != nil {
		since = *acc.BackfillAfter
	}
	since = maxTime(since, start)
	// Gmail's after: has second resolution and is inclusive enough; known ids are skipped.
	query := gmailQuery(since, 0)
	var ids []string
	page := ""
	for {
		got, next, err := gm.ListMessageIDs(ctx, query, page, backfillPageSize)
		if err != nil {
			return y.syncFailed(ctx, s, acc, err)
		}
		ids = append(ids, got...)
		if next == "" {
			break
		}
		page = next
	}
	slices.Reverse(ids)
	if _, err := y.ingestIDs(ctx, s, acc, gm, ids, jobs.QueueLLMLive, start); err != nil {
		return y.syncFailed(ctx, s, acc, err)
	}
	y.logger.InfoContext(ctx, "mail: history expired, resynced", "account_id", acc.ID, "messages", len(ids))
	return y.db.InScope(ctx, s, func(tx pgx.Tx) error { return setSynced(ctx, tx, acc.ID, hid) })
}

// Backfill ingests one page of the backfill run a and queues the next. A page records its
// progress (and queues the next) only while the account's bound and cursor are still the ones it
// read, so a page of a run restarted meanwhile, or a second chain on the same cursor (pages queued
// before runs carried their bound), stops instead of moving the cursor twice.
func (y *Syncer) Backfill(ctx context.Context, s scope.Scope, a BackfillArgs) error {
	acc, ok, err := y.loadAccount(ctx, s, a.AccountID)
	if err != nil || !ok || acc.BackfillStatus != BackfillRunning || acc.BackfillAfter == nil {
		return err
	}
	bound := *acc.BackfillAfter
	if a.After != 0 && bound.Unix() != a.After {
		return nil // a page of a run that was restarted from another date since
	}
	start, err := y.historyStart(ctx, s)
	if err != nil {
		return err
	}
	if start.After(bound) {
		// The date moved later while the run was going. Messages below it would be dropped, yet
		// the account would record the run's bound as covered and a later move back would find
		// nothing to catch up: the run restarts from the new date instead (known ids are skipped
		// without fetching them).
		return y.db.InScope(ctx, s, func(tx pgx.Tx) error {
			ok, err := rebaseBackfill(ctx, tx, acc.ID, bound, start)
			if err != nil || !ok {
				return err
			}
			_, err = y.jobs.InsertTx(ctx, tx, BackfillArgs{ScopedArgs: jobs.Scoped(s), AccountID: acc.ID,
				After: start.Unix(), Before: a.Before}, nil)
			return err
		})
	}
	gm, err := y.client(ctx, s, acc)
	if err != nil || gm == nil {
		return y.syncFailed(ctx, s, acc, err)
	}
	ids, next, err := gm.ListMessageIDs(ctx, gmailQuery(bound, a.Before), acc.BackfillCursor, backfillPageSize)
	if err != nil {
		return y.syncFailed(ctx, s, acc, err)
	}
	stored, err := y.ingestIDs(ctx, s, acc, gm, ids, jobs.QueueLLMBulk, start)
	if err != nil {
		return y.syncFailed(ctx, s, acc, err)
	}
	return y.db.InScope(ctx, s, func(tx pgx.Tx) error {
		ok, err := advanceBackfill(ctx, tx, acc.ID, bound, acc.BackfillCursor, next, stored)
		if err != nil || !ok || next == "" {
			return err
		}
		// A page queued before runs carried their bound adopts it, so a restart stops this chain.
		_, err = y.jobs.InsertTx(ctx, tx, BackfillArgs{ScopedArgs: jobs.Scoped(s), AccountID: acc.ID, Page: a.Page + 1,
			After: bound.Unix(), Before: a.Before}, nil)
		return err
	})
}

// ExtendHistory catches the account up after the "load data since" date moved earlier. Nothing
// happens when the account never synced (its first backfill starts at the date anyway) or its
// backfill already reaches back far enough. A finished backfill is extended by the gap only; a
// running one restarts from the new date (known messages are skipped, not fetched again).
func (y *Syncer) ExtendHistory(ctx context.Context, s scope.Scope, id uuid.UUID) error {
	acc, ok, err := y.loadAccount(ctx, s, id)
	if err != nil || !ok || acc.HistoryID == 0 || acc.BackfillAfter == nil {
		return err
	}
	start, err := y.historyStart(ctx, s)
	if err != nil {
		return err
	}
	if !acc.BackfillAfter.After(start) {
		return nil
	}
	var before int64
	if acc.BackfillStatus == BackfillDone {
		before = acc.BackfillAfter.Unix() + 1
	}
	y.logger.InfoContext(ctx, "mail: backfill extended to the earlier load-data-since date", "account_id", acc.ID,
		"from", start.Format(time.DateOnly), "gap_only", before != 0)
	return y.db.InScope(ctx, s, func(tx pgx.Tx) error {
		if err := restartBackfill(ctx, tx, acc.ID, start); err != nil {
			return err
		}
		_, err := y.jobs.InsertTx(ctx, tx, BackfillArgs{ScopedArgs: jobs.Scoped(s), AccountID: acc.ID, After: start.Unix(),
			Before: before}, nil)
		return err
	})
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// syncFailed records a content-free error on the account (shown in Settings) and returns err
// for River; a rate limit snoozes instead of failing.
func (y *Syncer) syncFailed(ctx context.Context, s scope.Scope, acc Account, err error) error {
	if err == nil || errors.Is(err, port.ErrNeedsReauth) {
		// Revoked mid-sync: the account is flagged and the banner shows; retrying cannot help.
		return nil
	}
	msg := jobs.Redact(err).Error()
	var rl *jobs.RateLimitError
	if errors.As(err, &rl) {
		msg = "rate limited"
	}
	if ferr := y.db.InScope(ctx, s, func(tx pgx.Tx) error { return setSyncError(ctx, tx, acc.ID, msg) }); ferr != nil {
		y.logger.WarnContext(ctx, "mail: sync error not recorded", "account_id", acc.ID, "error", ferr)
	}
	return jobs.SnoozeOnRateLimit(err, time.Minute)
}

// ingestIDs fetches and stores messages not stored yet, dropping those received before since (the
// "load data since" date); returns how many were new.
func (y *Syncer) ingestIDs(ctx context.Context, s scope.Scope, acc Account, gm Gmail, ids []string, llmQueue string,
	since time.Time) (int, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	var known map[string]bool
	if err := y.db.InScope(ctx, s, func(tx pgx.Tx) error {
		var err error
		known, err = knownGmailIDs(ctx, tx, acc.ID, ids)
		return err
	}); err != nil {
		return 0, err
	}
	stored := 0
	seen := map[string]bool{}
	for _, id := range ids {
		if known[id] || seen[id] {
			continue
		}
		seen[id] = true
		msg, err := gm.GetRaw(ctx, id)
		if errors.Is(err, ErrMessageGone) {
			continue // deleted between list and get
		}
		if err != nil {
			return stored, err
		}
		if msg.InternalAt.Before(since) {
			continue
		}
		created, err := y.ingest(ctx, s, acc, msg, llmQueue)
		if err != nil {
			return stored, err
		}
		if created {
			stored++
		}
	}
	return stored, nil
}

// skippedLabels are never ingested: drafts, sent-only chats, spam and trash.
var skippedLabels = []string{"DRAFT", "SPAM", "TRASH", "CHAT"}

// ingest parses and stores one message: the .eml goes to the blob store, the row and its
// attachments to the database, then classification and PDF hand-over are queued and
// mail.email_received published, all in one transaction.
func (y *Syncer) ingest(ctx context.Context, s scope.Scope, acc Account, m RawMessage, llmQueue string) (bool, error) {
	for _, l := range m.LabelIDs {
		for _, skip := range skippedLabels {
			if l == skip {
				return false, nil
			}
		}
	}
	p, err := parseMessage(m.Raw)
	if err != nil {
		// An unparsable message is stored with headers Gmail gave us only; it still counts.
		y.logger.WarnContext(ctx, "mail: message not parsable", "account_id", acc.ID, "error_class", fmt.Sprintf("%T", err))
		p = parsedMessage{}
	}
	var blobKey *uuid.UUID
	if len(m.Raw) <= blob.MaxSize {
		obj, err := y.blobs.Put(ctx, bytes.NewReader(m.Raw), "message/rfc822")
		if err != nil {
			return false, jobs.Safe("mail: store raw message", err)
		}
		blobKey = &obj.Key
	}
	created := false
	err = y.db.InScope(ctx, s, func(tx pgx.Tx) error {
		id, ok, err := insertEmail(ctx, tx, newEmail{scope: s, provider: y.provider(), accountID: acc.ID, gmailID: m.ID, threadID: m.ThreadID,
			internalAt: m.InternalAt, fromAddr: p.FromAddr, fromName: p.FromName, toAddrs: p.To, subject: p.Subject,
			snippet: snippetOf(p.Text), body: p.Text, labels: nonNil(m.LabelIDs), listUnsubscribe: p.ListUnsubscribe,
			senderVerified: p.SenderVerified, rawBlobKey: blobKey, size: len(m.Raw)})
		if err != nil || !ok {
			return err
		}
		created = true
		if err := storeAttachments(ctx, tx, y.jobs, s, id, p, blobKey != nil); err != nil {
			return err
		}
		if err := bumpLastSeen(ctx, tx, acc.ID, m.InternalAt); err != nil {
			return err
		}
		if _, err := y.jobs.InsertTx(ctx, tx, ClassifyArgs{ScopedArgs: jobs.Scoped(s), EmailID: id},
			&river.InsertOpts{Queue: llmQueue}); err != nil {
			return err
		}
		return publish(ctx, y.pub, tx, KindEmailReceived, SubjectEmail, id, s, scope.Private, "ingest", nil)
	})
	if (err != nil || !created) && blobKey != nil {
		if derr := y.blobs.Delete(context.WithoutCancel(ctx), *blobKey); derr != nil {
			y.logger.WarnContext(ctx, "mail: orphan blob not deleted", "blob_key", *blobKey, "error", derr)
		}
	}
	return created, err
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
