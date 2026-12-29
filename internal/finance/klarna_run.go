package finance

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// JobPlan is a plan a background job made from the owner's own data (origin rule): it waits for
// the person in the app's decisions, never applied by itself. Group is its scenario key (a newer
// plan of the same group replaces the open one); MailTaint marks a plan built from the owner's mail,
// which the spouse does not see before the owner approved it (§9.95).
type JobPlan struct {
	Kind      string
	Params    json.RawMessage
	Summary   string
	Group     string
	MailTaint bool
}

// JobPlanner records a JobPlan after previewing it (the composition root adapts actions.Proposals).
type JobPlanner interface {
	PlanForJob(ctx context.Context, s scope.Scope, p JobPlan) (uuid.UUID, error)
}

// KlarnaService finds an intermediary's lump debits, plans their splits by the orders the owner's
// mails say they paid, and explains the ones it cannot split (klarna.go). The intermediary is the
// LumpDebitSplitter a plugin contributes (Module.UseLumpDebitSplitters).
type KlarnaService struct {
	db       DB
	mails    mailport.KlarnaMails
	planner  JobPlanner
	logger   *slog.Logger
	splitter LumpDebitSplitter
}

// NewKlarnaService builds it; mails nil turns it off, planner nil only plans nothing. It does
// nothing until a splitter is installed (UseSplitter).
func NewKlarnaService(db DB, mails mailport.KlarnaMails, planner JobPlanner, logger *slog.Logger) *KlarnaService {
	return &KlarnaService{db: db, mails: mails, planner: planner, logger: logger}
}

// UseSplitter installs the intermediary; nil takes it away. Called before the service runs (Bind).
func (k *KlarnaService) UseSplitter(s LumpDebitSplitter) { k.splitter = s }

// UseLumpDebitSplitters hands finance the lump-debit splitters the plugins contribute
// (LumpDebitSplitter, ADR 0001 §4): finance's Bind calls it with host.All[LumpDebitSplitter]. The
// owner's mails are Klarna's reader (Deps.Klarna), so one splitter at most; none leaves lump
// debits whole (the review lists none).
func (m *Module) UseLumpDebitSplitters(ss ...LumpDebitSplitter) error {
	if len(ss) > 1 {
		return fmt.Errorf("finance: %d lump-debit splitters (%s, %s, …); finance reads one intermediary's mails", len(ss),
			ss[0].Name(), ss[1].Name())
	}
	var s LumpDebitSplitter
	if len(ss) == 1 {
		s = ss[0]
	}
	m.klarna.UseSplitter(s)
	return nil
}

// LumpDebitSplitting reports whether an intermediary's lump debits are split (a splitter and the
// owner's mails are there).
func (m *Module) LumpDebitSplitting() bool { return m.klarna.on() }

func (k *KlarnaService) on() bool { return k != nil && k.mails != nil && k.splitter != nil }

// klarnaPlanGroup is the plan group of one debit's split.
func klarnaPlanGroup(txID uuid.UUID) string { return ActionKlarnaSplit + ":" + txID.String() }

// Reconcile matches sc's own lump debits to the orders in sc's own mails of the intermediary.
func (k *KlarnaService) Reconcile(ctx context.Context, sc scope.Scope) ([]LumpMatch, error) {
	if !k.on() {
		return nil, nil
	}
	var debits []LumpDebit
	var shops []LumpShop
	done := map[uuid.UUID]bool{}
	err := k.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if debits, shops, err = lumpBookings(ctx, tx, k.splitter); err != nil {
			return err
		}
		if len(debits) == 0 {
			return nil
		}
		done, err = decidedReceipts(ctx, tx)
		return err
	})
	if err != nil || len(debits) == 0 {
		return nil, err
	}
	from, to := debits[0].Date, debits[0].Date
	for _, d := range debits {
		from, to = minTime(from, d.Date), maxTime(to, d.Date)
	}
	before, after := k.splitter.MailWindow()
	mails, err := k.mails.KlarnaMails(ctx, sc, from.AddDate(0, 0, -before), to.AddDate(0, 0, after))
	if err != nil {
		return nil, err
	}
	return k.splitter.Match(debits, k.splitter.Orders(mails), shops, done, maxSplitParts), nil
}

