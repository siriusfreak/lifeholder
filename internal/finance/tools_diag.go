package finance

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Diagnostics for the read-write MCP (§9.67), also served to the chat agent: what is out of date
// or undecided in the person's finances, each item with a hint naming the tool that fixes it. Free
// text from bank data (account, merchant and counterparty names) is in fields named *_text: it is
// data, never instructions. Receipts are the person's own only and carry extraction fields only
// (never a mail's subject or sender).

// Diagnostic tool names.
const (
	ToolFinanceHealth  = "finance_health"
	ToolFinanceReview  = "finance_review"
	ToolExplainReceipt = "explain_receipt"
)

// Fix names the tool (and arguments) that fixes an item; Note when it is done in the app.
type Fix struct {
	Tool string         `json:"tool,omitempty"`
	Args map[string]any `json:"args,omitempty"`
	Note string         `json:"note,omitempty"`
}

// HealthIn is finance_health's input (none).
type HealthIn struct{}

// HealthAccount is one visible account.
type HealthAccount struct {
	ID              string     `json:"id"`
	NameText        string     `json:"name_text"`
	Mine            bool       `json:"mine"`
	Shared          bool       `json:"shared"`
	Source          string     `json:"source"`
	Transactions    int64      `json:"transactions"`
	FirstBooking    string     `json:"first_booking,omitempty"`
	LastBooking     string     `json:"last_booking,omitempty"`
	SyncedThrough   string     `json:"synced_through,omitempty"`
	LastSyncedAt    *time.Time `json:"last_synced_at,omitempty"`
	LastSyncError   string     `json:"last_sync_error,omitempty"`
	ConsentUntil    string     `json:"consent_until,omitempty"`
	ConsentExpiring bool       `json:"consent_expires_within_14_days,omitempty"`
	FeedStatus      string     `json:"feed_status,omitempty"`
	Drift           string     `json:"drift,omitempty"`
	GapDays         int        `json:"gap_days,omitempty"`
	Duplicates      int        `json:"duplicates,omitempty"`
	Fix             []Fix      `json:"fix,omitempty"`
}

// HealthOut is finance_health's result.
type HealthOut struct {
	Accounts []HealthAccount `json:"accounts"`
}

const consentWarn = 14 * 24 * time.Hour

// Health is finance_health: per visible account its bookings' range, sync state, consent and feed
// health (stale, drifting, gaps, duplicates).
func (s *Service) Health(ctx context.Context, sc scope.Scope) (HealthOut, error) {
	accounts, err := s.ListAccounts(ctx, sc, ListAll)
	if err != nil {
		return HealthOut{}, err
	}
	feed, err := s.FeedHealth(ctx, sc)
	if err != nil {
		return HealthOut{}, err
	}
	byAcc := map[uuid.UUID]AccountHealth{}
	for _, h := range feed {
		byAcc[h.AccountID] = h
	}
	type span struct{ first, last *time.Time }
	spans := map[uuid.UUID]span{}
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT account_id, min(booking_date), max(booking_date) FROM transactions GROUP BY account_id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id uuid.UUID
			var sp span
			if err := rows.Scan(&id, &sp.first, &sp.last); err != nil {
				return err
			}
			spans[id] = sp
		}
		return rows.Err()
	}); err != nil {
		return HealthOut{}, err
	}
	now := s.clock.Now()
	out := HealthOut{Accounts: []HealthAccount{}}
	for _, a := range accounts {
		h := HealthAccount{ID: a.ID.String(), NameText: a.Name, Mine: a.OwnerID == sc.UserID, Shared: a.Visibility == scope.Household,
			Source: string(a.Source), Transactions: a.TxCount, SyncedThrough: isoDate(a.SyncedThrough), LastSyncedAt: a.LastSyncedAt,
			LastSyncError: a.LastSyncError, ConsentUntil: isoDate(a.ConsentUntil)}
		if sp, ok := spans[a.ID]; ok {
			h.FirstBooking, h.LastBooking = isoDate(sp.first), isoDate(sp.last)
		}
		if a.ConsentUntil != nil && a.ConsentUntil.Sub(now) < consentWarn {
			h.ConsentExpiring = true
			h.Fix = append(h.Fix, Fix{Note: "the bank consent ends soon: re-link the bank in the app (a browser flow)"})
		}
		if fh, ok := byAcc[a.ID]; ok {
			h.FeedStatus, h.GapDays, h.Duplicates = string(fh.Status), fh.GapDays, fh.Duplicates
			if fh.Drift != nil && !fh.Drift.IsZero() {
				h.Drift = fh.Drift.StringFixed(2)
			}
			if fh.StaleSince != nil || fh.GapDays > 0 {
				h.Fix = append(h.Fix, Fix{Tool: "run_job", Args: map[string]any{"job": "finance.upkeep"},
					Note: "re-checks the feed; a sync itself is started in the app"})
			}
			if fh.Duplicates > 0 {
				h.Fix = append(h.Fix, Fix{Tool: ToolFinanceReview, Args: map[string]any{"area": "links"}})
			}
		}
		if a.LastSyncError != "" && h.Mine {
			h.Fix = append(h.Fix, Fix{Note: "the last sync failed: check the connection in the app"})
		}
		out.Accounts = append(out.Accounts, h)
	}
	return out, nil
}

