package cases

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	taskport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

var discard = slog.New(slog.NewTextHandler(io.Discard, nil))

func dayp(s string) *time.Time {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return &t
}

type nopInserter struct{}

func (nopInserter) InsertTx(context.Context, pgx.Tx, river.JobArgs, *river.InsertOpts) (*rivertype.JobInsertResult, error) {
	return &rivertype.JobInsertResult{Job: &rivertype.JobRow{}}, nil
}

// subject is a record of another module as the fake resolver knows it.
type subject struct {
	owner uuid.UUID
	vis   scope.Visibility
	title string
}

// fakeRefs resolves like the real resolvers under RLS: the viewer sees their own records and the
// household ones, an email only its owner.
type fakeRefs struct {
	mu   sync.Mutex
	recs map[refs.Key]subject
	// extra are kinds of a pack or plugin it resolves too.
	extra []string
}

func (f *fakeRefs) put(kind string, owner uuid.UUID, vis scope.Visibility, title string) uuid.UUID {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := uuid.New()
	f.recs[refs.Key{Kind: kind, ID: id}] = subject{owner, vis, title}
	return id
}

func (f *fakeRefs) set(kind string, id uuid.UUID, vis scope.Visibility) {
	f.mu.Lock()
	defer f.mu.Unlock()
	k := refs.Key{Kind: kind, ID: id}
	s := f.recs[k]
	s.vis = vis
	f.recs[k] = s
}

func (f *fakeRefs) Kinds() []string {
	return append([]string{ItemDocument, ItemTransaction, ItemTask, ItemExtraction, ItemEmail}, f.extra...)
}

