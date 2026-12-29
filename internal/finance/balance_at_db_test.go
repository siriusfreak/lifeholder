package finance

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// netWorthWalk is net worth's balance of a on d (networth balanceOn + undisclosedOn), over the
// readers net worth reads it from: the bank's balance walked with the bookings in between, the
// hidden bookings through their per-day sums. BalanceAt must give the same figure.
func netWorthWalk(a port.AccountBalance, bookings []port.Booking, hidden []port.UndisclosedDay, d time.Time) decimal.Decimal {
	bal := *a.Balance
	at := d
	if a.BalanceAt != nil {
		at = balanceDay(*a.BalanceAt)
	}
	for _, b := range bookings {
		if b.AccountID != a.ID || b.CategoryKey == duplicateCategory {
			continue
		}
		bd := balanceDay(b.BookingDate)
		switch {
		case bd.After(d) && !bd.After(at):
			bal = bal.Sub(b.Amount)
		case bd.After(at) && !bd.After(d):
			bal = bal.Add(b.Amount)
		}
	}
	for _, u := range hidden {
		if u.AccountID != a.ID {
			continue
		}
		ud := balanceDay(u.Day)
		switch {
		case ud.After(d) && !ud.After(at):
			bal = bal.Sub(u.Amount)
		case ud.After(at) && !ud.After(d):
			bal = bal.Add(u.Amount)
		}
	}
	return bal
}

func TestBalanceAtWalksLikeNetWorth(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	joint := f.share(t, a, f.account(t, a, "DE02120300000000202051", scope.Private), scope.Household)
	own := f.account(t, a, "DE89370400440532013000", scope.Private)
	f.ingest(t, a, joint, raw("2026-11-03", "-50.00", "REWE Markt", "Einkauf"),
		raw("2026-11-04", "-300.00", "Juwelier Schmidt", "Ring"),
		raw("2026-11-10", "-40.00", "Stadtwerke", "Abschlag doppelt"),
		raw("2026-11-25", "2000.00", "Arbeitgeber GmbH", "Gehalt"))
	f.ingest(t, a, own, raw("2026-11-04", "-9.99", "Netflix", "Abo"))
	f.db.MustExec(t, a, `UPDATE accounts SET balance = 1000.00, balance_at = '2026-11-20' WHERE id = $1`, joint.ID)
	f.db.MustExec(t, a, `UPDATE transactions SET category_key = $2 WHERE account_id = $1 AND counterparty = 'Stadtwerke'`,
		joint.ID, duplicateCategory)
	all := f.txs(t, a, TxFilter{Scope: ListAll})
	gift, _ := byCounterparty(all, "Juwelier Schmidt")
	if _, err := f.svc.SetTransactionHidden(ctx, a, gift.ID, true); err != nil {
		t.Fatal(err)
	}

	bal := NewBalances(f.db)
	want := map[string]string{"2026-11-01": "1350.00", "2026-11-03": "1300.00", "2026-11-20": "1000.00", "2026-11-30": "3000.00"}
	for _, who := range []scope.Scope{a, b} {
		accs, err := ForecastReader{db: f.db}.AccountBalances(ctx, who)
		if err != nil {
			t.Fatal(err)
		}
		bookings, err := NewBookingReader(f.db).Bookings(ctx, who, port.BookingFilter{})
		if err != nil {
			t.Fatal(err)
		}
		hidden, err := NewBookingReader(f.db).UndisclosedDays(ctx, who, time.Time{})
		if err != nil {
			t.Fatal(err)
		}
		for d := day("2026-10-25"); !d.After(day("2026-12-05")); d = d.AddDate(0, 0, 1) {
			got, err := bal.BalancesAt(ctx, who, d)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != len(accs) {
				t.Fatalf("%s sees %d balances and %d accounts", d.Format(time.DateOnly), len(got), len(accs))
			}
			for _, acc := range accs {
				var g port.Balance
				for _, x := range got {
					if x.AccountID == acc.ID {
						g = x
					}
				}
				if acc.Balance == nil {
					if g.Amount != nil || g.Origin != port.OriginUnknown || g.Reason != port.ReasonNoBalance {
						t.Errorf("%s: an account without a balance is %v %s, want unknown", d.Format(time.DateOnly), g.Amount, g.Origin)
					}
					continue
				}
				nw := netWorthWalk(acc, bookings, hidden, d)
				if g.Amount == nil || !g.Amount.Equal(nw) {
					t.Errorf("%s on %s: BalanceAt %v, net worth %s", acc.Name, d.Format(time.DateOnly), g.Amount, nw)
				}
				if w, ok := want[d.Format(time.DateOnly)]; ok && acc.ID == joint.ID && g.Amount.StringFixed(2) != w {
					t.Errorf("joint on %s = %s, want %s", d.Format(time.DateOnly), g.Amount.StringFixed(2), w)
				}
				wantOrigin := port.OriginComputed
				if d.Equal(day("2026-11-20")) {
					wantOrigin = port.OriginProvider
				}
				if g.Origin != wantOrigin || (wantOrigin == port.OriginComputed) != (g.AnchorOn != nil) {
					t.Errorf("joint on %s: origin %s anchor %v", d.Format(time.DateOnly), g.Origin, g.AnchorOn)
				}
			}
		}
	}
	if _, err := bal.BalanceAt(ctx, b, own.ID, day("2026-11-30")); !errors.Is(err, ErrNotFound) {
		t.Errorf("the other member's private account: %v", err)
	}
}