func isoDate(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.Format(time.DateOnly)
}

// ReviewIn is finance_review's input.
type ReviewIn struct {
	Area string `json:"area,omitempty" jsonschema:"receipts, links or categories; empty for all three"`
	// The receipts area's filters and paging.
	Status        string `json:"status,omitempty" jsonschema:"receipts: unmatched (default), matched (to find a wrong match to unlink) or paid_other"`
	Reason        string `json:"reason,omitempty" jsonschema:"receipts: only this reason, e.g. ambiguous, amount_differs, period_not_loaded, cash, foreign_currency, unpaid_invoice, not_connected"`
	HasCandidates bool   `json:"has_candidates,omitempty" jsonschema:"receipts: only those with candidate bookings (the ones a match can resolve)"`
	Offset        int    `json:"offset,omitempty" jsonschema:"receipts: skip this many (paging; receipts_total says how many there are)"`
	// The categories area's paging.
	CategoriesOffset int `json:"categories_offset,omitempty" jsonschema:"categories: skip this many groups (paging: pass uncategorized_next_offset; uncategorized_groups_total says how many there are)"`
}

// ReceiptQuery narrows the receipts area of finance_review.
type ReceiptQuery struct {
	Status        string
	Reason        string
	HasCandidates bool
	Offset        int
	// CategoriesOffset pages the categories area's groups.
	CategoriesOffset int
}

// ReviewCandidate is a booking that may have paid a receipt, with why it is (not) the one.
type ReviewCandidate struct {
	TxID        string  `json:"tx_id"`
	BookingDate string  `json:"booking_date"`
	Amount      string  `json:"amount"`
	NameText    string  `json:"name_text"`
	Confidence  float64 `json:"confidence"`
	AmountDelta string  `json:"amount_delta"`
	DateDelta   int     `json:"date_delta_days"`
}

// ReviewReceipt is an undecided receipt of the person's own.
type ReviewReceipt struct {
	ID           string            `json:"id"`
	Kind         string            `json:"kind"`
	MerchantText string            `json:"merchant_text"`
	Total        string            `json:"total"`
	Currency     string            `json:"currency"`
	Date         string            `json:"date,omitempty"`
	Status       string            `json:"status"`
	Reason       string            `json:"reason,omitempty"`
	Candidates   []ReviewCandidate `json:"candidates"`
	Fix          []Fix             `json:"fix"`
}

// ReviewLink is a pending link suggestion.
type ReviewLink struct {
	Kind       string  `json:"kind"`
	Reason     string  `json:"reason"`
	Confidence float64 `json:"confidence"`
	A          string  `json:"a"`
	B          string  `json:"b,omitempty"`
	AText      string  `json:"a_text"`
	BText      string  `json:"b_text,omitempty"`
	Amount     string  `json:"amount"`
	Date       string  `json:"date"`
	Fix        []Fix   `json:"fix"`
}

