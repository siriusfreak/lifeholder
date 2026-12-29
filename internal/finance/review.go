package finance

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The review queue for links in Money: what the pairing could not decide alone.
//
//   - «possible transfer»: two bookings of the same amount on two accounts the caller may pair
//     (own, or both shared), in the window of their kind, that read as a movement between them but
//     lack the evidence the automatic pairing needs, or tie with another candidate; and bank
//     bookings that match a broker deposit or withdrawal in the same way;
//   - «possible duplicate»: one booking stored twice on one account: the statement file and the
//     bank sync dated a few days apart (a value date against a booking date), a pending row of an
//     earlier file and its booked row in a later one, or two rows with the same end-to-end id.
//
// Suggestions are computed on request in the caller's scope (nothing is stored until a person
// decides), only over bookings the caller may pair (§9.1: the spouse's private bookings are not
// visible; a shared booking pairs with a private one only in its owner's queue), so a suggestion
// never reveals the other member's private accounts. Confirming makes a manual pair (or, for a
// broker, a manual evidence link) the pairing keeps; rejecting is remembered (privately, or for the
// whole household when both ends are shared and the decider owns one) and the pairing never makes
// that pair again. Duplicates are the owner's alone: the redundant copy becomes
// transfers.duplicate (pre_pair keeps what it was) and counts nowhere; rejecting the duplicate
// later brings it back.

// LinkKind is what a suggestion or decision is about.
type LinkKind string

// Link kinds.
const (
	LinkPair      LinkKind = "pair"
	LinkDuplicate LinkKind = "duplicate"
	LinkBroker    LinkKind = "broker"
)

// Valid reports whether k is known.
func (k LinkKind) Valid() bool {
	return k == LinkPair || k == LinkDuplicate || k == LinkBroker || k == LinkStory
}

// Suggestion reasons.
const (
	ReasonNoEvidence    = "no_evidence"    // amount and date agree, nothing names the other side
	ReasonTie           = "tie"            // another booking fits equally well
	ReasonCrossSource   = "cross_source"   // the same booking from a statement file and the bank sync
	ReasonPendingBooked = "pending_booked" // a pending row of an earlier file and its booked row
	ReasonSameReference = "same_reference" // both carry the same end-to-end id or reference
)

// TxBrief is a booking as the review queue shows it.
type TxBrief struct {
	ID          uuid.UUID
	AccountID   uuid.UUID
	AccountName string
	Date        time.Time
	Amount      decimal.Decimal
	Currency    string
	Name        string
	Source      TxSource
	Shared      bool
}

// BrokerBrief is a broker deposit or withdrawal as the review queue shows it.
type BrokerBrief struct {
	ID           uuid.UUID
	AccountID    uuid.UUID
	Broker       string
	AccountLabel string
	Date         time.Time
	Amount       decimal.Decimal
	Currency     string
	Description  string
}

// LinkSuggestion is one item of the review queue.
type LinkSuggestion struct {
	Kind LinkKind
	// PairKind is the kind a confirmed pair gets (LinkPair).
	PairKind   PairKind
	Reason     string
	Confidence float64
	// A: the side that leaves (pair), the copy that would be hidden (duplicate), the bank booking
	// (broker). B: the other booking (pair, duplicate). Event: the broker's side (broker).
	A     TxBrief
	B     *TxBrief
	Event *BrokerBrief
}

// maxSuggestions bounds the queue (newest first).
const maxSuggestions = 100

// dupWindow is how many days apart two copies of one booking may be dated.
const dupWindow = 3

