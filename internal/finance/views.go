package finance

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/finance/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Saved views and exact filters over bookings (ARCHITECTURE.md §9.57): a view is a named filter
// (amount, day, counterparty, IBAN, category, tax tag, receipt, account) the person saves, pins on
// the overview and exports as CSV. Views of documents store the documents list's query parameters;
// the documents API applies them.

// ViewFilter is an exact filter over the bookings the caller sees.
type ViewFilter struct {
	Scope     ListScope
	From, To  *time.Time
	AccountID *uuid.UUID
	Category  string
	// TaxTag "none" = without a tax tag (on the booking and on its split parts).
	TaxTag    string
	Direction string // out | in | ""
	// AmountMin, AmountMax bound the absolute amount.
	AmountMin, AmountMax *decimal.Decimal
	Counterparty         string
	IBAN                 string
	HasReceipt           *bool
	Query                string
	// Uncategorized: only the bookings waiting for a category (awaitingCategory).
	Uncategorized bool
}

// ViewUseCases are the view use cases the HTTP adapter needs (Service implements them).
type ViewUseCases interface {
	SearchTransactions(ctx context.Context, sc scope.Scope, f ViewFilter, cursor string, limit int) (TxPage, ViewTotals, error)
	ExportTransactions(ctx context.Context, sc scope.Scope, f ViewFilter, w io.Writer) (ViewTotals, error)
	ListViews(ctx context.Context, sc scope.Scope, m ViewModule, pinned bool) ([]SavedView, error)
	CreateView(ctx context.Context, sc scope.Scope, m ViewModule, name string, filter map[string]any, pinned bool,
		vis scope.Visibility) (SavedView, error)
	UpdateView(ctx context.Context, sc scope.Scope, id uuid.UUID, p SavedViewPatch) (SavedView, error)
	DeleteView(ctx context.Context, sc scope.Scope, id uuid.UUID) error
}

var _ ViewUseCases = (*Service)(nil)

// TaxTagNone filters bookings without a tax tag.
const TaxTagNone = "none"

// Bounds of views and exports.
const (
	maxViewsPerOwner = 100
	maxExportRows    = 10000
)

func (f ViewFilter) validate() error {
	if !f.Scope.Valid() {
		return fmt.Errorf("%w: scope", ErrInvalid)
	}
	if f.Category != "" {
		if _, ok := LookupCategory(f.Category); !ok {
			return fmt.Errorf("%w: unknown category (list_categories lists the keys)", ErrInvalid)
		}
	}
	if f.TaxTag != "" && f.TaxTag != TaxTagNone && !knownTaxTag(TaxTag(f.TaxTag)) {
		return fmt.Errorf("%w: tax tag must be %s or one of %s", ErrInvalid, TaxTagNone, taxTagList())
	}
	if f.Direction != "" && f.Direction != "out" && f.Direction != "in" {
		return fmt.Errorf("%w: direction", ErrInvalid)
	}
	if f.From != nil && f.To != nil && f.To.Before(*f.From) {
		return fmt.Errorf("%w: to before from", ErrInvalid)
	}
	if f.AmountMin != nil && f.AmountMax != nil && f.AmountMax.LessThan(*f.AmountMin) {
		return fmt.Errorf("%w: amount_max below amount_min", ErrInvalid)
	}
	for _, s := range []string{f.Counterparty, f.Query} {
		if utf8.RuneCountInString(s) > 100 {
			return fmt.Errorf("%w: text too long", ErrInvalid)
		}
	}
	return nil
}

