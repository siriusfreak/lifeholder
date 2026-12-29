package finance

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	investport "github.com/siriusfreak/lifeholder/internal/invest/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Bank ↔ broker (G14). A transfer from a bank account to a broker account (Interactive Brokers,
// Trade Republic) shows up twice: as the bank debit and as the broker's deposit (and a withdrawal
// as the broker's withdrawal and the bank credit). The pairing links the two so the bank side
// counts as a transfer between own accounts, not as spending (the broker side never was income).
// The broker side is read through invest/port (CashMovementReader) in the caller's scope; the
// link is an evidence_links row transaction → broker_event (role transfer_pair), private unless
// both the bank booking and the broker account are shared.
//
// Rules: the same amount and currency (across currencies: within 3 % at the ECB rate, §9.53, and only
// with evidence), opposite signs, the broker books 1 day before to 5 days
// after the bank for a deposit (the reverse for a withdrawal), the bank side on a checking or
// savings account, and evidence: the bank text names the broker («Interactive Brokers», «IBKR»,
// «Trade Republic»), the broker account number (IBKR wants «U1234567» in the purpose), or a
// reference both carry. A link is taken only when it is the single best choice for both sides;
// the rest, and equal amounts without evidence, are offered in the review queue.

// kindBroker marks a bank ↔ broker edge (not a finance_tx_pairs kind).
const kindBroker PairKind = "broker"

// brokerWindow is how many days the broker may book after the bank (deposit) or the bank after
// the broker (withdrawal); one day the other way.
const brokerWindow = 5

// brokerWords name a broker in bank booking texts (folded by matchKey).
var brokerWords = map[string][]string{
	"ibkr":           {"interactive brokers", "interactive broker", "interactivebrokers", "ibkr"},
	"trade_republic": {"trade republic", "traderepublic"},
}

// brokerMoves are the broker cash movements visible to the caller.
type brokerMoves struct {
	list []investport.CashMovement
	byID map[uuid.UUID]investport.CashMovement
}

// brokerMoves reads the caller's visible broker deposits and withdrawals; nil when invest is not
// wired.
func (s *Service) brokerMoves(ctx context.Context, sc scope.Scope) (*brokerMoves, error) {
	if s.cfg.Broker == nil {
		return nil, nil
	}
	list, err := s.cfg.Broker.CashMovements(ctx, sc, time.Time{})
	if err != nil {
		return nil, err
	}
	out := &brokerMoves{list: list, byID: make(map[uuid.UUID]investport.CashMovement, len(list))}
	for _, m := range list {
		out.byID[m.ID] = m
	}
	return out, nil
}

// brokerLinkRow is a visible evidence_links row booking → broker event.
type brokerLinkRow struct {
	ID         uuid.UUID
	OwnerID    uuid.UUID
	TxID       uuid.UUID
	EventID    uuid.UUID
	Shared     bool
	Manual     bool
	Confidence float64
}

