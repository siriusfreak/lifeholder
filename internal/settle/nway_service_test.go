package settle

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	settlev1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/settle/v1"
	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

const ibanC = "DE89370400440532013000"

// The N-way settle-up with three adults (ADR 0008 §5, §9): a fixed split of three shares, each
// member's net balance, the plan of transfers and the payers' to-dos, settlements between any two
// members, the RPC answer, and the validation of the shares.
func TestSettleThreeMembers(t *testing.T) {
	now := time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC)
	f := newFixture(t, now)
	ctx := context.Background()
	hh := f.db.SeedHouseholdN(t, 3, 0)
	a, b, c := hh.Adults[0], hh.Adults[1], hh.Adults[2]
	privA, privB, privC := uuid.New(), uuid.New(), uuid.New()
	f.fin.accounts = []Account{
		{ID: privA, OwnerID: a.UserID, Name: "Giro A", IBAN: ibanA},
		{ID: privB, OwnerID: b.UserID, Name: "Giro B", IBAN: ibanB},
		{ID: privC, OwnerID: c.UserID, Name: "Giro C", IBAN: ibanC},
	}
	shares := map[uuid.UUID]decimal.Decimal{a.UserID: d("50"), b.UserID: d("30"), c.UserID: d("20")}

	// Validation: the fixed split of three names every member's share, summing to 100.
	for name, in := range map[string]SettingsInput{
		"no shares": {Mode: ModeFixed},
		"99 %":      {Mode: ModeFixed, FixedShares: map[uuid.UUID]decimal.Decimal{a.UserID: d("50"), b.UserID: d("30"), c.UserID: d("19")}},
		"a stranger": {Mode: ModeFixed, FixedShares: map[uuid.UUID]decimal.Decimal{a.UserID: d("50"), b.UserID: d("30"),
			uuid.New(): d("20")}},
		"two of three": {Mode: ModeFixed, FixedShares: map[uuid.UUID]decimal.Decimal{a.UserID: d("50"), b.UserID: d("50")}},
		"negative": {Mode: ModeFixed, FixedShares: map[uuid.UUID]decimal.Decimal{a.UserID: d("110"), b.UserID: d("-30"),
			c.UserID: d("20")}},
		"three decimals": {Mode: ModeFixed, FixedShares: map[uuid.UUID]decimal.Decimal{a.UserID: d("50.005"), b.UserID: d("29.995"),
			c.UserID: d("20")}},
	} {
		if _, err := f.svc.UpdateSettings(ctx, b, in); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	st, err := f.svc.UpdateSettings(ctx, b, SettingsInput{Mode: ModeFixed, FixedShares: shares})
	if err != nil {
		t.Fatal(err)
	}
	if len(st.FixedShares) != 3 || !st.FixedShares[c.UserID].Equal(d("20")) || st.FixedUserID != b.UserID ||
		!st.FixedPct.Equal(d("30")) {
		t.Fatalf("settings %+v", st)
	}
	// A later change of the threshold keeps the shares.
	th := d("20")
	if _, err := f.svc.UpdateSettings(ctx, c, SettingsInput{Mode: ModeFixed, Threshold: &th}); err != nil {
		t.Fatal(err)
	}

	// A pays 1,000 € of groceries: B owes 300, C owes 200.
	f.fin.add(finport.Outflow{OwnerID: a.UserID, AccountID: privA, BookingDate: day(2026, 11, 3), Amount: d("-1000"),
		Name: "REWE", CategoryKey: "groceries"})
	for _, s := range []scope.Scope{a, b, c, a, b, c} {
		f.run(t, s)
	}
	ov := f.overview(t, c)
	if ov.ShareReason != ReasonFixed || !ov.Balance.Amount.IsZero() || ov.Proposal != nil || ov.Settled {
		t.Fatalf("overview %+v %+v %s", ov.Balance, ov.Proposal, ov.ShareReason)
	}
	net := map[uuid.UUID]string{}
	for _, m := range ov.Members {
		net[m.ID] = m.Net.StringFixed(2)
	}
	if net[a.UserID] != "500.00" || net[b.UserID] != "-300.00" || net[c.UserID] != "-200.00" {
		t.Fatalf("net %v", net)
	}
	if len(ov.Transfers) != 2 || ov.Transfers[0].PayerID != b.UserID || ov.Transfers[0].PayeeID != a.UserID ||
		!ov.Transfers[0].Amount.Equal(d("300")) || !ov.Transfers[1].Due || ov.Transfers[1].PayerID != c.UserID {
		t.Fatalf("transfers %+v", ov.Transfers)
	}
	if open := f.tasks.open(b); len(open) != 1 || open[0].Title != "Settle up: transfer €300.00 to A" {
		t.Fatalf("B's to-do %+v", open)
	}
	if open := f.tasks.open(c); len(open) != 1 || !strings.Contains(open[0].Title, "€200.00 to A") {
		t.Fatalf("C's to-do %+v", open)
	}
	if open := f.tasks.open(a); len(open) != 0 {
		t.Fatalf("A (the creditor) got a to-do %+v", open)
	}

	// B pays A; C pays B instead of A (any two members settle between them): B then owes A 200.
	f.fin.add(finport.Outflow{OwnerID: b.UserID, AccountID: privB, BookingDate: day(2026, 11, 15), Amount: d("-300"),
		Name: "A", CounterpartyIBAN: ibanA, CategoryKey: "transfers.other"})
	f.fin.add(finport.Outflow{OwnerID: c.UserID, AccountID: privC, BookingDate: day(2026, 11, 16), Amount: d("-200"),
		Name: "B", CounterpartyIBAN: ibanB, CategoryKey: "transfers.other"})
	f.fin.add(finport.Outflow{OwnerID: b.UserID, AccountID: privB, BookingDate: day(2026, 11, 17), Amount: d("200"),
		Name: "C", CounterpartyIBAN: ibanC, CategoryKey: "income.other"})
	for _, s := range []scope.Scope{b, c, a, b, c} {
		f.run(t, s)
	}
	ov = f.overview(t, a)
	if len(ov.Transfers) != 1 || ov.Transfers[0].PayerID != b.UserID || ov.Transfers[0].PayeeID != a.UserID ||
		!ov.Transfers[0].Amount.Equal(d("200")) {
		t.Fatalf("after the transfers: %+v (entries %+v)", ov.Transfers, ov.Entries)
	}
	counted := 0
	for _, e := range ov.Entries {
		if e.Counted {
			counted++
		}
	}
	if len(ov.Entries) != 3 || counted != 2 {
		t.Fatalf("entries %+v", ov.Entries)
	}
	if open := f.tasks.open(c); len(open) != 0 {
		t.Fatalf("C's to-do stays open: %+v", open)
	}

	// An adjustment between any two members; then everything settles.
	if _, err := f.svc.AddEntry(ctx, c, EntryInput{Kind: EntryTransfer, PayerID: b.UserID, PayeeID: a.UserID, Amount: d("200"),
		Day: day(2026, 11, 20), Note: "cash"}); err != nil {
		t.Fatal(err)
	}
	ov = f.overview(t, b)
	if !ov.Settled || len(ov.Transfers) != 0 {
		t.Fatalf("settled %v %+v", ov.Settled, ov.Transfers)
	}

	// The RPC answer: each member's net, the plan, settled.
	rpc := NewRPCServer(f.mod.useCasesN())
	resp, err := rpc.GetSettle(scope.With(ctx, a), &settlev1.GetSettleRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if !resp.GetBalance().GetSettled() || len(resp.GetMembers()) != 3 || resp.GetMembers()[0].GetNet().GetAmount() != "0.00" ||
		len(resp.GetSettings().GetFixedShares()) != 3 {
		t.Fatalf("GetSettle %v", resp)
	}
	if _, err := rpc.UpdateSettleSettings(scope.With(ctx, a), &settlev1.UpdateSettleSettingsRequest{
		Mode: settlev1.SplitMode_SPLIT_MODE_FIXED, FixedShares: []*settlev1.MemberShare{
			{MemberId: a.UserID.String(), Pct: "40"}, {MemberId: b.UserID.String(), Pct: "40"}, {MemberId: c.UserID.String(), Pct: "20"},
		}}); err != nil {
		t.Fatal(err)
	}
	if ov := f.overview(t, c); !ov.Settings.FixedShares[a.UserID].Equal(d("40")) {
		t.Fatalf("shares after the RPC: %v", ov.Settings.FixedShares)
	}
}

// A household of two keeps the two-member storage: shares sent for two members set the caller's
// fixed percentage, fixed_shares stays NULL, and the figures are the same as through fixed_pct.
func TestSettleTwoMembersSharesKeepFixedPct(t *testing.T) {
	now := time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC)
	f := newFixture(t, now)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	st, err := f.svc.UpdateSettings(ctx, b, SettingsInput{Mode: ModeFixed,
		FixedShares: map[uuid.UUID]decimal.Decimal{a.UserID: d("60"), b.UserID: d("40")}})
	if err != nil {
		t.Fatal(err)
	}
	if st.FixedUserID != b.UserID || !st.FixedPct.Equal(d("40")) || len(st.FixedShares) != 0 {
		t.Fatalf("settings %+v", st)
	}
	var null bool
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT fixed_shares IS NULL FROM settle_settings`).Scan(&null)
	}); err != nil || !null {
		t.Fatalf("fixed_shares NULL = %v, %v", null, err)
	}
	privA, _, _ := f.household()
	f.fin.add(finport.Outflow{OwnerID: a.UserID, AccountID: privA, BookingDate: day(2026, 11, 3), Amount: d("-1000"),
		CategoryKey: "groceries"})
	f.run(t, a)
	ov := f.overview(t, b)
	if ov.Balance.DebtorID != b.UserID || !ov.Balance.Amount.Equal(d("400")) || ov.Proposal == nil ||
		len(ov.Transfers) != 1 || !ov.Transfers[0].Amount.Equal(d("400")) || !ov.Transfers[0].Due {
		t.Fatalf("balance %+v proposal %+v transfers %+v", ov.Balance, ov.Proposal, ov.Transfers)
	}
	for _, m := range ov.Members {
		if want := map[uuid.UUID]string{a.UserID: "400", b.UserID: "-400"}[m.ID]; m.Net.String() != want {
			t.Fatalf("members %+v", ov.Members)
		}
	}
	// Shares left from a larger household (a third member left): equal until the split is set again,
	// which clears them.
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE settle_settings SET fixed_shares = jsonb_build_object($1::text, '40.00',
			$2::text, '30.00', $3::text, '30.00')`, a.UserID.String(), b.UserID.String(), uuid.NewString())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if ov := f.overview(t, b); ov.ShareReason != ReasonEqual {
		t.Fatalf("shares left: %s %+v", ov.ShareReason, ov.Members)
	}
	pct := d("40")
	if _, err := f.svc.UpdateSettings(ctx, b, SettingsInput{Mode: ModeFixed, FixedPct: &pct}); err != nil {
		t.Fatal(err)
	}
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT fixed_shares IS NULL FROM settle_settings`).Scan(&null)
	}); err != nil || !null {
		t.Fatalf("fixed_shares NULL after the two-member form = %v, %v", null, err)
	}
	if ov := f.overview(t, b); ov.ShareReason != ReasonFixed {
		t.Fatalf("after setting the split: %s", ov.ShareReason)
	}
}