// LinkSuggestions computes the caller's review queue.
func (s *Service) LinkSuggestions(ctx context.Context, sc scope.Scope) ([]LinkSuggestion, error) {
	moves, err := s.brokerMoves(ctx, sc)
	if err != nil {
		return nil, err
	}
	var out []LinkSuggestion
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		accounts, err := pairAccounts(ctx, tx)
		if err != nil {
			return err
		}
		txs, _, err := pairTxs(ctx, tx, sc.UserID)
		if err != nil {
			return err
		}
		pairs, err := visiblePairs(ctx, tx)
		if err != nil {
			return err
		}
		rej, err := linkRejections(ctx, tx, sc.UserID)
		if err != nil {
			return err
		}
		blinks, err := visibleBrokerLinks(ctx, tx)
		if err != nil {
			return err
		}
		out = suggest(sc.UserID, accounts, txs, pairs, blinks, moves, rej)
		// «Похоже на возврат / на возмещение» (stories_api.go).
		stories, err := storySuggestionsTx(ctx, tx, sc)
		out = append(out, stories...)
		return err
	})
	return out, err
}

// suggest is the pure part of LinkSuggestions.
func suggest(me uuid.UUID, accounts map[uuid.UUID]pairAccount, txs []pairTx, pairs []pairRow, blinks []brokerLinkRow,
	moves *brokerMoves, rej rejections) []LinkSuggestion {
	used := map[uuid.UUID]bool{}
	hidden := map[uuid.UUID]bool{}
	dupOf := map[pairKey]bool{}
	for _, p := range pairs {
		used[p.A] = true
		if p.Kind != PairDuplicate {
			used[p.B] = true
		} else {
			hidden[p.A] = true
			dupOf[keyOf(p.A, p.B)] = true
		}
	}
	linked := map[uuid.UUID]bool{}
	for _, l := range blinks {
		used[l.TxID], linked[l.EventID] = true, true
	}
	// The other member's booking their run flagged as linked where the caller cannot see it.
	for _, t := range txs {
		if t.Busy {
			used[t.ID] = true
		}
	}
	// Copies in a pair the other member owns cannot be hidden (only they may change that pair).
	foreign := map[uuid.UUID]bool{}
	for _, p := range pairs {
		if p.OwnerID != me {
			foreign[p.A], foreign[p.B] = true, true
		}
	}
	in := pairInput{Me: me, Accounts: accounts, Txs: txs, Fixed: used, Rejected: rej.pairs}
	// What the next run will pair anyway is not a question.
	for _, e := range findPairs(in) {
		used[e.A], used[e.B] = true, true
	}
	in.refs = refIndex(txs)
	byID := make(map[uuid.UUID]pairTx, len(txs))
	for _, t := range txs {
		byID[t.ID] = t
	}
	brief := func(t pairTx) TxBrief {
		return TxBrief{ID: t.ID, AccountID: t.AccountID, AccountName: accounts[t.AccountID].Name, Date: t.Date,
			Amount: t.Amount, Currency: t.Currency, Name: t.Name, Source: t.Source, Shared: t.Shared}
	}
	var out []LinkSuggestion

	// Possible transfers between own accounts.
	var cands []pairEdge
	evidence := map[pairEdge]int{}
	byAmount := map[string][]pairTx{}
	for _, t := range txs {
		if _, ok := accounts[t.AccountID]; !ok || used[t.ID] || t.Override == OverrideSpending || t.Amount.IsZero() {
			continue
		}
		k := t.Amount.Abs().StringFixed(2)
		byAmount[k] = append(byAmount[k], t)
	}
	for _, group := range byAmount {
		for _, x := range group {
			if x.Amount.Sign() >= 0 {
				continue
			}
			for _, y := range group {
				if y.Amount.Sign() <= 0 || !in.together(x, y) {
					continue
				}
				if e, ev, ok := in.rateOpposite(x, y); ok {
					cands = append(cands, e)
					evidence[e] = ev
				}
			}
		}
	}
	for _, e := range bestEach(cands) {
		reason := ReasonNoEvidence
		if evidence[e] > 0 {
			reason = ReasonTie
		}
		b := brief(byID[e.B])
		out = append(out, LinkSuggestion{Kind: LinkPair, PairKind: e.Kind, Reason: reason,
			Confidence: suggestionConfidence(e.Score), A: brief(byID[e.A]), B: &b})
	}

	// Possible transfers to or from a broker.
	if moves != nil {
		taken := map[uuid.UUID]bool{}
		for id := range used {
			taken[id] = true
		}
		for id := range linked {
			taken[id] = true
		}
		bin := in
		bin.Fixed = nil
		auto, weak := bin.brokerEdges(moves.list, taken, rej)
		for _, e := range auto {
			taken[e.A], taken[e.B] = true, true // the next run links them
		}
		var open []pairEdge
		for _, e := range weak {
			if !taken[e.A] && !taken[e.B] {
				open = append(open, e)
			}
		}
		for _, e := range bestEach(open) {
			m := moves.byID[e.B]
			reason := ReasonNoEvidence
			if e.Score >= 1 {
				reason = ReasonTie
			}
			out = append(out, LinkSuggestion{Kind: LinkBroker, PairKind: kindBroker, Reason: reason,
				Confidence: suggestionConfidence(e.Score), A: brief(byID[e.A]),
				Event: &BrokerBrief{ID: m.ID, AccountID: m.AccountID, Broker: m.Broker, AccountLabel: m.AccountLabel,
					Date: m.Date, Amount: m.Amount, Currency: m.Currency, Description: m.Description}})
		}
	}

	// Possible duplicates.
	for _, d := range findDuplicates(in, hidden, foreign, dupOf, rej.dups) {
		b := brief(byID[d.keep])
		out = append(out, LinkSuggestion{Kind: LinkDuplicate, PairKind: PairDuplicate, Reason: d.reason,
			Confidence: d.confidence, A: brief(byID[d.hide]), B: &b})
	}

	slices.SortStableFunc(out, func(x, y LinkSuggestion) int {
		if c := y.A.Date.Compare(x.A.Date); c != 0 {
			return c
		}
		if c := cmp.Compare(x.Kind, y.Kind); c != 0 {
			return c
		}
		return cmp.Compare(x.A.ID.String()+x.otherID(), y.A.ID.String()+y.otherID())
	})
	if len(out) > maxSuggestions {
		out = out[:maxSuggestions]
	}
	return out
}

