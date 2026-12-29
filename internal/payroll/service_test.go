package payroll

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestParseDocumentDATEV(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	doc := addDocument(t, f.db, f.hh.A, scope.Private, "payslip", datevPayslip)
	res, err := f.svc.ParseDocument(ctx, f.hh.A, doc)
	if err != nil || res.Kind != KindPayslip || res.Parser != ParserDATEV || !res.Created || f.ex.calls != 0 {
		t.Fatalf("parse = %+v %v (llm calls %d)", res, err, f.ex.calls)
	}
	slips, err := f.svc.Payslips(ctx, f.hh.A, 2026, ListAll)
	if err != nil || len(slips) != 1 {
		t.Fatalf("payslips = %v %v", slips, err)
	}
	p := slips[0]
	if p.DocumentID != doc || p.Employer != "Muster Software GmbH" || p.Period.Month() != time.October || !p.Gross.Equal(d("6528")) ||
		!eq(p.Lohnsteuer, "1051.25") || !eq(p.Payout, "3645.78") || p.TaxClass != 3 || !eq(p.BAV, "200") || len(p.Benefits) != 2 ||
		p.Visibility != scope.Private {
		t.Errorf("stored = %+v", p)
	}
	// Re-parsing the same document updates in place.
	if res, err := f.svc.ParseDocument(ctx, f.hh.A, doc); err != nil || res.Created || res.RecordID != p.ID {
		t.Errorf("re-parse = %+v %v", res, err)
	}
	if kinds := f.eventKinds(t, f.hh.A); !slices.Equal(kinds, []string{KindPayslipImported, KindPayslipImported}) {
		t.Errorf("events = %v", kinds)
	}
	// The spouse sees nothing of a private payslip.
	if slips, _ := f.svc.Payslips(ctx, f.hh.B, 2026, ListAll); len(slips) != 0 {
		t.Errorf("spouse sees %d payslips", len(slips))
	}
	if _, err := f.svc.ParseDocument(ctx, f.hh.B, doc); !errors.Is(err, ErrDocumentNotFound) {
		t.Errorf("spouse parse = %v", err)
	}
	// Not payroll: left alone.
	invoice := addDocument(t, f.db, f.hh.A, scope.Private, "invoice", "Rechnung 4711\nGesamtbetrag 119,00 EUR")
	if _, err := f.svc.ParseDocument(ctx, f.hh.A, invoice); !errors.Is(err, ErrNotPayroll) {
		t.Errorf("invoice = %v", err)
	}
}

func TestParseDocumentLLMFallback(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	// A payslip whose layout the parser does not know: no Netto-Verdienst label.
	text := "Brutto/Netto-Abrechnung\nZeitraum Mai 2026\nGesamtbrutto 3.000,00\nAuszahlung 2.000,00"
	doc := addDocument(t, f.db, f.hh.A, scope.Household, "payslip", text)
	f.ex.res = &llm.Extraction{Provider: "anthropic", Model: "claude-sonnet-5-5", JSON: json.RawMessage(`{"employer":"Kita gGmbH",
		"period":"2026-05","gross":"3000.00","tax_gross":null,"lohnsteuer":"301.33","soli":null,"kirchensteuer":null,
		"kv":"245.00","pv":"51.00","rv":"279.00","av":"39.00","net":"2084.67","payout":"2000.00","tax_class":1,"bav":"-50.00"}`)}
	res, err := f.svc.ParseDocument(ctx, f.hh.A, doc)
	if err != nil || res.Parser != ParserLLM || f.ex.calls != 1 {
		t.Fatalf("fallback = %+v %v", res, err)
	}
	slips, _ := f.svc.Payslips(ctx, f.hh.B, 2026, ListHousehold)
	if len(slips) != 1 || slips[0].Provider != "anthropic" || slips[0].Employer != "Kita gGmbH" || !eq(slips[0].BAV, "50") ||
		!slips[0].Net.Equal(d("2084.67")) || slips[0].Visibility != scope.Household {
		t.Fatalf("spouse sees shared payslip = %+v", slips)
	}

	// Refusals and invalid answers are reported, nothing is stored.
	doc2 := addDocument(t, f.db, f.hh.A, scope.Private, "payslip", strings.Replace(text, "Mai", "Juni", 1))
	f.ex.err = llm.ErrRefused
	if _, err := f.svc.ParseDocument(ctx, f.hh.A, doc2); !errors.Is(err, llm.ErrRefused) {
		t.Errorf("refused = %v", err)
	}
	f.ex.err, f.ex.res = nil, &llm.Extraction{JSON: json.RawMessage(`{"period":"May","gross":"1","net":"1"}`)}
	var verr *llm.ValidationError
	if _, err := f.svc.ParseDocument(ctx, f.hh.A, doc2); !errors.As(err, &verr) {
		t.Errorf("bad period = %v", err)
	}
	// Without an extractor the layout miss is final.
	f.svc.extractor = nil
	if _, err := f.svc.ParseDocument(ctx, f.hh.A, doc2); !errors.Is(err, ErrUnparsed) {
		t.Errorf("no extractor = %v", err)
	}
}