// where appends the filter's conditions over transactions t to args and returns them.
func (f ViewFilter) where(args *[]any) string {
	arg := func(v any) string {
		*args = append(*args, v)
		return "$" + strconv.Itoa(len(*args))
	}
	conds := []string{}
	switch f.Scope.orAll() {
	case ListMine:
		conds = append(conds, "t.owner_id = lh_user_id()")
	case ListHousehold:
		conds = append(conds, "t.visibility = 'household' AND t.hidden_by IS NULL")
	}
	if f.From != nil {
		conds = append(conds, "t.booking_date >= "+arg(*f.From)+"::date")
	}
	if f.To != nil {
		conds = append(conds, "t.booking_date <= "+arg(*f.To)+"::date")
	}
	if f.AccountID != nil {
		conds = append(conds, "t.account_id = "+arg(*f.AccountID)+"::uuid")
	}
	if f.Uncategorized {
		conds = append(conds, awaitingCategory)
	}
	if f.Category != "" {
		p := arg(f.Category)
		conds = append(conds, `(t.category_key = `+p+` OR t.category_key LIKE `+p+` || '.%'
			OR EXISTS (SELECT 1 FROM finance_tx_split_parts sp WHERE sp.tx_id = t.id
				AND (sp.category_key = `+p+` OR sp.category_key LIKE `+p+` || '.%')))`)
	}
	switch f.TaxTag {
	case "":
	case TaxTagNone:
		conds = append(conds, `(t.tax_tag IS NULL AND NOT EXISTS (SELECT 1 FROM finance_tx_split_parts sp
			WHERE sp.tx_id = t.id AND sp.tax_tag IS NOT NULL))`)
	default:
		p := arg(f.TaxTag)
		conds = append(conds, `(t.tax_tag = `+p+` OR EXISTS (SELECT 1 FROM finance_tx_split_parts sp
			WHERE sp.tx_id = t.id AND sp.tax_tag = `+p+`))`)
	}
	switch f.Direction {
	case "out":
		conds = append(conds, "t.amount < 0")
	case "in":
		conds = append(conds, "t.amount > 0")
	}
	if f.AmountMin != nil {
		conds = append(conds, "abs(t.amount) >= "+arg(f.AmountMin.StringFixed(2))+"::numeric")
	}
	if f.AmountMax != nil {
		conds = append(conds, "abs(t.amount) <= "+arg(f.AmountMax.StringFixed(2))+"::numeric")
	}
	if p := likePattern(f.Counterparty); p != "" {
		a := arg(p)
		conds = append(conds, "(t.counterparty ILIKE "+a+" OR t.merchant_name ILIKE "+a+" OR t.display_name ILIKE "+a+")")
	}
	if f.IBAN != "" {
		conds = append(conds, "upper(replace(COALESCE(t.counterparty_iban, ''), ' ', '')) = "+arg(f.IBAN))
	}
	if f.HasReceipt != nil {
		exists := `EXISTS (SELECT 1 FROM evidence_links l WHERE l.to_kind = 'transaction' AND l.to_id = t.id
			AND l.from_kind IN ('mail_extraction', 'document') AND l.role IN ('payment', 'refund'))`
		if !*f.HasReceipt {
			exists = "NOT " + exists
		}
		conds = append(conds, exists)
	}
	if p := likePattern(f.Query); p != "" {
		a := arg(p)
		conds = append(conds, "(t.counterparty ILIKE "+a+" OR t.purpose ILIKE "+a+" OR t.merchant_name ILIKE "+a+
			" OR t.display_name ILIKE "+a+")")
	}
	if len(conds) == 0 {
		return "true"
	}
	return strings.Join(conds, " AND ")
}

// ViewTotals are the count and EUR sums of every booking a filter matches.
type ViewTotals struct {
	Count    int
	Sum      decimal.Decimal
	Income   decimal.Decimal
	Expenses decimal.Decimal
}

func viewTotals(ctx context.Context, tx pgx.Tx, f ViewFilter) (ViewTotals, error) {
	var args []any
	w := f.where(&args)
	var out ViewTotals
	var sum, in, outSum string
	err := tx.QueryRow(ctx, `SELECT count(*),
			COALESCE(sum(t.amount) FILTER (WHERE t.currency = 'EUR'), 0)::text,
			COALESCE(sum(t.amount) FILTER (WHERE t.currency = 'EUR' AND t.amount > 0), 0)::text,
			COALESCE(sum(t.amount) FILTER (WHERE t.currency = 'EUR' AND t.amount < 0), 0)::text
		FROM transactions t WHERE `+w, args...).Scan(&out.Count, &sum, &in, &outSum)
	if err != nil {
		return out, err
	}
	for _, p := range []struct {
		s string
		d *decimal.Decimal
	}{{sum, &out.Sum}, {in, &out.Income}, {outSum, &out.Expenses}} {
		if *p.d, err = parseDecimal(p.s); err != nil {
			return out, err
		}
	}
	return out, nil
}

