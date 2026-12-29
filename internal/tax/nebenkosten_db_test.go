package tax

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/internal/taxextras"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// fakeNKSource plays the documents port: each owner's statement documents and payment hints.
type fakeNKSource struct {
	mu    sync.Mutex
	docs  []NKDocument
	hints map[uuid.UUID]string
}

func (f *fakeNKSource) OwnStatementDocuments(_ context.Context, s scope.Scope) ([]NKDocument, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []NKDocument
	for _, d := range f.docs {
		if d.OwnerID == s.UserID {
			out = append(out, d)
		}
	}
	return out, nil
}

func (f *fakeNKSource) PaymentHints(_ context.Context, _ scope.Scope, ids []uuid.UUID) (map[uuid.UUID]string, error) {
	out := map[uuid.UUID]string{}
	for _, id := range ids {
		if h, ok := f.hints[id]; ok {
			out[id] = h
		}
	}
	return out, nil
}

type fakeNKTasks struct {
	mu    sync.Mutex
	tasks map[string]tasksport.NewTask
}

func (f *fakeNKTasks) CreateTask(_ context.Context, s scope.Scope, t tasksport.NewTask) (uuid.UUID, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	// Like the real port: ON CONFLICT (owner_id, dedupe_key) DO NOTHING, an existing to-do never
	// changes (its visibility follows the document through tasks.DocumentDerived instead).
	key := s.UserID.String() + "/" + t.DedupeKey
	if _, had := f.tasks[key]; had {
		return uuid.Nil, false, nil
	}
	f.tasks[key] = t
	return uuid.New(), true, nil
}

func newNKRow(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
	doc, err := newDocumentRow(ctx, tx, s, v)
	if err != nil {
		return uuid.Nil, err
	}
	if _, err := withModules(&Service{}).upsertNK(ctx, tx, s, NKDocument{ID: doc, OwnerID: s.UserID, Visibility: v, CreatedAt: today},
		ParseStatement(nkCertified, nil)); err != nil {
		return uuid.Nil, err
	}
	var id uuid.UUID
	err = tx.QueryRow(ctx, `SELECT id FROM tax_nebenkosten WHERE document_id = $1`, doc).Scan(&id)
	return id, err
}

func TestNebenkostenIsolation(t *testing.T) {
	d := dbtest.New(t)
	dbtest.AssertIsolation(t, d, newNKRow, readRow("tax_nebenkosten"))
}

type nkFixture struct {
	*registerFixture
	nk    *fakeNKSource
	tasks *fakeNKTasks
}

func newNKFixture(t *testing.T) *nkFixture {
	f := &nkFixture{registerFixture: newRegisterFixture(t), nk: &fakeNKSource{hints: map[uuid.UUID]string{}},
		tasks: &fakeNKTasks{tasks: map[string]tasksport.NewTask{}}}
	f.svc.sources.Nebenkosten = f.nk
	f.svc.WithNebenkostenTasks(f.tasks)
	return f
}

// addDoc stores a real documents row (the FK) and offers it to the fake port.
func (f *nkFixture) addDoc(t *testing.T, s scope.Scope, v scope.Visibility, text string, issued string) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		var err error
		id, err = newDocumentRow(context.Background(), tx, s, v)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	f.nk.mu.Lock()
	f.nk.docs = append(f.nk.docs, NKDocument{ID: id, OwnerID: s.UserID, Visibility: v, Title: "Betriebskostenabrechnung 2025",
		Issuer: "Hausverwaltung Muster GmbH", IssuedOn: nkd(issued), CreatedAt: nkd(issued).Add(72 * time.Hour), Text: text})
	f.nk.mu.Unlock()
	return id
}

func (f *nkFixture) share(t *testing.T, s scope.Scope, doc uuid.UUID, v scope.Visibility) {
	t.Helper()
	if err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		if _, err := tx.Exec(context.Background(), `UPDATE documents SET visibility = $2 WHERE id = $1`, doc, string(v)); err != nil {
			return err
		}
		return (NebenkostenDerived{NK: taxextras.Store{}}).SetSubjectVisibility(context.Background(), tx, memberDocument, doc, v)
	}); err != nil {
		t.Fatal(err)
	}
	f.nk.mu.Lock()
	for i := range f.nk.docs {
		if f.nk.docs[i].ID == doc {
			f.nk.docs[i].Visibility = v
		}
	}
	f.nk.mu.Unlock()
}