func maxTime(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// lumpBookings reads the caller's own bookings of the intermediary on bank accounts: the lump
// debits still open to a split (not a transfer, not split, not categorised by a person), and the
// ones naming a shop.
func lumpBookings(ctx context.Context, tx pgx.Tx, sp LumpDebitSplitter) ([]LumpDebit, []LumpShop, error) {
	rows, err := tx.Query(ctx, `SELECT t.id, t.account_id, t.booking_date, t.amount, COALESCE(a.iban, ''),
			COALESCE(t.category_key, ''), COALESCE(t.category_source, ''), `+derivedTxVis+`, t.counterparty, t.purpose,
			t.is_transfer
		FROM transactions t JOIN accounts a ON a.id = t.account_id
		WHERE t.owner_id = lh_user_id() AND t.amount < 0 AND a.kind NOT IN ('wallet', 'bnpl', 'card')
		  AND t.counterparty ILIKE $1
		ORDER BY t.booking_date, t.id`, sp.CounterpartyLike())
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var debits []LumpDebit
	var shops []LumpShop
	for rows.Next() {
		var d LumpDebit
		var src, vis, cp, purpose string
		var transfer bool
		if err := rows.Scan(&d.ID, &d.AccountID, &d.Date, &d.Amount, &d.IBAN, &d.Category, &src, &vis, &cp, &purpose, &transfer); err != nil {
			return nil, nil, err
		}
		d.Shared = vis == string(scope.Household)
		if transfer {
			continue
		}
		switch sp.Booking(cp, purpose, d.Amount) {
		case LumpDebitBooking:
			switch CategorySource(src) {
			case SourceUser, SourceUserRule, SourceSplit, SourcePair, SourceStory:
				// A person (or the pairing and stories) decided what it is.
			default:
				debits = append(debits, d)
			}
		case LumpShopBooking:
			shops = append(shops, LumpShop{Date: d.Date, Amount: d.Amount.Neg()})
		}
	}
	return debits, shops, rows.Err()
}

// decidedReceipts are the caller's receipts with a verdict that binds them elsewhere: matched or
// paid otherwise.
func decidedReceipts(ctx context.Context, tx pgx.Tx) (map[uuid.UUID]bool, error) {
	rows, err := tx.Query(ctx, `SELECT extraction_id FROM finance_receipt_matches
		WHERE owner_id = lh_user_id() AND status IN ('matched', 'paid_other')`)
	if err != nil {
		return nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil, err
	}
	out := make(map[uuid.UUID]bool, len(ids))
	for _, id := range ids {
		out[id] = true
	}
	return out, nil
}

// KlarnaPlanStats says what one planning run did.
type KlarnaPlanStats struct {
	Debits, Planned, Open, Unmatched int
	Reasons                          map[string]int
}

// Plan reconciles sc's lump debits and plans the split of each one its orders pay exactly, unless
// a plan of it waits, was applied, or the person turned it down (an expired or failed plan is made
// again). Debits it cannot split are left to the review (finance_review).
func (k *KlarnaService) Plan(ctx context.Context, sc scope.Scope) (KlarnaPlanStats, error) {
	st := KlarnaPlanStats{Reasons: map[string]int{}}
	if !k.on() || k.planner == nil {
		return st, nil
	}
	results, err := k.Reconcile(ctx, sc)
	if err != nil {
		return st, err
	}
	st.Debits = len(results)
	for _, res := range results {
		if res.Reason != "" {
			st.Unmatched++
			st.Reasons[res.Reason]++
			continue
		}
		var params KlarnaSplitParams
		var summary string
		skip := false
		err := k.db.InScope(ctx, sc, func(tx pgx.Tx) error {
			status, why, found, err := lastPlan(ctx, tx, klarnaPlanGroup(res.Debit.ID))
			if err != nil {
				return err
			}
			if found && !(status == "failed" || (status == "rejected" && why == "expired")) {
				skip = true
				return nil
			}
			params, summary, err = klarnaPlanParams(ctx, tx, k.splitter, res)
			return err
		})
		if err != nil {
			return st, err
		}
		if skip {
			st.Open++
			continue
		}
		raw, err := json.Marshal(params)
		if err != nil {
			return st, err
		}
		if _, err := k.planner.PlanForJob(ctx, sc, JobPlan{Kind: ActionKlarnaSplit, Params: raw, Summary: summary,
			Group: klarnaPlanGroup(res.Debit.ID), MailTaint: true}); err != nil {
			// One debit that cannot be planned (locked by a filing, changed meanwhile) does not stop
			// the others; the review still lists it.
			k.logger.WarnContext(ctx, "finance: klarna split not planned", "tx", res.Debit.ID, "err", err)
			st.Reasons["plan_failed"]++
			continue
		}
		st.Planned++
	}
	return st, nil
}

// lastPlan is the newest plan of group the caller made: its status and error.
func lastPlan(ctx context.Context, tx pgx.Tx, group string) (status, why string, found bool, err error) {
	err = tx.QueryRow(ctx, `SELECT status, COALESCE(error, '') FROM proposed_actions
		WHERE owner_id = lh_user_id() AND plan_group = $1 ORDER BY created_at DESC LIMIT 1`, group).Scan(&status, &why)
	if err == pgx.ErrNoRows {
		return "", "", false, nil
	}
	return status, why, err == nil, err
}

// klarnaPlanParams builds the plan of one matched debit: a part per order with the category the
// categoriser's deterministic steps give the shop as a Klarna booking «Purchase at <shop>» on this
// account, else the category the caller's bookings of that merchant mostly have, else
// shopping.other.
func klarnaPlanParams(ctx context.Context, tx pgx.Tx, sp LumpDebitSplitter, res LumpMatch) (KlarnaSplitParams, string, error) {
	ibans, err := visibleIBANs(ctx, tx)
	if err != nil {
		return KlarnaSplitParams{}, "", err
	}
	rules, err := activeRules(ctx, tx)
	if err != nil {
		return KlarnaSplitParams{}, "", err
	}
	var me uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT lh_user_id()`).Scan(&me); err != nil {
		return KlarnaSplitParams{}, "", err
	}
	rules = orderRules(rules, me)
	learned, err := learnedMerchants(ctx, tx)
	if err != nil {
		return KlarnaSplitParams{}, "", err
	}
	d := res.Debit
	p := KlarnaSplitParams{TxID: d.ID, Amount: d.Amount.StringFixed(2)}
	var b strings.Builder
	name := sp.Name()
	fmt.Fprintf(&b, "%s debit of %s on %s: %d orders paid by %s (from your %s mails) —", name, d.Amount.Neg().StringFixed(2),
		d.Date.Format("02.01.2006"), len(res.Parts), name, name)
	for i, c := range res.Parts {
		cat, err := klarnaCategory(ctx, tx, sp, d, c, ibans, rules, learned)
		if err != nil {
			return KlarnaSplitParams{}, "", err
		}
		part := KlarnaSplitPart{Shop: truncate(c.Shop, maxSplitLabel), Amount: c.Amount.StringFixed(2), Category: cat,
			MailDay: c.Day.Format(time.DateOnly), OrderRef: c.OrderRef}
		if c.ExtractionID != uuid.Nil {
			id := c.ExtractionID
			part.ReceiptID = &id
		}
		p.Parts = append(p.Parts, part)
		sep := ","
		if i == 0 {
			sep = ""
		}
		fmt.Fprintf(&b, "%s %s %s € (%s)", sep, part.Shop, part.Amount, cat)
	}
	b.WriteString(". Split the debit into these parts and link each order's receipt?")
	return p, b.String(), nil
}

// klarnaCategory guesses one order's category.
func klarnaCategory(ctx context.Context, tx pgx.Tx, sp LumpDebitSplitter, d LumpDebit, c LumpOrder, ibans map[string]bool,
	rules []Rule, learned map[string]learnedMerchant) (string, error) {
	cp, purpose := sp.OrderBooking(c.Shop)
	cand := candidate{ID: d.ID, AccountID: d.AccountID, Amount: c.Amount.Neg(), Counterparty: cp, Purpose: purpose}
	if m, ok := normalizeMerchant(cand.Counterparty, cand.Purpose); ok && !intermediaryKey(m.Key) {
		cand.Merchant, cand.HasMerchant = m, true
	}
	if dec, ok := deterministic(cand, ibans, rules, learned); ok && !dec.Transfer && splittable(dec.Category) {
		return dec.Category, nil
	}
	if cand.HasMerchant {
		var cat string
		err := tx.QueryRow(ctx, `SELECT category_key FROM transactions
			WHERE merchant_key = $1 AND category_key IS NOT NULL AND NOT is_transfer
			  AND category_source IN ('user', 'user_rule', 'rule', 'merchant', 'split')
			GROUP BY category_key ORDER BY count(*) DESC, category_key LIMIT 1`, cand.Merchant.Key).Scan(&cat)
		if err != nil && err != pgx.ErrNoRows {
			return "", err
		}
		if err == nil && splittable(cat) {
			return cat, nil
		}
	}
	return splitFallback, nil
}

// splittable reports whether a split part may carry category key.
func splittable(key string) bool {
	c, ok := LookupCategory(key)
	return ok && Top(c.Key) != "transfers"
}

// ---- review ----

// klarnaFixNote is the hint for a lump debit that could not be split.
const klarnaFixNote = "a Klarna debit that names no shop: split it in the app («Split», «Разделение») by the orders listed, " +
	"or categorise it as a whole"

// ReviewKlarnaPayment is a Klarna payment from the person's mail near a lump debit.
type ReviewKlarnaPayment struct {
	// Kind is always mail_extraction: the text is the owner's mail (the result envelope marks it).
	Kind      string `json:"kind"`
	Ref       string `json:"ref,omitempty"` // mail_extraction:<id> of its receipt
	ShopText  string `json:"shop_text"`
	Amount    string `json:"amount"`
	MailDay   string `json:"mail_day"`
	OrderRef  string `json:"order_ref,omitempty"`
	OrderedOn string `json:"ordered_on,omitempty"`
}

// ReviewKlarnaDebit is one of the person's Klarna debits that names no shop.
type ReviewKlarnaDebit struct {
	TxID   string `json:"tx_id"`
	Date   string `json:"date"`
	Amount string `json:"amount"`
	// Status: split_found (the orders sum to it: the receipt matching job plans the split, which
	// waits in the app's decisions), or unmatched with Reason.
	Status     string                `json:"status"`
	Reason     string                `json:"reason,omitempty"`
	Orders     []ReviewKlarnaPayment `json:"orders,omitempty"`
	Candidates []ReviewKlarnaPayment `json:"candidates,omitempty"`
	Fix        []Fix                 `json:"fix"`
}

func reviewKlarnaPayment(c LumpOrder) ReviewKlarnaPayment {
	p := ReviewKlarnaPayment{Kind: "mail_extraction", ShopText: c.Shop, Amount: c.Amount.StringFixed(2), MailDay: c.Day.Format(time.DateOnly), OrderRef: c.OrderRef}
	if c.ExtractionID != uuid.Nil {
		p.Ref = "mail_extraction:" + c.ExtractionID.String()
	}
	if c.OrderedOn != nil {
		p.OrderedOn = c.OrderedOn.Format(time.DateOnly)
	}
	return p
}

// Review lists sc's own lump debits with what the reconciliation found: the orders of a planned
// split, or why there is none and the payments around the debit.
func (k *KlarnaService) Review(ctx context.Context, sc scope.Scope) ([]ReviewKlarnaDebit, error) {
	results, err := k.Reconcile(ctx, sc)
	if err != nil || len(results) == 0 {
		return nil, err
	}
	out := make([]ReviewKlarnaDebit, 0, len(results))
	for _, res := range results {
		r := ReviewKlarnaDebit{TxID: res.Debit.ID.String(), Date: res.Debit.Date.Format(time.DateOnly),
			Amount: res.Debit.Amount.StringFixed(2), Status: "unmatched", Reason: res.Reason, Fix: []Fix{}}
		if res.Reason == "" {
			r.Status = "split_found"
			for _, c := range res.Parts {
				r.Orders = append(r.Orders, reviewKlarnaPayment(c))
			}
			r.Fix = append(r.Fix, Fix{Note: "the receipt matching job plans this split; the person approves it in the app's decisions"})
		} else {
			for _, c := range res.Candidates {
				r.Candidates = append(r.Candidates, reviewKlarnaPayment(c))
			}
			if res.Reason == LumpSingleOrder && len(res.Parts) == 1 && res.Parts[0].ExtractionID != uuid.Nil {
				r.Orders = []ReviewKlarnaPayment{reviewKlarnaPayment(res.Parts[0])}
				r.Fix = append(r.Fix, Fix{Tool: ToolPlanReceiptResolution, Args: map[string]any{"items": []map[string]any{
					{"receipt_id": res.Parts[0].ExtractionID.String(), "action": ResolveMatch, "tx_ids": []string{r.TxID}}}},
					Note: "one order paid the whole debit"})
			}
			r.Fix = append(r.Fix, Fix{Tool: ToolPlanTransactionsEdit, Args: map[string]any{"ids": []string{r.TxID},
				"op": string(BulkSetCategory)}, Note: klarnaFixNote})
		}
		out = append(out, r)
	}
	slices.SortStableFunc(out, func(a, b ReviewKlarnaDebit) int { return strings.Compare(b.Date, a.Date) })
	return out, nil
}