func (l LinkSuggestion) otherID() string {
	switch {
	case l.B != nil:
		return l.B.ID.String()
	case l.Event != nil:
		return l.Event.ID.String()
	}
	return ""
}

// suggestionConfidence turns a candidate score (0 without evidence) into a rough confidence.
func suggestionConfidence(score float64) float64 {
	return round3(min(0.95, 0.3+0.15*score))
}

// bestEach keeps the candidates that are among the best for both of their sides (ties stay: the
// person sees every equally good counterpart).
func bestEach(edges []pairEdge) []pairEdge {
	best := map[uuid.UUID]float64{}
	for _, e := range edges {
		for _, id := range []uuid.UUID{e.A, e.B} {
			if b, ok := best[id]; !ok || e.Score > b {
				best[id] = e.Score
			}
		}
	}
	var out []pairEdge
	for _, e := range edges {
		if e.Score >= best[e.A]-scoreEps && e.Score >= best[e.B]-scoreEps {
			out = append(out, e)
		}
	}
	return out
}

// dupEdge is a possible duplicate: hide is the copy that would be hidden, keep the one that stays.
type dupEdge struct {
	hide, keep uuid.UUID
	reason     string
	confidence float64
}

// sourceRank prefers the copy from the bank sync (it carries the bank's id and is refreshed),
// then the richer statement formats.
func sourceRank(s TxSource) int {
	switch s {
	case TxEnableBanking:
		return 3
	case TxCAMT053:
		return 2
	case TxMT940:
		return 1
	}
	return 0
}

// keepFirst reports whether x is the copy to keep rather than y.
func keepFirst(x, y pairTx) bool {
	if a, b := sourceRank(x.Source), sourceRank(y.Source); a != b {
		return a > b
	}
	if !x.Date.Equal(y.Date) {
		return x.Date.After(y.Date) // the booked row comes after the pending one
	}
	if x.SourceID != y.SourceID {
		return x.SourceID
	}
	return x.ID.String() < y.ID.String()
}