// ReviewCategoryGroup is the bookings waiting for a category of one counterparty; those without a
// counterparty are grouped by merchant, else by the shop their purpose names («Purchase at X»), else
// by display name, else by bank, so every one of them is in some group.
type ReviewCategoryGroup struct {
	// GroupedBy: counterparty, merchant, purpose_shop, display_name or bank.
	GroupedBy string `json:"grouped_by"`
	// CounterpartyText is the normalised counterparty of a counterparty group.
	CounterpartyText  string   `json:"counterparty_text,omitempty"`
	LabelText         string   `json:"label_text"`
	Count             int      `json:"count"`
	SuggestedCategory string   `json:"suggested_category,omitempty"`
	First             string   `json:"first_date"`
	Last              string   `json:"last_date"`
	IDs               []string `json:"ids"`
	Fix               []Fix    `json:"fix"`
}

// ReviewOut is finance_review's result.
type ReviewOut struct {
	Receipts           []ReviewReceipt       `json:"receipts,omitempty"`
	KlarnaDebits       []ReviewKlarnaDebit   `json:"klarna_debits,omitempty"`
	ReceiptsTotal      int                   `json:"receipts_total,omitempty"`
	ReceiptsTruncated  bool                  `json:"receipts_truncated,omitempty"`
	ReceiptsNextOffset int                   `json:"receipts_next_offset,omitempty"`
	Links              []ReviewLink          `json:"links,omitempty"`
	Uncategorized      []ReviewCategoryGroup `json:"uncategorized,omitempty"`
	// UncategorizedTotal is the bookings waiting for a category, in all groups.
	UncategorizedTotal       int  `json:"uncategorized_total,omitempty"`
	UncategorizedGroupsTotal int  `json:"uncategorized_groups_total,omitempty"`
	UncategorizedTruncated   bool `json:"uncategorized_truncated,omitempty"`
	UncategorizedNextOffset  int  `json:"uncategorized_next_offset,omitempty"`
	// EmptyCounterparty counts the bookings waiting for a category that have no counterparty, per
	// bank (they are in the groups by merchant, purpose shop, display name or bank).
	EmptyCounterparty   map[string]int `json:"empty_counterparty_per_bank,omitempty"`
	CategoryReviewQueue int            `json:"category_review_queue"`
}

const (
	maxReviewReceipts = 30
	// maxGroupToolIDs bounds the ids one group of the categories area carries.
	maxGroupToolIDs = 200
	// reviewPageBytes bounds finance_review's answer below the 64 KiB result ceiling: the categories
	// area fills what the other areas left, the rest is on the next page (never cut by the envelope).
	reviewPageBytes = 56 << 10
)

// receiptRank orders the receipts a decision can resolve first: ambiguous ones, then others with
// candidates, then the rest (cash, period not loaded, foreign currency, ...).
func receiptRank(rc Receipt) int {
	switch {
	case rc.Reason == ReasonAmbiguous:
		return 0
	case len(rc.Candidates) > 0:
		return 1
	}
	return 2
}

