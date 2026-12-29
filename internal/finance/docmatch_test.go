package finance

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// fakeDocuments stands in for the documents module with its visibility rules: own documents and
// the other member's shared ones.
type fakeDocuments struct {
	mu    sync.Mutex
	items []PayDocument
}

func (f *fakeDocuments) add(d PayDocument) PayDocument {
	f.mu.Lock()
	defer f.mu.Unlock()
	if d.ID == uuid.Nil {
		d.ID = uuid.New()
	}
	if d.Visibility == "" {
		d.Visibility = scope.Private
	}
	if d.Currency == "" {
		d.Currency = "EUR"
	}
	if d.Filename == "" {
		d.Filename = "scan.pdf"
	}
	if d.Source == "" {
		d.Source = "drive"
	}
	f.items = append(f.items, d)
	return d
}

func (f *fakeDocuments) share(id uuid.UUID, v scope.Visibility) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.items {
		if f.items[i].ID == id {
			f.items[i].Visibility = v
		}
	}
}

func (f *fakeDocuments) remove(id uuid.UUID) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.items = slices.DeleteFunc(f.items, func(d PayDocument) bool { return d.ID == id })
}

func (f *fakeDocuments) PaymentDocuments(_ context.Context, s scope.Scope, flt DocumentFilter) ([]PayDocument, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []PayDocument
	for _, d := range f.items {
		mine := d.OwnerID == s.UserID
		if (!mine && d.Visibility != scope.Household) || (flt.OwnOnly && !mine) || (flt.IDs != nil && !slices.Contains(flt.IDs, d.ID)) {
			continue
		}
		out = append(out, d)
	}
	return out, nil
}

func payDoc(owner scope.Scope, kind, issuer, total, date string) PayDocument {
	d := day(date)
	return PayDocument{OwnerID: owner.UserID, Kind: kind, Issuer: issuer, Title: issuer, Total: decimal.RequireFromString(total),
		Date: &d, CreatedAt: t0}
}

func linkRows(t *testing.T, f *fixture, s scope.Scope, from uuid.UUID) (kinds []string, vis []string) {
	t.Helper()
	err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		rows, err := tx.Query(context.Background(), `SELECT from_kind, visibility FROM evidence_links WHERE from_id = $1 ORDER BY to_id`, from)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var k, v string
			if err := rows.Scan(&k, &v); err != nil {
				return err
			}
			kinds, vis = append(kinds, k), append(vis, v)
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	return kinds, vis
}

