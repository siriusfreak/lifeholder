package finance

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The forecast reads balances under RLS (the spouse sees the shared account only) and the caller's
// own invoices awaiting payment (never the other member's, even shared).
func TestForecastReader(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	joint := f.account(t, A, "DE02120300000000202051", scope.Household)
	f.account(t, A, "DE89370400440532013000", scope.Private)
	f.db.MustExec(t, A, `UPDATE accounts SET balance = 1234.56, balance_at = '2026-11-20' WHERE id = $1`, joint.ID)

	src := &fakePayables{hints: map[uuid.UUID]string{}}
	inv := payable(A, "invoice", "Stadtwerke Berlin", "80.00", "2026-11-15")
	inv.Visibility = scope.Household
	src.add(inv)
	// A's Klarna invoice with a stated due date: the matcher makes its «pay by» to-do.
	klarna := payable(A, "invoice", "Moonshot AI", "1741.51", "2026-11-19")
	due := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	klarna.DueOn = &due
	klarna = src.add(klarna)
	zahnarzt := src.add(payable(B, "invoice", "Zahnarzt", "120.00", "2026-11-16"))
	src.hints[zahnarzt.ID] = mailport.HintDebit
	// A's Drive scan of an insurer's invoice collected by direct debit.
	docs := &fakeDocuments{}
	ins := payDoc(A, "invoice", "Allianz Versicherung", "40.00", "2026-11-14")
	ins.PaymentHint = mailport.HintDebit
	ins = docs.add(ins)
	rs := f.receipts(src, &fakeTasks{}).WithDocuments(docs)
	mustMatch(t, rs, A)
	mustMatch(t, rs, B)

	r := ForecastReader{db: f.db, rcpt: rs}
	accs, err := r.AccountBalances(ctx, A)
	if err != nil || len(accs) != 2 {
		t.Fatalf("A's balances %+v %v", accs, err)
	}
	accs, err = r.AccountBalances(ctx, B)
	if err != nil || len(accs) != 1 || accs[0].ID != joint.ID || !accs[0].Shared || accs[0].Balance == nil ||
		accs[0].Balance.StringFixed(2) != "1234.56" || accs[0].Kind == "" {
		t.Fatalf("B's balances %+v %v", accs, err)
	}
	invs, err := r.OpenInvoices(ctx, A)
	if err != nil || len(invs) != 3 {
		t.Fatalf("A's open invoices %+v %v", invs, err)
	}
	for _, inv := range invs {
		switch inv.ExtractionID {
		case klarna.ID:
			if !inv.PayByTask || inv.DueOn == nil || !inv.DueOn.Equal(due) || inv.Document {
				t.Errorf("invoice with a to-do %+v", inv)
			}
		case ins.ID:
			if !inv.Document || !inv.DirectDebit {
				t.Errorf("document invoice %+v", inv)
			}
		default:
			if inv.Merchant != "Stadtwerke Berlin" || inv.Amount.StringFixed(2) != "80.00" || inv.Date == nil || inv.DirectDebit || inv.Document ||
				inv.PayByTask {
				t.Errorf("mail invoice %+v", inv)
			}
		}
	}
	invs, err = r.OpenInvoices(ctx, B)
	if err != nil || len(invs) != 1 || invs[0].Merchant != "Zahnarzt" || !invs[0].DirectDebit || invs[0].PayByTask {
		t.Fatalf("B's open invoices %+v %v", invs, err)
	}
}