func (f *nkFixture) findings(t *testing.T, s scope.Scope, year int, rule string) []Finding {
	t.Helper()
	fs, _, err := f.svc.Findings(context.Background(), s, year, false)
	if err != nil {
		t.Fatal(err)
	}
	var out []Finding
	for _, x := range fs {
		if x.RuleID == rule {
			out = append(out, x)
		}
	}
	return out
}

func (f *nkFixture) nkItems(t *testing.T, s scope.Scope, year int) []Item {
	t.Helper()
	its, err := f.svc.Items(context.Background(), s, year)
	if err != nil {
		t.Fatal(err)
	}
	var out []Item
	for _, it := range its {
		if it.Origin == "rule:R080" {
			out = append(out, it)
		}
	}
	return out
}

// A private statement stays the owner's: parsed row, findings, suggested items and to-dos are
// private; the spouse sees, counts and drafts nothing. Shared, both see it; only the owner edits;
// unshared, the unconfirmed household suggestions leave the joint return.
func TestNebenkostenRefreshPrivacy(t *testing.T) {
	f := newNKFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	doc := f.addDoc(t, a, scope.Private, nkCertified, "2026-03-15")

	changed, err := f.svc.RefreshNebenkosten(ctx, a)
	if err != nil || !changed {
		t.Fatalf("refresh: %v %v", changed, err)
	}
	if again, err := f.svc.RefreshNebenkosten(ctx, a); err != nil || again {
		t.Fatalf("second refresh changed=%v err=%v", again, err)
	}
	la, err := f.svc.ListNebenkosten(ctx, a)
	if err != nil || len(la) != 1 || !la[0].Mine || !la[0].HasCertificate || la[0].Visibility != scope.Private {
		t.Fatalf("owner list: %+v %v", la, err)
	}
	if lb, _ := f.svc.ListNebenkosten(ctx, b); len(lb) != 0 {
		t.Fatalf("spouse sees a private statement: %+v", lb)
	}
	// The spouse's own refresh never touches the owner's row.
	if _, err := f.svc.RefreshNebenkosten(ctx, b); err != nil {
		t.Fatal(err)
	}
	if la, _ := f.svc.ListNebenkosten(ctx, a); len(la) != 1 {
		t.Fatal("spouse refresh removed the owner's statement")
	}

	if _, err := f.svc.Evaluate(ctx, a, 2026, "user"); err != nil {
		t.Fatal(err)
	}
	r080 := f.findings(t, a, 2026, "R080")
	// No wages in this household: no ESt to reduce, so no effect and no credit (the title shows the
	// saving after the caps and the tariff tax, not 20 % of the labour).
	if len(r080) != 1 || r080[0].Visibility != scope.Private || r080[0].Params["credit_eur"] != "0.00" ||
		r080[0].Params["haushaltsnah_eur"] != "577.58" {
		t.Fatalf("R080: %+v", r080)
	}
	its := f.nkItems(t, a, 2026)
	if len(its) != 2 || its[0].Visibility != scope.Private || its[0].LabourAmount == nil {
		t.Fatalf("items: %+v", its)
	}
	if _, err := f.svc.Evaluate(ctx, b, 2026, "user"); err != nil {
		t.Fatal(err)
	}
	if fs := f.findings(t, b, 2026, "R080"); len(fs) != 0 {
		t.Fatalf("spouse sees R080: %+v", fs)
	}
	if its := f.nkItems(t, b, 2026); len(its) != 0 {
		t.Fatalf("spouse sees items: %+v", its)
	}
	for k, tk := range f.tasks.tasks {
		if tk.Visibility != scope.Private {
			t.Errorf("task %s is %s", k, tk.Visibility)
		}
	}
	if len(f.tasks.tasks) == 0 {
		t.Error("no objection to-do")
	}

	// Shared: household row, finding and items; the spouse sees them but cannot edit the statement.
	f.share(t, a, doc, scope.Household)
	if _, err := f.svc.RefreshNebenkosten(ctx, a); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Evaluate(ctx, a, 2026, "user"); err != nil {
		t.Fatal(err)
	}
	lb, _ := f.svc.ListNebenkosten(ctx, b)
	if len(lb) != 1 || lb[0].Mine {
		t.Fatalf("spouse list after share: %+v", lb)
	}
	if fs := f.findings(t, b, 2026, "R080"); len(fs) != 1 || fs[0].Visibility != scope.Household {
		t.Fatalf("spouse R080 after share: %+v", fs)
	}
	alloc := NKAllocVorauszahlung
	if _, err := f.svc.UpdateNebenkosten(ctx, b, lb[0].ID, NKPatch{Allocation: &alloc}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("spouse update: %v", err)
	}
	v, err := f.svc.UpdateNebenkosten(ctx, a, lb[0].ID, NKPatch{Allocation: &alloc, ReceivedManual: nkd("2026-03-20")})
	if err != nil || v.Allocation != alloc || v.ReceivedManual == nil || len(v.Years) != 1 || v.Years[0].Year != 2025 {
		t.Fatalf("owner update: %+v %v", v, err)
	}
	if l, err := f.svc.NebenkostenLetter(ctx, b, lb[0].ID); err != nil || l.Body == "" {
		t.Fatalf("letter for the spouse of a shared statement: %v", err)
	}
	alloc = NKAllocAbrechnung
	if _, err := f.svc.UpdateNebenkosten(ctx, a, lb[0].ID, NKPatch{Allocation: &alloc}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Evaluate(ctx, a, 2026, "user"); err != nil {
		t.Fatal(err)
	}
	if its := f.nkItems(t, b, 2026); len(its) != 2 {
		t.Fatalf("spouse items after share: %+v", its)
	}

	// Unshared again: the household suggestions and findings are gone at once (no evaluation in
	// between), the row is private.
	f.share(t, a, doc, scope.Private)
	if its := f.nkItems(t, b, 2026); len(its) != 0 {
		t.Fatalf("spouse items after unshare: %+v", its)
	}
	for _, rule := range []string{"R080", "R083"} {
		if fs := f.findings(t, b, 2026, rule); len(fs) != 0 {
			t.Fatalf("spouse %s after unshare: %+v", rule, fs)
		}
	}
	for k := range f.tasks.tasks {
		if !strings.Contains(k, tasksport.FollowDocumentPrefix+"tax.nk.") {
			t.Errorf("to-do %s does not follow its document", k)
		}
	}
	if lb, _ := f.svc.ListNebenkosten(ctx, b); len(lb) != 0 {
		t.Fatalf("spouse list after unshare: %+v", lb)
	}

	// The document is no statement any more (or deleted): the row and the suggestions go.
	f.nk.mu.Lock()
	f.nk.docs = nil
	f.nk.mu.Unlock()
	if changed, err := f.svc.RefreshNebenkosten(ctx, a); err != nil || !changed {
		t.Fatalf("refresh after removal: %v %v", changed, err)
	}
	if la, _ := f.svc.ListNebenkosten(ctx, a); len(la) != 0 {
		t.Fatalf("row kept: %+v", la)
	}
}

// R084 end to end: a manual §35a item whose invoice says «bar bezahlt».
func TestNebenkostenCashItem(t *testing.T) {
	f := newNKFixture(t)
	ctx := context.Background()
	a := f.hh.A
	var doc uuid.UUID
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		var err error
		doc, err = newDocumentRow(ctx, tx, a, scope.Private)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	f.nk.hints[doc] = "cash"
	it, err := f.svc.CreateItem(ctx, a, 2026, NewItem{Category: CatHandwerker, Description: "Malerarbeiten",
		Amount: dec("800"), LabourAmount: ptr(dec("600")), Visibility: scope.Private})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		_, _, err := insertEvidence(ctx, tx, a, scope.Private, it.ID, EvidenceKey{Kind: memberDocument, ID: doc}, roleInvoice)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Evaluate(ctx, a, 2026, "user"); err != nil {
		t.Fatal(err)
	}
	fs := f.findings(t, a, 2026, "R084")
	if len(fs) != 1 || fs[0].Variant != "item" || fs[0].Visibility != scope.Private {
		t.Fatalf("R084: %+v", fs)
	}
}

// Changing the allocation (or the Zugang that decides the year) after confirming the statement's
// items would claim the same labour in a second year: refused until the owner rejects them.
func TestNebenkostenConfirmedAllocation(t *testing.T) {
	f := newNKFixture(t)
	ctx := context.Background()
	a := f.hh.A
	f.addDoc(t, a, scope.Household, nkCertified, "2026-03-15")
	if _, err := f.svc.RefreshNebenkosten(ctx, a); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Evaluate(ctx, a, 2026, "user"); err != nil {
		t.Fatal(err)
	}
	its := f.nkItems(t, a, 2026)
	if len(its) != 2 {
		t.Fatalf("items: %+v", its)
	}
	confirmed := ItemConfirmed
	if _, err := f.svc.UpdateItem(ctx, a, its[0].ID, ItemPatch{Status: &confirmed}); err != nil {
		t.Fatal(err)
	}
	la, _ := f.svc.ListNebenkosten(ctx, a)
	alloc := NKAllocVorauszahlung
	if _, err := f.svc.UpdateNebenkosten(ctx, a, la[0].ID, NKPatch{Allocation: &alloc}); !errors.Is(err, ErrNKConfirmed) {
		t.Fatalf("allocation change with a confirmed item: %v", err)
	}
	// A Zugang that does not move any year is fine.
	if _, err := f.svc.UpdateNebenkosten(ctx, a, la[0].ID, NKPatch{ReceivedManual: nkd("2026-03-20")}); err != nil {
		t.Fatal(err)
	}
	rejected := ItemRejected
	if _, err := f.svc.UpdateItem(ctx, a, its[0].ID, ItemPatch{Status: &rejected}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.UpdateNebenkosten(ctx, a, la[0].ID, NKPatch{Allocation: &alloc}); err != nil {
		t.Fatalf("after rejecting: %v", err)
	}
}

// Unsharing moves the statement's household findings to the owner; deleting it resolves them all.
func TestNebenkostenDeleteDropsFindings(t *testing.T) {
	f := newNKFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	doc := f.addDoc(t, a, scope.Household, nkCertified, "2026-03-15")
	if _, err := f.svc.RefreshNebenkosten(ctx, a); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Evaluate(ctx, a, 2026, "user"); err != nil {
		t.Fatal(err)
	}
	if fs := f.findings(t, b, 2026, "R080"); len(fs) != 1 {
		t.Fatalf("spouse R080: %+v", fs)
	}
	// Unshared: the household finding moves to the owner at once.
	f.share(t, a, doc, scope.Private)
	if fs := f.findings(t, b, 2026, "R080"); len(fs) != 0 {
		t.Fatalf("spouse R080 after unshare: %+v", fs)
	}
	if fs := f.findings(t, a, 2026, "R080"); len(fs) != 1 || fs[0].Visibility != scope.Private {
		t.Fatalf("owner R080 after unshare: %+v", fs)
	}
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		return (NebenkostenDerived{NK: taxextras.Store{}}).DeleteSubject(ctx, tx, memberDocument, doc)
	}); err != nil {
		t.Fatal(err)
	}
	for _, s := range []scope.Scope{a, b} {
		if fs := f.findings(t, s, 2026, "R080"); len(fs) != 0 {
			t.Errorf("R080 after delete: %+v", fs)
		}
	}
}

