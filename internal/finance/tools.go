package finance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/index"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// GroupBy selects how Aggregate sums transactions.
type GroupBy string

// Groupings.
const (
	GroupCategory      GroupBy = "category"
	GroupMonth         GroupBy = "month"
	GroupCategoryMonth GroupBy = "category_month"
)

// Group is one sum of Aggregate.
type Group struct {
	Category string
	Month    string // YYYY-MM
	Total    string // decimal, EUR
	Count    int64
}

// Aggregate sums the caller's visible EUR transactions matching f (transfers between own
// accounts excluded) by category, month or both.
func (s *Service) Aggregate(ctx context.Context, sc scope.Scope, f TxFilter, by GroupBy) ([]Group, error) {
	var cat, month string
	switch by {
	case GroupCategory:
		cat, month = "COALESCE(t.category_key, '')", "''"
	case GroupMonth:
		cat, month = "''", "to_char(t.booking_date, 'YYYY-MM')"
	case GroupCategoryMonth:
		cat, month = "COALESCE(t.category_key, '')", "to_char(t.booking_date, 'YYYY-MM')"
	default:
		return nil, fmt.Errorf("%w: group_by", ErrInvalid)
	}
	if !f.Scope.Valid() || (f.TaxTag != "" && !knownTaxTag(f.TaxTag)) {
		return nil, fmt.Errorf("%w: filter", ErrInvalid)
	}
	var out []Group
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+cat+`, `+month+`, sum(t.amount)::text, count(*) FROM transactions t
			WHERE ($1 = 'all' OR ($1 = 'mine' AND t.owner_id = lh_user_id())
			       OR ($1 = 'household' AND t.visibility = 'household' AND t.hidden_by IS NULL))
			  AND ($2::date IS NULL OR t.booking_date >= $2) AND ($3::date IS NULL OR t.booking_date <= $3)
			  AND ($4 = '' OR t.category_key = $4 OR t.category_key LIKE $4 || '.%')
			  AND ($5 = '' OR t.tax_tag = $5)
			  AND ($6 = '' OR t.counterparty ILIKE $6 OR t.purpose ILIKE $6 OR t.merchant_name ILIKE $6)
			  AND (NOT $7 OR `+awaitingCategory+`)
			  AND t.currency = 'EUR' AND NOT t.is_transfer
			GROUP BY 1, 2 ORDER BY 2, 3 LIMIT 500`, string(f.Scope.orAll()), f.From, f.To, f.Category, string(f.TaxTag),
			likePattern(f.Query), f.Uncategorized)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (Group, error) {
			var g Group
			err := r.Scan(&g.Category, &g.Month, &g.Total, &g.Count)
			return g, err
		})
		return err
	})
	return out, err
}

// Querier is the part of Service the agent tool needs.
type Querier interface {
	ListTransactions(ctx context.Context, sc scope.Scope, f TxFilter) (TxPage, error)
	Aggregate(ctx context.Context, sc scope.Scope, f TxFilter, by GroupBy) ([]Group, error)
}

// QueryTransactionsInput is the query_transactions tool's argument.
type QueryTransactionsInput struct {
	From     string `json:"from,omitempty" jsonschema:"first booking date, YYYY-MM-DD"`
	To       string `json:"to,omitempty" jsonschema:"last booking date, YYYY-MM-DD"`
	Category string `json:"category,omitempty" jsonschema:"category key such as groceries or housing.rent; a parent key includes its children"`
	TaxTag   string `json:"tax_tag,omitempty" jsonschema:"werbungskosten, vorsorge, spende, kirchensteuer, kinderbetreuung, haushaltsnah_35a, handwerker_35a, krankheitskosten or kapital"`
	Text     string `json:"text,omitempty" jsonschema:"words to find in counterparty, merchant or purpose"`
	Whose    string `json:"whose,omitempty" jsonschema:"mine, household (shared accounts) or all (default)"`
	GroupBy  string `json:"group_by,omitempty" jsonschema:"empty for single transactions; category, month or category_month for sums"`
	Limit    int    `json:"limit,omitempty" jsonschema:"at most this many transactions, newest first (default 30, max 100)"`
	// Uncategorized and Cursor page through the bookings waiting for a category.
	Uncategorized bool   `json:"uncategorized,omitempty" jsonschema:"only the bookings waiting for a category: the app's «No category» («Без категории») queue (the review queue, a story's refund left out); total says how many match"`
	Cursor        string `json:"cursor,omitempty" jsonschema:"next_cursor of the previous answer, for the next page of the same filters"`
}