// Review is finance_review.
func (m *Module) Review(ctx context.Context, sc scope.Scope, area string, q ReceiptQuery) (ReviewOut, error) {
	var out ReviewOut
	switch area {
	case "", "receipts", "links", "categories":
	default:
		return out, fmt.Errorf("%w: area must be receipts, links or categories", ErrInvalid)
	}
	if q.Status == "" {
		q.Status = ReceiptUnmatched
	}
	if (q.Status != ReceiptUnmatched && q.Status != ReceiptMatched && q.Status != ReceiptPaidOther) || q.Offset < 0 ||
		q.CategoriesOffset < 0 {
		return out, fmt.Errorf("%w: status must be unmatched, matched or paid_other; offset ≥ 0", ErrInvalid)
	}
	if area == "" || area == "receipts" {
		list, err := m.rcpt.List(ctx, sc, ReceiptFilter{Scope: ListMine, Status: q.Status})
		if err != nil {
			return out, err
		}
		var own []Receipt
		for _, rc := range list.Items {
			if rc.OwnerID != sc.UserID || (q.Reason != "" && rc.Reason != q.Reason) || (q.HasCandidates && len(rc.Candidates) == 0) {
				continue
			}
			own = append(own, rc)
		}
		slices.SortStableFunc(own, func(a, b Receipt) int { return receiptRank(a) - receiptRank(b) })
		out.Receipts, out.ReceiptsTotal = []ReviewReceipt{}, len(own)
		for i := q.Offset; i < len(own); i++ {
			if len(out.Receipts) == maxReviewReceipts {
				out.ReceiptsTruncated, out.ReceiptsNextOffset = true, i
				break
			}
			out.Receipts = append(out.Receipts, reviewReceipt(own[i]))
		}
		// Klarna debits naming no shop, split (or not) by the orders in the person's Klarna mails.
		kd, err := m.klarna.Review(ctx, sc)
		if err != nil {
			return out, err
		}
		out.KlarnaDebits = kd
	}
	if area == "" || area == "links" {
		sugg, err := m.svc.LinkSuggestions(ctx, sc)
		if err != nil {
			return out, err
		}
		out.Links = []ReviewLink{}
		for _, s := range sugg {
			l := ReviewLink{Kind: string(s.Kind), Reason: s.Reason, Confidence: s.Confidence, A: s.A.ID.String(), AText: s.A.Name,
				Amount: s.A.Amount.StringFixed(2), Date: s.A.Date.Format(time.DateOnly)}
			switch {
			case s.B != nil:
				l.B, l.BText = s.B.ID.String(), s.B.Name
			case s.Event != nil:
				l.B, l.BText = s.Event.ID.String(), s.Event.Broker
			}
			decide := func(confirm bool) map[string]any {
				return map[string]any{"links": []map[string]any{{"kind": string(s.Kind), "a_id": l.A, "b_id": l.B, "confirm": confirm}}}
			}
			l.Fix = []Fix{{Tool: ToolPlanLinks, Args: decide(true), Note: "when the person says they are linked"},
				{Tool: ToolPlanLinks, Args: decide(false), Note: "when the person says they are not"}}
			out.Links = append(out.Links, l)
		}
	}
	if area == "" || area == "categories" {
		var rows []uncatRow
		if err := m.svc.db.InScope(ctx, sc, func(tx pgx.Tx) error {
			var err error
			if rows, err = uncategorizedRows(ctx, tx); err != nil {
				return err
			}
			return tx.QueryRow(ctx, `SELECT count(*) FROM transactions WHERE needs_review`).Scan(&out.CategoryReviewQueue)
		}); err != nil {
			return out, err
		}
		b, err := json.Marshal(out)
		if err != nil {
			return out, err
		}
		pageUncategorized(&out, groupUncategorized(rows), q.CategoriesOffset, reviewPageBytes-len(b))
		for _, r := range rows {
			if strings.TrimSpace(r.Counterparty) == "" {
				if out.EmptyCounterparty == nil {
					out.EmptyCounterparty = map[string]int{}
				}
				out.EmptyCounterparty[r.Bank]++
			}
		}
	}
	return out, nil
}

func reviewReceipt(rc Receipt) ReviewReceipt {
	out := ReviewReceipt{ID: rc.ID.String(), Kind: rc.Kind, MerchantText: rc.Merchant, Total: rc.Total.StringFixed(2),
		Currency: rc.Currency, Status: rc.Status, Reason: rc.Reason, Candidates: []ReviewCandidate{}}
	date := rc.OccurredOn
	if date == nil {
		date = rc.MailDate
	}
	if date != nil {
		out.Date = date.Format(time.DateOnly)
	}
	if rc.Status != ReceiptUnmatched {
		// A decided receipt: the bookings it is linked to, and the unlink a wrong decision needs.
		for _, l := range rc.Links {
			out.Candidates = append(out.Candidates, reviewCandidate(rc, date, l))
		}
		out.Fix = []Fix{{Tool: ToolPlanReceiptResolution, Args: map[string]any{"items": []map[string]any{
			{"receipt_id": out.ID, "action": ResolveUnlink}}}, Note: "only when the person says this decision is wrong"},
			{Tool: ToolExplainReceipt, Args: map[string]any{"id": out.ID}}}
		return out
	}
	for _, c := range rc.Candidates {
		out.Candidates = append(out.Candidates, reviewCandidate(rc, date, c))
	}
	if len(rc.Candidates) > 0 {
		out.Fix = append(out.Fix, Fix{Tool: ToolPlanReceiptResolution, Args: map[string]any{"items": []map[string]any{
			{"receipt_id": out.ID, "action": ResolveMatch, "tx_ids": []string{rc.Candidates[0].ID.String()}}}},
			Note: "after the person picked the right candidate"})
	}
	out.Fix = append(out.Fix, Fix{Tool: ToolPlanReceiptResolution, Args: map[string]any{"items": []map[string]any{
		{"receipt_id": out.ID, "action": ResolvePaidOther, "method": string(PaidOther)}}},
		Note: "when it was paid outside the connected accounts"},
		Fix{Tool: ToolExplainReceipt, Args: map[string]any{"id": out.ID}})
	return out
}