// similarText reports whether two copies name the same counterparty (or one names none).
func similarText(x, y pairTx) bool {
	a, b := x.Name, y.Name
	if matchKey(a) == "" || matchKey(b) == "" {
		a, b = x.Text, y.Text
		if a == "" || b == "" {
			return true
		}
	}
	if matchKey(a) == matchKey(b) {
		return true
	}
	return max(merchantSim(a, b), merchantSim(b, a)) >= strongMerch
}

// findDuplicates finds the caller's bookings stored twice on one account.
// A copy in the other member's pair (foreign) is never the one to hide.
func findDuplicates(in pairInput, hidden, foreign map[uuid.UUID]bool, dupOf, rejected map[pairKey]bool) []dupEdge {
	groups := map[string][]pairTx{}
	for _, t := range in.Txs {
		// Two equal cash entries of a day are two coffees, not a copy.
		if t.OwnerID != in.Me || hidden[t.ID] || t.Amount.IsZero() || t.Source == TxCash {
			continue
		}
		k := t.AccountID.String() + "|" + t.Currency + "|" + t.Amount.StringFixed(2)
		groups[k] = append(groups[k], t)
	}
	var out []dupEdge
	for _, g := range groups {
		for i, x := range g {
			for _, y := range g[i+1:] {
				gap := absInt(daysBetween(x.Date, y.Date))
				k := keyOf(x.ID, y.ID)
				if gap > dupWindow || rejected[k] || dupOf[k] {
					continue
				}
				reason, conf := "", 0.0
				switch {
				case x.E2E != "" && x.E2E == y.E2E, sharesRef(x, y, in.refs):
					reason, conf = ReasonSameReference, 0.95
				case x.Source != y.Source && similarText(x, y):
					reason, conf = ReasonCrossSource, 0.85-0.05*float64(gap)
				case x.Source == y.Source && !x.SourceID && !y.SourceID && x.ImportID != uuid.Nil && y.ImportID != uuid.Nil &&
					x.ImportID != y.ImportID && gap >= 1 && similarText(x, y):
					reason, conf = ReasonPendingBooked, 0.7-0.05*float64(gap)
				}
				if reason == "" {
					continue
				}
				hide, keep := y, x
				if !keepFirst(x, y) {
					hide, keep = x, y
				}
				if foreign[hide.ID] {
					if foreign[keep.ID] {
						continue
					}
					hide, keep = keep, hide
				}
				out = append(out, dupEdge{hide: hide.ID, keep: keep.ID, reason: reason, confidence: round3(conf)})
			}
		}
	}
	return out
}

// ErrAlreadyLinked: a booking of the decision is in another pair or link.
var ErrAlreadyLinked = errors.New("finance: already linked")

// ConfirmLink records the caller's «yes»: a and b are one movement (pair: either order), b is the
// copy of a that stays (duplicate: a is hidden), or bank booking a is broker event b (broker).
func (s *Service) ConfirmLink(ctx context.Context, sc scope.Scope, kind LinkKind, a, b uuid.UUID) error {
	if kind == LinkStory && a != b {
		return s.confirmStoryLink(ctx, sc, a, b)
	}
	if !kind.Valid() || a == b {
		return fmt.Errorf("%w: link", ErrInvalid)
	}
	moves, err := s.brokerMoves(ctx, sc)
	if err != nil {
		return err
	}
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error { return s.confirmLinkTx(ctx, tx, sc, moves, kind, a, b) })
}

