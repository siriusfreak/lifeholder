package finance

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	fxport "github.com/siriusfreak/lifeholder/internal/fx/port"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Pairing in the database: one member's run, in their scope (§9.1: RLS decides what is visible;
// pairs.go decides what pairs). The run is a full, idempotent recompute: it guesses the kinds of
// the member's accounts, finds the pairs, writes only what changed (pairs the member owns), then
// makes every booking of the member that is one side of a movement between own accounts a
// transfer (transactions.pre_pair keeps what it was) and restores bookings that are no longer
// paired. Unpaired settlements of a card that is not connected are named as such.

// PairResult counts what a run changed.
type PairResult struct {
	Created  int
	Removed  int
	Flagged  int
	Restored int
	Kinds    int
	// Broker counts bank ↔ broker links made or dropped; Links evidence_links rows written.
	Broker int
	Links  int
}

func (r PairResult) changed() bool {
	return r.Created+r.Removed+r.Flagged+r.Restored+r.Kinds+r.Broker > 0
}

// pairRow is a stored pair visible to the caller.
type pairRow struct {
	ID         uuid.UUID
	OwnerID    uuid.UUID
	Shared     bool
	Kind       PairKind
	A, B       uuid.UUID
	Confidence float64
	Manual     bool
}

// pairTxState is what the flagging step needs of one of the caller's bookings.
type pairTxState struct {
	vis      scope.Visibility
	applied  bool // pre_pair is set: the pairing (or an override) made it a transfer
	source   string
	category string
	transfer bool
	override PairOverride
	uncat    bool // no category yet (pending or in review)
	debit    bool
	cardHint bool // names a card issuer
	issuer   string
}

// Pair runs the pairing for the caller.
func (s *Service) Pair(ctx context.Context, sc scope.Scope) (PairResult, error) {
	moves, err := s.brokerMoves(ctx, sc)
	if err != nil {
		return PairResult{}, err
	}
	var res PairResult
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		res, err = s.pairTx(ctx, tx, sc, moves)
		return err
	})
	return res, err
}