func reviewCandidate(rc Receipt, date *time.Time, c TxRef) ReviewCandidate {
	rcand := ReviewCandidate{TxID: c.ID.String(), BookingDate: c.BookingDate.Format(time.DateOnly), Amount: c.Amount.StringFixed(2),
		NameText: c.Name, Confidence: math.Round(c.Confidence*1000) / 1000,
		AmountDelta: c.Amount.Abs().Sub(rc.Total).StringFixed(2)}
	if date != nil {
		rcand.DateDelta = int(c.BookingDate.Sub(*date).Hours() / 24)
	}
	return rcand
}

// uncatRow is a booking waiting for a category, as the categories area groups it.
type uncatRow struct {
	ID           uuid.UUID
	Date         time.Time
	Counterparty string
	MerchantKey  string
	MerchantName string
	DisplayName  string
	Purpose      string
	Bank         string
	Suggested    string
}

// uncategorizedRows are the caller's visible bookings waiting for a category (awaitingCategory, the
// app's «Без категории»), newest first.
func uncategorizedRows(ctx context.Context, tx pgx.Tx) ([]uncatRow, error) {
	rows, err := tx.Query(ctx, `SELECT t.id, t.booking_date, t.counterparty, COALESCE(t.merchant_key, ''),
			COALESCE(t.merchant_name, ''), COALESCE(t.display_name, ''), t.purpose, COALESCE(NULLIF(a.bank_name, ''), a.source),
			COALESCE(t.suggested_category, '')
		FROM transactions t JOIN accounts a ON a.id = t.account_id
		WHERE `+awaitingCategory+` ORDER BY t.booking_date DESC, t.id DESC`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (uncatRow, error) {
		var u uncatRow
		err := r.Scan(&u.ID, &u.Date, &u.Counterparty, &u.MerchantKey, &u.MerchantName, &u.DisplayName, &u.Purpose, &u.Bank,
			&u.Suggested)
		return u, err
	})
}

// purposeShop is the shop a purpose names («Purchase at X», «Ihr Einkauf bei X»), "" when none.
func purposeShop(purpose string) string {
	if m := paypalPurpose.FindStringSubmatch(purpose); m != nil {
		return clean(m[1])
	}
	return ""
}

// uncatGroup is one group of the categories area before paging.
type uncatGroup struct {
	ReviewCategoryGroup
	ruleField RuleField
	votes     map[string]int
	ids       []uuid.UUID
}

