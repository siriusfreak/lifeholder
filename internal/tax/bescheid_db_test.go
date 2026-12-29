package tax

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/internal/taxbescheid"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

type fakeNoticeDocs struct {
	docs map[uuid.UUID][]NoticeDocument
}

func (f *fakeNoticeDocs) OwnNoticeDocuments(_ context.Context, s scope.Scope) ([]NoticeDocument, error) {
	return f.docs[s.UserID], nil
}

type fakeBookings struct{ bs []finport.Booking }

func (f *fakeBookings) Bookings(_ context.Context, s scope.Scope, _ finport.BookingFilter) ([]finport.Booking, error) {
	var out []finport.Booking
	for _, b := range f.bs {
		if b.OwnerID == s.UserID || b.Shared {
			out = append(out, b)
		}
	}
	return out, nil
}

func (f *fakeBookings) BookingAccounts(context.Context, scope.Scope) ([]finport.AccountRef, error) {
	return nil, nil
}

type fakeTasks struct {
	mu    sync.Mutex
	tasks map[string]tasksport.NewTask
	owner map[string]uuid.UUID
}

func (f *fakeTasks) CreateTask(_ context.Context, s scope.Scope, t tasksport.NewTask) (uuid.UUID, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.tasks[t.DedupeKey]; ok {
		return uuid.New(), false, nil
	}
	f.tasks[t.DedupeKey], f.owner[t.DedupeKey] = t, s.UserID
	return uuid.New(), true, nil
}

func newNoticeRow(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
	doc, err := newDocumentRow(ctx, tx, s, v)
	if err != nil {
		return uuid.Nil, err
	}
	p, _ := ParseNotice(sampleBescheid, nil)
	return taxbescheid.Store{}.Upsert(ctx, tx, s, NoticeFromParsed(doc, "Bescheid", v, p, nil))
}

func TestNoticeTablesIsolation(t *testing.T) {
	d := dbtest.New(t)
	dbtest.AssertIsolation(t, d, newNoticeRow, readRow("tax_notices"))
	dbtest.AssertIsolation(t, d, func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
		id, err := newNoticeRow(ctx, tx, s, v)
		if err != nil {
			return uuid.Nil, err
		}
		n, err := taxbescheid.Store{}.Get(ctx, tx, id)
		if err != nil {
			return uuid.Nil, err
		}
		txID := uuid.New()
		paid := dec("1260")
		on := day(2026, 5, 20)
		if err := (taxbescheid.Store{}).ReplacePayments(ctx, tx, s, n, []NoticePayment{{Kind: PaySettlement, Due: day(2026, 5, 12), Expected: paid,
			Status: PayMatched, TransactionID: &txID, Paid: &paid, PaidOn: &on}}, map[uuid.UUID]bool{txID: true}); err != nil {
			return uuid.Nil, err
		}
		var pid uuid.UUID
		err = tx.QueryRow(ctx, `SELECT id FROM tax_notice_payments WHERE notice_id = $1`, id).Scan(&pid)
		return pid, err
	}, readRow("tax_notice_payments"))
}