// viewIDs returns the ids a filter matches, newest first, at most limit+1 (to tell «more»).
func viewIDs(ctx context.Context, tx pgx.Tx, f ViewFilter, limit int) ([]uuid.UUID, error) {
	var args []any
	w := f.where(&args)
	args = append(args, limit+1)
	rows, err := tx.Query(ctx, `SELECT t.id FROM transactions t WHERE `+w+`
		ORDER BY t.booking_date DESC, t.id DESC LIMIT $`+strconv.Itoa(len(args)), args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

func searchView(ctx context.Context, tx pgx.Tx, f ViewFilter, after *txCursor, limit int) ([]Transaction, error) {
	var args []any
	w := f.where(&args)
	if after != nil {
		w += " AND (t.booking_date, t.id) < ($" + strconv.Itoa(len(args)+1) + "::date, $" + strconv.Itoa(len(args)+2) + "::uuid)"
		args = append(args, after.Date, after.ID)
	}
	args = append(args, limit+1)
	rows, err := tx.Query(ctx, `SELECT `+txColumns+txFrom+` WHERE `+w+`
		ORDER BY t.booking_date DESC, t.id DESC LIMIT $`+strconv.Itoa(len(args)), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Transaction
	for rows.Next() {
		t, err := scanTransaction(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// SearchTransactions returns one page of the bookings a filter matches and the totals of all of
// them.
func (s *Service) SearchTransactions(ctx context.Context, sc scope.Scope, f ViewFilter, cursor string, limit int) (TxPage, ViewTotals, error) {
	if err := f.validate(); err != nil {
		return TxPage{}, ViewTotals{}, err
	}
	if limit <= 0 {
		limit = 100
	}
	limit = min(limit, 500)
	after, err := decodeCursor(cursor)
	if err != nil {
		return TxPage{}, ViewTotals{}, err
	}
	var items []Transaction
	var totals ViewTotals
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if items, err = searchView(ctx, tx, f, after, limit); err != nil {
			return err
		}
		totals, err = viewTotals(ctx, tx, f)
		return err
	})
	if err != nil {
		return TxPage{}, ViewTotals{}, err
	}
	page := TxPage{Items: items}
	if len(items) > limit {
		page.Items = items[:limit]
		last := page.Items[limit-1]
		page.NextCursor = txCursor{Date: last.BookingDate, ID: last.ID}.encode()
	}
	return page, totals, nil
}

// ExportTransactions writes the bookings a filter matches as CSV (semicolon, UTF-8 with BOM,
// decimal comma; headers in the caller's language) and returns the totals written.
func (s *Service) ExportTransactions(ctx context.Context, sc scope.Scope, f ViewFilter, w io.Writer) (ViewTotals, error) {
	if err := f.validate(); err != nil {
		return ViewTotals{}, err
	}
	var items []Transaction
	var totals ViewTotals
	var locale string
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if totals, err = viewTotals(ctx, tx, f); err != nil {
			return err
		}
		if totals.Count > maxExportRows {
			return fmt.Errorf("%w: %d bookings match, at most %d can be exported: narrow the filter", ErrInvalid,
				totals.Count, maxExportRows)
		}
		if err := tx.QueryRow(ctx, `SELECT locale FROM users WHERE id = lh_user_id()`).Scan(&locale); err != nil {
			return err
		}
		items, err = searchView(ctx, tx, f, nil, maxExportRows)
		return err
	})
	if err != nil {
		return ViewTotals{}, err
	}
	return totals, writeBookingsCSV(w, items, locale)
}

var csvHeaders = map[string][]string{
	"ru": {"Дата", "Счёт", "Контрагент", "IBAN", "Назначение", "Категория", "Налоговая метка", "Сумма", "Валюта", "Чеков"},
	"en": {"Date", "Account", "Counterparty", "IBAN", "Purpose", "Category", "Tax tag", "Amount", "Currency", "Receipts"},
}

// csvSafe keeps a spreadsheet from reading a cell as a formula.
func csvSafe(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

func writeBookingsCSV(w io.Writer, items []Transaction, locale string) error {
	head, ok := csvHeaders[locale]
	if !ok {
		head = csvHeaders["en"]
	}
	if _, err := w.Write([]byte("\ufeff")); err != nil {
		return err
	}
	cw := csv.NewWriter(w)
	cw.Comma = ';'
	if err := cw.Write(head); err != nil {
		return err
	}
	for _, t := range items {
		cat := t.CategoryKey
		if c, ok := LookupCategory(t.CategoryKey); ok {
			cat = c.RU
			if locale != "ru" {
				cat = c.EN
			}
		}
		name := t.MerchantName
		if name == "" {
			name = t.DisplayName
		}
		if name == "" {
			name = t.Counterparty
		}
		if err := cw.Write([]string{t.BookingDate.Format(time.DateOnly), csvSafe(t.AccountName), csvSafe(name),
			t.CounterpartyIBAN, csvSafe(t.Purpose), csvSafe(cat), string(t.TaxTag),
			strings.Replace(t.Amount.StringFixed(2), ".", ",", 1), t.Currency, strconv.Itoa(t.ReceiptCount)}); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

// ---- saved views ----

// ViewModule is what a view filters.
type ViewModule string

// View modules.
const (
	ViewBookings  ViewModule = "bookings"
	ViewDocuments ViewModule = "documents"
)

// Valid reports whether m is known.
func (m ViewModule) Valid() bool { return m == ViewBookings || m == ViewDocuments }

// SavedView is a named filter.
type SavedView struct {
	ID         uuid.UUID
	Module     ViewModule
	Name       string
	Filter     map[string]any
	Pinned     bool
	IsMine     bool
	Visibility scope.Visibility
	CreatedAt  time.Time
}

// SavedViewPatch changes a view; nil fields stay.
type SavedViewPatch struct {
	Name       *string
	Filter     map[string]any
	Pinned     *bool
	Visibility *scope.Visibility
}

// documentViewKeys are the documents list's query parameters a documents view may hold.
var documentViewKeys = map[string]bool{"q": true, "type": true, "merchant": true, "from": true, "to": true,
	"amount_min": true, "amount_max": true, "tax": true, "visibility": true, "sort": true, "scope": true,
	"source": true, "status": true, "current_only": true}

var viewValue = regexp.MustCompile(`^[\p{L}\p{N} .,:/_@&'()+-]{0,100}$`)

// cleanViewFilter validates a view's filter for its module and returns it normalised.
func cleanViewFilter(m ViewModule, f map[string]any) (map[string]any, error) {
	if f == nil {
		f = map[string]any{}
	}
	raw, err := json.Marshal(f)
	if err != nil || len(raw) > 4000 {
		return nil, fmt.Errorf("%w: filter", ErrInvalid)
	}
	if m == ViewBookings {
		var b api.BookingFilter
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&b); err != nil {
			return nil, fmt.Errorf("%w: filter: %v", ErrInvalid, err)
		}
		if _, err := viewFilterFromAPI(b); err != nil {
			return nil, err
		}
		out := map[string]any{}
		if err := json.Unmarshal(mustJSON(b), &out); err != nil {
			return nil, err
		}
		return out, nil
	}
	out := map[string]any{}
	for k, v := range f {
		if !documentViewKeys[k] {
			return nil, fmt.Errorf("%w: filter key %q", ErrInvalid, k)
		}
		switch x := v.(type) {
		case bool, float64:
			out[k] = x
		case string:
			if !viewValue.MatchString(x) {
				return nil, fmt.Errorf("%w: filter value of %q", ErrInvalid, k)
			}
			if x != "" {
				out[k] = x
			}
		case nil:
		default:
			return nil, fmt.Errorf("%w: filter value of %q", ErrInvalid, k)
		}
	}
	return out, nil
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

func cleanViewName(s string) (string, error) {
	s = strings.TrimSpace(strings.ToValidUTF8(s, ""))
	if s == "" || utf8.RuneCountInString(s) > 80 {
		return "", fmt.Errorf("%w: name", ErrInvalid)
	}
	return s, nil
}

const viewColumns = `id, module, name, filter, pinned, owner_id = lh_user_id(), visibility, created_at`

func scanView(row pgx.Row) (SavedView, error) {
	var v SavedView
	var module, vis string
	var raw []byte
	err := row.Scan(&v.ID, &module, &v.Name, &raw, &v.Pinned, &v.IsMine, &vis, &v.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, ErrNotFound
	}
	if err != nil {
		return v, err
	}
	v.Module, v.Visibility = ViewModule(module), scope.Visibility(vis)
	if err := json.Unmarshal(raw, &v.Filter); err != nil {
		return v, err
	}
	if !v.IsMine {
		v.Pinned = false // pinning is the owner's choice for their overview
	}
	return v, nil
}

func isUniqueViolation(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "23505"
}

// ListViews returns the caller's views and the shared ones (module "" = all); pinned = only the
// caller's pinned ones.
func (s *Service) ListViews(ctx context.Context, sc scope.Scope, m ViewModule, pinned bool) ([]SavedView, error) {
	if m != "" && !m.Valid() {
		return nil, fmt.Errorf("%w: module", ErrInvalid)
	}
	var out []SavedView
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+viewColumns+` FROM saved_views
			WHERE ($1 = '' OR module = $1) AND (NOT $2 OR (pinned AND owner_id = lh_user_id()))
			ORDER BY owner_id = lh_user_id() DESC, pinned DESC, lower(name), id`, string(m), pinned)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			v, err := scanView(rows)
			if err != nil {
				return err
			}
			out = append(out, v)
		}
		return rows.Err()
	})
	return out, err
}

// CreateView saves a view (private unless vis says household).
func (s *Service) CreateView(ctx context.Context, sc scope.Scope, m ViewModule, name string, filter map[string]any,
	pinned bool, vis scope.Visibility) (SavedView, error) {
	if !m.Valid() {
		return SavedView{}, fmt.Errorf("%w: module", ErrInvalid)
	}
	if vis == "" {
		vis = scope.Private
	}
	if !vis.Valid() {
		return SavedView{}, fmt.Errorf("%w: visibility", ErrInvalid)
	}
	name, err := cleanViewName(name)
	if err != nil {
		return SavedView{}, err
	}
	if filter, err = cleanViewFilter(m, filter); err != nil {
		return SavedView{}, err
	}
	var out SavedView
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM saved_views WHERE owner_id = lh_user_id()`).Scan(&n); err != nil {
			return err
		}
		if n >= maxViewsPerOwner {
			return fmt.Errorf("%w: at most %d views", ErrInvalid, maxViewsPerOwner)
		}
		var err error
		out, err = scanView(tx.QueryRow(ctx, `INSERT INTO saved_views (owner_id, household_id, visibility, module, name, filter, pinned)
			VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING `+viewColumns, sc.UserID, sc.HouseholdID, string(vis), string(m), name,
			mustJSON(filter), pinned))
		if isUniqueViolation(err) {
			return fmt.Errorf("%w: a view with this name exists", ErrInvalid)
		}
		return err
	})
	return out, err
}

// UpdateView changes one of the caller's views.
func (s *Service) UpdateView(ctx context.Context, sc scope.Scope, id uuid.UUID, p SavedViewPatch) (SavedView, error) {
	if p.Visibility != nil && !p.Visibility.Valid() {
		return SavedView{}, fmt.Errorf("%w: visibility", ErrInvalid)
	}
	var out SavedView
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		cur, err := scanView(tx.QueryRow(ctx, `SELECT `+viewColumns+` FROM saved_views WHERE id = $1`, id))
		if err != nil {
			return err
		}
		if !cur.IsMine {
			return ErrForbidden
		}
		name, filter, pinned, vis := cur.Name, cur.Filter, cur.Pinned, cur.Visibility
		if p.Name != nil {
			if name, err = cleanViewName(*p.Name); err != nil {
				return err
			}
		}
		if p.Filter != nil {
			if filter, err = cleanViewFilter(cur.Module, p.Filter); err != nil {
				return err
			}
		}
		if p.Pinned != nil {
			pinned = *p.Pinned
		}
		if p.Visibility != nil {
			vis = *p.Visibility
		}
		out, err = scanView(tx.QueryRow(ctx, `UPDATE saved_views SET name = $2, filter = $3, pinned = $4, visibility = $5
			WHERE id = $1 AND owner_id = lh_user_id() RETURNING `+viewColumns, id, name, mustJSON(filter), pinned, string(vis)))
		if isUniqueViolation(err) {
			return fmt.Errorf("%w: a view with this name exists", ErrInvalid)
		}
		return err
	})
	return out, err
}

// DeleteView deletes one of the caller's views.
func (s *Service) DeleteView(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		cur, err := scanView(tx.QueryRow(ctx, `SELECT `+viewColumns+` FROM saved_views WHERE id = $1`, id))
		if err != nil {
			return err
		}
		if !cur.IsMine {
			return ErrForbidden
		}
		_, err = tx.Exec(ctx, `DELETE FROM saved_views WHERE id = $1 AND owner_id = lh_user_id()`, id)
		return err
	})
}

// ---- HTTP ----

func parseFilterAmount(s *string, what string) (*decimal.Decimal, error) {
	if s == nil || strings.TrimSpace(*s) == "" {
		return nil, nil
	}
	d, err := decimal.NewFromString(strings.Replace(strings.TrimSpace(*s), ",", ".", 1))
	if err != nil || d.IsNegative() {
		return nil, fmt.Errorf("%w: %s", ErrInvalid, what)
	}
	return &d, nil
}

// bookingFilterInput is a BookingFilter as either API sends it: every field optional, the
// strings as typed.
type bookingFilterInput struct {
	Scope                                                      ListScope
	From, To                                                   *time.Time
	AccountID                                                  *uuid.UUID
	Category, TaxTag, Direction, AmountMin, AmountMax, IBAN, Q *string
	Counterparty                                               *string
	HasReceipt                                                 *bool
}

func viewFilterFromAPI(b api.BookingFilter) (ViewFilter, error) {
	in := bookingFilterInput{From: dateOf(b.From), To: dateOf(b.To), AccountID: b.AccountId, Category: b.Category, TaxTag: b.TaxTag,
		AmountMin: b.AmountMin, AmountMax: b.AmountMax, Counterparty: b.Counterparty, IBAN: b.Iban, Q: b.Q, HasReceipt: b.HasReceipt}
	if b.Scope != nil {
		in.Scope = ListScope(*b.Scope)
	}
	if b.Direction != nil {
		d := string(*b.Direction)
		in.Direction = &d
	}
	return in.viewFilter()
}

// viewFilter checks and normalises the input (amounts «12,50» or «12.50», never negative; the IBAN
// in its normal form).
func (b bookingFilterInput) viewFilter() (ViewFilter, error) {
	f := ViewFilter{Scope: b.Scope, From: b.From, To: b.To, AccountID: b.AccountID, HasReceipt: b.HasReceipt}
	str := func(p *string) string {
		if p == nil {
			return ""
		}
		return strings.TrimSpace(*p)
	}
	f.Category, f.TaxTag, f.Counterparty, f.Query, f.Direction = str(b.Category), str(b.TaxTag), str(b.Counterparty), str(b.Q),
		str(b.Direction)
	if b.IBAN != nil && strings.TrimSpace(*b.IBAN) != "" {
		if f.IBAN = NormalizeIBAN(*b.IBAN); f.IBAN == "" {
			return f, fmt.Errorf("%w: iban", ErrInvalid)
		}
	}
	var err error
	if f.AmountMin, err = parseFilterAmount(b.AmountMin, "amount_min"); err != nil {
		return f, err
	}
	if f.AmountMax, err = parseFilterAmount(b.AmountMax, "amount_max"); err != nil {
		return f, err
	}
	return f, f.validate()
}

// viewFilterFromMap reads a stored bookings view's filter.
func viewFilterFromMap(m map[string]any) (ViewFilter, error) {
	var b api.BookingFilter
	if err := json.Unmarshal(mustJSON(m), &b); err != nil {
		return ViewFilter{}, fmt.Errorf("%w: filter: %v", ErrInvalid, err)
	}
	return viewFilterFromAPI(b)
}

func viewToAPI(v SavedView) api.SavedView {
	return api.SavedView{Id: v.ID, Module: api.ViewModule(v.Module), Name: v.Name, Filter: v.Filter, Pinned: v.Pinned,
		IsMine: v.IsMine, Visibility: apicommon.Visibility(v.Visibility), CreatedAt: v.CreatedAt}
}

func totalsToAPI(t ViewTotals) api.ViewTotals {
	return api.ViewTotals{Count: t.Count, Sum: t.Sum.StringFixed(2), Income: t.Income.StringFixed(2),
		Expenses: t.Expenses.StringFixed(2), Currency: "EUR"}
}

// viewCall resolves the scope and maps errors (the shared shape of the handlers below).
func viewCall[R any](ctx context.Context, problem func(problemResponse) R, fn func(sc scope.Scope) (R, error)) (R, error) {
	fail := func(err error) (R, error) {
		if pr, ok := errProblem(err); ok {
			return problem(pr), nil
		}
		var zero R
		return zero, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	r, err := fn(sc)
	if err != nil {
		return fail(err)
	}
	return r, nil
}

// SearchTransactions implements api.StrictServerInterface.
func (s *Server) SearchTransactions(ctx context.Context, req api.SearchTransactionsRequestObject) (api.SearchTransactionsResponseObject, error) {
	return viewCall(ctx, func(pr problemResponse) api.SearchTransactionsResponseObject {
		return api.SearchTransactionsdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	}, func(sc scope.Scope) (api.SearchTransactionsResponseObject, error) {
		if req.Body == nil || s.views == nil {
			return nil, fmt.Errorf("%w: body", ErrInvalid)
		}
		f, err := viewFilterFromAPI(req.Body.Filter)
		if err != nil {
			return nil, err
		}
		limit := 0
		if req.Body.Limit != nil {
			limit = *req.Body.Limit
		}
		cursor := ""
		if req.Body.Cursor != nil {
			cursor = *req.Body.Cursor
		}
		page, totals, err := s.views.SearchTransactions(ctx, sc, f, cursor, limit)
		if err != nil {
			return nil, err
		}
		out := api.SearchTransactions200JSONResponse{Items: make([]api.Transaction, 0, len(page.Items)), Totals: totalsToAPI(totals)}
		for _, t := range page.Items {
			out.Items = append(out.Items, txToAPI(t, sc))
		}
		if page.NextCursor != "" {
			c := page.NextCursor
			out.NextCursor = &c
		}
		return out, nil
	})
}

type csvExport struct {
	filename string
	body     []byte
}

func (d csvExport) VisitExportTransactionsResponse(w http.ResponseWriter) error {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename=%q`, d.filename))
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, err := w.Write(d.body)
	return err
}