func TestAnnualWageSummary(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	// A: three months of payslips, then the certificate arrives.
	for _, month := range []string{"Oktober", "September", "August"} {
		doc := addDocument(t, f.db, f.hh.A, scope.Household, "payslip", strings.Replace(datevPayslip, "Oktober 2026", month+" 2026", 1))
		if _, err := f.svc.ParseDocument(ctx, f.hh.A, doc); err != nil {
			t.Fatal(err)
		}
	}
	// B: one private payslip (invisible to A) and one shared.
	for i, v := range []scope.Visibility{scope.Private, scope.Household} {
		text := strings.Replace(transcribed, "03/2025", []string{"01/2026", "02/2026"}[i], 1)
		doc := addDocument(t, f.db, f.hh.B, v, "payslip", text)
		if _, err := f.svc.ParseDocument(ctx, f.hh.B, doc); err != nil {
			t.Fatal(err)
		}
	}
	sums, err := f.svc.AnnualWageSummary(ctx, f.hh.A, 2026)
	if err != nil || len(sums) != 2 {
		t.Fatalf("summaries = %+v %v", sums, err)
	}
	a, b := sums[0], sums[1]
	if a.PersonID != f.hh.A.UserID {
		a, b = b, a
	}
	if a.Certificate || a.Months != 3 || !a.Gross.Equal(d("18984")) || !a.Lohnsteuer.Equal(d("3153.75")) || !a.BAV.Equal(d("600")) ||
		a.TaxClass != 3 || len(a.PayslipIDs) != 3 || a.Visibility != scope.Household {
		t.Errorf("A summed = %+v", a)
	}
	if b.Months != 1 || !b.Gross.Equal(d("4000")) || b.Employer != "Beispiel AG" || !b.Faktor {
		t.Errorf("B (shared only) = %+v", b)
	}
	// B sees both of their own.
	if sums, _ := f.svc.AnnualWageSummary(ctx, f.hh.B, 2026); len(sums) != 2 {
		t.Errorf("B sees %d summaries", len(sums))
	}

	// The certificate replaces A's summed payslips; payslips stay as evidence.
	cert := addDocument(t, f.db, f.hh.A, scope.Private, "", strings.Replace(certificate, "2025", "2026", -1))
	if res, err := f.svc.ParseDocument(ctx, f.hh.A, cert); err != nil || res.Kind != KindCertificate {
		t.Fatalf("certificate = %+v %v", res, err)
	}
	sums, _ = f.svc.AnnualWageSummary(ctx, f.hh.A, 2026)
	var mine []int
	for i, s := range sums {
		if s.PersonID == f.hh.A.UserID {
			mine = append(mine, i)
		}
	}
	if len(mine) != 1 {
		t.Fatalf("A has %d summaries", len(mine))
	}
	c := sums[mine[0]]
	if !c.Certificate || !c.Gross.Equal(d("74400")) || !c.TaxFreeCommute.Equal(d("696")) || !c.RVEmployer.Equal(d("6919.20")) ||
		c.Months != 3 || len(c.DocumentIDs) != 4 || c.Visibility != scope.Private || c.CertificateID == uuid.Nil {
		t.Errorf("certificate summary = %+v", c)
	}
	if _, err := f.svc.AnnualWageSummary(ctx, f.hh.A, 1990); !errors.Is(err, ErrInvalid) {
		t.Errorf("bad year = %v", err)
	}
}