// Review: accepting a §35a register line of a purchase backed by a statement whose R080 item is
// already confirmed would claim the same labour twice; the accept-time check finds that item.
func TestConfirmedNKItemOnPurchase(t *testing.T) {
	f := newRegisterFixture(t)
	ctx := context.Background()
	a := f.hh.A
	doc, other := uuid.New(), uuid.New()
	p := Purchase{Members: []PurchaseMember{{SubjectKind: memberDocument, SubjectID: doc}}}
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		y, _, err := ensureYear(ctx, tx, a, 2025)
		if err != nil {
			return err
		}
		mk := func(key string, st ItemStatus) (uuid.UUID, error) {
			id, _, err := newRegisterItem(ctx, tx, a, y.ID, Item{Visibility: scope.Private, Category: CatHaushaltsnah,
				Description: "Nebenkostenabrechnung", Amount: dec("577.58"), DeductibleShare: dec("1"), Status: st,
				Origin: "rule:R080", OriginKey: key})
			return id, err
		}
		if _, err := mk(nkItemKey(other, NKHaushaltsnah), ItemConfirmed); err != nil {
			return err
		}
		if _, err := mk(nkItemKey(doc, NKHandwerker), ItemSuggested); err != nil {
			return err
		}
		if id, err := confirmedNKItemOn(ctx, tx, y.ID, p); err != nil || id != uuid.Nil {
			t.Errorf("only another statement / a suggestion: %v %v", id, err)
		}
		want, err := mk(nkItemKey(doc, NKHaushaltsnah), ItemConfirmed)
		if err != nil {
			return err
		}
		if id, err := confirmedNKItemOn(ctx, tx, y.ID, p); err != nil || id != want {
			t.Errorf("confirmed R080 item: %v %v, want %v", id, err, want)
		}
		if id, err := confirmedNKItemOn(ctx, tx, y.ID, Purchase{}); err != nil || id != uuid.Nil {
			t.Errorf("purchase without a document: %v %v", id, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