// pairTx is one member's run. moves are the broker cash movements visible to the caller (nil when
// invest is not wired: the bank ↔ broker links then stay as they are).
func (s *Service) pairTx(ctx context.Context, tx pgx.Tx, sc scope.Scope, moves *brokerMoves) (PairResult, error) {
	var res PairResult
	var err error
	if res.Kinds, err = guessAccountKinds(ctx, tx); err != nil {
		return res, err
	}
	// Cash wallets (§9.48): new ATM withdrawals feed the caller's wallet as manual pairs, which
	// this run keeps; credits whose pair went are dropped.
	if err := s.cashFeed(ctx, tx, sc, true); err != nil {
		return res, err
	}
	accounts, err := pairAccounts(ctx, tx)
	if err != nil {
		return res, err
	}
	txs, states, err := pairTxs(ctx, tx, sc.UserID)
	if err != nil {
		return res, err
	}
	pairs, err := visiblePairs(ctx, tx)
	if err != nil {
		return res, err
	}
	rejected, err := linkRejections(ctx, tx, sc.UserID)
	if err != nil {
		return res, err
	}
	blinks, err := visibleBrokerLinks(ctx, tx)
	if err != nil {
		return res, err
	}
	txByID := make(map[uuid.UUID]pairTx, len(txs))
	shared := map[uuid.UUID]bool{}
	owner := map[uuid.UUID]uuid.UUID{}
	for _, t := range txs {
		txByID[t.ID] = t
		shared[t.ID], owner[t.ID] = t.Shared, t.OwnerID
	}
	if err := syncRejectionVisibility(ctx, tx, sc.UserID, rejected, txByID, moves); err != nil {
		return res, err
	}
	// A household pair this run makes or drops changes the other member's bookings: their run
	// flags or restores their side.
	others := map[uuid.UUID]bool{}
	touch := func(ids ...uuid.UUID) {
		for _, id := range ids {
			if o, ok := owner[id]; ok && o != sc.UserID {
				others[o] = true
			}
		}
	}
	// A pair no longer holds, whoever made it, when one of its bookings is no longer visible, is
	// marked «never pair», or the two were rejected (the caller's own pairs: by any rejection the
	// caller sees; the other member's: only by one every member sees, so both runs agree). A stale
	// pair of the caller goes; one of the other member's no longer counts here and their run is
	// queued to drop it.
	stale := func(p pairRow) bool {
		for _, id := range []uuid.UUID{p.A, p.B} {
			t, ok := txByID[id]
			if !ok || t.Override == OverrideSpending {
				return true
			}
		}
		k := rejOf(rejectPair, p.A, p.B)
		if p.Kind == PairDuplicate {
			k.kind = rejectDuplicate
		}
		if p.OwnerID == sc.UserID {
			return rejected.has(k)
		}
		return rejected.household[k]
	}
	var live []pairRow
	for _, p := range pairs {
		if p.OwnerID != sc.UserID {
			if stale(p) {
				others[p.OwnerID] = true
				continue
			}
			if p.Shared && !(shared[p.A] && shared[p.B]) {
				others[p.OwnerID] = true // their run makes it private
			}
		}
		live = append(live, p)
	}
	// Bookings linked where the caller cannot see it: the other member's booking their run flagged
	// as one side of a pair or broker link that is private to them. Nothing pairs it here.
	linked := map[uuid.UUID]bool{}
	for _, p := range live {
		linked[p.A], linked[p.B] = true, true
	}
	for _, l := range blinks {
		linked[l.TxID] = true
	}
	fixed := map[uuid.UUID]bool{}
	for _, t := range txs {
		if t.Busy && !linked[t.ID] {
			fixed[t.ID] = true
		}
	}
	for _, p := range live {
		if p.OwnerID != sc.UserID || (p.Manual && !stale(p)) {
			fixed[p.A] = true
			if p.Kind != PairDuplicate {
				fixed[p.B] = true // the copy a duplicate points to pairs like any booking
			}
		}
	}
	for _, l := range blinks {
		if l.OwnerID != sc.UserID || l.Manual {
			fixed[l.TxID] = true
		}
	}
	in := pairInput{Me: sc.UserID, Accounts: accounts, Txs: txs, Fixed: fixed, Rejected: rejected.pairs}
	if in.FX, err = s.pairRates(ctx, tx, txs, moves); err != nil {
		return res, err
	}
	want := findPairs(in)
	type key struct {
		a, b uuid.UUID
		kind PairKind
	}
	wanted := map[key]pairEdge{}
	for _, e := range want {
		wanted[key{e.A, e.B, e.Kind}] = e
	}
	now := s.clock.Now()
	var kept []pairRow
	have := map[key]bool{}
	for _, p := range live {
		if p.OwnerID != sc.UserID {
			kept = append(kept, p)
			continue
		}
		k := key{p.A, p.B, p.Kind}
		if _, ok := wanted[k]; (!ok && !p.Manual) || stale(p) {
			if _, err := tx.Exec(ctx, `DELETE FROM finance_tx_pairs WHERE id = $1`, p.ID); err != nil {
				return res, err
			}
			res.Removed++
			touch(p.A, p.B)
			continue
		}
		have[k] = true
		// Sharing or unsharing an account changes what the pair may reveal.
		if vis := shared[p.A] && shared[p.B]; vis != p.Shared {
			if _, err := tx.Exec(ctx, `UPDATE finance_tx_pairs SET visibility = $2 WHERE id = $1`, p.ID,
				string(visOf(vis))); err != nil {
				return res, err
			}
			p.Shared = vis
			touch(p.A, p.B)
		}
		kept = append(kept, p)
	}
	for _, e := range want {
		k := key{e.A, e.B, e.Kind}
		if have[k] {
			continue
		}
		vis := visOf(shared[e.A] && shared[e.B])
		var id uuid.UUID
		err := tx.QueryRow(ctx, `INSERT INTO finance_tx_pairs (owner_id, household_id, visibility, kind, a_tx_id, b_tx_id,
				confidence) VALUES ($1, $2, $3, $4, $5, $6, $7) ON CONFLICT DO NOTHING RETURNING id`,
			sc.UserID, sc.HouseholdID, string(vis), string(e.Kind), e.A, e.B, pairConfidence(e.Score)).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			// One of the bookings is in a pair this member cannot see (the other member's run).
			continue
		}
		if err != nil {
			return res, err
		}
		res.Created++
		touch(e.A, e.B)
		kept = append(kept, pairRow{ID: id, OwnerID: sc.UserID, Shared: vis == scope.Household, Kind: e.Kind, A: e.A, B: e.B,
			Confidence: pairConfidence(e.Score)})
	}
	// Bank ↔ broker: the bookings no pair took may be the bank side of a broker deposit or
	// withdrawal.
	used := map[uuid.UUID]bool{}
	for _, p := range kept {
		used[p.A] = true
		if p.Kind != PairDuplicate {
			used[p.B] = true
		}
	}
	links, bres, err := s.syncBrokerLinks(ctx, tx, sc, in, blinks, moves, used, rejected)
	if err != nil {
		return res, err
	}
	res.Broker = bres
	for id := range links.touched {
		touch(id)
	}
	for o := range links.owners {
		others[o] = true
	}
	// evidence_links mirrors every pair and link the caller owns.
	if res.Links, err = syncPairLinks(ctx, tx, sc, kept, links.mine, moves != nil); err != nil {
		return res, err
	}
	// Flags: which of the caller's bookings are transfers between own accounts (or copies).
	internal := map[uuid.UUID]string{}
	for _, p := range kept {
		if excluded(p.Kind, "a") {
			internal[p.A] = flagCategory(p.Kind)
		}
		if excluded(p.Kind, "b") {
			internal[p.B] = flagCategory(p.Kind)
		}
	}
	for _, l := range links.all {
		internal[l.TxID] = catInternal
	}
	connected := connectedInstitutions(accounts)
	var changed []uuid.UUID
	recategorize := false
	for id, st := range states {
		cat, paired := internal[id]
		if !paired {
			cat = catInternal
		}
		should := st.override == OverrideInternal || (paired && st.override != OverrideSpending)
		wantSource := string(SourcePair)
		if st.override == OverrideInternal {
			wantSource = string(SourceUser)
		}
		switch {
		case should && !st.applied:
			if err := flagInternal(ctx, tx, id, wantSource, cat, now); err != nil {
				return res, err
			}
			res.Flagged++
			changed = append(changed, id)
		case should && (!st.transfer || Top(st.category) != "transfers" || (cat == catDuplicate) != (st.category == catDuplicate)):
			// Flagged before, but something made it spending since (a categoriser result that
			// landed after the pairing), or a transfer became a duplicate or back: flag it again;
			// pre_pair still holds what it was before.
			if err := reflagInternal(ctx, tx, id, wantSource, cat, now); err != nil {
				return res, err
			}
			res.Flagged++
			changed = append(changed, id)
		case should && st.source != wantSource:
			// Still a transfer (the other member may name a shared one more precisely).
			if _, err := tx.Exec(ctx, `UPDATE transactions SET category_source = $2 WHERE id = $1`, id, wantSource); err != nil {
				return res, err
			}
		case !should && st.applied:
			uncat, err := restorePrePair(ctx, tx, id, now)
			if err != nil {
				return res, err
			}
			res.Restored++
			changed = append(changed, id)
			recategorize = recategorize || uncat
		case !should && !st.applied && st.uncat && st.debit && st.cardHint && !connected[st.issuer] &&
			st.override != OverrideSpending:
			// The settlement of a card that is not connected: spending, named as such.
			if err := applyDecision(ctx, tx, id, decision{Category: "other.credit_card", Source: SourceHardRule,
				Confidence: 0.9}, now); err != nil {
				return res, err
			}
			changed = append(changed, id)
		}
	}
	for _, id := range changed {
		st := states[id]
		if err := s.publish(ctx, tx, subject{kind: SubjectTransaction, id: id, owner: sc.UserID, hh: sc.HouseholdID, vis: st.vis},
			KindTxCategorized, "system", map[string]any{"source": string(SourcePair)}); err != nil {
			return res, err
		}
	}
	for o := range others {
		os := scope.Scope{UserID: o, HouseholdID: sc.HouseholdID}
		if err := queuePair(ctx, s.jobs, tx, os, pairOpts(now)); err != nil {
			return res, err
		}
	}
	if recategorize {
		if _, err := s.jobs.InsertTx(ctx, tx, CategorizeArgs{ScopedArgs: jobs.Scoped(sc)}, nil); err != nil {
			return res, err
		}
	}
	// A withdrawal pair this run dropped (rejected, «this is spending») takes its wallet credit along.
	if res.Removed > 0 {
		if err := s.cashFeed(ctx, tx, sc, false); err != nil {
			return res, err
		}
	}
	if res.changed() && s.cfg.ReceiptMatching {
		// Receipts paid through PayPal or a card now find the wallet's or card's booking.
		if _, err := s.jobs.InsertTx(ctx, tx, MatchReceiptsArgs{ScopedArgs: jobs.Scoped(sc)}, debounced(now)); err != nil {
			return res, err
		}
	}
	return res, nil
}