func TestNotices(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	email := uuid.New()
	received := time.Date(2026, 10, 30, 7, 0, 0, 0, time.UTC)
	for range 2 {
		if err := f.svc.NotePayslipNotice(ctx, f.hh.A, email, received); err != nil {
			t.Fatal(err)
		}
	}
	ns, err := f.svc.Notices(ctx, f.hh.A)
	if err != nil || len(ns) != 1 || ns[0].EmailID != email || ns[0].Status != "open" {
		t.Fatalf("notices = %+v %v", ns, err)
	}
	task, ok := f.tasks.tasks["payroll.notice:"+email.String()]
	if !ok || len(f.tasks.tasks) != 1 || !strings.Contains(task.Title, "DATEV Arbeitnehmer online") || task.SourceID != ns[0].ID ||
		task.Visibility != scope.Private || !strings.Contains(task.Notes, ANOURL) {
		t.Errorf("task = %+v", f.tasks.tasks)
	}
	if kinds := f.eventKinds(t, f.hh.A); !slices.Equal(kinds, []string{KindNoticeReceived}) {
		t.Errorf("events = %v", kinds)
	}
	// Mail-derived: the spouse sees neither notice nor event.
	if ns, _ := f.svc.Notices(ctx, f.hh.B); len(ns) != 0 {
		t.Error("spouse sees notices")
	}
	if kinds := f.eventKinds(t, f.hh.B); len(kinds) != 0 {
		t.Errorf("spouse events = %v", kinds)
	}

	// The October payslip closes the notice.
	doc := addDocument(t, f.db, f.hh.A, scope.Private, "payslip", datevPayslip)
	if _, err := f.svc.ParseDocument(ctx, f.hh.A, doc); err != nil {
		t.Fatal(err)
	}
	if ns, _ := f.svc.Notices(ctx, f.hh.A); len(ns) != 0 {
		t.Errorf("open after payslip = %+v", ns)
	}

	// Dismissing by hand; a failing task sink is reported (and retried by the dispatcher).
	other := uuid.New()
	f.tasks.err = errors.New("tasks down")
	if err := f.svc.NotePayslipNotice(ctx, f.hh.A, other, received); err == nil {
		t.Error("task failure swallowed")
	}
	f.tasks.err = nil
	if err := f.svc.NotePayslipNotice(ctx, f.hh.A, other, received); err != nil || len(f.tasks.tasks) != 2 {
		t.Fatalf("retry: %v tasks=%d", err, len(f.tasks.tasks))
	}
	ns, _ = f.svc.Notices(ctx, f.hh.A)
	if err := f.svc.DismissNotice(ctx, f.hh.B, ns[0].ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("spouse dismiss = %v", err)
	}
	if err := f.svc.DismissNotice(ctx, f.hh.A, ns[0].ID); err != nil {
		t.Fatal(err)
	}
	if ns, _ := f.svc.Notices(ctx, f.hh.A); len(ns) != 0 {
		t.Errorf("open after dismiss = %+v", ns)
	}
	if err := f.svc.NotePayslipNotice(ctx, f.hh.A, uuid.Nil, received); !errors.Is(err, ErrInvalid) {
		t.Errorf("nil email = %v", err)
	}
}