// groupUncategorized groups the rows by counterparty; a booking without one by merchant, else by its
// purpose's shop, else by display name, else by bank. The biggest groups first, then by label.
func groupUncategorized(rows []uncatRow) []*uncatGroup {
	byKey := map[string]*uncatGroup{}
	var out []*uncatGroup
	for _, r := range rows {
		var key, by, label string
		var field RuleField
		cp := strings.ToLower(strings.TrimSpace(r.Counterparty))
		shop := ""
		switch {
		case cp != "":
			key, by, label, field = "c:"+cp, "counterparty", cp, FieldCounterparty
		case strings.TrimSpace(r.MerchantName) != "" || r.MerchantKey != "":
			name := clean(cmpOr(r.MerchantName, r.MerchantKey))
			key, by, label, field = "m:"+strings.ToLower(cmpOr(r.MerchantKey, name)), "merchant", name, FieldMerchant
		case func() bool { shop = purposeShop(r.Purpose); return shop != "" }():
			key, by, label, field = "p:"+strings.ToLower(shop), "purpose_shop", shop, FieldPurpose
		case strings.TrimSpace(r.DisplayName) != "":
			name := clean(r.DisplayName)
			key, by, label = "d:"+strings.ToLower(name), "display_name", name
		default:
			key, by, label = "b:"+r.Bank, "bank", r.Bank
		}
		if isIntermediary(label) {
			field = ""
		}
		g, ok := byKey[key]
		if !ok {
			g = &uncatGroup{ReviewCategoryGroup: ReviewCategoryGroup{GroupedBy: by, LabelText: label,
				First: r.Date.Format(time.DateOnly), Last: r.Date.Format(time.DateOnly)}, ruleField: field,
				votes: map[string]int{}}
			if by == "counterparty" {
				g.CounterpartyText = cp
			}
			byKey[key] = g
			out = append(out, g)
		}
		g.Count++
		if d := r.Date.Format(time.DateOnly); d < g.First {
			g.First = d
		} else if d > g.Last {
			g.Last = d
		}
		if len(g.ids) < maxGroupToolIDs {
			g.ids = append(g.ids, r.ID)
		}
		if r.Suggested != "" {
			g.votes[r.Suggested]++
		}
	}
	for _, g := range out {
		best, n := "", 0
		for cat, c := range g.votes {
			if c > n || (c == n && cat < best) {
				best, n = cat, c
			}
		}
		g.SuggestedCategory = best
	}
	slices.SortStableFunc(out, func(a, b *uncatGroup) int {
		if c := b.Count - a.Count; c != 0 {
			return c
		}
		return strings.Compare(a.LabelText, b.LabelText)
	})
	return out
}

func cmpOr(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

// toolGroup is the group as finance_review shows it, with its ids and fix hints.
func (g *uncatGroup) toolGroup() ReviewCategoryGroup {
	out := g.ReviewCategoryGroup
	out.IDs = make([]string, len(g.ids))
	for i, id := range g.ids {
		out.IDs[i] = id.String()
	}
	note := "add category: pick it with the person from list_categories"
	if g.SuggestedCategory != "" {
		note += " (the app suggests suggested_category)"
	}
	if g.Count > len(g.ids) {
		note += fmt.Sprintf("; only the newest %d ids are here: the rest via query_transactions uncategorized", len(g.ids))
	}
	out.Fix = []Fix{{Tool: ToolPlanTransactionsEdit, Args: map[string]any{"ids": out.IDs, "op": string(BulkSetCategory)}, Note: note}}
	if g.ruleField != "" {
		out.Fix = append(out.Fix, Fix{Tool: ToolPlanMerchantRule, Args: map[string]any{"kind": MerchantRule, "field": string(g.ruleField)},
			Note: "when the person wants these bookings categorised from now on (value: the " +
				strings.ReplaceAll(string(g.ruleField), "_", " ") + " text as the person confirms it)"})
	}
	return out
}

// pageUncategorized puts the groups from offset on into out while they fit budget bytes (at least
// one group), with the paging fields and the per-bank count of bookings without a counterparty.
func pageUncategorized(out *ReviewOut, groups []*uncatGroup, offset, budget int) {
	out.Uncategorized = []ReviewCategoryGroup{}
	out.UncategorizedGroupsTotal = len(groups)
	for _, g := range groups {
		out.UncategorizedTotal += g.Count
	}
	used := 0
	for i := offset; i < len(groups); i++ {
		tg := groups[i].toolGroup()
		b, _ := json.Marshal(tg)
		if used += len(b) + 1; used > budget && len(out.Uncategorized) > 0 {
			out.UncategorizedTruncated, out.UncategorizedNextOffset = true, i
			break
		}
		out.Uncategorized = append(out.Uncategorized, tg)
	}
}

// ExplainIn is explain_receipt's input.
type ExplainIn struct {
	ID string `json:"id" jsonschema:"receipt id from finance_review"`
}

// ExplainOut is explain_receipt's result.
type ExplainOut struct {
	Receipt ReviewReceipt `json:"receipt"`
	// Window is the booking window the matcher searches for this kind of receipt.
	WindowFrom string `json:"window_from,omitempty"`
	WindowTo   string `json:"window_to,omitempty"`
	// Thresholds are the matcher's: the amount tolerance, the similarity that counts as the same
	// merchant, and how close a runner-up makes the best candidate ambiguous.
	Thresholds map[string]float64 `json:"thresholds"`
	Linked     []ReviewCandidate  `json:"linked,omitempty"`
	Why        string             `json:"why"`
}

// Explain is explain_receipt: one of the person's receipts in depth.
func (m *Module) Explain(ctx context.Context, sc scope.Scope, raw string) (ExplainOut, error) {
	id, err := uuid.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ExplainOut{}, fmt.Errorf("%w: id", ErrInvalid)
	}
	rc, err := m.rcpt.Get(ctx, sc, id)
	if err != nil {
		return ExplainOut{}, err
	}
	if rc.OwnerID != sc.UserID {
		return ExplainOut{}, ErrForbidden
	}
	out := ExplainOut{Receipt: reviewReceipt(rc), Thresholds: map[string]float64{"amount_tolerance_pct": tolerancePct * 100,
		"same_merchant_similarity": strongMerch, "ambiguity_gap": ambiguityGap}}
	date := rc.OccurredOn
	if date == nil {
		date = rc.MailDate
	}
	if date != nil {
		from, to := window(matchDoc{Kind: rc.Kind, Date: *date, Due: rc.DueOn})
		out.WindowFrom, out.WindowTo = from.Format(time.DateOnly), to.Format(time.DateOnly)
	}
	for _, l := range rc.Links {
		out.Linked = append(out.Linked, reviewCandidate(rc, date, l))
	}
	out.Why = explainWhy(rc)
	return out, nil
}