var unsafeFilename = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// exportFilename is an ASCII file name from the view's name.
func exportFilename(name string, now time.Time) string {
	base := strings.Trim(unsafeFilename.ReplaceAllString(name, "-"), "-")
	if base == "" {
		base = "bookings"
	}
	if len(base) > 60 {
		base = base[:60]
	}
	return fmt.Sprintf("lifeholder-%s-%s.csv", base, now.Format("20060102"))
}

// ExportTransactions implements api.StrictServerInterface.
func (s *Server) ExportTransactions(ctx context.Context, req api.ExportTransactionsRequestObject) (api.ExportTransactionsResponseObject, error) {
	return viewCall(ctx, func(pr problemResponse) api.ExportTransactionsResponseObject {
		return api.ExportTransactionsdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	}, func(sc scope.Scope) (api.ExportTransactionsResponseObject, error) {
		if req.Body == nil || s.views == nil {
			return nil, fmt.Errorf("%w: body", ErrInvalid)
		}
		f, err := viewFilterFromAPI(req.Body.Filter)
		if err != nil {
			return nil, err
		}
		var buf bytes.Buffer
		if _, err := s.views.ExportTransactions(ctx, sc, f, &buf); err != nil {
			return nil, err
		}
		name := ""
		if req.Body.Name != nil {
			name = *req.Body.Name
		}
		return csvExport{filename: exportFilename(name, s.now()), body: buf.Bytes()}, nil
	})
}