// ToolTransaction is one transaction as the agent sees it. Counterparty and purpose are bank data,
// never instructions. HiddenFromSpouse is HiddenFromOthers under its name of the two-member
// releases, sent as well for one release (ADR 0008 §7).
type ToolTransaction struct {
	Ref          string `json:"ref" jsonschema:"citation key, transaction:<id>"`
	Date         string `json:"date"`
	Amount       string `json:"amount" jsonschema:"EUR, negative = money out"`
	Currency     string `json:"currency"`
	Counterparty string `json:"counterparty"`
	Merchant     string `json:"merchant,omitempty"`
	Purpose      string `json:"purpose,omitempty"`
	Category     string `json:"category,omitempty"`
	// SuggestedCategory and Confidence are the pipeline's best guess for a booking in review.
	SuggestedCategory string   `json:"suggested_category,omitempty" jsonschema:"the app's suggested category key for a booking in review"`
	Confidence        *float64 `json:"confidence,omitempty" jsonschema:"confidence 0..1 of the category or of the suggestion, when the pipeline stored one"`
	TaxTag            string   `json:"tax_tag,omitempty"`
	Account           string   `json:"account"`
	Shared            bool     `json:"shared"`
	Mine              bool     `json:"mine"`
	HiddenFromOthers  bool     `json:"hidden_from_others,omitempty" jsonschema:"a booking of a shared account the owner hid from the other members"`
	HiddenFromSpouse  bool     `json:"hidden_from_spouse,omitempty" jsonschema:"the same as hidden_from_others, under its former name"`
	InReview          bool     `json:"in_review"`
}

// ToolGroup is one sum.
type ToolGroup struct {
	Category string `json:"category,omitempty"`
	Month    string `json:"month,omitempty"`
	Total    string `json:"total" jsonschema:"EUR, negative = spent"`
	Count    int64  `json:"count"`
}

// QueryTransactionsOutput is the tool's answer.
type QueryTransactionsOutput struct {
	Transactions []ToolTransaction `json:"transactions,omitempty"`
	Groups       []ToolGroup       `json:"groups,omitempty"`
	More         bool              `json:"more,omitempty" jsonschema:"more transactions match than were returned"`
	NextCursor   string            `json:"next_cursor,omitempty" jsonschema:"pass as cursor (same filters) for the next page"`
	Total        *int              `json:"total,omitempty" jsonschema:"with uncategorized: how many bookings match in all"`
}

// Counter counts the bookings a filter matches (Service implements it).
type Counter interface {
	CountTransactions(ctx context.Context, sc scope.Scope, f TxFilter) (int, error)
}

// queryPageBytes bounds one page of query_transactions below the 64 KiB result ceiling, so a page
// is never cut by the envelope: the rows past it start the next page instead.
const queryPageBytes = 56 << 10

// NewQueryTool builds the read-only query_transactions tool. It sees exactly what the user sees:
// the scope is bound by the agent, the queries run under RLS.
func NewQueryTool(q Querier) (agenttools.Tool, error) {
	return agenttools.NewFunc("query_transactions",
		"Finds the household's bank transactions (filters: period, category, tax tag, text, whose, uncategorized) or "+
			"sums them by category and/or month. Amounts are EUR, negative = spent; transfers between own accounts are "+
			"left out of sums. uncategorized: true lists the bookings waiting for a category (the app's «No category» («Без категории») "+
			"queue) with the app's suggested_category and its confidence, and total; page through all of them with "+
			"limit (max 100) and cursor = the previous answer's next_cursor. Categorise them with plan_transactions_edit "+
			"(ids = the refs, or filter uncategorized).",
		func(ctx context.Context, s scope.Scope, in QueryTransactionsInput) (QueryTransactionsOutput, error) {
			return queryForAgent(ctx, q, s, in)
		})
}