func visOf(shared bool) scope.Visibility {
	if shared {
		return scope.Household
	}
	return scope.Private
}

// connectedInstitutions are the known institutions among the visible accounts (a card issuer
// whose account is connected or imported).
func connectedInstitutions(accounts map[uuid.UUID]pairAccount) map[string]bool {
	out := map[string]bool{}
	for _, a := range accounts {
		if in, ok := institutionOf(joinWords(a.Words)); ok {
			out[in.key] = true
		}
	}
	return out
}

func joinWords(ws []string) string {
	out := ""
	for _, w := range ws {
		out += " " + w
	}
	return out
}

func pairAccounts(ctx context.Context, tx pgx.Tx) (map[uuid.UUID]pairAccount, error) {
	// Cash wallets never pair by evidence: their withdrawals are linked by cash.go.
	rows, err := tx.Query(ctx, `SELECT id, owner_id, visibility = 'household', kind, COALESCE(iban, ''),
		COALESCE(bank_name, ''), name FROM accounts WHERE kind <> 'cash'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uuid.UUID]pairAccount{}
	for rows.Next() {
		var a pairAccount
		var kind, bank, name string
		if err := rows.Scan(&a.ID, &a.OwnerID, &a.Shared, &kind, &a.IBAN, &bank, &name); err != nil {
			return nil, err
		}
		a.Kind, a.Words, a.Name = AccountKind(kind), institutionWords(bank, name), name
		if in, ok := institutionOf(bank + " " + name); ok {
			a.Inst = in.key
		}
		out[a.ID] = a
	}
	return out, rows.Err()
}

// pairTxs loads every visible booking for the pairing, and the flag state of the caller's own.
func pairTxs(ctx context.Context, tx pgx.Tx, me uuid.UUID) ([]pairTx, map[uuid.UUID]*pairTxState, error) {
	// A hidden booking pairs as a private one, also when hidden from some members only (hide.go).
	rows, err := tx.Query(ctx, `SELECT id, owner_id, account_id, CASE WHEN hidden_by IS NOT NULL THEN 'private' ELSE visibility END,
			booking_date, amount::text, currency,
			counterparty, display_name, purpose, COALESCE(counterparty_iban, ''), merchant_name, COALESCE(pair_override, ''),
			pre_pair IS NOT NULL, COALESCE(category_source, ''), category_key IS NULL OR needs_review,
			COALESCE(category_key, ''), is_transfer, COALESCE(creditor_id, ''), COALESCE(mandate_ref, ''),
			COALESCE(end_to_end_id, ''), COALESCE(source_tx_id, ''), source, import_id
		FROM transactions ORDER BY booking_date, id`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var out []pairTx
	states := map[uuid.UUID]*pairTxState{}
	for rows.Next() {
		var t pairTx
		var vis, amount, counterparty, display, purpose, override, source, category string
		var applied, uncat, transfer bool
		var mandate, e2e, sourceID, src string
		var importID *uuid.UUID
		if err := rows.Scan(&t.ID, &t.OwnerID, &t.AccountID, &vis, &t.Date, &amount, &t.Currency, &counterparty, &display,
			&purpose, &t.CounterpartyIBAN, &t.Merchant, &override, &applied, &source, &uncat, &category, &transfer,
			&t.CreditorID, &mandate, &e2e, &sourceID, &src, &importID); err != nil {
			return nil, nil, err
		}
		t.Refs = refTokens(e2e, mandate, sourceID, purpose, counterparty)
		t.Source, t.SourceID = TxSource(src), sourceID != ""
		if w := strings.ToUpper(strings.TrimSpace(e2e)); !notProvided[w] {
			t.E2E = w
		}
		if importID != nil {
			t.ImportID = *importID
		}
		if t.Amount, err = parseDecimal(amount); err != nil {
			return nil, nil, err
		}
		t.Shared, t.Override, t.Name = vis == string(scope.Household), PairOverride(override), firstNonEmpty(display, counterparty)
		t.Text, t.Party = pairText(counterparty, display, purpose), matchKey(counterparty)
		t.Busy = t.OwnerID != me && applied && source == string(SourcePair)
		out = append(out, t)
		if t.OwnerID == me {
			st := &pairTxState{vis: scope.Visibility(vis), applied: applied, source: source, category: category,
				transfer: transfer, override: t.Override,
				uncat: uncat && source != string(SourceUser), debit: t.Amount.Sign() < 0}
			if in, ok := institutionOf(counterparty + " " + display + " " + purpose); ok && in.card {
				st.cardHint, st.issuer = true, in.key
			}
			states[t.ID] = st
		}
	}
	return out, states, rows.Err()
}

func visiblePairs(ctx context.Context, tx pgx.Tx) ([]pairRow, error) {
	rows, err := tx.Query(ctx, `SELECT id, owner_id, visibility = 'household', kind, a_tx_id, b_tx_id, confidence::float8,
			manual FROM finance_tx_pairs ORDER BY id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (pairRow, error) {
		var p pairRow
		var kind string
		err := r.Scan(&p.ID, &p.OwnerID, &p.Shared, &kind, &p.A, &p.B, &p.Confidence, &p.Manual)
		p.Kind = PairKind(kind)
		return p, err
	})
}