// confirmLinkTx is ConfirmLink's pair, duplicate or broker decision in tx (finance_plan_links runs
// it in its plan's transaction).
func (s *Service) confirmLinkTx(ctx context.Context, tx pgx.Tx, sc scope.Scope, moves *brokerMoves, kind LinkKind, a, b uuid.UUID) error {
	x, err := getTransactionForUpdate(ctx, tx, a)
	if err != nil {
		return err
	}
	others := map[uuid.UUID]bool{}
	switch kind {
	case LinkPair:
		y, err := getTransactionForUpdate(ctx, tx, b)
		if err != nil {
			return err
		}
		if err := s.confirmPair(ctx, tx, sc, x, y); err != nil {
			return err
		}
		for _, t := range []Transaction{x, y} {
			if t.OwnerID != sc.UserID {
				others[t.OwnerID] = true
			}
		}
	case LinkDuplicate:
		y, err := getTransactionForUpdate(ctx, tx, b)
		if err != nil {
			return err
		}
		if err := confirmDuplicate(ctx, tx, sc, x, y); err != nil {
			return err
		}
	case LinkBroker:
		if err := confirmBroker(ctx, tx, sc, x, b, moves); err != nil {
			return err
		}
		if x.OwnerID != sc.UserID {
			others[x.OwnerID] = true
		}
	}
	return s.afterDecision(ctx, tx, sc, moves, others)
}

// afterDecision re-runs the caller's pairing at once and queues the other member's when their
// bookings are involved (they flag their own side).
func (s *Service) afterDecision(ctx context.Context, tx pgx.Tx, sc scope.Scope, moves *brokerMoves, others map[uuid.UUID]bool) error {
	if _, err := s.pairTx(ctx, tx, sc, moves); err != nil {
		return err
	}
	for o := range others {
		os := scope.Scope{UserID: o, HouseholdID: sc.HouseholdID}
		if err := queuePair(ctx, s.jobs, tx, os, pairOpts(s.clock.Now())); err != nil {
			return err
		}
	}
	return nil
}

// mayPair reports whether the caller may pair x and y: both theirs, or both shared.
func mayPair(sc scope.Scope, x, y Transaction) bool {
	return (x.OwnerID == sc.UserID && y.OwnerID == sc.UserID) ||
		(x.Visibility == scope.Household && y.Visibility == scope.Household)
}