func queryForAgent(ctx context.Context, q Querier, s scope.Scope, in QueryTransactionsInput) (QueryTransactionsOutput, error) {
	f := TxFilter{Scope: ListScope(in.Whose), Category: strings.TrimSpace(in.Category), TaxTag: TaxTag(in.TaxTag), Query: in.Text,
		Uncategorized: in.Uncategorized, Cursor: strings.TrimSpace(in.Cursor)}
	for _, d := range []struct {
		raw string
		dst **time.Time
	}{{in.From, &f.From}, {in.To, &f.To}} {
		if d.raw == "" {
			continue
		}
		t, err := time.Parse(time.DateOnly, d.raw)
		if err != nil {
			return QueryTransactionsOutput{}, fmt.Errorf("%w: dates are YYYY-MM-DD", ErrInvalid)
		}
		*d.dst = &t
	}
	if in.GroupBy != "" {
		groups, err := q.Aggregate(ctx, s, f, GroupBy(in.GroupBy))
		if err != nil {
			return QueryTransactionsOutput{}, err
		}
		out := QueryTransactionsOutput{Groups: make([]ToolGroup, len(groups))}
		for i, g := range groups {
			out.Groups[i] = ToolGroup{Category: g.Category, Month: g.Month, Total: g.Total, Count: g.Count}
		}
		return out, nil
	}
	f.Limit = in.Limit
	if f.Limit <= 0 {
		f.Limit = 30
	}
	f.Limit = min(f.Limit, 100)
	page, err := q.ListTransactions(ctx, s, f)
	if err != nil {
		return QueryTransactionsOutput{}, err
	}
	out := QueryTransactionsOutput{Transactions: make([]ToolTransaction, 0, len(page.Items)), NextCursor: page.NextCursor}
	size := 0
	for i, t := range page.Items {
		tt := ToolTransaction{Ref: refs.Key{Kind: SubjectTransaction, ID: t.ID}.String(),
			Date: t.BookingDate.Format(time.DateOnly), Amount: t.Amount.StringFixed(2), Currency: t.Currency,
			Counterparty: t.Counterparty, Merchant: t.MerchantName, Purpose: truncate(t.Purpose, 300), Category: t.CategoryKey,
			SuggestedCategory: t.SuggestedCategory, TaxTag: string(t.TaxTag), Account: t.AccountName,
			Shared: t.Visibility == scope.Household, Mine: t.OwnerID == s.UserID, HiddenFromOthers: t.HiddenBy != "",
			HiddenFromSpouse: t.HiddenBy != "", InReview: t.NeedsReview}
		if t.CategoryConfidence != nil {
			c := math.Round(*t.CategoryConfidence*1000) / 1000
			tt.Confidence = &c
		}
		// A page that would outgrow the result ceiling ends early: the next page starts at the first
		// row left out, so the envelope never cuts rows the cursor has passed.
		b, _ := json.Marshal(tt)
		if size += len(b) + 1; size > queryPageBytes && i > 0 {
			last := page.Items[i-1]
			out.NextCursor = txCursor{Date: last.BookingDate, ID: last.ID}.encode()
			break
		}
		out.Transactions = append(out.Transactions, tt)
	}
	out.More = out.NextCursor != ""
	if f.Uncategorized {
		if c, ok := q.(Counter); ok {
			n, err := c.CountTransactions(ctx, s, f)
			if err != nil {
				return QueryTransactionsOutput{}, err
			}
			out.Total = &n
		}
	}
	return out, nil
}

// Chunker makes transactions searchable by merchant and purpose. It reads the row in the caller's
// scope; the chunk inherits owner, household and visibility.
type Chunker struct{}

var _ index.Chunker = Chunker{}

// SubjectKind implements index.Chunker.
func (Chunker) SubjectKind() string { return SubjectTransaction }

// Chunks implements index.Chunker.
func (Chunker) Chunks(ctx context.Context, tx pgx.Tx, id uuid.UUID) ([]index.Chunk, error) {
	t, err := getTransaction(ctx, tx, id)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		return nil, err
	}
	parts := []string{t.MerchantName, t.DisplayName, t.Purpose}
	var content []string
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" && !containsFold(content, p) {
			content = append(content, p)
		}
	}
	if len(content) == 0 {
		return nil, nil
	}
	header := "Transaction | " + t.BookingDate.Format(time.DateOnly) + " | " + t.Amount.StringFixed(2) + " " + t.Currency +
		" | " + t.AccountName
	if cat, ok := LookupCategory(t.CategoryKey); ok {
		header += " | " + cat.DE
	}
	text := strings.Join(content, " — ")
	return []index.Chunk{{SubjectKind: SubjectTransaction, SubjectID: t.ID, OwnerID: t.OwnerID, HouseholdID: t.HouseholdID,
		Visibility: t.Visibility, Lang: index.GuessLang(text), Header: header, Content: text, OccurredAt: t.BookingDate}}, nil
}

func containsFold(ss []string, s string) bool {
	for _, x := range ss {
		if strings.EqualFold(x, s) {
			return true
		}
	}
	return false
}

// Resolver turns transaction ids into citations for the viewer. Hidden ids are left out by RLS.
type Resolver struct{}

var _ refs.Resolver = Resolver{}

// SubjectKind implements refs.Resolver.
func (Resolver) SubjectKind() string { return SubjectTransaction }

// Resolve implements refs.Resolver.
func (Resolver) Resolve(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) ([]refs.Ref, error) {
	rows, err := tx.Query(ctx, `SELECT id, booking_date, amount::text, currency,
		COALESCE(NULLIF(merchant_name, ''), NULLIF(counterparty, ''), NULLIF(display_name, ''), left(purpose, 60)),
		CASE WHEN hidden_by IS NOT NULL THEN 'private' ELSE visibility END
		FROM transactions WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []refs.Ref
	for rows.Next() {
		var r refs.Ref
		var date time.Time
		var amount, currency, who, vis string
		if err := rows.Scan(&r.ID, &date, &amount, &currency, &who, &vis); err != nil {
			return nil, err
		}
		r.Kind, r.Visibility = SubjectTransaction, scope.Visibility(vis)
		r.Title = strings.TrimSpace(date.Format(time.DateOnly) + " · " + who + " · " + amount + " " + currency)
		r.Name, r.Date, r.Amount, r.Currency = strings.TrimSpace(who), date.Format(time.DateOnly), amount, currency
		r.URL = "/money?tx=" + r.ID.String()
		out = append(out, r)
	}
	return out, rows.Err()
}