func TestBalanceAtEnteredValueWins(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	joint := f.share(t, a, f.account(t, a, "DE02120300000000202051", scope.Private), scope.Household)
	own := f.account(t, a, "DE89370400440532013000", scope.Private)
	f.ingest(t, a, joint, raw("2026-11-03", "-50.00", "REWE Markt", "Einkauf"))
	f.ingest(t, a, own, raw("2026-11-04", "-9.99", "Netflix", "Abo"), raw("2027-01-02", "-20.00", "Bäcker", "Brot"))
	f.db.MustExec(t, a, `UPDATE accounts SET balance = 1000.00, balance_at = '2026-11-20' WHERE id = $1`, joint.ID)
	bal := NewBalances(f.db)

	// A value entered for the day overrides the computed one, for both members.
	st, err := bal.PutStatement(ctx, a, port.Statement{SubjectKind: port.SubjectBankAccount, SubjectID: joint.ID,
		On: day("2026-11-01"), Amount: decimal.RequireFromString("1400.00"), Origin: port.OriginEntered, Note: " checked "})
	if err != nil {
		t.Fatal(err)
	}
	if !st.Shared || st.Note != "checked" || st.Currency != "EUR" {
		t.Errorf("stored %+v", st)
	}
	for _, who := range []scope.Scope{a, b} {
		got, err := bal.BalanceAt(ctx, who, joint.ID, day("2026-11-01"))
		if err != nil || got.Amount == nil || got.Amount.StringFixed(2) != "1400.00" || got.Origin != port.OriginEntered ||
			got.StatementID == nil || *got.StatementID != st.ID {
			t.Errorf("entered value for %v: %+v %v", who.UserID, got, err)
		}
		// The next day is computed from the bank's balance again.
		next, err := bal.BalanceAt(ctx, who, joint.ID, day("2026-11-02"))
		if err != nil || next.Amount.StringFixed(2) != "1050.00" || next.Origin != port.OriginComputed {
			t.Errorf("the day after: %+v %v", next, err)
		}
	}
	// The other member cannot replace A's value, nor store one for A's private account.
	if _, err := bal.PutStatement(ctx, b, port.Statement{SubjectKind: port.SubjectBankAccount, SubjectID: joint.ID,
		On: day("2026-11-01"), Amount: decimal.RequireFromString("1.00"), Origin: port.OriginEntered}); !errors.Is(err, ErrForbidden) {
		t.Errorf("B over A's value: %v", err)
	}
	if _, err := bal.PutStatement(ctx, b, port.Statement{SubjectKind: port.SubjectBankAccount, SubjectID: own.ID,
		On: day("2026-11-01"), Amount: decimal.RequireFromString("1.00"), Origin: port.OriginEntered}); !errors.Is(err, ErrNotFound) {
		t.Errorf("B on A's private account: %v", err)
	}

	// An account without a bank balance is unknown, until a statement gives an anchor: the days after
	// it are walked from it, the statement's own day is the statement's.
	if got, err := bal.BalanceAt(ctx, a, own.ID, day("2027-01-01")); err != nil || got.Amount != nil || got.Origin != port.OriginUnknown {
		t.Fatalf("no balance: %+v %v", got, err)
	}
	jan, err := bal.PutStatement(ctx, a, port.Statement{SubjectKind: port.SubjectBankAccount, SubjectID: own.ID,
		On: day("2027-01-01"), Amount: decimal.RequireFromString("500.00"), Origin: port.OriginStatement})
	if err != nil || jan.Shared {
		t.Fatalf("statement %+v %v", jan, err)
	}
	if got, err := bal.BalanceAt(ctx, a, own.ID, day("2027-01-01")); err != nil || got.Amount.StringFixed(2) != "500.00" ||
		got.Origin != port.OriginStatement {
		t.Errorf("the statement's day: %+v %v", got, err)
	}
	got, err := bal.BalanceAt(ctx, a, own.ID, day("2027-01-05"))
	if err != nil || got.Amount == nil || got.Amount.StringFixed(2) != "480.00" || got.Origin != port.OriginComputed ||
		got.AnchorOn == nil || !got.AnchorOn.Equal(day("2027-01-01")) {
		t.Errorf("walked from the statement: %+v %v", got, err)
	}
	if got, _ := bal.BalanceAt(ctx, a, own.ID, day("2026-12-31")); got.Origin != port.OriginUnknown {
		t.Errorf("before the only statement: %+v", got)
	}

	// Statements of a day: B sees the shared one only; a broker account's value takes the caller's
	// visibility.
	broker := uuid.New()
	if _, err := bal.PutStatement(ctx, a, port.Statement{SubjectKind: port.SubjectBrokerAccount, SubjectID: broker,
		On: day("2027-01-01"), Amount: decimal.RequireFromString("100000.00"), Origin: port.OriginStatement, Shared: true}); err != nil {
		t.Fatal(err)
	}
	for who, n := range map[scope.Scope]int{a: 2, b: 1} {
		sts, err := bal.StatementsAt(ctx, who, day("2027-01-01"))
		if err != nil || len(sts) != n {
			t.Errorf("%v sees %d statements, want %d: %v", who.UserID, len(sts), n, err)
		}
	}
	// Replacing and deleting are the owner's.
	if _, err := bal.PutStatement(ctx, a, port.Statement{SubjectKind: port.SubjectBankAccount, SubjectID: own.ID,
		On: day("2027-01-01"), Amount: decimal.RequireFromString("510.00"), Origin: port.OriginStatement}); err != nil {
		t.Fatal(err)
	}
	if got, _ := bal.BalanceAt(ctx, a, own.ID, day("2027-01-01")); got.Amount.StringFixed(2) != "510.00" {
		t.Errorf("replaced value %+v", got)
	}
	if err := bal.DeleteStatement(ctx, b, st.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("B deleting A's value: %v", err)
	}
	if err := bal.DeleteStatement(ctx, a, st.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := bal.BalanceAt(ctx, a, joint.ID, day("2026-11-01")); got.Origin != port.OriginComputed {
		t.Errorf("after deleting the entered value: %+v", got)
	}
	for _, bad := range []port.Statement{
		{SubjectKind: "document", SubjectID: own.ID, On: day("2027-01-01"), Origin: port.OriginEntered},
		{SubjectKind: port.SubjectBankAccount, SubjectID: own.ID, On: day("2027-01-01"), Origin: port.OriginProvider},
		{SubjectKind: port.SubjectBankAccount, SubjectID: own.ID, On: day("2027-01-01"), Origin: port.OriginEntered,
			Amount: decimal.RequireFromString("0.001")},
		{SubjectKind: port.SubjectBankAccount, SubjectID: own.ID, On: day("1999-12-31"), Origin: port.OriginEntered},
		{SubjectKind: port.SubjectBankAccount, SubjectID: own.ID, On: day("2027-01-01"), Origin: port.OriginEntered, Currency: "eur"},
	} {
		if _, err := bal.PutStatement(ctx, a, bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("%+v: %v, want invalid", bad, err)
		}
	}
}

// An entered value has its account's visibility (ARCH §9.1: derived rows change in the same
// transaction): sharing or unsharing the account carries the owner's values along, a value the other
// member entered while it was shared stops counting once it is private, and deleting the account
// removes the owner's values.
func TestBalanceStatementsFollowTheAccount(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	acct := f.account(t, a, "DE02120300000000202051", scope.Private)
	f.db.MustExec(t, a, `UPDATE accounts SET balance = 1000.00, balance_at = '2026-11-20' WHERE id = $1`, acct.ID)
	bal := NewBalances(f.db)
	put := func(who scope.Scope, on, amount string) (port.Statement, error) {
		return bal.PutStatement(ctx, who, port.Statement{SubjectKind: port.SubjectBankAccount, SubjectID: acct.ID,
			On: day(on), Amount: decimal.RequireFromString(amount), Origin: port.OriginEntered, Note: "private note"})
	}
	seen := func(who scope.Scope, on string) int {
		t.Helper()
		sts, err := bal.StatementsAt(ctx, who, day(on))
		if err != nil {
			t.Fatal(err)
		}
		return len(sts)
	}

	// A private value of a private account becomes household-visible with the account.
	if st, err := put(a, "2026-11-01", "1400.00"); err != nil || st.Shared {
		t.Fatalf("private value %+v %v", st, err)
	}
	f.share(t, a, acct, scope.Household)
	if n := seen(b, "2026-11-01"); n != 1 {
		t.Errorf("B sees %d values of the shared account, want 1", n)
	}
	// B enters a value of the shared account on another day; it counts for both while shared.
	if _, err := put(b, "2026-11-02", "1500.00"); err != nil {
		t.Fatal(err)
	}
	if got, err := bal.BalanceAt(ctx, a, acct.ID, day("2026-11-02")); err != nil || got.Origin != port.OriginEntered {
		t.Errorf("B's value of the shared account for A: %+v %v", got, err)
	}

	// Unshared: A's value is A's alone again, B's no longer decides A's balance.
	f.share(t, a, acct, scope.Private)
	if n := seen(b, "2026-11-01"); n != 0 {
		t.Errorf("B still sees %d values of the account made private", n)
	}
	if got, err := bal.BalanceAt(ctx, a, acct.ID, day("2026-11-01")); err != nil || got.Origin != port.OriginEntered ||
		got.Amount.StringFixed(2) != "1400.00" {
		t.Errorf("A's own value of the private account: %+v %v", got, err)
	}
	if got, err := bal.BalanceAt(ctx, a, acct.ID, day("2026-11-02")); err != nil || got.Origin != port.OriginComputed {
		t.Errorf("B's value applied to A's private account: %+v %v", got, err)
	}

	// Deleting the account removes A's values with it.
	if err := f.svc.DeleteAccount(ctx, a, acct.ID); err != nil {
		t.Fatal(err)
	}
	if n := seen(a, "2026-11-01"); n != 0 {
		t.Errorf("A's value outlived the account: %d", n)
	}
}

func TestOverride(t *testing.T) {
	acc := uuid.New()
	v := decimal.RequireFromString("10")
	on := day("2026-01-01")
	b := port.Balance{AccountID: acc, On: on, Amount: &v, Origin: port.OriginComputed, AnchorOn: &on, Currency: "EUR"}
	st := &port.Statement{ID: uuid.New(), SubjectKind: port.SubjectBankAccount, SubjectID: acc, On: on.Add(5 * time.Hour),
		Amount: decimal.RequireFromString("12"), Origin: port.OriginStatement, Currency: "EUR"}
	got := port.Override(b, st)
	if got.Amount.String() != "12" || got.Origin != port.OriginStatement || got.AnchorOn != nil || *got.StatementID != st.ID {
		t.Errorf("override %+v", got)
	}
	other := *st
	other.On = day("2026-01-02")
	if got := port.Override(b, &other); got.Origin != port.OriginComputed {
		t.Errorf("another day's statement: %+v", got)
	}
	other = *st
	other.SubjectKind = port.SubjectBrokerAccount
	if got := port.Override(b, &other); got.Origin != port.OriginComputed {
		t.Errorf("a broker account's statement: %+v", got)
	}
	if got := port.Override(b, nil); got.Origin != port.OriginComputed {
		t.Errorf("no statement: %+v", got)
	}
}
