package mail

import (
	"context"
	"slices"
	"sort"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func (f *fixture) gmailIDs(t *testing.T, s scope.Scope) []string {
	t.Helper()
	var out []string
	err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		rows, err := tx.Query(context.Background(), `SELECT gmail_id FROM emails`)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(out)
	return out
}

// classifyQueues lists the queues classification jobs were enqueued on.
func (f *fixture) classifyQueues() []string {
	f.jobs.mu.Lock()
	defer f.jobs.mu.Unlock()
	var out []string
	for i, a := range f.jobs.args {
		if _, ok := a.(ClassifyArgs); ok && f.jobs.opts[i] != nil {
			out = append(out, f.jobs.opts[i].Queue)
		}
	}
	return out
}

func (f *fixture) account(t *testing.T, s scope.Scope) Account {
	t.Helper()
	acc, err := f.g.Status(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	return acc
}

func TestSync(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	acc := f.mustLink(t, f.hh.A, "sub-a", port.CapGmail)
	day := 24 * time.Hour
	f.google.addMessage("a001", t0.Add(-40*day), []string{"INBOX"}, rawMail("old@shop.example", "Too old", "x"))
	f.google.addMessage("a002", t0.Add(-2*day), []string{"INBOX"}, rawMail("erika_muster@gmail.com", "Привет", "Как дела?"))
	f.google.addMessage("a003", t0.Add(-1*day), []string{"INBOX", "CATEGORY_UPDATES"},
		rawMailWithPDF("Vodafone <rechnung@vodafone.de>", "Ihre Rechnung", "<p>Betrag 39,99 €</p>"))
	f.google.addMessage("a004", t0.Add(-1*day), []string{"DRAFT"}, rawMail("me@example.com", "Entwurf", "draft"))
	f.jobs.reset()

	// First sync: the history id is recorded before the backfill starts (§9.2).
	if err := f.syncer.SyncAccount(ctx, f.hh.A, acc.ID); err != nil {
		t.Fatal(err)
	}
	acc = f.account(t, f.hh.A)
	if acc.HistoryID != 1004 || acc.BackfillStatus != BackfillRunning || acc.BackfillAfter == nil ||
		!acc.BackfillAfter.Equal(t0.AddDate(0, 0, -30)) {
		t.Fatalf("after start: %+v", acc)
	}
	bf := jobsOf[BackfillArgs](f.jobs)
	if len(bf) != 1 || bf[0].AccountID != acc.ID || bf[0].Page != 0 || bf[0].After != t0.AddDate(0, 0, -30).Unix() {
		t.Fatalf("backfill jobs = %+v", bf)
	}

	// Backfill: the "load data since" date keeps a001 out, drafts are skipped.
	f.jobs.reset()
	if err := f.syncer.Backfill(ctx, f.hh.A, bf[0]); err != nil {
		t.Fatal(err)
	}
	if got := f.gmailIDs(t, f.hh.A); !slices.Equal(got, []string{"a002", "a003"}) {
		t.Fatalf("stored = %v", got)
	}
	acc = f.account(t, f.hh.A)
	if acc.BackfillStatus != BackfillDone || acc.BackfillCount != 2 || acc.LastSeenAt == nil || !acc.LastSeenAt.Equal(t0.Add(-day)) {
		t.Fatalf("after backfill: %+v", acc)
	}
	if q := f.classifyQueues(); !slices.Equal(q, []string{jobs.QueueLLMBulk, jobs.QueueLLMBulk}) {
		t.Fatalf("backfill classification queues = %v", q)
	}
	if att := jobsOf[AttachmentArgs](f.jobs); len(att) != 1 {
		t.Fatalf("attachment jobs = %+v", att)
	}
	if n := f.blobs.Len(); n != 2 {
		t.Fatalf("raw messages stored = %d", n)
	}
	if got := f.eventKinds(t, f.hh.A); slices.Index(got, KindEmailReceived) < 0 {
		t.Fatalf("events = %v", got)
	}
	if got := f.eventKinds(t, f.hh.B); len(got) != 0 {
		t.Fatalf("spouse sees mail events: %v", got)
	}

	// Incremental: history since the recorded id brings the new message only.
	f.jobs.reset()
	f.google.addMessage("a005", t0.Add(-time.Hour), []string{"INBOX"}, rawMail("shop@zalando.de", "Bestellung", "ok"))
	if err := f.syncer.SyncAccount(ctx, f.hh.A, acc.ID); err != nil {
		t.Fatal(err)
	}
	if got := f.gmailIDs(t, f.hh.A); !slices.Equal(got, []string{"a002", "a003", "a005"}) {
		t.Fatalf("after history = %v", got)
	}
	if acc = f.account(t, f.hh.A); acc.HistoryID != 1005 {
		t.Fatalf("history id = %d", acc.HistoryID)
	}
	if q := f.classifyQueues(); !slices.Equal(q, []string{jobs.QueueLLMLive}) {
		t.Fatalf("live classification queues = %v", q)
	}

	// History 404: resync from internalDate > last_seen, then continue from the current id.
	f.google.mu.Lock()
	f.google.historyGone = true
	f.google.calls = nil
	f.google.mu.Unlock()
	f.google.addMessage("a006", t0, []string{"INBOX"}, rawMail("news@bahn.de", "Angebot", "-25 %"))
	if err := f.syncer.SyncAccount(ctx, f.hh.A, acc.ID); err != nil {
		t.Fatal(err)
	}
	if got := f.gmailIDs(t, f.hh.A); !slices.Equal(got, []string{"a002", "a003", "a005", "a006"}) {
		t.Fatalf("after resync = %v", got)
	}
	acc = f.account(t, f.hh.A)
	if acc.HistoryID != 1006 {
		t.Fatalf("history id after resync = %d", acc.HistoryID)
	}
	wantQuery := "list after:" + strconv.FormatInt(t0.Add(-time.Hour).Unix()-1, 10)
	if !slices.Contains(f.google.calls, wantQuery) {
		t.Fatalf("resync query: calls = %v, want %q", f.google.calls, wantQuery)
	}

	// Running again stores nothing twice.
	f.google.historyGone = false
	if err := f.syncer.SyncAccount(ctx, f.hh.A, acc.ID); err != nil {
		t.Fatal(err)
	}
	if got := f.gmailIDs(t, f.hh.A); len(got) != 4 {
		t.Fatalf("duplicates: %v", got)
	}

	// A resync that fails part-way loses nothing: oldest first, so the retry "after last_seen"
	// still covers every message not stored yet.
	f.google.mu.Lock()
	f.google.historyGone, f.google.failGet = true, "a008"
	f.google.mu.Unlock()
	for i, id := range []string{"a007", "a008", "a009"} {
		f.google.addMessage(id, t0.Add(time.Duration(i+1)*time.Minute), []string{"INBOX"}, rawMail("shop@zalando.de", id, "x"))
	}
	if err := f.syncer.SyncAccount(ctx, f.hh.A, acc.ID); err == nil {
		t.Fatal("resync with a failing message reported success")
	}
	if got := f.gmailIDs(t, f.hh.A); !slices.Equal(got, []string{"a002", "a003", "a005", "a006", "a007"}) {
		t.Fatalf("after failed resync = %v, want the older message only", got)
	}
	if f.account(t, f.hh.A).HistoryID != acc.HistoryID {
		t.Fatal("history id moved although the resync failed")
	}
	f.google.mu.Lock()
	f.google.failGet = ""
	f.google.mu.Unlock()
	if err := f.syncer.SyncAccount(ctx, f.hh.A, acc.ID); err != nil {
		t.Fatal(err)
	}
	if got := f.gmailIDs(t, f.hh.A); !slices.Equal(got, []string{"a002", "a003", "a005", "a006", "a007", "a008", "a009"}) {
		t.Fatalf("after retried resync = %v", got)
	}
	// The spouse sees none of it.
	if got := f.gmailIDs(t, f.hh.B); len(got) != 0 {
		t.Fatalf("spouse sees %v", got)
	}
}

func TestSyncSkipsUnusableAccounts(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	acc := f.mustLink(t, f.hh.A, "sub-a", port.CapGmail)
	f.google.revoked["rt-sub-a"] = true
	if err := f.syncer.SyncAccount(ctx, f.hh.A, acc.ID); err != nil {
		t.Fatalf("revoked grant: %v", err)
	}
	if st := f.account(t, f.hh.A); st.Status != AccountNeedsReauth {
		t.Fatalf("status = %s", st.Status)
	}
	// Later runs are quiet no-ops until the user reconnects.
	f.google.calls = nil
	if err := f.syncer.SyncAccount(ctx, f.hh.A, acc.ID); err != nil || len(f.google.calls) != 0 {
		t.Fatalf("needs_reauth sync: %v calls=%v", err, f.google.calls)
	}
	// A job for an account that is not the scope's is ignored.
	if err := f.syncer.SyncAccount(ctx, f.hh.B, acc.ID); err != nil {
		t.Fatalf("foreign account: %v", err)
	}
}

// fakeSink records documents created from attachments.
type fakeSink struct {
	got []MailDocument
	id  uuid.UUID
}

func (s *fakeSink) UploadFromMail(_ context.Context, _ scope.Scope, d MailDocument) (uuid.UUID, error) {
	s.got = append(s.got, d)
	return s.id, nil
}

func TestAttachmentWorker(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	acc := f.mustLink(t, f.hh.A, "sub-a", port.CapGmail)
	email := f.ingest(t, f.hh.A, acc, "b001", rawMailWithPDF("rechnung@vodafone.de", "Rechnung", "<p>x</p>"))
	att := jobsOf[AttachmentArgs](f.jobs)
	if len(att) != 1 {
		t.Fatalf("attachment jobs = %v", att)
	}
	// A real document row so the FK holds.
	var docID uuid.UUID
	if err := f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `INSERT INTO documents (owner_id, household_id, blob_key, sha256, mime_type, size_bytes, filename, title, source)
			VALUES ($1, $2, gen_random_uuid(), sha256('x'::bytea), 'application/pdf', 1, 'Rechnung.pdf', 'Rechnung', 'gmail') RETURNING id`,
			f.hh.A.UserID, f.hh.A.HouseholdID).Scan(&docID)
	}); err != nil {
		t.Fatal(err)
	}
	sink := &fakeSink{id: docID}
	w := &AttachmentWorker{db: f.db, blobs: f.blobs, sink: sink, logger: discard}
	job := &river.Job[AttachmentArgs]{Args: att[0]}
	if err := w.Work(scope.With(ctx, f.hh.A), job); err != nil {
		t.Fatal(err)
	}
	if len(sink.got) != 1 || sink.got[0].EmailID != email || sink.got[0].Filename != "Rechnung.pdf" ||
		string(sink.got[0].Data) != string(pdfBytes) {
		t.Fatalf("sink got %+v", sink.got)
	}
	e, err := f.svc.GetEmail(ctx, f.hh.A, email)
	if err != nil || len(e.Attachments) != 1 || e.Attachments[0].DocumentID == nil || *e.Attachments[0].DocumentID != docID {
		t.Fatalf("attachment = %+v %v", e.Attachments, err)
	}
	// Done once: a retry does not upload again.
	if err := w.Work(scope.With(ctx, f.hh.A), job); err != nil || len(sink.got) != 1 {
		t.Fatalf("retry uploaded again: %v %d", err, len(sink.got))
	}
}