func TestDocumentDerived(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	doc := addDocument(t, f.db, f.hh.A, scope.Private, "payslip", datevPayslip)
	if _, err := f.svc.ParseDocument(ctx, f.hh.A, doc); err != nil {
		t.Fatal(err)
	}
	// What documents.SetVisibility does: the document and its derived rows in one transaction.
	err := f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE documents SET visibility = 'household' WHERE id = $1`, doc); err != nil {
			return err
		}
		if err := (DocumentDerived{}).SetSubjectVisibility(ctx, tx, "chunk", doc, scope.Private); err != nil {
			return err // other subjects are ignored
		}
		return DocumentDerived{}.SetSubjectVisibility(ctx, tx, "document", doc, scope.Household)
	})
	if err != nil {
		t.Fatal(err)
	}
	if slips, _ := f.svc.Payslips(ctx, f.hh.B, 2026, ListAll); len(slips) != 1 {
		t.Fatalf("spouse sees %d after sharing", len(slips))
	}
	err = f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error { return DocumentDerived{}.DeleteSubject(ctx, tx, "document", doc) })
	if slips, _ := f.svc.Payslips(ctx, f.hh.A, 2026, ListAll); err != nil || len(slips) != 0 {
		t.Fatalf("after delete: %d %v", len(slips), err)
	}
}

func TestIsolation(t *testing.T) {
	d := dbtest.New(t)
	read := func(table string) dbtest.ReadFunc {
		return func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
			var n int
			err := tx.QueryRow(ctx, `SELECT count(*) FROM `+table+` WHERE id = $1`, id).Scan(&n)
			return n == 1, err
		}
	}
	newDoc := func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
		var id uuid.UUID
		err := tx.QueryRow(ctx, `INSERT INTO documents (owner_id, household_id, visibility, blob_key, sha256, mime_type,
				size_bytes, title, source) VALUES ($1, $2, $3, gen_random_uuid(), sha256(gen_random_uuid()::text::bytea),
				'application/pdf', 1, 't', 'upload') RETURNING id`, s.UserID, s.HouseholdID, string(v)).Scan(&id)
		return id, err
	}
	t.Run("payslips", func(t *testing.T) {
		dbtest.AssertIsolation(t, d, func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			doc, err := newDoc(ctx, tx, s, v)
			if err != nil {
				return uuid.Nil, err
			}
			var id uuid.UUID
			err = tx.QueryRow(ctx, `INSERT INTO payslips (owner_id, household_id, visibility, document_id, period, gross, net, parser)
				VALUES ($1, $2, $3, $4, '2026-10-01', 1, 1, 'datev') RETURNING id`, s.UserID, s.HouseholdID, string(v), doc).Scan(&id)
			return id, err
		}, read("payslips"))
	})
	t.Run("wage_certificates", func(t *testing.T) {
		dbtest.AssertIsolation(t, d, func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			doc, err := newDoc(ctx, tx, s, v)
			if err != nil {
				return uuid.Nil, err
			}
			var id uuid.UUID
			err = tx.QueryRow(ctx, `INSERT INTO wage_certificates (owner_id, household_id, visibility, document_id, year, gross,
				figures, parser) VALUES ($1, $2, $3, $4, 2025, 1, '{"de:lstb.4": 1}', 'datev') RETURNING id`,
				s.UserID, s.HouseholdID, string(v), doc).Scan(&id)
			return id, err
		}, read("wage_certificates"))
	})
	t.Run("payslip_notices", func(t *testing.T) {
		dbtest.AssertIsolation(t, d, func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			var id uuid.UUID
			err := tx.QueryRow(ctx, `INSERT INTO payslip_notices (owner_id, household_id, visibility, email_id, received_at)
				VALUES ($1, $2, $3, gen_random_uuid(), now()) RETURNING id`, s.UserID, s.HouseholdID, string(v)).Scan(&id)
			return id, err
		}, read("payslip_notices"), dbtest.PrivateOnly())
	})
}

type fakeMailDates map[uuid.UUID]time.Time

func (f fakeMailDates) EmailDates(_ context.Context, _ scope.Scope, ids []uuid.UUID) (map[uuid.UUID]time.Time, error) {
	out := map[uuid.UUID]time.Time{}
	for _, id := range ids {
		if at, ok := f[id]; ok {
			out[id] = at
		}
	}
	return out, nil
}

// TestNoticesOfOldMail: a re-ingest classified a year of DATEV notices in one day. The upkeep dates
// them by their mail and closes their download to-dos; a notice of old mail read now makes none;
// a notice whose payslip is in already is done at once (audit 2026-11).
func TestNoticesOfOldMail(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	jan, sep := uuid.New(), uuid.New()
	// Before the fix: dated by the classification (t0), so both got a to-do.
	for _, e := range []uuid.UUID{jan, sep} {
		if err := f.svc.NotePayslipNotice(ctx, f.hh.A, e, t0); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.tasks.tasks) != 2 {
		t.Fatalf("tasks = %d", len(f.tasks.tasks))
	}
	dates := fakeMailDates{jan: time.Date(2025, 1, 29, 8, 0, 0, 0, time.UTC), sep: time.Date(2025, 9, 26, 8, 0, 0, 0, time.UTC)}
	f.svc.WithMailDates(dates)
	for range 2 { // idempotent
		if err := f.svc.TidyNotices(ctx, f.hh.A); err != nil {
			t.Fatal(err)
		}
	}
	if !f.tasks.closed[noticeTaskKey(jan)] || !f.tasks.closed[noticeTaskKey(sep)] {
		t.Errorf("closed = %v", f.tasks.closed)
	}
	if err := f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
		all, err := allNotices(ctx, tx)
		if err != nil || len(all) != 2 || !all[0].ReceivedAt.Equal(dates[jan]) || !all[1].ReceivedAt.Equal(dates[sep]) {
			return fmt.Errorf("notices %+v %v", all, err)
		}
		return nil
	}); err != nil {
		t.Error(err)
	}
	// An old notice mail read now: recorded, no to-do.
	late := uuid.New()
	dates[late] = time.Date(2025, 3, 27, 8, 0, 0, 0, time.UTC)
	if err := f.svc.NotePayslipNotice(ctx, f.hh.A, late, t0); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.tasks.tasks[noticeTaskKey(late)]; ok {
		t.Error("to-do for an old notice")
	}
	// The October payslip is in; its notice, read afterwards, is done at once and asks for nothing.
	doc := addDocument(t, f.db, f.hh.A, scope.Private, "payslip", datevPayslip)
	if _, err := f.svc.ParseDocument(ctx, f.hh.A, doc); err != nil {
		t.Fatal(err)
	}
	oct := uuid.New()
	dates[oct] = time.Date(2026, 10, 29, 8, 0, 0, 0, time.UTC)
	if err := f.svc.NotePayslipNotice(ctx, f.hh.A, oct, t0); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.tasks.tasks[noticeTaskKey(oct)]; ok {
		t.Error("to-do for a notice whose payslip is in")
	}
	ns, _ := f.svc.Notices(ctx, f.hh.A)
	for _, n := range ns {
		if n.EmailID == oct {
			t.Errorf("october notice still open: %+v", n)
		}
	}
}

// TestRedatedDoneNoticeStaysDone (review 2026-11): re-dating a settled notice whose month has no
// payslip (or whose twin mail takes the payslip) does not reopen it for good.
func TestRedatedDoneNoticeStaysDone(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	alone, twin1, twin2 := uuid.New(), uuid.New(), uuid.New()
	for _, e := range []uuid.UUID{alone, twin1, twin2} {
		if err := f.svc.NotePayslipNotice(ctx, f.hh.A, e, t0); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE payslip_notices SET status = 'done' WHERE owner_id = lh_user_id()`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	f.svc.WithMailDates(fakeMailDates{alone: time.Date(2025, 1, 29, 8, 0, 0, 0, time.UTC),
		twin1: time.Date(2025, 2, 26, 8, 0, 0, 0, time.UTC), twin2: time.Date(2025, 2, 26, 9, 0, 0, 0, time.UTC)})
	for range 2 {
		if err := f.svc.TidyNotices(ctx, f.hh.A); err != nil {
			t.Fatal(err)
		}
	}
	if ns, err := f.svc.Notices(ctx, f.hh.A); err != nil || len(ns) != 0 {
		t.Errorf("open notices %+v %v", ns, err)
	}
}