// inAnyLink reports whether one of ids is in a visible pair or broker link.
func inAnyLink(ctx context.Context, tx pgx.Tx, ids ...uuid.UUID) (bool, error) {
	var n int
	err := tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM finance_tx_pairs
			WHERE a_tx_id = ANY($1) OR (b_tx_id = ANY($1) AND kind <> 'duplicate'))
		+ (SELECT count(*) FROM evidence_links WHERE from_kind = 'transaction' AND from_id = ANY($1)
			AND to_kind = 'broker_event' AND role = 'transfer_pair')`, ids).Scan(&n)
	return n > 0, err
}

// clearSpending drops the caller's «never pair» decision on bookings they now pair by hand.
func clearSpending(ctx context.Context, tx pgx.Tx, ids ...uuid.UUID) error {
	_, err := tx.Exec(ctx, `UPDATE transactions SET pair_override = NULL
		WHERE id = ANY($1) AND owner_id = lh_user_id() AND pair_override = 'spending'`, ids)
	return err
}

func dropRejection(ctx context.Context, tx pgx.Tx, kind string, a, b uuid.UUID) error {
	_, err := tx.Exec(ctx, `DELETE FROM finance_link_rejections WHERE owner_id = lh_user_id() AND kind = $1
		AND ((a_id = $2 AND b_id = $3) OR (a_id = $3 AND b_id = $2))`, kind, a, b)
	return err
}

func (s *Service) confirmPair(ctx context.Context, tx pgx.Tx, sc scope.Scope, x, y Transaction) error {
	if !mayPair(sc, x, y) {
		return ErrForbidden
	}
	if x.AccountID == y.AccountID || x.Currency != y.Currency || x.Amount.IsZero() || !x.Amount.Abs().Equal(y.Amount.Abs()) {
		return fmt.Errorf("%w: a pair is the same amount on two accounts", ErrInvalid)
	}
	if err := mayLink(ctx, tx, sc, rejOf(rejectPair, x.ID, y.ID), x, y); err != nil {
		return err
	}
	accounts, err := pairAccounts(ctx, tx)
	if err != nil {
		return err
	}
	var kind PairKind
	switch {
	case x.Amount.Sign() != y.Amount.Sign():
		if x.Amount.Sign() > 0 {
			x, y = y, x
		}
		kind = oppositeKind(accounts[x.AccountID], accounts[y.AccountID])
	default:
		if isWalletKind(accounts[x.AccountID].Kind) {
			x, y = y, x
		}
		if isWalletKind(accounts[x.AccountID].Kind) || !isWalletKind(accounts[y.AccountID].Kind) {
			return fmt.Errorf("%w: two bookings of the same sign pair only as a purchase paid through PayPal or Klarna", ErrInvalid)
		}
		kind = PairWalletPurchase
	}
	if err := clearSpending(ctx, tx, x.ID, y.ID); err != nil {
		return err
	}
	if err := dropRejection(ctx, tx, rejectPair, x.ID, y.ID); err != nil {
		return err
	}
	shared := x.Visibility == scope.Household && y.Visibility == scope.Household
	// A booking may sit in a pair the caller cannot see (the other member's private one): the
	// unique index says so.
	var id uuid.UUID
	err = tx.QueryRow(ctx, `INSERT INTO finance_tx_pairs (owner_id, household_id, visibility, kind, a_tx_id, b_tx_id,
		confidence, manual) VALUES ($1, $2, $3, $4, $5, $6, 1, true) ON CONFLICT DO NOTHING RETURNING id`,
		sc.UserID, sc.HouseholdID, string(visOf(shared)), string(kind), x.ID, y.ID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrAlreadyLinked
	}
	return err
}

// ErrRejectedByOther: the other member said the two are not one movement (only they may undo that).
var ErrRejectedByOther = errors.New("finance: rejected by the other member")

// mayLink checks what a manual pair or broker link of bookings ts needs beyond the ownership rule:
// no booking is linked already (visibly, or — the other member's booking — where only they see it),
// none of the other member's bookings is «never pair», and the other member did not reject the two.
func mayLink(ctx context.Context, tx pgx.Tx, sc scope.Scope, k rejKey, ts ...Transaction) error {
	ids := make([]uuid.UUID, len(ts))
	for i, t := range ts {
		ids[i] = t.ID
		if t.OwnerID != sc.UserID && t.PairOverride == OverrideSpending {
			return ErrForbidden
		}
	}
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM transactions WHERE id = ANY($1) AND owner_id <> lh_user_id()
		AND pre_pair IS NOT NULL AND category_source = $2`, ids, string(SourcePair)).Scan(&n); err != nil {
		return err
	}
	busy, err := inAnyLink(ctx, tx, ids...)
	if err != nil {
		return err
	}
	if busy || n > 0 {
		return ErrAlreadyLinked
	}
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM finance_link_rejections WHERE owner_id <> lh_user_id()
		AND kind = $1 AND a_id = $2 AND b_id = $3`, k.kind, k.a, k.b).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return ErrRejectedByOther
	}
	return nil
}

func confirmDuplicate(ctx context.Context, tx pgx.Tx, sc scope.Scope, hide, keep Transaction) error {
	if hide.OwnerID != sc.UserID || keep.OwnerID != sc.UserID {
		return ErrForbidden
	}
	if hide.AccountID != keep.AccountID || hide.Currency != keep.Currency || !hide.Amount.Equal(keep.Amount) {
		return fmt.Errorf("%w: a duplicate is the same amount on the same account", ErrInvalid)
	}
	var foreign, hidden int
	if err := tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE owner_id <> lh_user_id() AND (a_tx_id = $1 OR b_tx_id = $1)),
			count(*) FILTER (WHERE kind = 'duplicate' AND a_tx_id = ANY(ARRAY[$1, $2]::uuid[]))
		FROM finance_tx_pairs WHERE a_tx_id = ANY(ARRAY[$1, $2]::uuid[]) OR b_tx_id = ANY(ARRAY[$1, $2]::uuid[])`,
		hide.ID, keep.ID).Scan(&foreign, &hidden); err != nil {
		return err
	}
	if foreign > 0 || hidden > 0 {
		return ErrAlreadyLinked
	}
	// A third copy that pointed to the hidden one now points to the kept one; the hidden copy leaves
	// its pairs and broker link, and the next step pairs the kept one instead.
	if _, err := tx.Exec(ctx, `UPDATE finance_tx_pairs SET b_tx_id = $2 WHERE owner_id = lh_user_id() AND kind = 'duplicate'
		AND b_tx_id = $1`, hide.ID, keep.ID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM finance_tx_pairs WHERE owner_id = lh_user_id() AND (a_tx_id = $1 OR b_tx_id = $1)`,
		hide.ID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM evidence_links WHERE owner_id = lh_user_id() AND from_kind = 'transaction'
		AND from_id = $1 AND to_kind = 'broker_event'`, hide.ID); err != nil {
		return err
	}
	if err := dropRejection(ctx, tx, rejectDuplicate, hide.ID, keep.ID); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO finance_tx_pairs (owner_id, household_id, visibility, kind, a_tx_id, b_tx_id,
		confidence, manual) VALUES ($1, $2, $3, 'duplicate', $4, $5, 1, true)`,
		sc.UserID, sc.HouseholdID, string(hide.Visibility), hide.ID, keep.ID)
	return err
}

func confirmBroker(ctx context.Context, tx pgx.Tx, sc scope.Scope, t Transaction, event uuid.UUID, moves *brokerMoves) error {
	if moves == nil {
		return ErrNotFound
	}
	m, ok := moves.byID[event]
	if !ok {
		return ErrNotFound
	}
	shared := t.Visibility == scope.Household && m.Shared
	if !((t.OwnerID == sc.UserID && m.OwnerID == sc.UserID) || shared) {
		return ErrForbidden
	}
	if t.Currency != m.Currency || t.Amount.IsZero() || !t.Amount.Neg().Equal(m.Amount) {
		return fmt.Errorf("%w: a broker transfer is the same amount the other way", ErrInvalid)
	}
	if err := mayLink(ctx, tx, sc, rejOf(rejectBroker, t.ID, event), t); err != nil {
		return err
	}
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM evidence_links WHERE to_kind = 'broker_event' AND to_id = $1
		AND from_kind = 'transaction' AND role = 'transfer_pair'`, event).Scan(&n); err != nil || n > 0 {
		if err == nil {
			err = ErrAlreadyLinked
		}
		return err
	}
	if err := clearSpending(ctx, tx, t.ID); err != nil {
		return err
	}
	if err := dropRejection(ctx, tx, rejectBroker, t.ID, event); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO evidence_links (owner_id, household_id, visibility, from_kind, from_id, to_kind,
		to_id, role, confidence, manual) VALUES ($1, $2, $3, 'transaction', $4, 'broker_event', $5, 'transfer_pair', 1, true)
		ON CONFLICT (owner_id, from_kind, from_id, to_kind, to_id, role) DO UPDATE SET manual = true, confidence = 1`,
		sc.UserID, sc.HouseholdID, string(visOf(shared)), t.ID, event)
	return err
}

// RejectLink records the caller's «no»: a and b are not one movement (pair), not one booking
// (duplicate: brings a hidden copy back) or not one broker transfer (broker: b is the event). A
// pair or link the caller owns between them goes. One the other member made may be undone only by
// the owner of one of its bookings: the rejection is then household-visible and the other member's
// run drops it (and never makes it again); otherwise 403.
func (s *Service) RejectLink(ctx context.Context, sc scope.Scope, kind LinkKind, a, b uuid.UUID) error {
	if kind == LinkStory && a != b {
		return s.rejectStoryLink(ctx, sc, a, b)
	}
	if !kind.Valid() || a == b {
		return fmt.Errorf("%w: link", ErrInvalid)
	}
	moves, err := s.brokerMoves(ctx, sc)
	if err != nil {
		return err
	}
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error { return s.rejectLinkTx(ctx, tx, sc, moves, kind, a, b) })
}

// rejectLinkTx is RejectLink's pair, duplicate or broker decision in tx.
func (s *Service) rejectLinkTx(ctx context.Context, tx pgx.Tx, sc scope.Scope, moves *brokerMoves, kind LinkKind, a, b uuid.UUID) error {
	x, err := getTransactionForUpdate(ctx, tx, a)
	if err != nil {
		return err
	}
	others := map[uuid.UUID]bool{}
	var rejKind string
	lo, hi := a, b
	shared := false
	switch kind {
	case LinkPair, LinkDuplicate:
		y, err := getTransactionForUpdate(ctx, tx, b)
		if err != nil {
			return err
		}
		if kind == LinkDuplicate && (x.OwnerID != sc.UserID || y.OwnerID != sc.UserID) {
			return ErrForbidden
		}
		var owner uuid.UUID
		err = tx.QueryRow(ctx, `SELECT owner_id FROM finance_tx_pairs
			WHERE (a_tx_id = $1 AND b_tx_id = $2) OR (a_tx_id = $2 AND b_tx_id = $1) LIMIT 1`, a, b).Scan(&owner)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
		case err != nil:
			return err
		case owner != sc.UserID:
			if x.OwnerID != sc.UserID && y.OwnerID != sc.UserID {
				return ErrForbidden
			}
			others[owner] = true
		}
		if _, err := tx.Exec(ctx, `DELETE FROM finance_tx_pairs WHERE owner_id = lh_user_id()
			AND ((a_tx_id = $1 AND b_tx_id = $2) OR (a_tx_id = $2 AND b_tx_id = $1))`, a, b); err != nil {
			return err
		}
		for _, t := range []Transaction{x, y} {
			if t.OwnerID != sc.UserID {
				others[t.OwnerID] = true
			}
		}
		rejKind = rejectPair
		if kind == LinkDuplicate {
			rejKind = rejectDuplicate
		}
		k := keyOf(a, b)
		lo, hi = k.lo, k.hi
		shared = rejectionShared(sc.UserID, x.Visibility == scope.Household, y.Visibility == scope.Household,
			x.OwnerID, y.OwnerID)
	case LinkBroker:
		var owner uuid.UUID
		err := tx.QueryRow(ctx, `SELECT owner_id FROM evidence_links WHERE from_kind = 'transaction' AND from_id = $1
			AND to_kind = 'broker_event' AND to_id = $2 AND role = 'transfer_pair' LIMIT 1`, a, b).Scan(&owner)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			if moves != nil {
				if _, ok := moves.byID[b]; !ok {
					return ErrNotFound
				}
			}
		case err != nil:
			return err
		case owner != sc.UserID:
			if x.OwnerID != sc.UserID {
				return ErrForbidden
			}
			others[owner] = true
		}
		if _, err := tx.Exec(ctx, `DELETE FROM evidence_links WHERE owner_id = lh_user_id() AND from_kind = 'transaction'
			AND from_id = $1 AND to_kind = 'broker_event' AND to_id = $2`, a, b); err != nil {
			return err
		}
		if moves != nil {
			if m, ok := moves.byID[b]; ok {
				shared = rejectionShared(sc.UserID, x.Visibility == scope.Household, m.Shared, x.OwnerID, m.OwnerID)
			}
		}
		if x.OwnerID != sc.UserID {
			others[x.OwnerID] = true
		}
		rejKind = rejectBroker
	}
	if _, err := tx.Exec(ctx, `INSERT INTO finance_link_rejections (owner_id, household_id, visibility, kind, a_id, b_id)
		VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT (owner_id, kind, a_id, b_id) DO UPDATE SET visibility = EXCLUDED.visibility`,
		sc.UserID, sc.HouseholdID, string(visOf(shared)), rejKind, lo, hi); err != nil {
		return err
	}
	return s.afterDecision(ctx, tx, sc, moves, others)
}