// TestDocumentReceipts: a shared Drive scan of an invoice matches a booking on the shared account
// (document → transaction, household); the spouse sees it in the list and the drawer with the
// document as its file. A mail attachment whose email has a receipt is not matched twice. A private
// document's verdict and links stay A's alone; unsharing and deleting the document carry them.
func TestDocumentReceipts(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	joint := f.account(t, A, "DE02120300000000202051", scope.Household)
	f.ingest(t, A, joint, raw("2026-03-05", "-84.00", "Stadtwerke Berlin", "Rechnung RE-2026-0042"),
		raw("2026-03-11", "-23.45", "REWE SAGT DANKE", ""), raw("2026-03-15", "-19.90", "Apotheke am Markt", ""))
	src := &fakePayables{}
	mail := src.add(payable(A, "receipt", "REWE Markt GmbH", "23.45", "2026-03-10"))
	docs := &fakeDocuments{}
	inv := payDoc(A, "invoice", "Stadtwerke Berlin GmbH", "84.00", "2026-03-01")
	inv.Visibility, inv.Refs = scope.Household, []string{"RE-2026-0042"}
	inv = docs.add(inv)
	// The PDF of the REWE mail: the mail receipt covers it.
	attached := docs.add(PayDocument{ID: mail.Documents[0].ID, OwnerID: A.UserID, Kind: "receipt", Issuer: "REWE",
		Total: decimal.RequireFromString("23.45"), Date: dayPtr("2026-03-10"), CreatedAt: t0})
	private := docs.add(payDoc(A, "receipt", "Apotheke am Markt", "19.90", "2026-03-14"))
	svc := f.receipts(src, &fakeTasks{}).WithDocuments(docs)
	mustMatch(t, svc, A)

	got, err := svc.Get(ctx, A, inv.ID)
	if err != nil || got.Status != ReceiptMatched || got.Source != SourceDocument || len(got.Links) != 1 || got.DocumentSource != "drive" {
		t.Fatalf("invoice document: %+v %v", got, err)
	}
	if kinds, vis := linkRows(t, f, B, inv.ID); !slices.Equal(kinds, []string{"document"}) || !slices.Equal(vis, []string{"household"}) {
		t.Fatalf("spouse sees links %v %v", kinds, vis)
	}
	if _, verdicts := linkCount(t, f, A, attached.ID); verdicts != 0 {
		t.Fatalf("the attachment of a mail receipt got its own verdict")
	}
	if links, verdicts := linkCount(t, f, B, private.ID); links != 0 || verdicts != 0 {
		t.Fatalf("spouse sees %d links, %d verdicts of a private document", links, verdicts)
	}
	if _, vis := linkRows(t, f, A, private.ID); !slices.Equal(vis, []string{"private"}) {
		t.Fatalf("private document's link: %v", vis)
	}

	// The spouse's list: the shared document with its file, nothing of A's private ones.
	list, err := svc.List(ctx, B, ReceiptFilter{})
	if err != nil || len(list.Items) != 1 || list.Items[0].ID != inv.ID || len(list.Items[0].Documents) != 1 ||
		list.Items[0].Documents[0].ID != inv.ID {
		t.Fatalf("spouse's list: %+v %v", list, err)
	}
	if only, err := svc.List(ctx, A, ReceiptFilter{Source: SourceDocument}); err != nil || len(only.Items) != 2 {
		t.Fatalf("owner's documents: %+v %v", only, err)
	}
	stadtwerke, _ := byCounterparty(f.txs(t, B, TxFilter{}), "Stadtwerke Berlin")
	if stadtwerke.ReceiptCount != 1 {
		t.Fatalf("spouse counts %d receipts on the booking", stadtwerke.ReceiptCount)
	}
	if drawer, err := svc.ForTransaction(ctx, B, stadtwerke.ID); err != nil || len(drawer) != 1 || drawer[0].Source != SourceDocument {
		t.Fatalf("spouse's drawer: %+v %v", drawer, err)
	}
	if _, err := svc.Unlink(ctx, B, inv.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("spouse unlinked A's document: %v", err)
	}

	// A second run writes nothing.
	if n := mustMatch(t, svc, A); n != 0 {
		t.Fatalf("second run changed %d verdicts", n)
	}

	// Unsharing the document (documents' hook in its transaction).
	docs.share(inv.ID, scope.Private)
	if err := f.db.InScope(ctx, A, func(tx pgx.Tx) error {
		return DocumentDerived{}.SetSubjectVisibility(ctx, tx, SubjectDocument, inv.ID, scope.Private)
	}); err != nil {
		t.Fatal(err)
	}
	if links, verdicts := linkCount(t, f, B, inv.ID); links != 0 || verdicts != 0 {
		t.Fatalf("after unsharing the spouse sees %d links, %d verdicts", links, verdicts)
	}
	// Deleting it drops verdict and links.
	docs.remove(inv.ID)
	if err := f.db.InScope(ctx, A, func(tx pgx.Tx) error {
		return DocumentDerived{}.DeleteSubject(ctx, tx, SubjectDocument, inv.ID)
	}); err != nil {
		t.Fatal(err)
	}
	if links, verdicts := linkCount(t, f, A, inv.ID); links != 0 || verdicts != 0 {
		t.Fatalf("after deleting %d links, %d verdicts remain", links, verdicts)
	}
}