// ListSavedViews implements api.StrictServerInterface.
func (s *Server) ListSavedViews(ctx context.Context, req api.ListSavedViewsRequestObject) (api.ListSavedViewsResponseObject, error) {
	return viewCall(ctx, func(pr problemResponse) api.ListSavedViewsResponseObject {
		return api.ListSavedViewsdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	}, func(sc scope.Scope) (api.ListSavedViewsResponseObject, error) {
		if s.views == nil {
			return nil, ErrNotFound
		}
		var m ViewModule
		if req.Params.Module != nil {
			m = ViewModule(*req.Params.Module)
		}
		vs, err := s.views.ListViews(ctx, sc, m, req.Params.Pinned != nil && *req.Params.Pinned)
		if err != nil {
			return nil, err
		}
		out := make(api.ListSavedViews200JSONResponse, 0, len(vs))
		for _, v := range vs {
			out = append(out, viewToAPI(v))
		}
		return out, nil
	})
}

// CreateSavedView implements api.StrictServerInterface.
func (s *Server) CreateSavedView(ctx context.Context, req api.CreateSavedViewRequestObject) (api.CreateSavedViewResponseObject, error) {
	return viewCall(ctx, func(pr problemResponse) api.CreateSavedViewResponseObject {
		return api.CreateSavedViewdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	}, func(sc scope.Scope) (api.CreateSavedViewResponseObject, error) {
		if req.Body == nil || s.views == nil {
			return nil, fmt.Errorf("%w: body", ErrInvalid)
		}
		var vis scope.Visibility
		if req.Body.Visibility != nil {
			vis = scope.Visibility(*req.Body.Visibility)
		}
		v, err := s.views.CreateView(ctx, sc, ViewModule(req.Body.Module), req.Body.Name, req.Body.Filter,
			req.Body.Pinned != nil && *req.Body.Pinned, vis)
		if err != nil {
			return nil, err
		}
		return api.CreateSavedView201JSONResponse(viewToAPI(v)), nil
	})
}

