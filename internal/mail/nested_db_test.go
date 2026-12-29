package mail

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// deskBooking is a synthetic desk booking confirmation as its own message.
func deskBooking(subjectDay, sent, body string) string {
	return mimeMail("Desk Provider <noreply@desks.example>",
		"Buchung des gemeinsamen Arbeitsbereichs bestätigt für "+subjectDay+" in Musterstraße 11, Berlin", sent, body,
		mimeAttach{"Bestätigung.pdf", "application/pdf", pdfBytes})
}

// A mail forwarded with attached messages (§9.85): the inner messages are stored with the mail, their
// PDFs go to documents, the workday scan reads every booking, and none of it reaches the spouse.
func TestNestedMailEndToEnd(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	acc := f.mustLink(t, f.hh.A, "sub-a", port.CapGmail)
	outer := mimeMail("Me <me@example.org>", "FW: Buchung des gemeinsamen Arbeitsbereichs", "Sun, 22 Nov 2026 15:00:00 +0100", "",
		mimeAttach{"Buchung 22-07-2026.eml", "application/octet-stream",
			[]byte(deskBooking("22-07-2026", "Mon, 20 Jul 2026 08:00:00 +0200", "Ihr Platz ist gebucht."))},
		mimeAttach{"Buchung 09-11-2026.eml", "application/octet-stream",
			[]byte(deskBooking("09-11-2026", "Mon, 2 Nov 2026 08:00:00 +0100", "Datum: Montag, 9. November 2026"))},
		mimeAttach{"Buchung 7-15-2026.eml", "message/rfc822",
			[]byte(deskBooking("7-15-2026", "Mon, 13 Jul 2026 08:00:00 +0200", "Booked."))})
	id := f.ingest(t, f.hh.A, acc, "c001", outer)

	e, err := f.svc.GetEmail(ctx, f.hh.A, id)
	if err != nil || len(e.Parts) != 3 || e.Parts[0].Path != "0" || e.Parts[0].FromAddr != "noreply@desks.example" ||
		e.Parts[1].BodyText != "Datum: Montag, 9. November 2026" || e.Parts[2].SentAt == nil {
		t.Fatalf("parts = %+v %v", e.Parts, err)
	}
	var inner []Attachment
	for _, a := range e.Attachments {
		if a.MessagePath != "" {
			inner = append(inner, a)
		}
	}
	if len(e.Attachments) != 6 || len(inner) != 3 || inner[0].MessagePath != "0" || inner[0].Filename != "Bestätigung.pdf" {
		t.Fatalf("attachments = %+v", e.Attachments)
	}
	jobsQueued := jobsOf[AttachmentArgs](f.jobs)
	if len(jobsQueued) != 3 {
		t.Fatalf("PDF jobs = %d", len(jobsQueued))
	}
	// The inner PDF goes to documents through the same private sink.
	var docID uuid.UUID
	if err := f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `INSERT INTO documents (owner_id, household_id, blob_key, sha256, mime_type, size_bytes, filename, title, source)
			VALUES ($1, $2, gen_random_uuid(), sha256('y'::bytea), 'application/pdf', 1, 'b.pdf', 'b', 'gmail') RETURNING id`,
			f.hh.A.UserID, f.hh.A.HouseholdID).Scan(&docID)
	}); err != nil {
		t.Fatal(err)
	}
	sink := &fakeSink{id: docID}
	w := &AttachmentWorker{db: f.db, blobs: f.blobs, sink: sink, logger: discard}
	if err := w.Work(scope.With(ctx, f.hh.A), &river.Job[AttachmentArgs]{Args: jobsQueued[0]}); err != nil {
		t.Fatal(err)
	}
	if len(sink.got) != 1 || sink.got[0].EmailID != id || sink.got[0].Filename != "Bestätigung.pdf" || !isPDF(parsedAttachment{Data: sink.got[0].Data}) {
		t.Fatalf("sink = %+v", sink.got)
	}

	// The workday scan reads each attached booking: one office day per message.
	sc := &WorkdayScanner{db: f.db, loc: time.UTC, now: func() time.Time { return t0 }, logger: discard}
	if _, _, err := sc.Scan(ctx, f.hh.A); err != nil {
		t.Fatal(err)
	}
	sigs, err := WorkdayReader{db: f.db}.WorkdaySignals(ctx, f.hh.A, day(2026, 1, 1), day(2027, 1, 1))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]time.Time{}
	for _, s := range sigs {
		if s.EmailID == id && s.Kind == port.WorkdayOffice {
			got[s.Part] = s.From
		}
	}
	want := map[string]time.Time{"0": day(2026, 7, 22), "1": day(2026, 11, 9), "2": day(2026, 7, 15)}
	for p, d := range want {
		if !got[p].Equal(d) {
			t.Errorf("part %s office day = %v, want %v (all %+v)", p, got[p], d, sigs)
		}
	}

	// Privacy: the spouse never sees the mail, its inner messages or their attachments.
	if _, err := f.svc.GetEmail(ctx, f.hh.B, id); !errors.Is(err, ErrNotFound) {
		t.Errorf("spouse GetEmail = %v", err)
	}
	var n int
	if err := f.db.InScope(ctx, f.hh.B, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM email_parts) + (SELECT count(*) FROM email_attachments)
			+ (SELECT count(*) FROM mail_workday_signals)`).Scan(&n)
	}); err != nil || n != 0 {
		t.Errorf("spouse sees %d rows (%v)", n, err)
	}
	if err := f.db.InScope(ctx, f.hh.B, func(tx pgx.Tx) error {
		ps, err := listParts(ctx, tx, id)
		n = len(ps)
		return err
	}); err != nil || n != 0 {
		t.Errorf("spouse listParts = %d %v", n, err)
	}
}

// The retro job re-reads mail stored before the nested parsing: the inline forward's text comes
// back, the attached messages are found, the mail is scanned and classified again — once.
func TestReparseNested(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	acc := f.mustLink(t, f.hh.A, "sub-a", port.CapGmail)
	inline := f.ingest(t, f.hh.A, acc, "d001", rawMail("Me <me@example.org>", "Fwd: Ihre Reiseübersicht 4711 ist abgerechnet",
		"---------- Forwarded message ---------\r\nFrom: Reisekosten <travel@employer.example>\r\n"+
			"Date: Tue, Mar 3, 2026 at 10:15 AM\r\nSubject: Ihre Reiseübersicht 4711 ist abgerechnet\r\nTo: <me@example.org>\r\n\r\n"+
			"Erstattung 245,80 EUR"))
	attached := f.ingest(t, f.hh.A, acc, "d002", mimeMail("Me <me@example.org>", "FW: Buchungen", "Sun, 22 Nov 2026 15:00:00 +0100", "",
		mimeAttach{"Buchung.eml", "application/octet-stream", []byte(deskBooking("22-07-2026", "Mon, 20 Jul 2026 08:00:00 +0200", "x"))}))
	plain := f.ingest(t, f.hh.A, acc, "d003", rawMail("shop@example.com", "Ihre Bestellung", "Danke"))
	// The state before §9.85: forward text cut at its From:/Date: lines, no parts, classified from that.
	if err := f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE emails SET nested_version = 0, body_text = '---------- Forwarded message ---------',
				kind = 'personal', classified_by = 'llm', classified_at = now() WHERE id = ANY($1)`, []uuid.UUID{inline, attached}); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE emails SET nested_version = 0 WHERE id = $1`, plain); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM email_parts`); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM email_attachments WHERE message_path <> ''`); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO mail_workday_signals (owner_id, household_id, email_id, version, kind, method, mail_at)
			VALUES ($1, $2, $3, 1, 'none', 'rule', now())`, f.hh.A.UserID, f.hh.A.HouseholdID, attached)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	f.jobs.reset()
	r := &Reparser{db: f.db, blobs: f.blobs, jobs: f.jobs, pub: f.outbox, logger: discard}
	st, err := r.Reparse(ctx, f.hh.A)
	if err != nil || st.Mails != 2 || st.Parts != 1 || st.BodyChanged != 2 || st.Reclassified != 2 || st.More {
		t.Fatalf("reparse = %+v %v", st, err)
	}
	e, err := f.svc.GetEmail(ctx, f.hh.A, inline)
	if err != nil || e.Kind != nil || len(e.BodyText) < 100 {
		t.Fatalf("inline = kind %v body %q %v", e.Kind, e.BodyText, err)
	}
	in := effectiveMail(e.FromAddr, e.Subject, e.BodyText, day(2026, 11, 20), t0)
	if in.FromAddr != "travel@employer.example" || !in.Sent.Equal(day(2026, 3, 3)) {
		t.Errorf("forward unwrapped = %+v", in)
	}
	if e, _ := f.svc.GetEmail(ctx, f.hh.A, attached); len(e.Parts) != 1 {
		t.Errorf("attached parts = %+v", e.Parts)
	}
	if got := jobsOf[ClassifyArgs](f.jobs); len(got) != 2 {
		t.Errorf("classify jobs = %d", len(got))
	}
	if got := jobsOf[WorkdayScanArgs](f.jobs); len(got) != 1 {
		t.Errorf("scan jobs = %d", len(got))
	}
	var stale int
	if err := f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM mail_workday_signals WHERE email_id = $1`, attached).Scan(&stale)
	}); err != nil || stale != 0 {
		t.Errorf("stale signals = %d %v", stale, err)
	}
	// Idempotent: everything carries the version now; nothing is read twice.
	f.jobs.reset()
	if st, err := r.Reparse(ctx, f.hh.A); err != nil || st.Mails != 0 || len(jobsOf[ClassifyArgs](f.jobs)) != 0 {
		t.Fatalf("second run = %+v %v", st, err)
	}
	// The spouse's run never touches the owner's mail.
	if err := f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE emails SET nested_version = 0`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if st, err := r.Reparse(ctx, f.hh.B); err != nil || st.Mails != 0 {
		t.Fatalf("spouse run = %+v %v", st, err)
	}
}