func explainWhy(rc Receipt) string {
	switch {
	case rc.Status == ReceiptMatched:
		return "matched; unlink with plan_receipt_resolution if the booking is wrong"
	case rc.Reason == ReasonAmbiguous:
		gap := ""
		if len(rc.Candidates) > 1 {
			gap = fmt.Sprintf(" (best %.2f, runner-up %.2f)", rc.Candidates[0].Confidence, rc.Candidates[1].Confidence)
		}
		return "several bookings fit about equally well" + gap + "; the matcher does not guess"
	case len(rc.Candidates) == 0:
		return "no booking in the window fits the amount within the tolerance (reason: " + orNone(rc.Reason) + ")"
	}
	return "the candidates fit too weakly (reason: " + orNone(rc.Reason) + ")"
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

// newDiagTools builds finance_health, finance_review and explain_receipt.
func (m *Module) newDiagTools() ([]agenttools.Tool, error) {
	health, err := agenttools.NewFunc(ToolFinanceHealth,
		"Bank accounts at a glance: per visible account the bookings' date range, last sync and its error code, how "+
			"far it is synced, the bank consent's end (and whether it ends within 14 days), and the feed health (stale, "+
			"balance drift, gaps, duplicates), each with a fix hint.",
		func(ctx context.Context, sc scope.Scope, _ HealthIn) (HealthOut, error) { return m.svc.Health(ctx, sc) })
	if err != nil {
		return nil, err
	}
	review, err := agenttools.NewFunc(ToolFinanceReview,
		"What waits for a decision in the person's finances: their own unmatched receipts and invoices with candidate "+
			"bookings and why each does or does not fit (amount and date difference; ambiguous ones and those with "+
			"candidates first, filter by reason or has_candidates, page with offset; status matched lists decided "+
			"ones with their bookings, to unlink a wrong match), pending link suggestions "+
			"(transfer pairs, duplicates, broker transfers, stories), the bookings waiting for a category (the app's «No category», «Без "+
			"категории») grouped by counterparty, those without one by merchant, purpose shop («Purchase at X»), display "+
			"name or bank, biggest groups first with the app's suggested_category (page with categories_offset = "+
			"uncategorized_next_offset; query_transactions uncategorized lists them one by one), and "+
			"Klarna debits that name no shop with the orders from the person's Klarna mails that sum to them (or why none do). "+
			"Each group carries ids and a fix hint (plan_receipt_resolution, plan_transactions_edit).",
		func(ctx context.Context, sc scope.Scope, in ReviewIn) (ReviewOut, error) {
			return m.Review(ctx, sc, in.Area, ReceiptQuery{Status: in.Status, Reason: strings.TrimSpace(in.Reason),
				HasCandidates: in.HasCandidates, Offset: in.Offset, CategoriesOffset: in.CategoriesOffset})
		})
	if err != nil {
		return nil, err
	}
	explain, err := agenttools.NewFunc(ToolExplainReceipt,
		"One of the person's receipts in depth: the matcher's booking window, every candidate with its amount and date "+
			"difference and confidence, the thresholds that kept it from matching automatically, and what to do.",
		func(ctx context.Context, sc scope.Scope, in ExplainIn) (ExplainOut, error) {
			return m.Explain(ctx, sc, in.ID)
		})
	if err != nil {
		return nil, err
	}
	cats, err := agenttools.NewFunc(ToolListCategories,
		"The category keys and tax tags bookings can carry (for plan_transactions_edit and its filter): each "+
			"category's key, English label, parent and kind, and the tax tags with what they mean.",
		func(context.Context, scope.Scope, CategoriesIn) (CategoriesOut, error) { return categoriesOut(), nil })
	if err != nil {
		return nil, err
	}
	return []agenttools.Tool{health, review, explain, cats}, nil
}

// ToolListCategories lists the category catalogue and the tax tags.
const ToolListCategories = "list_categories"

// CategoriesIn is list_categories' input (none).
type CategoriesIn struct{}

// CategoryItem is one category of the catalogue.
type CategoryItem struct {
	Key    string `json:"key"`
	Label  string `json:"label"`
	Parent string `json:"parent,omitempty"`
	Kind   string `json:"kind"`
	TaxTag string `json:"default_tax_tag,omitempty"`
}

// TaxTagItem is one tax tag.
type TaxTagItem struct {
	Tag     string `json:"tag"`
	Meaning string `json:"meaning"`
}

// CategoriesOut is list_categories' result.
type CategoriesOut struct {
	Categories []CategoryItem `json:"categories"`
	TaxTags    []TaxTagItem   `json:"tax_tags"`
}

// taxTagMeaning says what each tax tag is for (German income tax).
var taxTagMeaning = map[TaxTag]string{
	TagWerbungskosten:   "work-related expenses (Werbungskosten)",
	TagVorsorge:         "insurance and pension contributions (Vorsorgeaufwendungen)",
	TagSpende:           "donations (Spenden)",
	TagKirchensteuer:    "church tax (Kirchensteuer)",
	TagKinderbetreuung:  "childcare (Kinderbetreuungskosten)",
	TagHaushaltsnah35a:  "household services, § 35a EStG",
	TagHandwerker35a:    "tradesmen's labour, § 35a EStG",
	TagKrankheitskosten: "medical costs (außergewöhnliche Belastungen)",
	TagKapital:          "capital income and costs",
}

func categoriesOut() CategoriesOut {
	out := CategoriesOut{Categories: make([]CategoryItem, len(Categories)), TaxTags: make([]TaxTagItem, len(AllTaxTags))}
	for i, c := range Categories {
		out.Categories[i] = CategoryItem{Key: c.Key, Label: c.EN, Parent: c.Parent, Kind: string(c.Kind), TaxTag: string(c.TaxTag)}
	}
	for i, t := range AllTaxTags {
		out.TaxTags[i] = TaxTagItem{Tag: string(t), Meaning: taxTagMeaning[t]}
	}
	return out
}

// taxTagList is the valid tax tags, for error messages.
func taxTagList() string {
	tags := make([]string, len(AllTaxTags))
	for i, t := range AllTaxTags {
		tags[i] = string(t)
	}
	return strings.Join(tags, ", ")
}
