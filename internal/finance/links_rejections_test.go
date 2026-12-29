package finance

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	investport "github.com/siriusfreak/lifeholder/internal/invest/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

const tgIBAN = "DE02120300000000202051"

// The owner's «not a pair» on two shared bookings binds the spouse's run too: the spouse's run does
// not make the pair again, and the owner may undo a pair the spouse's run made.
func TestRejectionBindsSpouse(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	joint := f.kindAccount(t, a, "Gemeinschaftskonto", "Sparkasse Musterstadt", sparIBAN, KindChecking, scope.Household)
	tg := f.kindAccount(t, a, "Tagesgeld", "Sparkasse Musterstadt", tgIBAN, KindSavings, scope.Household)
	f.ingest(t, a, joint, RawTransaction{BookingDate: day("2026-11-02"), Amount: decimal.RequireFromString("-500.00"),
		Currency: "EUR", Counterparty: "Max Mustermann", Purpose: "Umbuchung", CounterpartyIBAN: tgIBAN})
	f.ingest(t, a, tg, RawTransaction{BookingDate: day("2026-11-03"), Amount: decimal.RequireFromString("500.00"),
		Currency: "EUR", Counterparty: "Max Mustermann", Purpose: "Umbuchung", CounterpartyIBAN: sparIBAN})
	// The spouse's run makes the household pair first.
	if res := f.pair(t, b); res.Created != 1 {
		t.Fatalf("spouse run = %+v", res)
	}
	f.pair(t, a)
	out := f.find(t, a, joint.ID, "-500.00")
	in := f.find(t, a, tg.ID, "500.00")
	if out.Pair == nil || !out.IsTransfer {
		t.Fatalf("not paired: %+v", out)
	}
	// The owner of the bookings undoes the spouse's pair.
	if err := f.svc.RejectLink(ctx, a, LinkPair, out.ID, in.ID); err != nil {
		t.Fatalf("owner rejects the spouse's pair: %v", err)
	}
	if got := f.get(t, a, out.ID); got.IsTransfer {
		t.Fatalf("still a transfer for the owner: %+v", got)
	}
	f.pair(t, b) // the queued run of the pair's owner drops it
	f.pair(t, a)
	f.pair(t, b)
	for _, id := range []uuid.UUID{out.ID, in.ID} {
		if got := f.get(t, a, id); got.Pair != nil || got.IsTransfer {
			t.Fatalf("re-paired after the owner's «no»: %+v pair %+v", got, got.Pair)
		}
	}
	if ls := f.links(t, b); len(ls) != 0 {
		t.Fatalf("links = %+v", ls)
	}
	// Nor does the spouse's queue offer it, and the spouse cannot confirm it over the owner's «no».
	for _, s := range f.suggestions(t, b) {
		if s.Kind == LinkPair && (s.A.ID == out.ID || s.A.ID == in.ID) {
			t.Fatalf("spouse offered a rejected pair: %+v", s)
		}
	}
	if err := f.svc.ConfirmLink(ctx, b, LinkPair, out.ID, in.ID); !errors.Is(err, ErrRejectedByOther) {
		t.Fatalf("spouse confirms the owner's rejection: %v", err)
	}
	// The owner may change their mind.
	if err := f.svc.ConfirmLink(ctx, a, LinkPair, out.ID, in.ID); err != nil {
		t.Fatal(err)
	}
	if got := f.get(t, b, in.ID); got.Pair == nil || !got.Pair.Manual {
		t.Fatalf("spouse does not see the confirmed pair: %+v", got.Pair)
	}
}