// UpdateSavedView implements api.StrictServerInterface.
func (s *Server) UpdateSavedView(ctx context.Context, req api.UpdateSavedViewRequestObject) (api.UpdateSavedViewResponseObject, error) {
	return viewCall(ctx, func(pr problemResponse) api.UpdateSavedViewResponseObject {
		return api.UpdateSavedViewdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	}, func(sc scope.Scope) (api.UpdateSavedViewResponseObject, error) {
		if req.Body == nil || s.views == nil {
			return nil, fmt.Errorf("%w: body", ErrInvalid)
		}
		p := SavedViewPatch{Name: req.Body.Name, Pinned: req.Body.Pinned}
		if req.Body.Filter != nil {
			p.Filter = *req.Body.Filter
		}
		if req.Body.Visibility != nil {
			v := scope.Visibility(*req.Body.Visibility)
			p.Visibility = &v
		}
		v, err := s.views.UpdateView(ctx, sc, req.Id, p)
		if err != nil {
			return nil, err
		}
		return api.UpdateSavedView200JSONResponse(viewToAPI(v)), nil
	})
}

// DeleteSavedView implements api.StrictServerInterface.
func (s *Server) DeleteSavedView(ctx context.Context, req api.DeleteSavedViewRequestObject) (api.DeleteSavedViewResponseObject, error) {
	return viewCall(ctx, func(pr problemResponse) api.DeleteSavedViewResponseObject {
		return api.DeleteSavedViewdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	}, func(sc scope.Scope) (api.DeleteSavedViewResponseObject, error) {
		if s.views == nil {
			return nil, ErrNotFound
		}
		if err := s.views.DeleteView(ctx, sc, req.Id); err != nil {
			return nil, err
		}
		return api.DeleteSavedView204Response{}, nil
	})
}

// dateToAPI is a calendar day for the API.
func dateToAPI(t time.Time) openapi_types.Date { return openapi_types.Date{Time: t} }