func visibleBrokerLinks(ctx context.Context, tx pgx.Tx) ([]brokerLinkRow, error) {
	rows, err := tx.Query(ctx, `SELECT id, owner_id, from_id, to_id, visibility = 'household', manual,
			COALESCE(confidence, 1)::float8
		FROM evidence_links WHERE from_kind = 'transaction' AND to_kind = 'broker_event' AND role = 'transfer_pair'
		ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (brokerLinkRow, error) {
		var l brokerLinkRow
		err := r.Scan(&l.ID, &l.OwnerID, &l.TxID, &l.EventID, &l.Shared, &l.Manual, &l.Confidence)
		return l, err
	})
}

// brokerLinkSet is the outcome of the broker step of a run.
type brokerLinkSet struct {
	all     []brokerLinkRow    // every link that holds after the run (the caller's and the other member's)
	mine    []linkWant         // the caller's links, for evidence_links
	touched map[uuid.UUID]bool // bookings whose link changed
	used    map[uuid.UUID]bool // bookings with a link
	linked  map[uuid.UUID]bool // broker events with a link
	owners  map[uuid.UUID]bool // other members whose run must drop or narrow one of their links
}

// syncBrokerLinks decides the caller's bank ↔ broker links: the caller's manual links that still
// hold, plus the automatic ones over bookings no pair took (used). It returns the links and how
// many of the caller's automatic links appeared or went.
func (s *Service) syncBrokerLinks(_ context.Context, _ pgx.Tx, sc scope.Scope, in pairInput, blinks []brokerLinkRow,
	moves *brokerMoves, used map[uuid.UUID]bool, rej rejections) (brokerLinkSet, int, error) {
	set := brokerLinkSet{touched: map[uuid.UUID]bool{}, used: map[uuid.UUID]bool{}, linked: map[uuid.UUID]bool{},
		owners: map[uuid.UUID]bool{}}
	if moves == nil {
		// Invest is not wired: the stored links stand as they are.
		for _, l := range blinks {
			set.all = append(set.all, l)
			set.used[l.TxID], set.linked[l.EventID] = true, true
		}
		return set, 0, nil
	}
	txByID := make(map[uuid.UUID]pairTx, len(in.Txs))
	for _, t := range in.Txs {
		txByID[t.ID] = t
	}
	oldAuto := map[[2]uuid.UUID]bool{}
	for _, l := range blinks {
		t, okT := txByID[l.TxID]
		m, okM := moves.byID[l.EventID]
		k := rejOf(rejectBroker, l.TxID, l.EventID)
		switch {
		case l.OwnerID != sc.UserID:
			// The other member's link: it no longer counts here when its booking or event is gone
			// from view, the booking is «never pair», or the two were rejected where both runs see
			// it; their run drops it (or makes it private when an end was unshared).
			if !okT || !okM || t.Override == OverrideSpending || rej.household[k] {
				set.owners[l.OwnerID] = true
				continue
			}
			if l.Shared && !(t.Shared && m.Shared) {
				set.owners[l.OwnerID] = true
			}
			set.all = append(set.all, l)
		case !l.Manual:
			oldAuto[[2]uuid.UUID{l.TxID, l.EventID}] = true
			continue
		case okT && okM && !used[l.TxID] && !rej.has(k) && t.Override != OverrideSpending:
			l.Shared = t.Shared && m.Shared
			set.all = append(set.all, l)
			set.mine = append(set.mine, linkWant{From: l.TxID, ToKind: linkKindBrokerEvent, To: l.EventID,
				Role: RoleTransferPair, Shared: l.Shared, Confidence: 1, Manual: true})
		default:
			set.touched[l.TxID] = true // a manual link whose booking or event went
			continue
		}
		set.used[l.TxID], set.linked[l.EventID] = true, true
	}
	taken := map[uuid.UUID]bool{}
	for id := range used {
		taken[id] = true
	}
	for id := range set.used {
		taken[id] = true
	}
	for id := range set.linked {
		taken[id] = true
	}
	auto, _ := in.brokerEdges(moves.list, taken, rej)
	n := 0
	newAuto := map[[2]uuid.UUID]bool{}
	for _, e := range auto {
		t, m := txByID[e.A], moves.byID[e.B]
		shared := t.Shared && m.Shared
		set.all = append(set.all, brokerLinkRow{OwnerID: sc.UserID, TxID: e.A, EventID: e.B, Shared: shared,
			Confidence: pairConfidence(e.Score)})
		set.mine = append(set.mine, linkWant{From: e.A, ToKind: linkKindBrokerEvent, To: e.B, Role: RoleTransferPair,
			Shared: shared, Confidence: pairConfidence(e.Score)})
		set.used[e.A], set.linked[e.B] = true, true
		k := [2]uuid.UUID{e.A, e.B}
		newAuto[k] = true
		if !oldAuto[k] {
			n++
			set.touched[e.A] = true
		}
	}
	for k := range oldAuto {
		if !newAuto[k] {
			n++
			set.touched[k[0]] = true
		}
	}
	return set, n, nil
}

// brokerMentions is how strongly bank booking t names the broker account of movement m: 2 by the
// account number, 1 by the broker's name, 0 not.
func brokerMentions(t pairTx, m investport.CashMovement) int {
	text := " " + t.Text + " "
	if ref := matchKey(m.AccountRef); len(ref) >= 5 && strings.Contains(text, " "+ref+" ") {
		return 2
	}
	words := brokerWords[m.Broker]
	if len(words) == 0 {
		words = institutionWords(m.AccountLabel, "")
	}
	for _, w := range words {
		if k := matchKey(w); k != "" && strings.Contains(text, " "+k+" ") {
			return 1
		}
	}
	return 0
}

// rateBroker rates bank booking t and broker movement m as one transfer; ev is the evidence (0:
// only amount and date agree), ok false when they cannot be one.
func (in pairInput) rateBroker(t pairTx, m investport.CashMovement, rej rejections) (pairEdge, int, bool) {
	acc, ok := in.Accounts[t.AccountID]
	if !ok || acc.Kind == KindCard || isWalletKind(acc.Kind) || t.Amount.IsZero() || t.Override == OverrideSpending ||
		t.Amount.Sign() == m.Amount.Sign() || rej.broker[[2]uuid.UUID{t.ID, m.ID}] {
		return pairEdge{}, 0, false
	}
	// The same amount and currency; across currencies (EUR to the broker's USD account) within
	// fxTolerance at the bank day's ECB rate, and only with evidence (below).
	cross := !sameCurrency(t.Currency, m.Currency)
	if (!cross && !t.Amount.Neg().Equal(m.Amount)) || (cross && !in.fxClose(t.Amount, t.Currency, m.Amount, m.Currency, t.Date)) {
		return pairEdge{}, 0, false
	}
	if !((t.OwnerID == in.Me && m.OwnerID == in.Me) || (t.Shared && m.Shared)) {
		return pairEdge{}, 0, false
	}
	lag := daysBetween(t.Date, m.Date) // deposit: the broker books after the bank
	if m.Amount.IsNegative() {
		lag = -lag // withdrawal: the bank books after the broker
	}
	if lag < -1 || lag > brokerWindow {
		return pairEdge{}, 0, false
	}
	ev := brokerMentions(t, m)
	for _, r := range refTokens("", "", "", m.Description) {
		if slices.Contains(t.Refs, r) {
			ev = refEvidence
		}
	}
	if cross && ev == 0 {
		return pairEdge{}, 0, false // amounts across currencies alone are no evidence
	}
	score := float64(ev) + 0.5*(1-float64(absInt(lag))/float64(brokerWindow+2))
	if cross {
		score -= crossPenalty
	}
	return pairEdge{A: t.ID, B: m.ID, Kind: kindBroker, Score: score}, ev, true
}

// brokerEdges returns the automatic bank ↔ broker links over bookings and movements not taken,
// and the weak candidates (no evidence, or not the single best choice) for the review queue.
func (in pairInput) brokerEdges(moves []investport.CashMovement, taken map[uuid.UUID]bool, rej rejections) (auto, weak []pairEdge) {
	var strong, all []pairEdge
	for _, t := range in.Txs {
		if taken[t.ID] || in.Fixed[t.ID] {
			continue
		}
		for _, m := range moves {
			if taken[m.ID] {
				continue
			}
			e, ev, ok := in.rateBroker(t, m, rej)
			if !ok {
				continue
			}
			all = append(all, e)
			if ev > 0 {
				strong = append(strong, e)
			}
		}
	}
	auto = selectEdges(strong, nil)
	done := map[uuid.UUID]bool{}
	for _, e := range auto {
		done[e.A], done[e.B] = true, true
	}
	for _, e := range all {
		if !done[e.A] && !done[e.B] {
			weak = append(weak, e)
		}
	}
	return auto, weak
}

// withBroker fills the broker side of a booking's link from moves (read when nil).
func (s *Service) withBroker(ctx context.Context, sc scope.Scope, t Transaction, moves *brokerMoves) Transaction {
	if t.BrokerLink == nil || s.cfg.Broker == nil {
		return t
	}
	if moves == nil {
		var err error
		if moves, err = s.brokerMoves(ctx, sc); err != nil || moves == nil {
			return t // the link stays without the broker's details
		}
	}
	if m, ok := moves.byID[t.BrokerLink.EventID]; ok {
		l := *t.BrokerLink
		d := m.Date
		l.Broker, l.AccountLabel, l.Date, l.Amount, l.Currency = m.Broker, m.AccountLabel, &d, m.Amount, m.Currency
		t.BrokerLink = &l
	}
	return t
}