// The same for a bank ↔ broker link over a shared booking and a shared broker account.
func TestBrokerRejectionBindsSpouse(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	broker := &fakeBroker{}
	f.svc.cfg.Broker = broker
	joint := f.kindAccount(t, a, "Gemeinschaftskonto", "Sparkasse Musterstadt", sparIBAN, KindChecking, scope.Household)
	f.ingest(t, a, joint, raw("2026-11-03", "-1000.00", "Interactive Brokers Ireland Limited", "U1234567"))
	dep := broker.add(investport.CashMovement{ID: uuid.New(), AccountID: uuid.New(), OwnerID: a.UserID, Shared: true,
		Broker: "ibkr", AccountLabel: "IBKR U1234567", AccountRef: "U1234567", Date: day("2026-11-04"),
		Amount: decimal.RequireFromString("1000.00"), Currency: "EUR"})
	f.pair(t, a)
	x := f.find(t, a, joint.ID, "-1000.00")
	if x.BrokerLink == nil || !x.IsTransfer {
		t.Fatalf("not linked: %+v", x)
	}
	if err := f.svc.RejectLink(ctx, a, LinkBroker, x.ID, dep.ID); err != nil {
		t.Fatal(err)
	}
	f.pair(t, b)
	f.pair(t, a)
	if got := f.get(t, a, x.ID); got.BrokerLink != nil || got.IsTransfer {
		t.Fatalf("re-linked by the spouse's run: %+v", got.BrokerLink)
	}
	if ls := f.links(t, b); len(ls) != 0 {
		t.Fatalf("links = %+v", ls)
	}
	if err := f.svc.ConfirmLink(ctx, b, LinkBroker, x.ID, dep.ID); !errors.Is(err, ErrRejectedByOther) {
		t.Fatalf("spouse confirms over the owner's «no»: %v", err)
	}
	// The other way round: the spouse's link, undone by the booking's owner.
	if err := f.svc.ConfirmLink(ctx, a, LinkBroker, x.ID, dep.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.RejectLink(ctx, b, LinkBroker, x.ID, dep.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("spouse undoes the owner's link on the owner's booking: %v", err)
	}
}

// «Never pair» (spending) drops a pair or broker link confirmed by hand, on both sides.
func TestSpendingOverrideDropsManualLinks(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.hh.A
	broker := &fakeBroker{}
	f.svc.cfg.Broker = broker
	spar := f.kindAccount(t, a, "Girokonto", "Sparkasse Musterstadt", sparIBAN, KindChecking, scope.Private)
	tg := f.kindAccount(t, a, "Tagesgeld", "Sparkasse Musterstadt", tgIBAN, KindSavings, scope.Private)
	f.ingest(t, a, spar, raw("2026-11-04", "-250.00", "Übertrag", ""), raw("2026-11-10", "-400.00", "Max", "Sparen"))
	f.ingest(t, a, tg, raw("2026-11-04", "250.00", "Übertrag", ""))
	ev := broker.add(investport.CashMovement{ID: uuid.New(), AccountID: uuid.New(), OwnerID: a.UserID,
		Broker: "trade_republic", AccountLabel: "Trade Republic", Date: day("2026-11-11"),
		Amount: decimal.RequireFromString("400.00"), Currency: "EUR"})
	x := f.find(t, a, spar.ID, "-250.00")
	y := f.find(t, a, tg.ID, "250.00")
	w := f.find(t, a, spar.ID, "-400.00")
	if err := f.svc.ConfirmLink(ctx, a, LinkPair, x.ID, y.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.ConfirmLink(ctx, a, LinkBroker, w.ID, ev.ID); err != nil {
		t.Fatal(err)
	}
	if len(f.links(t, a)) != 2 {
		t.Fatalf("links = %+v", f.links(t, a))
	}
	if _, err := f.svc.SetPairOverride(ctx, a, x.ID, OverrideSpending); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.SetPairOverride(ctx, a, w.ID, OverrideSpending); err != nil {
		t.Fatal(err)
	}
	for _, id := range []uuid.UUID{x.ID, y.ID, w.ID} {
		if got := f.get(t, a, id); got.Pair != nil || got.BrokerLink != nil || got.IsTransfer {
			t.Fatalf("still linked after «spending»: %+v", got)
		}
	}
	if ls := f.links(t, a); len(ls) != 0 {
		t.Fatalf("links = %+v", ls)
	}
	if res := f.pair(t, a); res.changed() {
		t.Fatalf("run after = %+v", res)
	}
}

// A pair confirmed by hand goes when one of its bookings is no longer visible to the pair's owner:
// the owner's booking does not stay a transfer with no pair.
func TestManualPairUnshared(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	ja := f.kindAccount(t, a, "Tagesgeld", "Sparkasse Musterstadt", tgIBAN, KindSavings, scope.Household)
	jb := f.kindAccount(t, b, "Girokonto", "Musterbank", "DE12500105170648489890", KindChecking, scope.Household)
	f.ingest(t, b, jb, raw("2026-11-04", "-100.00", "Übertrag", ""))
	f.ingest(t, a, ja, raw("2026-11-04", "100.00", "Übertrag", ""))
	out := f.find(t, b, jb.ID, "-100.00")
	in := f.find(t, b, ja.ID, "100.00")
	if err := f.svc.ConfirmLink(ctx, b, LinkPair, out.ID, in.ID); err != nil {
		t.Fatal(err)
	}
	f.pair(t, a)
	if got := f.get(t, b, out.ID); !got.IsTransfer || got.Pair == nil {
		t.Fatalf("confirmed = %+v", got)
	}
	private := scope.Private
	if _, err := f.svc.UpdateAccount(ctx, a, ja.ID, AccountPatch{Visibility: &private}); err != nil {
		t.Fatal(err)
	}
	f.pair(t, a)
	f.pair(t, b)
	f.pair(t, a)
	if got := f.get(t, b, out.ID); got.IsTransfer || got.Pair != nil {
		t.Fatalf("spouse's booking stuck as a transfer: %+v pair %+v", got, got.Pair)
	}
	if got := f.get(t, a, in.ID); got.IsTransfer || got.Pair != nil {
		t.Fatalf("owner's booking: %+v pair %+v", got, got.Pair)
	}
	if ls := f.links(t, b); len(ls) != 0 {
		t.Fatalf("spouse's links = %+v", ls)
	}
}

// A shared booking in the other member's private pair or broker link is not offered to the
// spouse, and confirming it anyway is a conflict, not a server error, that leaves the owner's link.
func TestConfirmOverHiddenLink(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	broker := &fakeBroker{}
	f.svc.cfg.Broker = broker
	joint := f.kindAccount(t, a, "Gemeinschaftskonto", "Sparkasse Musterstadt", sparIBAN, KindChecking, scope.Household)
	rev := f.kindAccount(t, a, "Revolut", "Revolut", revIBAN, KindChecking, scope.Private)
	jb := f.kindAccount(t, b, "Girokonto", "Musterbank", "DE12500105170648489890", KindChecking, scope.Household)
	f.ingest(t, a, joint, RawTransaction{BookingDate: day("2026-11-02"), Amount: decimal.RequireFromString("-300.00"),
		Currency: "EUR", Counterparty: "Max Mustermann", Purpose: "Umbuchung", CounterpartyIBAN: revIBAN},
		raw("2026-11-05", "-80.00", "Interactive Brokers", "U7654321"))
	f.ingest(t, a, rev, RawTransaction{BookingDate: day("2026-11-03"), Amount: decimal.RequireFromString("300.00"),
		Currency: "EUR", Counterparty: "Max Mustermann", Purpose: "Top up", CounterpartyIBAN: sparIBAN})
	broker.add(investport.CashMovement{ID: uuid.New(), AccountID: uuid.New(), OwnerID: a.UserID, Broker: "ibkr",
		AccountLabel: "IBKR", AccountRef: "U7654321", Date: day("2026-11-06"), Amount: decimal.RequireFromString("80.00"),
		Currency: "EUR"})
	f.ingest(t, b, jb, raw("2026-11-03", "300.00", "Übertrag", ""), raw("2026-11-05", "80.00", "Übertrag", ""))
	f.pair(t, a)
	f.pair(t, b)
	x := f.find(t, b, joint.ID, "-300.00")
	z := f.find(t, b, joint.ID, "-80.00")
	if !x.IsTransfer || x.Pair != nil || !z.IsTransfer || z.BrokerLink != nil {
		t.Fatalf("spouse's view: %+v %+v", x, z)
	}
	for _, s := range f.suggestions(t, b) {
		if s.A.ID == x.ID || s.A.ID == z.ID || (s.B != nil && (s.B.ID == x.ID || s.B.ID == z.ID)) {
			t.Fatalf("spouse offered a booking linked privately: %+v", s)
		}
	}
	y := f.find(t, b, jb.ID, "300.00")
	if err := f.svc.ConfirmLink(ctx, b, LinkPair, x.ID, y.ID); !errors.Is(err, ErrAlreadyLinked) {
		t.Fatalf("confirm over a private pair: %v", err)
	}
	w := f.find(t, b, jb.ID, "80.00")
	if err := f.svc.ConfirmLink(ctx, b, LinkPair, z.ID, w.ID); !errors.Is(err, ErrAlreadyLinked) {
		t.Fatalf("confirm over a private broker link: %v", err)
	}
	f.pair(t, a)
	if got := f.get(t, a, z.ID); got.BrokerLink == nil || !got.IsTransfer {
		t.Fatalf("owner's broker link lost: %+v", got)
	}
	if got := f.get(t, a, x.ID); got.Pair == nil || !got.IsTransfer {
		t.Fatalf("owner's pair lost: %+v", got)
	}
}

// A copy in the other member's pair is never the one offered for hiding.
func TestDuplicateKeepsForeignPaired(t *testing.T) {
	me := uuid.New()
	acc := uuid.New()
	csv := pairTx{ID: uuid.New(), OwnerID: me, AccountID: acc, Date: day("2026-11-10"), Currency: "EUR",
		Amount: decimal.RequireFromString("-42.00"), Name: "REWE", Source: TxCSV}
	eb := pairTx{ID: uuid.New(), OwnerID: me, AccountID: acc, Date: day("2026-11-11"), Currency: "EUR",
		Amount: decimal.RequireFromString("-42.00"), Name: "REWE", Source: TxEnableBanking, SourceID: true}
	in := pairInput{Me: me, Txs: []pairTx{csv, eb}}
	in.refs = refIndex(in.Txs)
	got := findDuplicates(in, nil, nil, nil, nil)
	if len(got) != 1 || got[0].hide != csv.ID {
		t.Fatalf("plain = %+v", got)
	}
	got = findDuplicates(in, nil, map[uuid.UUID]bool{csv.ID: true}, nil, nil)
	if len(got) != 1 || got[0].hide != eb.ID || got[0].keep != csv.ID {
		t.Fatalf("foreign csv = %+v", got)
	}
	if got := findDuplicates(in, nil, map[uuid.UUID]bool{csv.ID: true, eb.ID: true}, nil, nil); len(got) != 0 {
		t.Fatalf("both foreign = %+v", got)
	}
}