// Categories a pairing gives the excluded side.
const (
	catInternal  = "transfers.internal"
	catDuplicate = "transfers.duplicate"
)

// flagCategory is the category of the excluded side of a pair of kind k.
func flagCategory(k PairKind) string {
	if k == PairDuplicate {
		return catDuplicate
	}
	return catInternal
}

// flagInternal makes one of the caller's bookings a transfer between own accounts (or a duplicate:
// cat), keeping what it was in pre_pair. A tax tag set by hand stays.
func flagInternal(ctx context.Context, tx pgx.Tx, id uuid.UUID, source, cat string, at time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE transactions SET pre_pair = jsonb_build_object('category', category_key,
			'source', category_source, 'confidence', category_confidence, 'tax_tag', tax_tag, 'tax_manual', tax_tag_manual,
			'review', needs_review, 'suggested', suggested_category, 'transfer', is_transfer),
		category_key = $4, category_source = $2, category_confidence = 1, category_rule_id = NULL,
		category_model = NULL, suggested_category = NULL, needs_review = false, is_transfer = true,
		tax_tag = CASE WHEN tax_tag_manual THEN tax_tag END, categorized_at = $3
		WHERE id = $1 AND owner_id = lh_user_id() AND pre_pair IS NULL`, id, source, at, cat)
	return err
}

// reflagInternal makes a booking that is flagged already (pre_pair set) a transfer (or duplicate)
// again.
func reflagInternal(ctx context.Context, tx pgx.Tx, id uuid.UUID, source, cat string, at time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE transactions SET category_key = $4, category_source = $2,
		category_confidence = 1, category_rule_id = NULL, category_model = NULL, suggested_category = NULL,
		needs_review = false, is_transfer = true, tax_tag = CASE WHEN tax_tag_manual THEN tax_tag END, categorized_at = $3
		WHERE id = $1 AND owner_id = lh_user_id() AND pre_pair IS NOT NULL`, id, source, at, cat)
	return err
}

