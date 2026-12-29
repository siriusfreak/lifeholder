package finance

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// «Проверка категорий» (roadmap #13): the bookings whose category nobody is sure of — the review
// queue (the pipeline had no confident answer), bookings the pipeline never reached, and
// categories the LLM or the kNN step set with low confidence — grouped by merchant (else by
// counterparty), so one decision settles a merchant's bookings at once, optionally as a rule.
// Transfers and the pairing's bookings are never in it.

// lowConfidence: a model's (LLM, kNN) category below it is shown for checking.
const lowConfidence = 0.85

// stalePending: a booking the pipeline has not looked at for this long shows up as uncategorised.
const stalePending = time.Hour

// maxQueueRows bounds the bookings the queue groups (newest first).
const maxQueueRows = 3000

// maxGroupIDs bounds the bookings one group hands to a bulk change.
const maxGroupIDs = 500

// ReviewItem is one booking of the category queue.
type ReviewItem struct {
	ID          uuid.UUID
	Date        time.Time
	Amount      decimal.Decimal
	Currency    string
	Name        string
	Purpose     string
	AccountName string
	Category    string
	Suggested   string
	Source      CategorySource
	Confidence  *float64
	Review      bool
	Shared      bool
	Mine        bool
}

// Why an item is in the queue.
const (
	QueueReview   = "review"
	QueuePending  = "uncategorised"
	QueueLowModel = "low_confidence"
)

// Reason says why the item is in the queue.
func (i ReviewItem) Reason() string {
	switch {
	case i.Review:
		return QueueReview
	case i.Source == "":
		return QueuePending
	}
	return QueueLowModel
}

// ReviewGroup is the queue's bookings of one merchant (or counterparty, or a lone nameless one).
type ReviewGroup struct {
	Key string
	// Kind: merchant, counterparty or single.
	Kind        string
	Label       string
	Count       int
	ReviewCount int
	LowCount    int
	Total       decimal.Decimal
	Currency    string
	First, Last time.Time
	// Suggested is the category most of the group's suggestions and model guesses name.
	Suggested string
	Accounts  []string
	IDs       []uuid.UUID
	Items     []ReviewItem
	// RuleField/RuleValue is the rule «make it a rule» proposes ("" for a single booking).
	RuleField RuleField
	RuleValue string
}

// CategoryQueue is the grouped queue.
type CategoryQueue struct {
	Groups    []ReviewGroup
	Total     int
	Review    int
	Pending   int
	Low       int
	Truncated bool
}

// maxGroupItems is how many bookings a group shows inline.
const maxGroupItems = 8

// CategoryReview returns the caller's category queue over the bookings ls covers; withLow adds
// the model's low-confidence categories.
func (s *Service) CategoryReview(ctx context.Context, sc scope.Scope, ls ListScope, withLow bool) (CategoryQueue, error) {
	if !ls.Valid() {
		return CategoryQueue{}, fmt.Errorf("%w: scope", ErrInvalid)
	}
	var items []queueRow
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		items, err = queueRows(ctx, tx, ls.orAll(), withLow, s.clock.Now().Add(-stalePending))
		return err
	})
	if err != nil {
		return CategoryQueue{}, err
	}
	q := groupQueue(items)
	q.Truncated = len(items) >= maxQueueRows
	return q, nil
}

type queueRow struct {
	ReviewItem
	MerchantKey  string
	MerchantName string
	Counterparty string
}

// notStoryRefund leaves out a credit a story nets against its purchase (a refund, a reimbursement):
// it counts under the purchase's category (stories_summary.go), so its own category asks nothing.
const notStoryRefund = `NOT (t.amount > 0 AND EXISTS (SELECT 1 FROM finance_story_members m
	JOIN transactions p ON p.id = m.anchor_tx_id AND p.id <> m.tx_id AND NOT p.is_transfer
	WHERE m.tx_id = t.id AND m.net = 'purchase'))`

// awaitingCategory is a booking waiting for a category over transactions t: the review queue as
// «Без категории» counts it (Summary's review), a story's refund left out. The MCP tools'
// uncategorized filters and finance_review's categories area use it too, so they agree with the app.
const awaitingCategory = `(t.needs_review AND ` + notStoryRefund + `)`

