package finance

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	investport "github.com/siriusfreak/lifeholder/internal/invest/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// fakeBroker is invest's CashMovementReader: it returns what RLS would show the caller (their own
// movements and the shared ones).
type fakeBroker struct {
	mu    sync.Mutex
	moves []investport.CashMovement
}

func (f *fakeBroker) CashMovements(_ context.Context, s scope.Scope, _ time.Time) ([]investport.CashMovement, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []investport.CashMovement
	for _, m := range f.moves {
		if m.OwnerID == s.UserID || m.Shared {
			out = append(out, m)
		}
	}
	return out, nil
}

func (f *fakeBroker) add(m investport.CashMovement) investport.CashMovement {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.moves = append(f.moves, m)
	return m
}

// linkRow is an evidence_links row as a test reads it.
type linkRow struct {
	Owner    uuid.UUID
	Shared   bool
	From, To uuid.UUID
	ToKind   string
	Role     string
	Manual   bool
}

// links reads the evidence_links rows of the pair roles visible to s.
func (f *fixture) links(t *testing.T, s scope.Scope) []linkRow {
	t.Helper()
	var out []linkRow
	err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		rows, err := tx.Query(context.Background(), `SELECT owner_id, visibility = 'household', from_id, to_id, to_kind, role, manual
			FROM evidence_links WHERE from_kind = 'transaction' ORDER BY created_at, id`)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (linkRow, error) {
			var l linkRow
			err := r.Scan(&l.Owner, &l.Shared, &l.From, &l.To, &l.ToKind, &l.Role, &l.Manual)
			return l, err
		})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func (f *fixture) suggestions(t *testing.T, s scope.Scope) []LinkSuggestion {
	t.Helper()
	out, err := f.svc.LinkSuggestions(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func (f *fixture) get(t *testing.T, s scope.Scope, id uuid.UUID) Transaction {
	t.Helper()
	tx, err := f.svc.GetTransaction(context.Background(), s, id)
	if err != nil {
		t.Fatal(err)
	}
	return tx
}

// Every pair is mirrored in evidence_links with its role, and the mirror follows the pair.
func TestPairLinksMirrorEvidence(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.hh.A
	spar := f.kindAccount(t, a, "Sparkasse …6199", "Sparkasse Musterstadt", sparIBAN, KindChecking, scope.Private)
	amex := f.kindAccount(t, a, "American Express …21004", "American Express", "", KindCard, scope.Private)
	rev := f.kindAccount(t, a, "Revolut", "Revolut", revIBAN, KindChecking, scope.Private)
	f.ingest(t, a, spar,
		raw("2026-11-05", "-1000.00", "AMERICAN EXPRESS EUROPE S.A.", "Lastschrift Abrechnung 10/2026"),
		RawTransaction{BookingDate: day("2026-11-07"), Amount: decimal.RequireFromString("-200.00"), Currency: "EUR",
			Counterparty: "Max Mustermann", Purpose: "Umbuchung", CounterpartyIBAN: revIBAN})
	f.ingest(t, a, amex, raw("2026-11-08", "1000.00", "ZAHLUNG/ÜBERWEISUNG ERHALTEN BESTEN DANK", ""))
	f.ingest(t, a, rev, RawTransaction{BookingDate: day("2026-11-08"), Amount: decimal.RequireFromString("200.00"),
		Currency: "EUR", Counterparty: "Max Mustermann", Purpose: "Top up", CounterpartyIBAN: sparIBAN})
	if res := f.pair(t, a); res.Created != 2 || res.Links != 2 {
		t.Fatalf("run = %+v", res)
	}
	sett := f.find(t, a, spar.ID, "-1000.00")
	pay := f.find(t, a, amex.ID, "1000.00")
	top := f.find(t, a, spar.ID, "-200.00")
	in := f.find(t, a, rev.ID, "200.00")
	got := f.links(t, a)
	want := map[[2]uuid.UUID]string{{sett.ID, pay.ID}: RoleSettles, {top.ID, in.ID}: RoleTransferPair}
	if len(got) != 2 {
		t.Fatalf("links = %+v", got)
	}
	for _, l := range got {
		if want[[2]uuid.UUID{l.From, l.To}] != l.Role || l.ToKind != "transaction" || l.Owner != a.UserID || l.Shared || l.Manual {
			t.Fatalf("link = %+v", l)
		}
	}
	// Idempotent.
	if res := f.pair(t, a); res.changed() || res.Links != 0 {
		t.Fatalf("second run = %+v", res)
	}
	// The pair goes (the owner says «spending»): so does its link.
	if _, err := f.svc.SetPairOverride(ctx, a, sett.ID, OverrideSpending); err != nil {
		t.Fatal(err)
	}
	if got := f.links(t, a); len(got) != 1 || got[0].From != top.ID {
		t.Fatalf("links after override = %+v", got)
	}
	// A link the run lost track of (a cascade, an older version) is repaired by the next run.
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM evidence_links WHERE from_kind = 'transaction'`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if res := f.pair(t, a); res.Links != 1 {
		t.Fatalf("repair run = %+v", res)
	}
}

// A link with a private end is private: the spouse sees the shared booking as a transfer, never
// the link, the pair, the private account or a suggestion about it.
func TestPairLinksPrivacy(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	joint := f.kindAccount(t, a, "Gemeinschaftskonto", "Sparkasse Musterstadt", sparIBAN, KindChecking, scope.Household)
	rev := f.kindAccount(t, a, "Revolut", "Revolut", revIBAN, KindChecking, scope.Private)
	savings := f.kindAccount(t, a, "Tagesgeld", "Sparkasse Musterstadt", "DE02120300000000202051", KindSavings, scope.Household)
	f.ingest(t, a, joint,
		RawTransaction{BookingDate: day("2026-11-02"), Amount: decimal.RequireFromString("-300.00"), Currency: "EUR",
			Counterparty: "Max Mustermann", Purpose: "Umbuchung", CounterpartyIBAN: revIBAN},
		raw("2026-11-04", "-150.00", "Übertrag", ""))
	f.ingest(t, a, rev, RawTransaction{BookingDate: day("2026-11-03"), Amount: decimal.RequireFromString("300.00"),
		Currency: "EUR", Counterparty: "Max Mustermann", Purpose: "Top up", CounterpartyIBAN: sparIBAN})
	f.ingest(t, a, savings, raw("2026-11-04", "150.00", "Übertrag", ""))
	broker := &fakeBroker{}
	f.svc.cfg.Broker = broker
	broker.add(investport.CashMovement{ID: uuid.New(), AccountID: uuid.New(), OwnerID: a.UserID, Broker: "ibkr",
		AccountLabel: "IBKR", AccountRef: "U7654321", Date: day("2026-11-06"), Amount: decimal.RequireFromString("80.00"),
		Currency: "EUR"})
	f.ingest(t, a, joint, raw("2026-11-05", "-80.00", "Interactive Brokers", "U7654321"))
	f.pair(t, a)
	f.pair(t, b)

	out := f.find(t, a, joint.ID, "-300.00")
	if out.Pair == nil || !out.IsTransfer {
		t.Fatalf("owner: %+v", out)
	}
	ls := f.links(t, a)
	if len(ls) != 2 {
		t.Fatalf("owner links = %+v", ls)
	}
	for _, l := range ls {
		if l.Shared {
			t.Fatalf("a link with a private end is shared: %+v", l)
		}
	}
	ibkr := f.find(t, a, joint.ID, "-80.00")
	if ibkr.BrokerLink == nil || !ibkr.IsTransfer {
		t.Fatalf("broker link: %+v", ibkr)
	}
	// The spouse.
	seen := f.find(t, b, joint.ID, "-300.00")
	if seen.Pair != nil || !seen.IsTransfer {
		t.Fatalf("spouse sees the pair: %+v", seen.Pair)
	}
	if got := f.find(t, b, joint.ID, "-80.00"); got.BrokerLink != nil {
		t.Fatalf("spouse sees the broker link: %+v", got.BrokerLink)
	}
	if got := f.links(t, b); len(got) != 0 {
		t.Fatalf("spouse sees links: %+v", got)
	}
	for _, s := range f.suggestions(t, b) {
		for _, id := range []uuid.UUID{s.A.AccountID, s.otherAccount()} {
			if id == rev.ID {
				t.Fatalf("spouse's queue names the private account: %+v", s)
			}
		}
		if s.Kind == LinkBroker {
			t.Fatalf("spouse's queue offers the owner's private broker account: %+v", s)
		}
	}
	// The spouse cannot undo the owner's pair or link.
	in := f.find(t, a, rev.ID, "300.00")
	if err := f.svc.RejectLink(ctx, b, LinkPair, out.ID, in.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("spouse rejects a pair with a private side: %v", err)
	}
	if err := f.svc.RejectLink(ctx, b, LinkBroker, ibkr.ID, ibkr.BrokerLink.EventID); !errors.Is(err, ErrForbidden) &&
		!errors.Is(err, ErrNotFound) {
		t.Fatalf("spouse rejects the owner's broker link: %v", err)
	}
	if ls := f.links(t, a); len(ls) != 2 {
		t.Fatalf("owner links after the spouse tried = %+v", ls)
	}

	// Two shared accounts: the pair (confirmed by hand) is household, and the spouse sees it.
	sugg := f.suggestions(t, a)
	var pick *LinkSuggestion
	for i, s := range sugg {
		if s.Kind == LinkPair && s.A.Amount.Equal(decimal.RequireFromString("-150.00")) {
			pick = &sugg[i]
		}
	}
	if pick == nil || pick.Reason != ReasonNoEvidence || pick.B.AccountID != savings.ID {
		t.Fatalf("suggestions = %+v", sugg)
	}
	// The spouse may confirm a pair of two shared bookings too, but this one the owner confirms.
	if err := f.svc.ConfirmLink(ctx, a, LinkPair, pick.A.ID, pick.B.ID); err != nil {
		t.Fatal(err)
	}
	got := f.find(t, b, savings.ID, "150.00")
	if got.Pair == nil || !got.Pair.Manual {
		t.Fatalf("spouse does not see the household pair: %+v", got.Pair)
	}
	shared := 0
	for _, l := range f.links(t, b) {
		if !l.Shared || !l.Manual || l.Owner != a.UserID {
			t.Fatalf("spouse sees %+v", l)
		}
		shared++
	}
	if shared != 1 {
		t.Fatalf("spouse sees %d links", shared)
	}
	// Only the owner of a pair undoes it.
	if err := f.svc.RejectLink(ctx, b, LinkPair, pick.A.ID, pick.B.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("spouse undoes the owner's pair: %v", err)
	}
}

func (l LinkSuggestion) otherAccount() uuid.UUID {
	if l.B != nil {
		return l.B.AccountID
	}
	return uuid.Nil
}

// Bank ↔ broker: a Sparkasse transfer to IBKR is not spending; a weak one is offered, confirmed or
// rejected.
func TestBrokerPairing(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.hh.A
	broker := &fakeBroker{}
	f.svc.cfg.Broker = broker
	spar := f.kindAccount(t, a, "Sparkasse", "Sparkasse Musterstadt", sparIBAN, KindChecking, scope.Private)
	f.ingest(t, a, spar,
		raw("2026-11-03", "-1000.00", "Interactive Brokers Ireland Limited", "U1234567"),
		raw("2026-11-10", "-400.00", "Max Mustermann", "Sparen"),
		raw("2026-11-11", "-55.00", "REWE", ""))
	dep := broker.add(investport.CashMovement{ID: uuid.New(), AccountID: uuid.New(), OwnerID: a.UserID, Broker: "ibkr",
		AccountLabel: "IBKR U1234567", AccountRef: "U1234567", Date: day("2026-11-04"),
		Amount: decimal.RequireFromString("1000.00"), Currency: "EUR"})
	weak := broker.add(investport.CashMovement{ID: uuid.New(), AccountID: uuid.New(), OwnerID: a.UserID,
		Broker: "trade_republic", AccountLabel: "Trade Republic", Date: day("2026-11-11"),
		Amount: decimal.RequireFromString("400.00"), Currency: "EUR"})

	money(t, f.summary(t, a).Expenses, "-1455.00")
	if res := f.pair(t, a); res.Broker != 1 {
		t.Fatalf("run = %+v", res)
	}
	sum := f.summary(t, a)
	money(t, sum.Expenses, "-455.00")
	money(t, sum.Internal, "1000.00")
	got := f.get(t, a, f.find(t, a, spar.ID, "-1000.00").ID)
	if got.BrokerLink == nil || got.BrokerLink.EventID != dep.ID || got.BrokerLink.Broker != "ibkr" ||
		got.CategoryKey != "transfers.internal" {
		t.Fatalf("bank side = %+v link %+v", got, got.BrokerLink)
	}
	ls := f.links(t, a)
	if len(ls) != 1 || ls[0].ToKind != "broker_event" || ls[0].To != dep.ID || ls[0].Role != RoleTransferPair {
		t.Fatalf("links = %+v", ls)
	}
	if res := f.pair(t, a); res.changed() {
		t.Fatalf("second run = %+v", res)
	}

	// The 400 € transfer names no broker: a suggestion.
	sugg := f.suggestions(t, a)
	var s *LinkSuggestion
	for i := range sugg {
		if sugg[i].Kind == LinkBroker {
			s = &sugg[i]
		}
	}
	if s == nil || s.Event.ID != weak.ID || s.Reason != ReasonNoEvidence {
		t.Fatalf("suggestions = %+v", sugg)
	}
	if err := f.svc.ConfirmLink(ctx, a, LinkBroker, s.A.ID, weak.ID); err != nil {
		t.Fatal(err)
	}
	money(t, f.summary(t, a).Expenses, "-55.00")
	if res := f.pair(t, a); res.changed() {
		t.Fatalf("a manual link survives the run: %+v", res)
	}
	for _, x := range f.suggestions(t, a) {
		if x.Kind == LinkBroker {
			t.Fatalf("still suggested: %+v", x)
		}
	}
	// Confirming twice is a conflict.
	if err := f.svc.ConfirmLink(ctx, a, LinkBroker, s.A.ID, weak.ID); !errors.Is(err, ErrAlreadyLinked) {
		t.Fatalf("twice: %v", err)
	}
	// «Not this broker transfer» undoes it and is remembered.
	if err := f.svc.RejectLink(ctx, a, LinkBroker, s.A.ID, weak.ID); err != nil {
		t.Fatal(err)
	}
	money(t, f.summary(t, a).Expenses, "-455.00")
	for _, x := range f.suggestions(t, a) {
		if x.Kind == LinkBroker {
			t.Fatalf("rejected but suggested: %+v", x)
		}
	}
	// Rejecting the automatic link too.
	if err := f.svc.RejectLink(ctx, a, LinkBroker, got.ID, dep.ID); err != nil {
		t.Fatal(err)
	}
	f.pair(t, a)
	if len(f.links(t, a)) != 0 {
		t.Fatalf("links after rejections = %+v", f.links(t, a))
	}
	money(t, f.summary(t, a).Expenses, "-1455.00")
}

// The same booking from a statement file and the bank sync: suggested, hidden on confirmation,
// brought back by «not a duplicate».
func TestDuplicateReview(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	joint := f.kindAccount(t, a, "Gemeinschaftskonto", "Sparkasse Musterstadt", sparIBAN, KindChecking, scope.Household)
	f.ingestFrom(t, a, joint, TxCSV, raw("2026-11-10", "-42.00", "REWE Markt GmbH", "Kartenzahlung"))
	f.ingestFrom(t, a, joint, TxEnableBanking, RawTransaction{BookingDate: day("2026-11-12"),
		Amount: decimal.RequireFromString("-42.00"), Currency: "EUR", Counterparty: "REWE Markt GmbH", SourceTxID: "eb-1"})
	money(t, f.summary(t, a).Expenses, "-84.00")
	var dup *LinkSuggestion
	for _, s := range f.suggestions(t, a) {
		if s.Kind == LinkDuplicate {
			dup = &s
		}
	}
	if dup == nil || dup.Reason != ReasonCrossSource || dup.A.Source != TxCSV || dup.B.Source != TxEnableBanking {
		t.Fatalf("suggestion = %+v", dup)
	}
	// Duplicates are the owner's: the spouse sees none and may not decide.
	for _, s := range f.suggestions(t, b) {
		if s.Kind == LinkDuplicate {
			t.Fatalf("spouse gets a duplicate: %+v", s)
		}
	}
	if err := f.svc.ConfirmLink(ctx, b, LinkDuplicate, dup.A.ID, dup.B.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("spouse confirms a duplicate: %v", err)
	}
	if err := f.svc.ConfirmLink(ctx, a, LinkDuplicate, dup.A.ID, dup.B.ID); err != nil {
		t.Fatal(err)
	}
	money(t, f.summary(t, a).Expenses, "-42.00")
	money(t, f.summary(t, a).Internal, "0")
	money(t, f.summary(t, b).Expenses, "-42.00")
	hidden := f.get(t, a, dup.A.ID)
	if hidden.CategoryKey != catDuplicate || !hidden.IsTransfer || hidden.Pair == nil || hidden.Pair.Kind != PairDuplicate {
		t.Fatalf("hidden = %+v", hidden)
	}
	if kept := f.get(t, a, dup.B.ID); kept.IsTransfer {
		t.Fatalf("kept copy = %+v", kept)
	}
	ls := f.links(t, a)
	if len(ls) != 1 || ls[0].Role != RoleDuplicateOf || ls[0].From != dup.A.ID || !ls[0].Shared || !ls[0].Manual {
		t.Fatalf("links = %+v", ls)
	}
	if res := f.pair(t, a); res.changed() {
		t.Fatalf("run after confirmation = %+v", res)
	}
	for _, s := range f.suggestions(t, a) {
		if s.Kind == LinkDuplicate {
			t.Fatalf("still suggested: %+v", s)
		}
	}
	// «Not a duplicate»: back in the totals and never suggested again.
	if err := f.svc.RejectLink(ctx, a, LinkDuplicate, dup.A.ID, dup.B.ID); err != nil {
		t.Fatal(err)
	}
	money(t, f.summary(t, a).Expenses, "-84.00")
	if back := f.get(t, a, dup.A.ID); back.IsTransfer || back.Pair != nil {
		t.Fatalf("restored = %+v", back)
	}
	for _, s := range f.suggestions(t, a) {
		if s.Kind == LinkDuplicate {
			t.Fatalf("rejected but suggested: %+v", s)
		}
	}
}

// A pair confirmed by hand stays through runs and is rejected for good.
func TestManualPairReview(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.hh.A
	spar := f.kindAccount(t, a, "Girokonto", "Sparkasse Musterstadt", sparIBAN, KindChecking, scope.Private)
	tg := f.kindAccount(t, a, "Tagesgeld", "Sparkasse Musterstadt", "DE02120300000000202051", KindSavings, scope.Private)
	f.ingest(t, a, spar, raw("2026-11-04", "-250.00", "Übertrag", ""), raw("2026-11-05", "-250.00", "Übertrag", ""))
	f.ingest(t, a, tg, raw("2026-11-04", "250.00", "Übertrag", ""))
	f.pair(t, a)
	sugg := f.suggestions(t, a)
	var picks []LinkSuggestion
	for _, s := range sugg {
		if s.Kind == LinkPair {
			picks = append(picks, s)
		}
	}
	// Two debits fit the credit; the one on the same day is closer.
	if len(picks) != 1 || !picks[0].A.Date.Equal(day("2026-11-04")) || picks[0].PairKind != PairTransfer {
		t.Fatalf("suggestions = %+v", sugg)
	}
	p := picks[0]
	if err := f.svc.ConfirmLink(ctx, a, LinkPair, p.B.ID, p.A.ID); err != nil { // either order
		t.Fatal(err)
	}
	got := f.get(t, a, p.A.ID)
	if got.Pair == nil || got.Pair.Role != "a" || !got.Pair.Manual || !got.IsTransfer {
		t.Fatalf("confirmed = %+v pair %+v", got, got.Pair)
	}
	if res := f.pair(t, a); res.changed() {
		t.Fatalf("run after confirmation = %+v", res)
	}
	if err := f.svc.ConfirmLink(ctx, a, LinkPair, p.A.ID, p.B.ID); !errors.Is(err, ErrAlreadyLinked) {
		t.Fatalf("twice: %v", err)
	}
	if err := f.svc.RejectLink(ctx, a, LinkPair, p.A.ID, p.B.ID); err != nil {
		t.Fatal(err)
	}
	if got := f.get(t, a, p.A.ID); got.Pair != nil || got.IsTransfer {
		t.Fatalf("rejected = %+v", got)
	}
	for _, s := range f.suggestions(t, a) {
		if s.Kind == LinkPair && (s.A.ID == p.A.ID || s.B.ID == p.A.ID) && (s.A.ID == p.B.ID || s.B.ID == p.B.ID) {
			t.Fatalf("rejected but suggested: %+v", s)
		}
	}
	// Bad decisions.
	if err := f.svc.ConfirmLink(ctx, a, LinkPair, p.A.ID, p.A.ID); !errors.Is(err, ErrInvalid) {
		t.Fatalf("self pair: %v", err)
	}
	if err := f.svc.ConfirmLink(ctx, a, "nope", p.A.ID, p.B.ID); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad kind: %v", err)
	}
}