// restorePrePair gives a booking back the categorisation it had before it was paired; uncat
// reports that it had none (the categoriser picks it up again).
func restorePrePair(ctx context.Context, tx pgx.Tx, id uuid.UUID, at time.Time) (uncat bool, err error) {
	var source *string
	err = tx.QueryRow(ctx, `UPDATE transactions SET category_key = pre_pair->>'category',
			category_source = pre_pair->>'source', category_confidence = (pre_pair->>'confidence')::numeric,
			tax_tag = CASE WHEN tax_tag_manual THEN tax_tag ELSE pre_pair->>'tax_tag' END,
			needs_review = COALESCE((pre_pair->>'review')::boolean, false), suggested_category = pre_pair->>'suggested',
			is_transfer = COALESCE((pre_pair->>'transfer')::boolean, false), category_rule_id = NULL, category_model = NULL,
			pre_pair = NULL, categorized_at = $2
		WHERE id = $1 AND owner_id = lh_user_id() AND pre_pair IS NOT NULL RETURNING category_source`, id, at).Scan(&source)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return source == nil, err
}

// SetPairOverride records the owner's decision about a booking: internal (a transfer between own
// accounts, paired or not), spending (never paired) or "" (automatic again), then re-runs the
// pairing so the booking and its former counterpart follow at once.
func (s *Service) SetPairOverride(ctx context.Context, sc scope.Scope, id uuid.UUID, o PairOverride) (Transaction, error) {
	if o != "" && o != OverrideInternal && o != OverrideSpending {
		return Transaction{}, fmt.Errorf("%w: override", ErrInvalid)
	}
	moves, err := s.brokerMoves(ctx, sc)
	if err != nil {
		return Transaction{}, err
	}
	var out Transaction
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		t, err := getTransaction(ctx, tx, id)
		if err != nil {
			return err
		}
		if t.OwnerID != sc.UserID {
			return ErrForbidden
		}
		if err := ensureUnlocked(ctx, tx, id); err != nil { // §9.56
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE transactions SET pair_override = $2 WHERE id = $1`, id, nullable(string(o))); err != nil {
			return err
		}
		if _, err := s.pairTx(ctx, tx, sc, moves); err != nil {
			return err
		}
		out, err = s.withHint(ctx, tx, id)
		return err
	})
	if err != nil {
		return out, err
	}
	return s.withBroker(ctx, sc, out, moves), nil
}

// withHint reads a booking with its pair hint (why a settlement or wallet payment has no
// counterpart).
func (s *Service) withHint(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Transaction, error) {
	t, err := getTransaction(ctx, tx, id)
	if err != nil || t.Pair != nil || t.PairOverride != "" || t.Amount.Sign() >= 0 {
		return t, err
	}
	in, ok := institutionOf(t.Counterparty + " " + t.DisplayName + " " + t.Purpose)
	if !ok || (!in.card && !isWalletKind(in.kind)) {
		return t, nil
	}
	accounts, err := pairAccounts(ctx, tx)
	if err != nil {
		return t, err
	}
	if own, ok := accounts[t.AccountID]; ok {
		if o, ok := institutionOf(joinWords(own.Words)); ok && o.key == in.key {
			return t, nil // a booking of the card or wallet itself
		}
	}
	switch {
	case connectedInstitutions(accounts)[in.key]:
		t.PairHint = HintNoCounterpart
	case in.card:
		t.PairHint = HintCardNotConnected
	default:
		t.PairHint = HintWalletNotConnected
	}
	return t, nil
}

// PairArgs runs the pairing for one member, in their scope. Idempotent (a full recompute), so
// imports, account changes and the daily upkeep (the backfill after a deploy) just queue it
// (queuePair).
type PairArgs struct {
	jobs.ScopedArgs
	// Rerun is the follow-up run queued while the member's run was working: that run may have read
	// before the change that asked for it, and the same args would collapse into it (unique with
	// «running» in ByState). It has its own uniqueness slot, so a burst still makes one follow-up.
	Rerun bool `json:"rerun,omitempty"`
}

// Kind implements river.JobArgs.
func (PairArgs) Kind() string { return "finance.pair_transfers" }

// InsertOpts implements river.JobArgsWithInsertOpts: one queued or running run per member.
func (PairArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 3,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: unfinished}}
}

// pairDebounce lets a sync's burst of imports collapse into one run.
const pairDebounce = 15 * time.Second

func pairOpts(now time.Time) *river.InsertOpts {
	o := PairArgs{}.InsertOpts()
	o.ScheduledAt = now.Add(pairDebounce)
	return &o
}

// queuePair queues the member's pairing run; when it collapsed into a run working right now, the
// follow-up run. opts nil: at once.
func queuePair(ctx context.Context, ins Inserter, tx pgx.Tx, sc scope.Scope, opts *river.InsertOpts) error {
	res, err := ins.InsertTx(ctx, tx, PairArgs{ScopedArgs: jobs.Scoped(sc)}, opts)
	if err != nil || !runningDuplicate(res) {
		return err
	}
	_, err = ins.InsertTx(ctx, tx, PairArgs{ScopedArgs: jobs.Scoped(sc), Rerun: true}, opts)
	return err
}

// runningDuplicate reports an insert that collapsed into a job working right now.
func runningDuplicate(res *rivertype.JobInsertResult) bool {
	return res != nil && res.UniqueSkippedAsDuplicate && res.Job != nil && res.Job.State == rivertype.JobStateRunning
}

// PairWorker runs PairArgs.
type PairWorker struct {
	river.WorkerDefaults[PairArgs]
	svc     *Service
	running sync.Map // uuid.UUID -> *sync.Mutex: a member's run and its follow-up, one at a time
}

// Timeout implements river.Worker.
func (w *PairWorker) Timeout(*river.Job[PairArgs]) time.Duration { return 5 * time.Minute }

// Work implements river.Worker.
func (w *PairWorker) Work(ctx context.Context, job *river.Job[PairArgs]) error {
	mu, _ := w.running.LoadOrStore(job.Args.UserID, &sync.Mutex{})
	mu.(*sync.Mutex).Lock()
	defer mu.(*sync.Mutex).Unlock()
	if _, err := w.svc.Pair(ctx, job.Args.Scope()); err != nil {
		return jobs.Safe("pairing transfers failed", err)
	}
	// Stories (stories_run.go) build on what the pairing left: transfers between own accounts
	// never take part.
	return w.svc.queueStories(ctx, job.Args.Scope())
}

// Event kinds of the invest module the pairing follows (strings: finance does not import invest).
const (
	investEventsImported = "invest.events_imported"
	investAccountUpdated = "invest.account_updated"
)

// PairHandler queues the pairing when bookings arrive or accounts change (here or at a broker):
// for a shared booking or account every member's run (each pairs what they see), else the owner's.
type PairHandler struct {
	db  ModuleDB
	ins JobClient
	now func() time.Time
}

// Name implements events.Handler.
func (h *PairHandler) Name() string { return "finance.pairs" }

// HandleEvent implements events.Handler.
func (h *PairHandler) HandleEvent(ctx context.Context, e events.Event) error {
	switch e.Kind {
	case KindTxImported, KindAccountCreated, KindAccountUpdated, KindAccountDeleted,
		// Broker deposits and withdrawals arrived, or a broker account was shared or unshared
		// (invest's kinds: the bank ↔ broker links follow).
		investEventsImported, investAccountUpdated:
	default:
		return nil
	}
	if e.Visibility != scope.Household {
		s := scope.Scope{UserID: e.OwnerID, HouseholdID: e.HouseholdID}
		return h.db.InScope(ctx, s, func(tx pgx.Tx) error {
			return queuePair(ctx, h.ins, tx, s, pairOpts(h.now()))
		})
	}
	return h.db.AsSystem(ctx, "finance: pair transfers of each member after a shared booking or account changed", func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, householdMembers, e.HouseholdID)
		if err != nil {
			return err
		}
		targets, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (jobs.Target, error) {
			var t jobs.Target
			err := r.Scan(&t.ID, &t.Scope.UserID, &t.Scope.HouseholdID)
			return t, err
		})
		if err != nil || len(targets) == 0 {
			return err
		}
		// One insert per member: each may collapse into that member's running run (queuePair).
		for _, t := range targets {
			if err := queuePair(ctx, h.ins, tx, t.Scope, pairOpts(h.now())); err != nil {
				return err
			}
		}
		return nil
	})
}

// UseFX hands the pairing the ECB rates (fx/port, §9.53): transfers between accounts in different
// currencies pair within fxTolerance. Called once while wiring, before serving.
func (s *Service) UseFX(r fxport.TxReader) { s.fx = r }

// pairRates loads the rates of the foreign currencies among the bookings and broker movements,
// over the days of the foreign bookings (empty without fx or without foreign bookings), inside
// the run's own scoped transaction (no second connection).
func (s *Service) pairRates(ctx context.Context, tx pgx.Tx, txs []pairTx, moves *brokerMoves) (fxport.Table, error) {
	if s.fx == nil {
		return fxport.Table{}, nil
	}
	var ccys []string
	var from, to time.Time
	add := func(ccy string, d time.Time) {
		if fxport.IsEUR(ccy) {
			return
		}
		ccys = append(ccys, ccy)
		if from.IsZero() || d.Before(from) {
			from = d
		}
		if d.After(to) {
			to = d
		}
	}
	for _, t := range txs {
		add(t.Currency, t.Date)
	}
	if moves != nil {
		for _, m := range moves.list {
			add(m.Currency, m.Date)
		}
	}
	if len(ccys) == 0 {
		return fxport.Table{}, nil
	}
	// The other side may be booked a few days apart.
	return fxport.LoadTx(ctx, s.fx, tx, ccys, from.AddDate(0, 0, -brokerWindow-1), to.AddDate(0, 0, brokerWindow+1))
}
