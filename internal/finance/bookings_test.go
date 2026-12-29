package finance

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The subscriptions module reads bookings with their linked receipts under RLS: the spouse sees
// the shared booking but not the owner's private receipt link.
func TestBookingReader(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	joint := f.account(t, A, "DE02120300000000202051", scope.Household)
	own := f.account(t, A, "DE89370400440532013000", scope.Private)
	f.ingest(t, A, joint, raw("2026-03-11", "-23.45", "REWE SAGT DANKE", ""))
	f.ingest(t, A, own, raw("2026-03-12", "-13.99", "NETFLIX.COM", ""))
	src := &fakePayables{}
	src.add(payable(A, "receipt", "REWE Markt GmbH", "23.45", "2026-03-10"))
	mustMatch(t, f.receipts(src, &fakeTasks{}), A)

	r := NewBookingReader(f.db)
	mine, err := r.Bookings(ctx, A, port.BookingFilter{})
	if err != nil || len(mine) != 2 {
		t.Fatalf("A's bookings %+v %v", mine, err)
	}
	var rewe port.Booking
	for _, b := range mine {
		if b.Name == "REWE SAGT DANKE" {
			rewe = b
		}
	}
	if !rewe.Shared || rewe.AccountName == "" || !rewe.Amount.IsNegative() || len(rewe.Payables) != 1 || rewe.Payables[0].Shared {
		t.Fatalf("A's shared booking %+v", rewe)
	}
	spouse, err := r.Bookings(ctx, B, port.BookingFilter{})
	if err != nil || len(spouse) != 1 || spouse[0].ID != rewe.ID || len(spouse[0].Payables) != 0 {
		t.Fatalf("spouse's bookings %+v %v", spouse, err)
	}
	if own, _ := r.Bookings(ctx, B, port.BookingFilter{OwnOnly: true}); len(own) != 0 {
		t.Fatalf("spouse's own %+v", own)
	}
	// The price history reads the category of the booking that paid a receipt: the owner sees it,
	// the spouse — who cannot see the private receipt link — learns nothing.
	if err := f.db.InScope(ctx, A, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE transactions SET category_key = 'groceries.supermarket' WHERE id = $1`, rewe.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	pc := NewPaymentCategoryReader(f.db)
	ext := rewe.Payables[0].ExtractionID
	if cats, err := pc.PaymentCategories(ctx, A, []uuid.UUID{ext, uuid.New()}); err != nil || len(cats) != 1 ||
		cats[ext] != "groceries.supermarket" {
		t.Fatalf("A's payment categories %v %v", cats, err)
	}
	if cats, err := pc.PaymentCategories(ctx, B, []uuid.UUID{ext}); err != nil || len(cats) != 0 {
		t.Fatalf("spouse's payment categories %v %v", cats, err)
	}
	accs, err := r.BookingAccounts(ctx, B)
	if err != nil || len(accs) != 1 || !accs[0].Shared || accs[0].IBANTail != "2051" {
		t.Fatalf("spouse's accounts %+v %v", accs, err)
	}
}