func queueRows(ctx context.Context, tx pgx.Tx, ls ListScope, withLow bool, staleBefore time.Time) ([]queueRow, error) {
	rows, err := tx.Query(ctx, `SELECT t.id, t.booking_date, t.amount::text, t.currency, t.display_name, t.purpose, a.name,
		COALESCE(t.category_key, ''), COALESCE(t.suggested_category, ''), COALESCE(t.category_source, ''),
		t.category_confidence::float8, t.needs_review, t.visibility = 'household' AND t.hidden_by IS NULL, t.owner_id = lh_user_id(),
		t.merchant_key, t.merchant_name, t.counterparty
		FROM transactions t JOIN accounts a ON a.id = t.account_id
		WHERE ($1 = 'all' OR ($1 = 'mine' AND t.owner_id = lh_user_id())
		       OR ($1 = 'household' AND t.visibility = 'household' AND t.hidden_by IS NULL))
		  AND NOT t.is_transfer AND t.pre_pair IS NULL AND t.category_source IS DISTINCT FROM 'pair'
		  AND t.category_source IS DISTINCT FROM 'user' AND t.category_source IS DISTINCT FROM 'story'
		  AND t.category_source IS DISTINCT FROM 'split' AND `+notStoryRefund+`
		  AND (t.needs_review
		       OR (t.category_source IS NULL AND t.created_at < $3)
		       OR ($2 AND t.category_source IN ('llm', 'knn') AND t.category_confidence < $4))
		ORDER BY t.booking_date DESC, t.id LIMIT $5`, string(ls), withLow, staleBefore, lowConfidence, maxQueueRows)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []queueRow
	for rows.Next() {
		var r queueRow
		var amount, src string
		if err := rows.Scan(&r.ID, &r.Date, &amount, &r.Currency, &r.Name, &r.Purpose, &r.AccountName, &r.Category,
			&r.Suggested, &src, &r.Confidence, &r.Review, &r.Shared, &r.Mine, &r.MerchantKey, &r.MerchantName,
			&r.Counterparty); err != nil {
			return nil, err
		}
		if r.Amount, err = parseDecimal(amount); err != nil {
			return nil, err
		}
		r.Source = CategorySource(src)
		if r.Name == "" {
			r.Name = cmp.Or(r.MerchantName, r.Counterparty)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// groupQueue groups queue rows by merchant, else counterparty; the biggest groups first.
func groupQueue(rows []queueRow) CategoryQueue {
	var q CategoryQueue
	byKey := map[string]*ReviewGroup{}
	votes := map[string]map[string]int{}
	var order []string
	for _, r := range rows {
		q.Total++
		switch r.Reason() {
		case QueueReview:
			q.Review++
		case QueuePending:
			q.Pending++
		default:
			q.Low++
		}
		key, kind, label := "tx:"+r.ID.String(), "single", cmp.Or(r.Name, truncate(r.Purpose, 60))
		var field RuleField
		var value string
		switch {
		case r.MerchantKey != "":
			key, kind, label = "m:"+r.MerchantKey, "merchant", cmp.Or(r.MerchantName, r.MerchantKey)
			field, value = FieldMerchant, r.MerchantKey
		case strings.TrimSpace(r.Counterparty) != "":
			cp := strings.ToLower(clean(r.Counterparty))
			key, kind, label = "c:"+cp, "counterparty", clean(r.Counterparty)
			field, value = FieldCounterparty, truncate(clean(r.Counterparty), 120)
		}
		// A payment intermediary (PayPal, Klarna, …) books every shop under its own name: a rule on
		// it would give all of them one category, so the group proposes none.
		if isIntermediary(value) {
			field, value = "", ""
		}
		g, ok := byKey[key]
		if !ok {
			g = &ReviewGroup{Key: key, Kind: kind, Label: label, Currency: r.Currency, First: r.Date, Last: r.Date,
				RuleField: field, RuleValue: value}
			byKey[key] = g
			votes[key] = map[string]int{}
			order = append(order, key)
		}
		g.Count++
		if r.Review || r.Source == "" {
			g.ReviewCount++
		} else {
			g.LowCount++
		}
		if r.Currency == g.Currency {
			g.Total = g.Total.Add(r.Amount)
		}
		if r.Date.Before(g.First) {
			g.First = r.Date
		}
		if r.Date.After(g.Last) {
			g.Last = r.Date
		}
		if !slices.Contains(g.Accounts, r.AccountName) {
			g.Accounts = append(g.Accounts, r.AccountName)
		}
		if len(g.IDs) < maxGroupIDs {
			g.IDs = append(g.IDs, r.ID)
		}
		if len(g.Items) < maxGroupItems {
			g.Items = append(g.Items, r.ReviewItem)
		}
		if guess := cmp.Or(r.Suggested, r.Category); guess != "" {
			votes[key][guess]++
		}
	}
	for _, k := range order {
		g := byKey[k]
		best, n := "", 0
		for cat, c := range votes[k] {
			if c > n || (c == n && cat < best) {
				best, n = cat, c
			}
		}
		g.Suggested = best
		q.Groups = append(q.Groups, *g)
	}
	slices.SortStableFunc(q.Groups, func(a, b ReviewGroup) int {
		if c := cmp.Compare(b.Count, a.Count); c != 0 {
			return c
		}
		return b.Last.Compare(a.Last)
	})
	return q
}

// BulkCategoryChange sets one category on many bookings (a merchant's group), optionally making
// it a rule.
type BulkCategoryChange struct {
	IDs      []uuid.UUID
	Category string
	TaxTag   *TaxTag
	// Rule, when set, is created active with this category (its conditions as given).
	Rule *Rule
	// Retro applies the new rule to every booking it may categorise, not only the review queue.
	Retro bool
}

// BulkResult is what a bulk change did.
type BulkResult struct {
	Changed int
	Skipped int
	// Rule is the rule created (BulkCategoryChange.Rule) or suggested from the correction.
	Rule        *Rule
	RuleCreated bool
	RuleApplied int
}

// Recategorize sets ch.Category on every booking of ch.IDs the caller may categorise (their own
// and shared ones; a transfer the pairing found on the other member's accounts is skipped), as
// corrections by hand. Without a rule it teaches the merchants and suggests a rule, like a single
// correction.
func (s *Service) Recategorize(ctx context.Context, sc scope.Scope, ch BulkCategoryChange) (BulkResult, error) {
	if len(ch.IDs) == 0 || len(ch.IDs) > maxGroupIDs {
		return BulkResult{}, fmt.Errorf("%w: between 1 and %d bookings", ErrInvalid, maxGroupIDs)
	}
	change := CategoryChange{Category: ch.Category, TaxTag: ch.TaxTag}
	if err := validateChange(change); err != nil {
		return BulkResult{}, err
	}
	var rule Rule
	if ch.Rule != nil {
		r := *ch.Rule
		r.CategoryKey = ch.Category
		if r.TaxTag == "" && ch.TaxTag != nil {
			r.TaxTag = *ch.TaxTag
		}
		var err error
		if rule, err = validateRule(r); err != nil {
			return BulkResult{}, err
		}
		rule.Status = RuleActive
	}
	var res BulkResult
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if ch.Rule != nil {
			if err := checkRuleAccount(ctx, tx, sc, rule); err != nil {
				return err
			}
		}
		seen := map[uuid.UUID]bool{}
		var first *Transaction
		for _, id := range ch.IDs {
			if seen[id] {
				continue
			}
			seen[id] = true
			t, err := getTransaction(ctx, tx, id)
			if errors.Is(err, ErrNotFound) {
				res.Skipped++
				continue
			}
			if err != nil {
				return err
			}
			mine := t.OwnerID == sc.UserID
			if (!mine && t.Visibility != scope.Household) ||
				(!mine && t.CategorySource == SourcePair && Top(ch.Category) != "transfers") ||
				(t.CategorySource == SourceUser && t.CategoryKey == ch.Category && (ch.TaxTag == nil || *ch.TaxTag == t.TaxTag)) {
				res.Skipped++
				continue
			}
			out, err := s.setCategory(ctx, tx, sc, id, change)
			if err != nil {
				return err
			}
			res.Changed++
			if first == nil {
				first = &out.Transaction
			} else if out.Transaction.MerchantKey != "" && ch.Rule == nil {
				m := Merchant{Key: out.Transaction.MerchantKey, Name: out.Transaction.MerchantName}
				if err := learnMerchant(ctx, tx, sc, m, ch.Category, "user", 1); err != nil {
					return err
				}
			}
		}
		if ch.Rule != nil {
			created, isNew, err := upsertRule(ctx, tx, sc, rule)
			if err != nil {
				return err
			}
			if first != nil && first.MerchantKey != "" {
				m := Merchant{Key: first.MerchantKey, Name: first.MerchantName}
				if err := learnMerchant(ctx, tx, sc, m, ch.Category, "user", 1); err != nil {
					return err
				}
			}
			if res.RuleApplied, err = s.applyRule(ctx, tx, sc, created, !ch.Retro); err != nil {
				return err
			}
			if ch.Retro {
				if err := markRuleApplied(ctx, tx, created.ID, s.clock.Now()); err != nil {
					return err
				}
			}
			r, err := getRule(ctx, tx, created.ID)
			if err != nil {
				return err
			}
			res.Rule, res.RuleCreated = &r, isNew
			return nil
		}
		if first != nil {
			suggestion, err := s.learn(ctx, tx, sc, *first)
			if err != nil {
				return err
			}
			res.Rule = suggestion
		}
		return nil
	})
	return res, err
}