// The owner's private Bescheid: parsed, compared, its refund matched to the owner's private
// account, findings and the Einspruch to-do private; the spouse sees none of it until the owner
// shares the document, and then only the notice (the payment stays with the private booking).
func TestRefreshNoticesPrivacy(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	f.src.wages = []WageSummary{employee(a.UserID, "62000", scope.Household), employee(b.UserID, "41500", scope.Household)}
	var doc uuid.UUID
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		var err error
		doc, err = newDocumentRow(ctx, tx, a, scope.Private)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	docs := &fakeNoticeDocs{docs: map[uuid.UUID][]NoticeDocument{a.UserID: {{ID: doc, Visibility: scope.Private,
		Title: "Bescheid 2025", DocType: "tax_notice", Date: ptr(day(2026, 11, 2)),
		// A Festsetzung far above any estimate of these wages: the Einspruch to-do must come.
		Text: strings.Replace(sampleBescheid, "14.320,00", "34.320,00", 1)}}}}
	refund := finport.Booking{ID: uuid.New(), OwnerID: a.UserID, BookingDate: day(2026, 11, 10), Amount: dec("1260"),
		Currency: "EUR", Name: "Finanzamt Musterstadt", Purpose: "13/456/78901 EST 2025"}
	tk := &fakeTasks{tasks: map[string]tasksport.NewTask{}, owner: map[string]uuid.UUID{}}
	f.svc.WithBescheid(BescheidDeps{Documents: docs, Bookings: &fakeBookings{bs: []finport.Booking{refund}}, Tasks: tk})

	st, err := f.svc.RefreshNotices(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	// The refund, the three 2026 quarters already due at the Bekanntgabe (06.11.2026) as one
	// Erhöhungsbetrag (§37 Abs. 4 EStG), and 10.12.2026.
	if st.Notices != 1 || st.Payments != 3 || len(st.Evaluated) != 2 {
		t.Fatalf("stats %+v", st)
	}
	views, _, err := f.svc.NoticesOfYear(ctx, a, 2025)
	if err != nil || len(views) != 1 {
		t.Fatalf("views %v %v", views, err)
	}
	n := views[0].Notice
	if n.Visibility != scope.Private || n.AppealUntil == nil || !n.AppealUntil.Equal(day(2026, 12, 7)) {
		t.Errorf("notice %+v", n)
	}
	var settle *NoticePayment
	for i := range n.Payments {
		if n.Payments[i].Kind == PaySettlement {
			settle = &n.Payments[i]
		}
	}
	if settle == nil || settle.Status != PayMatched || *settle.TransactionID != refund.ID || settle.Visibility != scope.Private {
		t.Fatalf("settlement %+v", settle)
	}
	// The sample's figures are made up: the Festsetzung is compared with our estimate of the year.
	if views[0].Comparison == nil || !views[0].Comparison.HasTax {
		t.Fatalf("comparison %+v", views[0].Comparison)
	}
	fs, _, err := f.svc.Findings(ctx, a, 2025, false)
	if err != nil {
		t.Fatal(err)
	}
	var mine int
	for _, x := range fs {
		if x.RuleID >= "R095" && x.RuleID <= "R098" {
			mine++
			if x.Visibility != scope.Private {
				t.Errorf("%s/%s is %s", x.RuleID, x.Variant, x.Visibility)
			}
		}
	}
	if mine == 0 {
		t.Fatal("no Bescheid findings for the owner")
	}
	task, ok := tk.tasks["tax.einspruch:"+doc.String()]
	if !ok || task.Visibility != scope.Private || !strings.Contains(task.Notes, "Einspruch gegen den Bescheid für 2025") ||
		task.Due == nil || !task.Due.Equal(day(2026, 12, 7)) || tk.owner["tax.einspruch:"+doc.String()] != a.UserID ||
		task.SourceKind != "document" || task.SourceID != doc {
		t.Errorf("task %v %+v", ok, task)
	}
	text, due, err := f.svc.EinspruchText(ctx, a, n.ID)
	if err != nil || due == nil || !strings.Contains(text, "Steuernummer: 13/456/78901") {
		t.Fatalf("draft %q %v %v", text, due, err)
	}

	// The spouse: no notice, no finding, no draft, no links.
	if _, err := f.svc.RefreshNotices(ctx, b); err != nil {
		t.Fatal(err)
	}
	bv, _, err := f.svc.NoticesOfYear(ctx, b, 2025)
	if err != nil || len(bv) != 0 {
		t.Fatalf("spouse sees %d notices (%v)", len(bv), err)
	}
	bf, _, err := f.svc.Findings(ctx, b, 2025, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range bf {
		if x.RuleID >= "R095" && x.RuleID <= "R098" {
			t.Errorf("spouse sees %s/%s", x.RuleID, x.Variant)
		}
	}
	if _, _, err := f.svc.EinspruchText(ctx, b, n.ID); err == nil {
		t.Error("spouse got the draft of a private notice")
	}
	countLinks := func(s scope.Scope) int {
		var c int
		if err := f.db.InScope(ctx, s, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT count(*) FROM evidence_links WHERE from_id = $1 AND role = $2`, doc, roleTaxSettlement).Scan(&c)
		}); err != nil {
			t.Fatal(err)
		}
		return c
	}
	if countLinks(a) != 1 || countLinks(b) != 0 {
		t.Errorf("links: A %d B %d", countLinks(a), countLinks(b))
	}

	// The owner shares the document: the notice follows; the payment on the private account does not.
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		return (taxbescheid.NoticeDerived{}).SetSubjectVisibility(ctx, tx, memberDocument, doc, scope.Household)
	}); err != nil {
		t.Fatal(err)
	}
	docs.docs[a.UserID][0].Visibility = scope.Household
	if _, err := f.svc.RefreshNotices(ctx, a); err != nil {
		t.Fatal(err)
	}
	bv, _, _ = f.svc.NoticesOfYear(ctx, b, 2025)
	if len(bv) != 1 || len(bv[0].Notice.Payments) != 0 || bv[0].Mine {
		t.Fatalf("spouse view after sharing: %+v", bv)
	}
	if countLinks(b) != 0 {
		t.Error("the spouse sees the link to the private booking")
	}
	// Unshared again, at once.
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		return (taxbescheid.NoticeDerived{}).SetSubjectVisibility(ctx, tx, memberDocument, doc, scope.Private)
	}); err != nil {
		t.Fatal(err)
	}
	if bv, _, _ = f.svc.NoticesOfYear(ctx, b, 2025); len(bv) != 0 {
		t.Error("notice still visible after unsharing")
	}
	// Deleting the document drops the notice.
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		return (taxbescheid.NoticeDerived{}).DeleteSubject(ctx, tx, memberDocument, doc)
	}); err != nil {
		t.Fatal(err)
	}
	if av, _, _ := f.svc.NoticesOfYear(ctx, a, 2025); len(av) != 0 {
		t.Error("notice survived its document")
	}
}

func TestSimulateYearService(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	f.src.wages = []WageSummary{employee(a.UserID, "90000", scope.Household), employee(b.UserID, "40000", scope.Household)}
	if _, err := f.svc.UpdatePerson(ctx, a, 2026, a.UserID, PersonPatch{TaxClass: ptr("III")}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.UpdatePerson(ctx, a, 2026, b.UserID, PersonPatch{TaxClass: ptr("V")}); err != nil {
		t.Fatal(err)
	}
	sim, _, err := f.svc.SimulateYear(ctx, b, 2026, nil)
	if err != nil {
		t.Fatal(err)
	}
	if sim.Current != SimIIIV || !sim.Obliged || len(sim.Classes) != 4 {
		t.Errorf("sim %+v", sim)
	}
	if _, _, err := f.svc.SimulateYear(ctx, a, 2026, map[uuid.UUID]decimal.Decimal{uuid.New(): dec("1")}); err == nil {
		t.Error("a stranger's gross was accepted")
	}
	if _, _, err := f.svc.SimulateYear(ctx, a, 2019, nil); err == nil {
		t.Error("unsupported year")
	}
}

// HTTP: the four endpoints on the real service; the fake use cases answer 501.
func TestBescheidHTTP(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	f.src.wages = []WageSummary{employee(a.UserID, "62000", scope.Household), employee(b.UserID, "41500", scope.Household)}
	var doc uuid.UUID
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		var err error
		doc, err = newDocumentRow(ctx, tx, a, scope.Household)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	f.svc.WithBescheid(BescheidDeps{Documents: &fakeNoticeDocs{docs: map[uuid.UUID][]NoticeDocument{a.UserID: {{ID: doc,
		Visibility: scope.Household, Title: "Bescheid", Date: ptr(day(2026, 11, 2)), Text: sampleBescheid}}}}})
	h := newHTTP(f.svc, a)
	if rec := do(t, h, "POST", "/api/tax/notices/refresh", ""); rec.Code != 202 {
		t.Fatalf("refresh %d %s", rec.Code, rec.Body)
	}
	rec := do(t, h, "GET", "/api/tax/years/2025/notices", "")
	body := rec.Body.String()
	for _, want := range []string{`"kind":"assessment"`, `"appeal_until":"2026-12-07"`, `"appeal_open":true`, `"refund":"1260.00"`,
		`"key":"brutto"`, `"comparison":{`, `"is_mine":true`, `"finanzamt":"Finanzamt Musterstadt"`} {
		if !strings.Contains(body, want) {
			t.Errorf("notices lack %s: %s", want, body)
		}
	}
	var id string
	if i := strings.Index(body, `"id":"`); i >= 0 {
		id = body[i+6 : i+42]
	}
	rec = do(t, h, "GET", "/api/tax/notices/"+id+"/einspruch", "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Einspruch gegen den Bescheid") {
		t.Errorf("draft %d %s", rec.Code, rec.Body)
	}
	rec = do(t, h, "POST", "/api/tax/years/2026/simulate", `{"gross":[{"user_id":"`+b.UserID.String()+`","gross":"50000"}]}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"class":"IV_F"`) || !strings.Contains(rec.Body.String(), `"gross":"50000.00"`) ||
		!strings.Contains(rec.Body.String(), `"key":"stkl5_w1"`) {
		t.Errorf("simulate %d %s", rec.Code, rec.Body)
	}
	if rec := do(t, h, "POST", "/api/tax/years/2026/simulate", `{"gross":[{"user_id":"`+uuid.NewString()+`","gross":"1"}]}`); rec.Code != 422 {
		t.Errorf("stranger gross: %d", rec.Code)
	}
	// The spouse sees the shared notice, not the owner's.
	hb := newHTTP(f.svc, b)
	if rec := do(t, hb, "GET", "/api/tax/years/2025/notices", ""); !strings.Contains(rec.Body.String(), `"is_mine":false`) {
		t.Errorf("spouse %s", rec.Body)
	}
	if rec := do(t, newHTTP(fakeUC(), me), "GET", "/api/tax/years/2025/notices", ""); rec.Code != 501 {
		t.Errorf("fake use cases: %d", rec.Code)
	}
}

// A shared Bescheid compared with a view that uses the owner's private wage facts: the Einspruch
// to-do prints those figures, so it stays private. A refund matched on a shared account is a
// household row until the owner makes the account private (NoticePaymentDerived, same
// transaction) or deletes it.
func TestEinspruchTaskAndPaymentPrivacy(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	f.src.wages = []WageSummary{employee(a.UserID, "62000", scope.Private), employee(b.UserID, "41500", scope.Household)}
	var doc uuid.UUID
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		var err error
		doc, err = newDocumentRow(ctx, tx, a, scope.Household)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	docs := &fakeNoticeDocs{docs: map[uuid.UUID][]NoticeDocument{a.UserID: {{ID: doc, Visibility: scope.Household,
		Title: "Bescheid 2025", DocType: "tax_notice", Date: ptr(day(2026, 11, 2)),
		Text: strings.Replace(sampleBescheid, "14.320,00", "34.320,00", 1)}}}}
	refund := finport.Booking{ID: uuid.New(), OwnerID: a.UserID, BookingDate: day(2026, 11, 10), Amount: dec("1260"),
		Currency: "EUR", Name: "Finanzamt Musterstadt", Purpose: "13/456/78901 EST 2025", Shared: true}
	tk := &fakeTasks{tasks: map[string]tasksport.NewTask{}, owner: map[string]uuid.UUID{}}
	f.svc.WithBescheid(BescheidDeps{Documents: docs, Bookings: &fakeBookings{bs: []finport.Booking{refund}}, Tasks: tk})
	if _, err := f.svc.RefreshNotices(ctx, a); err != nil {
		t.Fatal(err)
	}
	task, ok := tk.tasks["tax.einspruch:"+doc.String()]
	if !ok || task.Visibility != scope.Private {
		t.Errorf("Einspruch to-do from private facts: %v %s", ok, task.Visibility)
	}
	spouseRows := func() int {
		var c int
		if err := f.db.InScope(ctx, b, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT count(*) FROM tax_notice_payments WHERE transaction_id = $1`, refund.ID).Scan(&c)
		}); err != nil {
			t.Fatal(err)
		}
		return c
	}
	if spouseRows() != 1 {
		t.Fatal("the refund on the shared account should be a household row")
	}
	// The spouse makes an account of theirs private: the owner's rows are the owner's to rewrite,
	// so the owner's rematch is queued at once.
	ins := &recordingInserter{}
	h := &NoticeEventHandler{db: f.db, ins: ins, now: f.clock.Now, notices: taxbescheid.Store{}}
	if err := h.HandleEvent(ctx, events.Event{Kind: evFinanceAccountUpdated, OwnerID: b.UserID, HouseholdID: b.HouseholdID}); err != nil {
		t.Fatal(err)
	}
	if len(ins.args) != 1 || ins.args[0].(NoticesRefreshArgs).Scope().UserID != a.UserID {
		t.Errorf("queued %+v", ins.args)
	}
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		return (taxbescheid.NoticePaymentDerived{}).SetSubjectsVisibility(ctx, tx, memberTransaction, []uuid.UUID{refund.ID}, scope.Private)
	}); err != nil {
		t.Fatal(err)
	}
	if spouseRows() != 0 {
		t.Error("the spouse still sees the payment row of a booking made private")
	}
	var links int
	if err := f.db.InScope(ctx, b, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM evidence_links WHERE to_id = $1`, refund.ID).Scan(&links)
	}); err != nil || links != 0 {
		t.Errorf("spouse links %d %v", links, err)
	}
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		return (taxbescheid.NoticePaymentDerived{}).DeleteSubjects(ctx, tx, memberTransaction, []uuid.UUID{refund.ID})
	}); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM tax_notice_payments WHERE transaction_id = $1`, refund.ID).Scan(&left)
	}); err != nil || left != 0 {
		t.Errorf("rows still on the deleted booking: %d %v", left, err)
	}
}