func (f *fakeRefs) Resolve(ctx context.Context, tx pgx.Tx, keys []refs.Key) ([]refs.Ref, error) {
	var me uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT lh_user_id()`).Scan(&me); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []refs.Ref
	for _, k := range keys {
		s, ok := f.recs[k]
		if !ok || (s.owner != me && (s.vis != scope.Household || k.Kind == ItemEmail)) {
			continue
		}
		out = append(out, refs.Ref{Kind: k.Kind, ID: k.ID, Title: s.title, URL: "/x/" + k.ID.String(), Visibility: s.vis})
	}
	return out, nil
}

type fakeTasks struct {
	mu  sync.Mutex
	got []taskport.NewTask
	ids []uuid.UUID
	ref *fakeRefs
}

func (f *fakeTasks) CreateTask(_ context.Context, s scope.Scope, t taskport.NewTask) (uuid.UUID, bool, error) {
	f.mu.Lock()
	f.got = append(f.got, t)
	f.mu.Unlock()
	id := f.ref.put(ItemTask, s.UserID, t.Visibility, t.Title)
	f.ids = append(f.ids, id)
	return id, true, nil
}

type fakeDocs struct {
	docs []SourceDocument
}

func (f *fakeDocs) CaseDocuments(_ context.Context, s scope.Scope) ([]SourceDocument, error) {
	var out []SourceDocument
	for _, d := range f.docs {
		if d.OwnerID == s.UserID || d.Visibility == scope.Household {
			out = append(out, d)
		}
	}
	return out, nil
}

func (f *fakeDocs) DocumentDate(context.Context, scope.Scope, uuid.UUID) (*time.Time, error) {
	return dayp("2026-02-03"), nil
}

type fakeBookings struct{ bs []finport.Booking }

func (f fakeBookings) Bookings(context.Context, scope.Scope, finport.BookingFilter) ([]finport.Booking, error) {
	return f.bs, nil
}

func (f fakeBookings) BookingAccounts(context.Context, scope.Scope) ([]finport.AccountRef, error) {
	return nil, nil
}

type fakePayables struct{ ps []mailport.Payable }

func (f fakePayables) Payables(_ context.Context, s scope.Scope, _ mailport.PayableFilter) ([]mailport.Payable, error) {
	var out []mailport.Payable
	for _, p := range f.ps {
		if p.OwnerID == s.UserID || p.Visibility == scope.Household {
			out = append(out, p)
		}
	}
	return out, nil
}

type fixture struct {
	db    *dbtest.DB
	hh    dbtest.Household
	refs  *fakeRefs
	tasks *fakeTasks
	docs  *fakeDocs
	svc   *Service
}

func newFixture(t *testing.T, bookings []finport.Booking, payables []mailport.Payable) *fixture {
	t.Helper()
	d := dbtest.New(t)
	catalog, err := events.NewCatalog(KindSpecs()...)
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{db: d, hh: d.SeedHousehold(t), refs: &fakeRefs{recs: map[refs.Key]subject{}}, docs: &fakeDocs{}}
	f.tasks = &fakeTasks{ref: f.refs}
	m, err := New(Deps{DB: d, Publisher: events.NewOutbox(catalog, nopInserter{}, clock.System{}), Refs: f.refs,
		Sources: Sources{Documents: f.docs, Bookings: fakeBookings{bookings}, Payables: fakePayables{payables}},
		Tasks:   f.tasks, Clock: clock.NewFake(time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC)), Logger: discard})
	if err != nil {
		t.Fatal(err)
	}
	f.svc = m.Service()
	return f
}

func titles(d Detail) []string {
	var out []string
	for _, it := range d.Items {
		if it.Kind == ItemNote {
			out = append(out, "note:"+it.Note)
			continue
		}
		out = append(out, it.Title)
	}
	return out
}

func strp(s string) *string { return &s }

func TestCasesPrivacyAndCoEdit(t *testing.T) {
	f := newFixture(t, nil, nil)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	hh := scope.Household
	kind := KindAccident
	c, err := f.svc.Create(ctx, a, Input{Title: strp("Kfz-Unfall 2026"), Kind: &kind, Visibility: &hh})
	if err != nil {
		t.Fatal(err)
	}
	shared := f.refs.put(ItemDocument, a.UserID, scope.Household, "Polizeibericht")
	private := f.refs.put(ItemDocument, a.UserID, scope.Private, "Arztbrief")
	email := f.refs.put(ItemEmail, a.UserID, scope.Private, "Mail der Versicherung")
	for _, in := range []ItemInput{
		{Kind: ItemDocument, SubjectID: &shared},
		{Kind: ItemDocument, SubjectID: &private},
		{Kind: ItemEmail, SubjectID: &email},
		{Kind: ItemNote, Note: "Gutachter kommt Montag", OccurredOn: dayp("2026-03-02")},
	} {
		if _, err := f.svc.AddItem(ctx, a, c.ID, in); err != nil {
			t.Fatalf("add %+v: %v", in, err)
		}
	}
	// Twice the same record is one item.
	if d, err := f.svc.AddItem(ctx, a, c.ID, ItemInput{Kind: ItemDocument, SubjectID: &shared}); err != nil || len(d.Items) != 4 {
		t.Fatalf("idempotent add = %d %v", len(d.Items), err)
	}
	da, err := f.svc.Get(ctx, a, c.ID)
	if err != nil || len(da.Items) != 4 {
		t.Fatalf("owner timeline = %v %v", titles(da), err)
	}
	for _, it := range da.Items {
		if (it.Kind == ItemEmail || (it.SubjectID != nil && *it.SubjectID == private)) && it.Visibility != scope.Private {
			t.Errorf("%s is %s", it.Title, it.Visibility)
		}
	}
	// The spouse: the shared document and the note, never the private document or the email (§9.11),
	// not even as "unavailable".
	db, err := f.svc.Get(ctx, b, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := titles(db); !slices.Equal(got, []string{"Polizeibericht", "note:Gutachter kommt Montag"}) {
		t.Errorf("spouse timeline = %v", got)
	}
	// The spouse cannot add the owner's private record (not visible) but adds an own private one.
	if _, err := f.svc.AddItem(ctx, b, c.ID, ItemInput{Kind: ItemDocument, SubjectID: &private}); !errors.Is(err, ErrNotFound) {
		t.Errorf("spouse adds a hidden record: %v", err)
	}
	mine := f.refs.put(ItemDocument, b.UserID, scope.Private, "Mein Attest")
	if _, err := f.svc.AddItem(ctx, b, c.ID, ItemInput{Kind: ItemDocument, SubjectID: &mine}); err != nil {
		t.Fatal(err)
	}
	if da, _ := f.svc.Get(ctx, a, c.ID); slices.Contains(titles(da), "Mein Attest") {
		t.Errorf("owner sees the spouse's private record")
	}
	theirs := f.refs.put(ItemTransaction, b.UserID, scope.Household, "Abschleppdienst")
	if _, err := f.svc.AddItem(ctx, b, c.ID, ItemInput{Kind: ItemTransaction, SubjectID: &theirs}); err != nil {
		t.Fatal(err)
	}
	if da, _ := f.svc.Get(ctx, a, c.ID); !slices.Contains(titles(da), "Abschleppdienst") {
		t.Errorf("owner misses the spouse's shared record: %v", titles(da))
	}
	// Co-edit: the spouse changes the status of the household case, but cannot delete or unshare it.
	waiting := StatusWaiting
	if d, err := f.svc.Update(ctx, b, c.ID, Input{Status: &waiting}); err != nil || d.Status != StatusWaiting {
		t.Fatalf("spouse update = %v %v", d.Status, err)
	}
	if err := f.svc.Delete(ctx, b, c.ID); !errors.Is(err, ErrForbidden) {
		t.Errorf("spouse delete: %v", err)
	}
	if _, err := f.svc.SetVisibility(ctx, b, c.ID, scope.Private); !errors.Is(err, ErrForbidden) {
		t.Errorf("spouse unshare: %v", err)
	}
	// Unsharing while the spouse has shared entries is refused (their private entries are invisible to
	// the owner and stay dormant with them); after they leave it works and the case is gone for them.
	if _, err := f.svc.SetVisibility(ctx, a, c.ID, scope.Private); !errors.Is(err, ErrConflict) {
		t.Errorf("unshare with spouse entries: %v", err)
	}
	db, _ = f.svc.Get(ctx, b, c.ID)
	for _, it := range db.Items {
		if it.IsMineOf(b) {
			if err := f.svc.RemoveItem(ctx, b, c.ID, it.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := f.svc.SetVisibility(ctx, a, c.ID, scope.Private); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Get(ctx, b, c.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("spouse sees a private case: %v", err)
	}
	if l, err := f.svc.List(ctx, b, ""); err != nil || len(l) != 0 {
		t.Errorf("spouse list = %v %v", l, err)
	}
	// Closing sets the day; the owner deletes it.
	closed := StatusClosed
	if d, err := f.svc.Update(ctx, a, c.ID, Input{Status: &closed}); err != nil || d.ClosedOn == nil {
		t.Fatalf("close = %v %v", d.ClosedOn, err)
	}
	if err := f.svc.Delete(ctx, a, c.ID); err != nil {
		t.Fatal(err)
	}
}

func (it Item) IsMineOf(s scope.Scope) bool { return it.OwnerID == s.UserID }

func TestCaseItemsFollowDocument(t *testing.T) {
	f := newFixture(t, nil, nil)
	ctx := context.Background()
	a := f.hh.A
	hh := scope.Household
	c, err := f.svc.Create(ctx, a, Input{Title: strp("Steuer 2025"), Visibility: &hh})
	if err != nil {
		t.Fatal(err)
	}
	doc := f.refs.put(ItemDocument, a.UserID, scope.Household, "Bescheid")
	if _, err := f.svc.AddItem(ctx, a, c.ID, ItemInput{Kind: ItemDocument, SubjectID: &doc}); err != nil {
		t.Fatal(err)
	}
	// The document is unshared: the item follows in the same transaction.
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		return DocumentDerived{}.SetSubjectVisibility(ctx, tx, ItemDocument, doc, scope.Private)
	}); err != nil {
		t.Fatal(err)
	}
	f.refs.set(ItemDocument, doc, scope.Private)
	if d, _ := f.svc.Get(ctx, f.hh.B, c.ID); len(d.Items) != 0 {
		t.Errorf("spouse still sees %v", titles(d))
	}
	if d, _ := f.svc.Get(ctx, a, c.ID); len(d.Items) != 1 || d.Items[0].Visibility != scope.Private {
		t.Errorf("owner item = %+v", d.Items)
	}
	// Deleted: the item goes.
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		return DocumentDerived{}.DeleteSubject(ctx, tx, ItemDocument, doc)
	}); err != nil {
		t.Fatal(err)
	}
	if d, _ := f.svc.Get(ctx, a, c.ID); len(d.Items) != 0 {
		t.Errorf("after delete %v", titles(d))
	}
}

func TestCaseTasksAndSteps(t *testing.T) {
	f := newFixture(t, nil, nil)
	ctx := context.Background()
	a := f.hh.A
	hh := scope.Household
	kind := KindAccident
	c, err := f.svc.Create(ctx, a, Input{Title: strp("Kfz-Unfall"), Kind: &kind, Visibility: &hh, OpenedOn: dayp("2026-03-10")})
	if err != nil {
		t.Fatal(err)
	}
	steps, err := f.svc.Steps(ctx, a, c.ID)
	if err != nil || len(steps) != 3 {
		t.Fatalf("steps = %+v %v", steps, err)
	}
	if steps[0].Law != "§104 Abs. 1 VVG" || steps[0].Due.Format(time.DateOnly) != "2026-03-17" {
		t.Errorf("liability step = %+v", steps[0])
	}
	if steps[2].Due.Format(time.DateOnly) != "2029-12-31" {
		t.Errorf("limitation = %v", steps[2].Due)
	}
	d, err := f.svc.AddTask(ctx, a, c.ID, NewTask{Title: steps[0].Title, Due: steps[0].Due})
	if err != nil {
		t.Fatal(err)
	}
	if len(f.tasks.got) != 1 {
		t.Fatalf("tasks = %+v", f.tasks.got)
	}
	got := f.tasks.got[0]
	if got.SourceKind != SubjectCase || got.SourceID != c.ID || got.Visibility != scope.Household || got.DedupeKey == "" {
		t.Errorf("task = %+v", got)
	}
	if len(d.Items) != 1 || d.Items[0].Kind != ItemTask || d.Items[0].Origin != "created" ||
		d.Items[0].OccurredOn.Format(time.DateOnly) != "2026-03-17" {
		t.Errorf("timeline = %+v", d.Items)
	}
	if cs, err := f.svc.ForSubject(ctx, f.hh.B, ItemTask, f.tasks.ids[0]); err != nil || len(cs) != 1 {
		t.Errorf("for subject = %v %v", cs, err)
	}
	if _, err := f.svc.Steps(ctx, a, uuid.New()); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown case steps: %v", err)
	}
	if _, err := f.svc.Create(ctx, a, Input{Title: strp("  ")}); !errors.Is(err, ErrInvalid) {
		t.Errorf("empty title: %v", err)
	}
}

func TestSuggestPure(t *testing.T) {
	a := uuid.New()
	d1, d2, d3, lone := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	ref := DocRef{Kind: "claim", Value: "KS202600981", Display: "KS-2026-00981"}
	tax := DocRef{Kind: "tax_number", Value: "2712345678", Display: "27/123/45678"}
	docs := []SourceDocument{
		{ID: d1, OwnerID: a, Title: "Schadenmeldung Kfz Unfall", Issuer: "HUK-COBURG", Date: dayp("2026-03-01"), Refs: []DocRef{ref}},
		{ID: d2, OwnerID: a, Title: "Gutachten", Issuer: "DEKRA", Date: dayp("2026-03-20"), Refs: []DocRef{ref}},
		{ID: d3, OwnerID: a, Title: "Einkommensteuerbescheid 2025", Issuer: "Finanzamt Mitte", Date: dayp("2026-06-01"), Refs: []DocRef{tax}},
		{ID: lone, OwnerID: a, Title: "Brief", Issuer: "X", Date: dayp("2026-01-01"), Refs: []DocRef{{Kind: "file", Value: "VG12345", Display: "VG-12345"}}},
	}
	pay := uuid.New()
	bookings := []finport.Booking{{ID: pay, BookingDate: *dayp("2026-07-01"), Name: "Finanzamt Mitte", Amount: decimal.RequireFromString("-812.00"),
		Currency: "EUR", Purpose: "StNr 27/123/45678 ESt 2025"}}
	out := suggest(suggestInput{docs: docs, bookings: bookings, dismissed: map[string]bool{}})
	if len(out) != 2 {
		t.Fatalf("suggestions = %+v", out)
	}
	// Newest first: the tax case (Bescheid + payment), then the accident (two letters).
	if out[0].Kind != KindTax || len(out[0].Records) != 2 || out[0].Records[1].Kind != ItemTransaction {
		t.Errorf("tax = %+v", out[0])
	}
	if out[1].Kind != KindAccident || len(out[1].Records) != 2 || out[1].Title != "HUK-COBURG · KS-2026-00981" {
		t.Errorf("accident = %+v", out[1])
	}
	// A case holding one of the letters gets the other offered; dismissed keys stay away.
	cid := uuid.New()
	out = suggest(suggestInput{docs: docs, bookings: bookings, dismissed: map[string]bool{out[0].Key: true},
		cases: []caseRefs{{c: Case{ID: cid, Title: "Unfall"}, items: map[string]bool{"document:" + d1.String(): true}}}})
	if len(out) != 1 || out[0].CaseID == nil || *out[0].CaseID != cid || len(out[0].Records) != 1 || out[0].Records[0].ID != d2 {
		t.Errorf("add to case = %+v", out)
	}
}

// A seller's own Steuernummer on its letterhead is no tax matter of the household: its invoices are
// not grouped by it. The household's own tax letters are, with a title free of any language's words.
func TestSuggestTaxNumberOnlyFromTaxLetters(t *testing.T) {
	a := uuid.New()
	shopTax := DocRef{Kind: "tax_number", Value: "1122233333", Display: "11/222/33333"}
	ownTax := DocRef{Kind: "tax_number", Value: "4455566666", Display: "44/555/66666"}
	var docs []SourceDocument
	for i, kind := range []string{"invoice", "invoice", "other", "receipt"} {
		docs = append(docs, SourceDocument{ID: uuid.New(), OwnerID: a, Title: fmt.Sprintf("Rechnung %d", i), Issuer: "Example Shop GmbH",
			DocType: kind, Date: dayp("2026-02-0" + fmt.Sprint(i+1)), Refs: []DocRef{shopTax}})
	}
	docs = append(docs,
		SourceDocument{ID: uuid.New(), OwnerID: a, Title: "Bescheid", Issuer: "Finanzamt Example", DocType: "bank_letter",
			Date: dayp("2026-05-01"), Refs: []DocRef{ownTax}},
		SourceDocument{ID: uuid.New(), OwnerID: a, Title: "Anfrage", DocType: "tax_notice",
			Date: dayp("2026-06-01"), Refs: []DocRef{ownTax}})
	out := suggest(suggestInput{docs: docs, dismissed: map[string]bool{}})
	if len(out) != 1 {
		t.Fatalf("suggestions = %+v", out)
	}
	sg := out[0]
	if sg.Reference != "44/555/66666" || sg.Kind != KindTax || len(sg.Records) != 2 {
		t.Errorf("tax suggestion = %+v", sg)
	}
	if sg.Issuer != "Finanzamt Example" || sg.Year != 2026 || sg.Title != "Finanzamt Example · 44/555/66666 · 2026" {
		t.Errorf("title parts = %q %q %d", sg.Title, sg.Issuer, sg.Year)
	}
}

func TestSuggestionsAcceptAndDismiss(t *testing.T) {
	ref := DocRef{Kind: "aktenzeichen", Value: "LEA12345", Display: "LEA-12345"}
	f := newFixture(t, nil, nil)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	d1 := f.refs.put(ItemDocument, a.UserID, scope.Household, "Einladung Ausländerbehörde")
	d2 := f.refs.put(ItemDocument, a.UserID, scope.Private, "Fiktionsbescheinigung")
	f.docs.docs = []SourceDocument{
		{ID: d1, OwnerID: a.UserID, Visibility: scope.Household, Title: "Einladung", Issuer: "Landesamt für Einwanderung", Date: dayp("2026-04-01"), Refs: []DocRef{ref}},
		{ID: d2, OwnerID: a.UserID, Visibility: scope.Private, Title: "Fiktionsbescheinigung", Issuer: "Landesamt für Einwanderung", Date: dayp("2026-05-01"), Refs: []DocRef{ref}},
	}
	// The spouse sees one shared letter only: no suggestion built from the owner's private one.
	if sb, err := f.svc.Suggestions(ctx, b); err != nil || len(sb) != 0 {
		t.Fatalf("spouse suggestions = %+v %v", sb, err)
	}
	sa, err := f.svc.Suggestions(ctx, a)
	if err != nil || len(sa) != 1 || sa[0].Kind != KindResidence {
		t.Fatalf("owner suggestions = %+v %v", sa, err)
	}
	// Each record links to its page, named as the rest of the app names it.
	for _, r := range sa[0].Records {
		if r.URL != "/x/"+r.ID.String() {
			t.Errorf("record %v url = %q", r.ID, r.URL)
		}
	}
	if sa[0].Records[0].Title != "Einladung Ausländerbehörde" {
		t.Errorf("record title = %q", sa[0].Records[0].Title)
	}
	d, err := f.svc.AcceptSuggestion(ctx, a, AcceptInput{Key: sa[0].Key, Visibility: scope.Household})
	if err != nil {
		t.Fatal(err)
	}
	if d.Kind != KindResidence || d.Reference != "LEA-12345" || len(d.Items) != 2 || d.OpenedOn.Format(time.DateOnly) != "2026-04-01" {
		t.Errorf("case = %+v %v", d.Case, titles(d))
	}
	if again, _ := f.svc.Suggestions(ctx, a); len(again) != 0 {
		t.Errorf("accepted suggestion still offered: %+v", again)
	}
	if _, err := f.svc.AcceptSuggestion(ctx, a, AcceptInput{Key: sa[0].Key}); !errors.Is(err, ErrNotFound) {
		t.Errorf("accept twice: %v", err)
	}
	// A third letter later: offered for the case, then dismissed.
	d3 := f.refs.put(ItemDocument, a.UserID, scope.Private, "Termin")
	f.docs.docs = append(f.docs.docs, SourceDocument{ID: d3, OwnerID: a.UserID, Visibility: scope.Private, Title: "Termin",
		Issuer: "Landesamt für Einwanderung", Date: dayp("2026-06-01"), Refs: []DocRef{ref}})
	sa, err = f.svc.Suggestions(ctx, a)
	if err != nil || len(sa) != 1 || sa[0].CaseID == nil || *sa[0].CaseID != d.ID || len(sa[0].Records) != 1 {
		t.Fatalf("add-to-case suggestion = %+v %v", sa, err)
	}
	if err := f.svc.DismissSuggestion(ctx, a, sa[0].Key); err != nil {
		t.Fatal(err)
	}
	if again, _ := f.svc.Suggestions(ctx, a); len(again) != 0 {
		t.Errorf("dismissed still offered: %+v", again)
	}
}

func TestCasesIsolation(t *testing.T) {
	d := dbtest.New(t)
	read := func(table string) dbtest.ReadFunc {
		return func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
			var n int
			err := tx.QueryRow(ctx, `SELECT count(*) FROM `+table+` WHERE id = $1`, id).Scan(&n)
			return n > 0, err
		}
	}
	newCase := func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
		var id uuid.UUID
		err := tx.QueryRow(ctx, `INSERT INTO cases (owner_id, household_id, visibility, title) VALUES ($1, $2, $3, 'x')
			RETURNING id`, s.UserID, s.HouseholdID, string(v)).Scan(&id)
		return id, err
	}
	t.Run("cases", func(t *testing.T) { dbtest.AssertIsolation(t, d, newCase, read("cases")) })
	t.Run("case_items", func(t *testing.T) {
		dbtest.AssertIsolation(t, d, func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			c, err := newCase(ctx, tx, s, scope.Household)
			if err != nil {
				return c, err
			}
			var id uuid.UUID
			err = tx.QueryRow(ctx, `INSERT INTO case_items (owner_id, household_id, visibility, case_id, subject_kind, subject_id)
				VALUES ($1, $2, $3, $4, 'document', gen_random_uuid()) RETURNING id`, s.UserID, s.HouseholdID, string(v), c).Scan(&id)
			return id, err
		}, read("case_items"))
	})
	t.Run("case_items email", func(t *testing.T) {
		// §9.11: an email item is private, always.
		dbtest.AssertIsolation(t, d, func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			c, err := newCase(ctx, tx, s, scope.Household)
			if err != nil {
				return c, err
			}
			var id uuid.UUID
			err = tx.QueryRow(ctx, `INSERT INTO case_items (owner_id, household_id, visibility, case_id, subject_kind, subject_id)
				VALUES ($1, $2, $3, $4, 'email', gen_random_uuid()) RETURNING id`, s.UserID, s.HouseholdID, string(v), c).Scan(&id)
			return id, err
		}, read("case_items"), dbtest.PrivateOnly())
	})
	t.Run("case_dismissals", func(t *testing.T) {
		dbtest.AssertIsolation(t, d, func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			var id uuid.UUID
			err := tx.QueryRow(ctx, `INSERT INTO case_dismissals (owner_id, household_id, visibility, key) VALUES ($1, $2, $3, $4)
				RETURNING id`, s.UserID, s.HouseholdID, string(v), uuid.NewString()).Scan(&id)
			return id, err
		}, read("case_dismissals"), dbtest.PrivateOnly())
	})
}