// TestReceiptLinkFollowsBooking: a shared receipt's link to a booking is household only while the
// booking is; unsharing the account (finance's Derived of transactions) makes it private.
func TestReceiptLinkFollowsBooking(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	own := f.account(t, A, "DE02120300000000202051", scope.Private)
	f.ingest(t, A, own, raw("2026-03-11", "-23.45", "REWE SAGT DANKE", ""))
	src := &fakePayables{}
	p := payable(A, "receipt", "REWE Markt GmbH", "23.45", "2026-03-10")
	p.Visibility = scope.Household
	r := src.add(p)
	svc := f.receipts(src, &fakeTasks{})
	mustMatch(t, svc, A)
	if _, vis := linkRows(t, f, A, r.ID); !slices.Equal(vis, []string{"private"}) {
		t.Fatalf("link to a private booking: %v", vis)
	}
	if links, _ := linkCount(t, f, B, r.ID); links != 0 {
		t.Fatalf("spouse sees a link to A's private booking")
	}
	household := scope.Household
	if _, err := f.svc.UpdateAccount(ctx, A, own.ID, AccountPatch{Visibility: &household}); err != nil {
		t.Fatal(err)
	}
	mustMatch(t, svc, A)
	if _, vis := linkRows(t, f, B, r.ID); !slices.Equal(vis, []string{"household"}) {
		t.Fatalf("after sharing the account: %v", vis)
	}
	// Unsharing: the Derived hook in the account's transaction.
	private := scope.Private
	if _, err := f.svc.UpdateAccount(ctx, A, own.ID, AccountPatch{Visibility: &private}); err != nil {
		t.Fatal(err)
	}
	tx, _ := byCounterparty(f.txs(t, A, TxFilter{}), "REWE SAGT DANKE")
	if err := f.db.InScope(ctx, A, func(t2 pgx.Tx) error {
		return receiptLinks{}.SetSubjectsVisibility(ctx, t2, SubjectTransaction, []uuid.UUID{tx.ID}, scope.Private)
	}); err != nil {
		t.Fatal(err)
	}
	if links, _ := linkCount(t, f, B, r.ID); links != 0 {
		t.Fatalf("after unsharing the account the spouse still sees the link")
	}
}

// TestManualMatchTeachesAlias: matching a receipt by hand to a booking with another name teaches
// the matcher, so the merchant's next receipt matches by itself.
func TestManualMatchTeachesAlias(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	acc := f.account(t, A, "DE02120300000000202051", scope.Private)
	f.ingest(t, A, acc, raw("2026-03-11", "-34.00", "BEISPIELTEL GMBH", ""), raw("2026-03-12", "-34.00", "TEDI", ""),
		raw("2026-04-11", "-34.00", "BEISPIELTEL GMBH", ""), raw("2026-04-12", "-34.00", "TEDI", ""))
	src := &fakePayables{}
	first := src.add(payable(A, "invoice", "Muster Telefon", "34.00", "2026-03-09"))
	svc := f.receipts(src, &fakeTasks{})
	mustMatch(t, svc, A)
	if r, _ := svc.Get(ctx, A, first.ID); r.Status == ReceiptMatched {
		t.Fatalf("setup: matched without the alias")
	}
	var beispieltel uuid.UUID
	for _, x := range f.txs(t, A, TxFilter{}) {
		if x.Counterparty == "BEISPIELTEL GMBH" && x.BookingDate.Month() == 3 {
			beispieltel = x.ID
		}
	}
	if _, err := svc.MatchManually(ctx, A, first.ID, []uuid.UUID{beispieltel}); err != nil {
		t.Fatal(err)
	}
	second := src.add(payable(A, "invoice", "Muster Telefon", "34.00", "2026-04-09"))
	mustMatch(t, svc, A)
	if r, err := svc.Get(ctx, A, second.ID); err != nil || r.Status != ReceiptMatched || len(r.Links) != 1 {
		t.Fatalf("second invoice: %+v %v", r, err)
	}
	// The alias is private to A.
	var n int
	if err := f.db.InScope(ctx, f.hh.B, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM finance_merchant_aliases`).Scan(&n)
	}); err != nil || n != 0 {
		t.Fatalf("spouse sees %d aliases (%v)", n, err)
	}
	// Undoing the manual match forgets what it taught.
	if _, err := svc.Unlink(ctx, A, first.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.db.InScope(ctx, A, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM finance_merchant_aliases`).Scan(&n)
	}); err != nil || n != 0 {
		t.Fatalf("after unlink: %d aliases (%v)", n, err)
	}
}
