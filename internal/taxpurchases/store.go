package taxpurchases

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	taxport "github.com/siriusfreak/lifeholder/internal/tax/port"
	"github.com/siriusfreak/lifeholder/internal/taxpurchases/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Store is the SQL of the purchase register (port.Store): tax_purchases with their members and
// lines, the merchant preferences and the assets. RLS decides what the caller sees.
type Store struct{}

var _ port.Store = Store{}

// LockOwnerPurchases serialises the register refreshes of one owner (neighbouring year windows
// overlap, so two year jobs could merge the same purchase).
func (st Store) LockOwnerPurchases(ctx context.Context, tx pgx.Tx, owner uuid.UUID) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('tax.purchases:' || $1::text, 0))`, owner)
	return err
}

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func strOr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func nonNilStrings(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

const purchaseColumns = `id, owner_id, household_id, visibility, year, merchant, merchant_norm, purchased_on, acquired_on,
	paid_on, amount_orig, currency, amount_eur, fx_source, refunded_eur, payment_channel, status, flags, line_source,
	fingerprint, created_at, updated_at, fx_rate, fx_rate_day`

func scanPurchase(row pgx.Row) (port.Purchase, error) {
	var p port.Purchase
	var vis, status string
	var fx *string
	var rate *decimal.Decimal
	err := row.Scan(&p.ID, &p.OwnerID, &p.HouseholdID, &vis, &p.Year, &p.Merchant, &p.MerchantNorm, &p.PurchasedOn,
		&p.AcquiredOn, &p.PaidOn, &p.AmountOrig, &p.Currency, &p.AmountEUR, &fx, &p.RefundedEUR, &p.PaymentChannel,
		&status, &p.Flags, &p.LineSource, &p.Fingerprint, &p.CreatedAt, &p.UpdatedAt, &rate, &p.FXRateDay)
	if errors.Is(err, pgx.ErrNoRows) {
		return port.Purchase{}, taxport.ErrNotFound
	}
	p.Visibility, p.Status, p.FXSource = scope.Visibility(vis), port.PurchaseStatus(status), strOr(fx)
	if rate != nil {
		p.FXRate = *rate
	}
	return p, err
}

// InsertPurchase stores a new purchase owned by the caller.
func (st Store) InsertPurchase(ctx context.Context, tx pgx.Tx, s scope.Scope, p port.Purchase) (uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO tax_purchases (owner_id, household_id, visibility, year, merchant, merchant_norm,
		purchased_on, acquired_on, paid_on, amount_orig, currency, amount_eur, fx_source, refunded_eur, payment_channel,
		status, flags, line_source, fingerprint, fx_rate, fx_rate_day)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21) RETURNING id`,
		s.UserID, s.HouseholdID, string(p.Visibility), p.Year, p.Merchant, p.MerchantNorm, p.PurchasedOn, p.AcquiredOn,
		p.PaidOn, p.AmountOrig, p.Currency, p.AmountEUR, nullStr(p.FXSource), p.RefundedEUR, p.PaymentChannel,
		string(p.Status), nonNilStrings(p.Flags), p.LineSource, p.Fingerprint, FXRateArg(p), FXDayArg(p)).Scan(&id)
	return id, err
}

// UpdatePurchase rewrites what the refresh derives for one of the caller's purchases.
func (st Store) UpdatePurchase(ctx context.Context, tx pgx.Tx, p port.Purchase) error {
	tag, err := tx.Exec(ctx, `UPDATE tax_purchases SET visibility = $2, year = $3, merchant = $4, merchant_norm = $5,
		purchased_on = $6, acquired_on = $7, paid_on = $8, amount_orig = $9, currency = $10, amount_eur = $11,
		fx_source = $12, refunded_eur = $13, payment_channel = $14, status = $15, flags = $16, line_source = $17,
		fingerprint = $18, fx_rate = $19, fx_rate_day = $20
		WHERE id = $1 AND owner_id = lh_user_id()`,
		p.ID, string(p.Visibility), p.Year, p.Merchant, p.MerchantNorm, p.PurchasedOn, p.AcquiredOn, p.PaidOn,
		p.AmountOrig, p.Currency, p.AmountEUR, nullStr(p.FXSource), p.RefundedEUR, p.PaymentChannel, string(p.Status),
		nonNilStrings(p.Flags), p.LineSource, p.Fingerprint, FXRateArg(p), FXDayArg(p))
	if err == nil && tag.RowsAffected() == 0 {
		return taxport.ErrNotFound
	}
	return err
}

// FXRateArg and FXDayArg are the stored fixing of an "ecb" conversion (NULL otherwise, CHECK
// tax_purchases_fx_stamp_check).
func FXRateArg(p port.Purchase) *decimal.Decimal {
	if p.FXSource != port.FXSourceECB || !p.FXRate.IsPositive() || p.FXRateDay == nil {
		return nil
	}
	v := p.FXRate
	return &v
}

func FXDayArg(p port.Purchase) *time.Time {
	if FXRateArg(p) == nil {
		return nil
	}
	return p.FXRateDay
}

// SetPurchaseFX stores a manual or looked-up EUR amount of the caller's purchase.
func (st Store) SetPurchaseFX(ctx context.Context, tx pgx.Tx, id uuid.UUID, eur decimal.Decimal, source string) error {
	tag, err := tx.Exec(ctx, `UPDATE tax_purchases SET amount_eur = $2, fx_source = $3, fx_rate = NULL, fx_rate_day = NULL,
		flags = array_remove(flags, 'needs_fx') WHERE id = $1 AND owner_id = lh_user_id()`, id, eur, source)
	if err == nil && tag.RowsAffected() == 0 {
		return taxport.ErrNotFound
	}
	return err
}

// DeletePurchase removes one of the caller's purchases with its members and lines (cascade); an
// item made from a line keeps standing (purchase_line_id is set NULL).
func (st Store) DeletePurchase(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	_, err := tx.Exec(ctx, `DELETE FROM tax_purchases WHERE id = $1 AND owner_id = lh_user_id()`, id)
	return err
}

func (st Store) GetPurchase(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (port.Purchase, error) {
	q := `SELECT ` + purchaseColumns + ` FROM tax_purchases WHERE id = $1`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	return scanPurchase(tx.QueryRow(ctx, q, id))
}

// ListPurchases returns visible purchases, newest payment first.
func (st Store) ListPurchases(ctx context.Context, tx pgx.Tx, q port.PurchaseQuery) ([]port.Purchase, error) {
	rows, err := tx.Query(ctx, `SELECT `+purchaseColumns+` FROM tax_purchases
		WHERE ($1 = 0 OR year = $1) AND (NOT $2 OR owner_id = lh_user_id())
		  AND (cardinality($3::uuid[]) = 0 OR id = ANY($3))
		  AND ($4 = 0 OR year >= $4) AND ($5 = 0 OR year <= $5)
		ORDER BY paid_on DESC, id LIMIT 5000`, q.Year, q.OwnOnly, nonNilIDs(q.IDs), q.FromYear, q.ToYear)
	if err != nil {
		return nil, err
	}
	var out []port.Purchase
	for rows.Next() {
		p, err := scanPurchase(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil || !q.WithDetail || len(out) == 0 {
		return out, err
	}
	ids := make([]uuid.UUID, len(out))
	index := make(map[uuid.UUID]int, len(out))
	for i, p := range out {
		ids[i], index[p.ID] = p.ID, i
	}
	members, err := st.ListPurchaseMembers(ctx, tx, ids)
	if err != nil {
		return nil, err
	}
	for _, m := range members {
		i := index[m.PurchaseID]
		out[i].Members = append(out[i].Members, m)
	}
	lines, err := st.ListPurchaseLines(ctx, tx, ids)
	if err != nil {
		return nil, err
	}
	for _, l := range lines {
		i := index[l.PurchaseID]
		out[i].Lines = append(out[i].Lines, l)
	}
	return out, nil
}

func nonNilIDs(ids []uuid.UUID) []uuid.UUID {
	if ids == nil {
		return []uuid.UUID{}
	}
	return ids
}

func (st Store) ListPurchaseMembers(ctx context.Context, tx pgx.Tx, purchaseIDs []uuid.UUID) ([]port.PurchaseMember, error) {
	rows, err := tx.Query(ctx, `SELECT id, purchase_id, owner_id, visibility, subject_kind, subject_id, role
		FROM tax_purchase_members WHERE purchase_id = ANY($1) ORDER BY purchase_id, subject_kind, role, subject_id`,
		nonNilIDs(purchaseIDs))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []port.PurchaseMember
	for rows.Next() {
		var m port.PurchaseMember
		var vis string
		if err := rows.Scan(&m.ID, &m.PurchaseID, &m.OwnerID, &vis, &m.SubjectKind, &m.SubjectID, &m.Role); err != nil {
			return nil, err
		}
		m.Visibility = scope.Visibility(vis)
		out = append(out, m)
	}
	return out, rows.Err()
}

// PurchasesBySubject maps the caller's own member records to their purchase ("<kind>:<uuid>" →
// purchase id): the refresh merges a new group into the purchase a member already belongs to.
func (st Store) PurchasesBySubject(ctx context.Context, tx pgx.Tx, keys []taxport.EvidenceKey) (map[taxport.EvidenceKey]uuid.UUID, error) {
	out := map[taxport.EvidenceKey]uuid.UUID{}
	if len(keys) == 0 {
		return out, nil
	}
	kinds := make([]string, len(keys))
	ids := make([]uuid.UUID, len(keys))
	for i, k := range keys {
		kinds[i], ids[i] = k.Kind, k.ID
	}
	rows, err := tx.Query(ctx, `SELECT DISTINCT m.subject_kind, m.subject_id, m.purchase_id FROM tax_purchase_members m
		JOIN unnest($1::text[], $2::uuid[]) AS k(kind, id) ON m.subject_kind = k.kind AND m.subject_id = k.id
		WHERE m.owner_id = lh_user_id()`, kinds, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var k taxport.EvidenceKey
		var p uuid.UUID
		if err := rows.Scan(&k.Kind, &k.ID, &p); err != nil {
			return nil, err
		}
		out[k] = p
	}
	return out, rows.Err()
}

// ReplacePurchaseMembers makes the caller's purchase have exactly these members. A record that
// belonged to another purchase of the caller moves here.
func (st Store) ReplacePurchaseMembers(ctx context.Context, tx pgx.Tx, s scope.Scope, purchaseID uuid.UUID, ms []port.PurchaseMember) error {
	kinds := make([]string, len(ms))
	ids := make([]uuid.UUID, len(ms))
	roles := make([]string, len(ms))
	vis := make([]string, len(ms))
	for i, m := range ms {
		kinds[i], ids[i], roles[i], vis[i] = m.SubjectKind, m.SubjectID, m.Role, string(m.Visibility)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM tax_purchase_members m WHERE m.purchase_id = $1 AND m.owner_id = lh_user_id()
		AND NOT EXISTS (SELECT 1 FROM unnest($2::text[], $3::uuid[], $4::text[]) AS k(kind, id, role)
		                WHERE k.kind = m.subject_kind AND k.id = m.subject_id AND k.role = m.role)`,
		purchaseID, kinds, ids, roles); err != nil {
		return err
	}
	if len(ms) == 0 {
		return nil
	}
	_, err := tx.Exec(ctx, `INSERT INTO tax_purchase_members (owner_id, household_id, visibility, purchase_id, subject_kind,
		subject_id, role)
		SELECT $1, $2, k.vis, $3, k.kind, k.id, k.role FROM unnest($4::text[], $5::uuid[], $6::text[], $7::text[]) AS k(kind, id, role, vis)
		ON CONFLICT (owner_id, subject_kind, subject_id, role)
		DO UPDATE SET purchase_id = EXCLUDED.purchase_id, visibility = EXCLUDED.visibility`,
		s.UserID, s.HouseholdID, purchaseID, kinds, ids, roles, vis)
	return err
}

// SetPurchaseVisibility moves the caller's purchase, its members and lines to v (derived rows,
// §9.1/§9.11). Items made from the lines keep theirs: an accepted household item stays (I2).
func (st Store) SetPurchaseVisibility(ctx context.Context, tx pgx.Tx, id uuid.UUID, v scope.Visibility) error {
	tag, err := tx.Exec(ctx, `UPDATE tax_purchases SET visibility = $2 WHERE id = $1 AND owner_id = lh_user_id()`, id, string(v))
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return taxport.ErrNotFound
	}
	if _, err := tx.Exec(ctx, `UPDATE tax_purchase_members SET visibility = $2
		WHERE purchase_id = $1 AND owner_id = lh_user_id() AND visibility <> $2`, id, string(v)); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE tax_purchase_lines SET visibility = $2
		WHERE purchase_id = $1 AND owner_id = lh_user_id() AND visibility <> $2`, id, string(v))
	return err
}

const lineColumns = `id, owner_id, visibility, purchase_id, line_no, description, qty, amount_orig, amount_eur,
	amount_estimated, vat_rate, refunded_eur, category, subcategory, confidence, classifier, class_version, text_hash,
	labour_eur, decision, person_user_id, work_share, depreciation, useful_life_months, decided_by, decided_at,
	created_at, updated_at, reason, amount_user`

func scanLine(row pgx.Row) (port.PurchaseLine, error) {
	var l port.PurchaseLine
	var vis, cat, decision string
	var sub, classifier, depr, reason *string
	err := row.Scan(&l.ID, &l.OwnerID, &vis, &l.PurchaseID, &l.LineNo, &l.Description, &l.Qty, &l.AmountOrig,
		&l.AmountEUR, &l.AmountEstimated, &l.VATRate, &l.RefundedEUR, &cat, &sub, &l.Class.Confidence, &classifier,
		&l.Class.Version, &l.TextHash, &l.LabourEUR, &decision, &l.PersonUserID, &l.WorkShare, &depr,
		&l.UsefulLifeMonth, &l.DecidedBy, &l.DecidedAt, &l.CreatedAt, &l.UpdatedAt, &reason, &l.AmountUser)
	l.Class.Reason = strOr(reason)
	if errors.Is(err, pgx.ErrNoRows) {
		return port.PurchaseLine{}, taxport.ErrNotFound
	}
	l.Visibility, l.Decision = scope.Visibility(vis), port.LineDecision(decision)
	l.Class.Category, l.Class.Subcategory, l.Class.Classifier = port.LineCategory(cat), strOr(sub), strOr(classifier)
	l.Depreciation = strOr(depr)
	return l, err
}

func (st Store) ListPurchaseLines(ctx context.Context, tx pgx.Tx, purchaseIDs []uuid.UUID) ([]port.PurchaseLine, error) {
	rows, err := tx.Query(ctx, `SELECT `+lineColumns+` FROM tax_purchase_lines WHERE purchase_id = ANY($1)
		ORDER BY purchase_id, line_no`, nonNilIDs(purchaseIDs))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []port.PurchaseLine
	for rows.Next() {
		l, err := scanLine(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

func (st Store) GetPurchaseLine(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (port.PurchaseLine, error) {
	q := `SELECT ` + lineColumns + ` FROM tax_purchase_lines WHERE id = $1`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	return scanLine(tx.QueryRow(ctx, q, id))
}

// UnclassifiedLines returns up to limit of the caller's own lines waiting for classification
// (below version, or still unclassified), of purchases in years (nil = every year).
func (st Store) UnclassifiedLines(ctx context.Context, tx pgx.Tx, version, limit int, years []int) ([]port.PurchaseLine, error) {
	rows, err := tx.Query(ctx, `SELECT `+lineColumns+` FROM tax_purchase_lines
		WHERE owner_id = lh_user_id() AND decision = 'pending'
		  AND (category = 'unclassified' OR (class_version < $1 AND classifier IS DISTINCT FROM 'user'))
		  AND ($3::int[] IS NULL OR purchase_id IN (SELECT id FROM tax_purchases WHERE year = ANY($3)))
		ORDER BY created_at, id LIMIT $2`, version, limit, years)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []port.PurchaseLine
	for rows.Next() {
		l, err := scanLine(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// UpsertPurchaseLine writes what the refresh derives for a line of the caller's purchase; the
// classification and decision of an existing line stay. A changed text (text_hash) resets the
// classification of an undecided line, which then waits for the classifier again.
func (st Store) UpsertPurchaseLine(ctx context.Context, tx pgx.Tx, s scope.Scope, l port.PurchaseLine) (uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO tax_purchase_lines (owner_id, household_id, visibility, purchase_id, line_no,
		description, qty, amount_orig, amount_eur, amount_estimated, vat_rate, refunded_eur, text_hash, labour_eur)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
		ON CONFLICT (purchase_id, line_no) DO UPDATE SET visibility = EXCLUDED.visibility,
			description = EXCLUDED.description, qty = EXCLUDED.qty, amount_orig = EXCLUDED.amount_orig,
			amount_eur = CASE WHEN tax_purchase_lines.amount_user THEN tax_purchase_lines.amount_eur ELSE EXCLUDED.amount_eur END,
			amount_estimated = CASE WHEN tax_purchase_lines.amount_user THEN false ELSE EXCLUDED.amount_estimated END,
			vat_rate = EXCLUDED.vat_rate,
			refunded_eur = EXCLUDED.refunded_eur, text_hash = EXCLUDED.text_hash,
			labour_eur = COALESCE(tax_purchase_lines.labour_eur, EXCLUDED.labour_eur),
			category = CASE WHEN tax_purchase_lines.text_hash <> EXCLUDED.text_hash AND tax_purchase_lines.decision = 'pending'
			           THEN 'unclassified' ELSE tax_purchase_lines.category END,
			classifier = CASE WHEN tax_purchase_lines.text_hash <> EXCLUDED.text_hash AND tax_purchase_lines.decision = 'pending'
			           THEN NULL ELSE tax_purchase_lines.classifier END
		WHERE tax_purchase_lines.owner_id = lh_user_id()
		RETURNING id`,
		s.UserID, s.HouseholdID, string(l.Visibility), l.PurchaseID, l.LineNo, l.Description, l.Qty, l.AmountOrig,
		l.AmountEUR, l.AmountEstimated, l.VATRate, l.RefundedEUR, l.TextHash, l.LabourEUR).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, taxport.ErrNotFound
	}
	return id, err
}

// DeletePurchaseLinesFrom removes the caller's lines of a purchase whose number is not in keep
// (the source now has fewer items). An accepted line stays with its item: the decision is never
// dropped by a refresh.
func (st Store) DeletePurchaseLinesFrom(ctx context.Context, tx pgx.Tx, purchaseID uuid.UUID, keep []int) error {
	if keep == nil {
		keep = []int{}
	}
	_, err := tx.Exec(ctx, `DELETE FROM tax_purchase_lines WHERE purchase_id = $1 AND owner_id = lh_user_id()
		AND NOT (line_no = ANY($2)) AND decision <> 'accepted'`, purchaseID, keep)
	return err
}

// SetLineClass stores a classification. A machine classifier never overwrites a user's.
func (st Store) SetLineClass(ctx context.Context, tx pgx.Tx, id uuid.UUID, c port.LineClass) (bool, error) {
	if !c.Category.Valid() {
		return false, taxport.ErrInvalid
	}
	tag, err := tx.Exec(ctx, `UPDATE tax_purchase_lines SET category = $2, subcategory = $3, confidence = $4,
		classifier = $5, class_version = $6, reason = $7
		WHERE id = $1 AND ($5 = 'user' OR classifier IS DISTINCT FROM 'user')`,
		id, string(c.Category), nullStr(c.Subcategory), c.Confidence, nullStr(c.Classifier), c.Version, nullStr(c.Reason))
	return tag.RowsAffected() == 1, err
}

// SetLineVerdict stores a person's decision on a visible line (the owner's, or a household one).
func (st Store) SetLineVerdict(ctx context.Context, tx pgx.Tx, id uuid.UUID, by uuid.UUID, at time.Time, v port.LineVerdict) error {
	if !v.Decision.Valid() {
		return taxport.ErrInvalid
	}
	var decidedBy, decidedAt any
	if v.Decision != port.DecisionPending {
		decidedBy, decidedAt = by, at
	}
	tag, err := tx.Exec(ctx, `UPDATE tax_purchase_lines SET decision = $2, person_user_id = $3, work_share = $4,
		depreciation = $5, useful_life_months = $6, labour_eur = $7, decided_by = $8, decided_at = $9 WHERE id = $1`,
		id, string(v.Decision), v.PersonUserID, v.WorkShare, nullStr(v.Depreciation), v.UsefulLifeMonths, v.LabourEUR,
		decidedBy, decidedAt)
	if err == nil && tag.RowsAffected() == 0 {
		return taxport.ErrNotFound
	}
	return err
}

// LinesByTextHash returns the caller's classified lines with these text hashes (classification
// reuse); the newest classification per hash.
func (st Store) LinesByTextHash(ctx context.Context, tx pgx.Tx, hashes []string) (map[string]port.LineClass, error) {
	rows, err := tx.Query(ctx, `SELECT DISTINCT ON (text_hash) text_hash, category, subcategory, confidence, classifier,
		class_version, reason FROM tax_purchase_lines
		WHERE owner_id = lh_user_id() AND text_hash = ANY($1) AND category <> 'unclassified'
		ORDER BY text_hash, updated_at DESC`, hashes)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]port.LineClass{}
	for rows.Next() {
		var h, cat string
		var c port.LineClass
		var sub, classifier, reason *string
		if err := rows.Scan(&h, &cat, &sub, &c.Confidence, &classifier, &c.Version, &reason); err != nil {
			return nil, err
		}
		c.Category, c.Subcategory, c.Classifier, c.Reason = port.LineCategory(cat), strOr(sub), strOr(classifier), strOr(reason)
		out[h] = c
	}
	return out, rows.Err()
}

// UpsertPurchasePref stores the caller's preference for a merchant (always private).
func (st Store) UpsertPurchasePref(ctx context.Context, tx pgx.Tx, s scope.Scope, p port.PurchasePref) (uuid.UUID, error) {
	if p.Action != "classify" && p.Action != "ignore" {
		return uuid.Nil, taxport.ErrInvalid
	}
	var cat any
	if p.Category != "" {
		if !p.Category.Valid() {
			return uuid.Nil, taxport.ErrInvalid
		}
		cat = string(p.Category)
	}
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO tax_purchase_prefs (owner_id, household_id, visibility, merchant_norm, action,
		category, subcategory, work_share, auto_accept)
		VALUES ($1, $2, 'private', $3, $4, $5, $6, $7, $8)
		ON CONFLICT (owner_id, merchant_norm) DO UPDATE SET action = EXCLUDED.action, category = EXCLUDED.category,
			subcategory = EXCLUDED.subcategory, work_share = EXCLUDED.work_share, auto_accept = EXCLUDED.auto_accept
		RETURNING id`,
		s.UserID, s.HouseholdID, p.MerchantNorm, p.Action, cat, nullStr(p.Subcategory), p.WorkShare, p.AutoAccept).Scan(&id)
	return id, err
}

// ListPurchasePrefs returns the caller's merchant preferences by merchant_norm.
func (st Store) ListPurchasePrefs(ctx context.Context, tx pgx.Tx) (map[string]port.PurchasePref, error) {
	rows, err := tx.Query(ctx, `SELECT id, merchant_norm, action, category, subcategory, work_share, auto_accept, updated_at
		FROM tax_purchase_prefs WHERE owner_id = lh_user_id()`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]port.PurchasePref{}
	for rows.Next() {
		var p port.PurchasePref
		var cat, sub *string
		if err := rows.Scan(&p.ID, &p.MerchantNorm, &p.Action, &cat, &sub, &p.WorkShare, &p.AutoAccept, &p.UpdatedAt); err != nil {
			return nil, err
		}
		p.Category, p.Subcategory = port.LineCategory(strOr(cat)), strOr(sub)
		out[p.MerchantNorm] = p
	}
	return out, rows.Err()
}

func (st Store) DeletePurchasePref(ctx context.Context, tx pgx.Tx, merchantNorm string) error {
	_, err := tx.Exec(ctx, `DELETE FROM tax_purchase_prefs WHERE owner_id = lh_user_id() AND merchant_norm = $1`, merchantNorm)
	return err
}

const assetColumns = `id, owner_id, visibility, line_id, person_user_id, description, acquired_on, cost_eur, work_share,
	useful_life_months, disposed_on, created_at, updated_at`

func scanAsset(row pgx.Row) (port.Asset, error) {
	var a port.Asset
	var vis string
	err := row.Scan(&a.ID, &a.OwnerID, &vis, &a.LineID, &a.PersonUserID, &a.Description, &a.AcquiredOn, &a.CostEUR,
		&a.WorkShare, &a.UsefulLifeMonths, &a.DisposedOn, &a.CreatedAt, &a.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return port.Asset{}, taxport.ErrNotFound
	}
	a.Visibility = scope.Visibility(vis)
	return a, err
}

// UpsertAsset stores the caller's asset; one per purchase line (a line's asset is updated in place).
func (st Store) UpsertAsset(ctx context.Context, tx pgx.Tx, s scope.Scope, a port.Asset) (uuid.UUID, error) {
	var id uuid.UUID
	if a.ID != uuid.Nil {
		tag, err := tx.Exec(ctx, `UPDATE tax_assets SET visibility = $2, person_user_id = $3, description = $4,
			acquired_on = $5, cost_eur = $6, work_share = $7, useful_life_months = $8, disposed_on = $9 WHERE id = $1`,
			a.ID, string(a.Visibility), a.PersonUserID, a.Description, a.AcquiredOn, a.CostEUR, a.WorkShare,
			a.UsefulLifeMonths, a.DisposedOn)
		if err == nil && tag.RowsAffected() == 0 {
			return uuid.Nil, taxport.ErrNotFound
		}
		return a.ID, err
	}
	err := tx.QueryRow(ctx, `INSERT INTO tax_assets (owner_id, household_id, visibility, line_id, person_user_id, description,
		acquired_on, cost_eur, work_share, useful_life_months, disposed_on)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
		ON CONFLICT (line_id) DO UPDATE SET visibility = EXCLUDED.visibility, person_user_id = EXCLUDED.person_user_id,
			description = EXCLUDED.description, acquired_on = EXCLUDED.acquired_on, cost_eur = EXCLUDED.cost_eur,
			work_share = EXCLUDED.work_share, useful_life_months = EXCLUDED.useful_life_months,
			disposed_on = EXCLUDED.disposed_on
		WHERE tax_assets.owner_id = lh_user_id()
		RETURNING id`,
		s.UserID, s.HouseholdID, string(a.Visibility), a.LineID, a.PersonUserID, a.Description, a.AcquiredOn, a.CostEUR,
		a.WorkShare, a.UsefulLifeMonths, a.DisposedOn).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, taxport.ErrNotFound
	}
	return id, err
}

func (st Store) GetAsset(ctx context.Context, tx pgx.Tx, id uuid.UUID) (port.Asset, error) {
	return scanAsset(tx.QueryRow(ctx, `SELECT `+assetColumns+` FROM tax_assets WHERE id = $1`, id))
}

// ListAssets returns the visible assets still depreciating in year (acquired by its end, not
// disposed before it); year 0 = all.
func (st Store) ListAssets(ctx context.Context, tx pgx.Tx, year int) ([]port.Asset, error) {
	rows, err := tx.Query(ctx, `SELECT `+assetColumns+` FROM tax_assets
		WHERE $1 = 0 OR (extract(year FROM acquired_on) <= $1 AND (disposed_on IS NULL OR extract(year FROM disposed_on) >= $1))
		ORDER BY acquired_on, id`, year)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []port.Asset
	for rows.Next() {
		a, err := scanAsset(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (st Store) DeleteAsset(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	tag, err := tx.Exec(ctx, `DELETE FROM tax_assets WHERE id = $1 AND owner_id = lh_user_id()`, id)
	if err == nil && tag.RowsAffected() == 0 {
		return taxport.ErrNotFound
	}
	return err
}

// SetLineAmount stores the EUR amount the owner entered on one of their lines (needs_fx or an
// estimated split); the refresh keeps it from now on.
func (st Store) SetLineAmount(ctx context.Context, tx pgx.Tx, id uuid.UUID, eur decimal.Decimal) error {
	tag, err := tx.Exec(ctx, `UPDATE tax_purchase_lines SET amount_eur = $2, amount_user = true, amount_estimated = false
		WHERE id = $1 AND owner_id = lh_user_id()`, id, eur)
	if err == nil && tag.RowsAffected() == 0 {
		return taxport.ErrForbidden
	}
	return err
}

// ResetLineClass sends one of the caller's undecided lines back to the classifier (a user's
// class included: the user asked for it).
func (st Store) ResetLineClass(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	tag, err := tx.Exec(ctx, `UPDATE tax_purchase_lines SET category = 'unclassified', subcategory = NULL,
		confidence = NULL, classifier = NULL, reason = NULL, class_version = $2
		WHERE id = $1 AND owner_id = lh_user_id()`, id, port.ClassVersion)
	if err == nil && tag.RowsAffected() == 0 {
		return taxport.ErrForbidden
	}
	return err
}

// ListPurchasePrefList returns the caller's merchant preferences, newest first.
func (st Store) ListPurchasePrefList(ctx context.Context, tx pgx.Tx) ([]port.PurchasePref, error) {
	m, err := st.ListPurchasePrefs(ctx, tx)
	if err != nil {
		return nil, err
	}
	out := make([]port.PurchasePref, 0, len(m))
	for _, p := range m {
		out = append(out, p)
	}
	slices.SortFunc(out, func(a, b port.PurchasePref) int {
		if c := b.UpdatedAt.Compare(a.UpdatedAt); c != 0 {
			return c
		}
		return strings.Compare(a.MerchantNorm, b.MerchantNorm)
	})
	return out, nil
}

// DeletePurchasePrefByID removes one of the caller's merchant preferences.
func (st Store) DeletePurchasePrefByID(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	tag, err := tx.Exec(ctx, `DELETE FROM tax_purchase_prefs WHERE id = $1 AND owner_id = lh_user_id()`, id)
	if err == nil && tag.RowsAffected() == 0 {
		return taxport.ErrNotFound
	}
	return err
}

// AssetByLine returns the asset of a purchase line visible to the caller.
func (st Store) AssetByLine(ctx context.Context, tx pgx.Tx, lineID uuid.UUID) (port.Asset, error) {
	return scanAsset(tx.QueryRow(ctx, `SELECT `+assetColumns+` FROM tax_assets WHERE line_id = $1`, lineID))
}

// VisibleLineIDs are the lines among ids the caller sees.
func (Store) VisibleLineIDs(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) ([]uuid.UUID, error) {
	rows, err := tx.Query(ctx, `SELECT id FROM tax_purchase_lines WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

// MerchantRecurring reports a merchant the caller sees purchases from in two or more months.
func (Store) MerchantRecurring(ctx context.Context, tx pgx.Tx, merchantNorm string) (bool, error) {
	var n int
	err := tx.QueryRow(ctx, `SELECT count(DISTINCT to_char(paid_on, 'YYYY-MM')) FROM tax_purchases WHERE merchant_norm = $1`,
		merchantNorm).Scan(&n)
	return n >= 2, err
}

// RecurringMerchants are the merchants the caller sees purchases from in two or more months.
func (Store) RecurringMerchants(ctx context.Context, tx pgx.Tx) (map[string]bool, error) {
	rows, err := tx.Query(ctx, `SELECT merchant_norm FROM tax_purchases GROUP BY merchant_norm
		HAVING count(DISTINCT to_char(paid_on, 'YYYY-MM')) >= 2`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var m string
		if err := rows.Scan(&m); err != nil {
			return nil, err
		}
		out[m] = true
	}
	return out, rows.Err()
}

// CountOwnPurchases counts the caller's own purchases of a year.
func (Store) CountOwnPurchases(ctx context.Context, tx pgx.Tx, year int) (int, error) {
	var n int
	err := tx.QueryRow(ctx, `SELECT count(*) FROM tax_purchases WHERE owner_id = lh_user_id() AND year = $1`,
		year).Scan(&n)
	return n, err
}

// MoveAssetLine moves the caller's asset of a line to another line (unless that one has an asset).
func (Store) MoveAssetLine(ctx context.Context, tx pgx.Tx, from, to uuid.UUID) error {
	_, err := tx.Exec(ctx, `UPDATE tax_assets SET line_id = $2 WHERE line_id = $1 AND owner_id = lh_user_id()
			AND NOT EXISTS (SELECT 1 FROM tax_assets a WHERE a.line_id = $2)`, from, to)
	return err
}

// CountUnclassified counts the caller's undecided lines waiting for the classifier (unclassified,
// or classified by the LLM before version), of purchases in years (nil = every year).
func (Store) CountUnclassified(ctx context.Context, tx pgx.Tx, version int, years []int) (int, error) {
	var n int
	err := tx.QueryRow(ctx, `SELECT count(*) FROM tax_purchase_lines WHERE owner_id = lh_user_id() AND decision = 'pending'
		AND (category = 'unclassified' OR (class_version < $1 AND classifier LIKE 'llm:%'))
		AND ($2::int[] IS NULL OR purchase_id IN (SELECT id FROM tax_purchases WHERE year = ANY($2)))`,
		version, years).Scan(&n)
	return n, err
}

// SetLabourIfMissing stores the labour part the classifier read, unless the line has one.
func (Store) SetLabourIfMissing(ctx context.Context, tx pgx.Tx, id uuid.UUID, labour decimal.Decimal) error {
	_, err := tx.Exec(ctx, `UPDATE tax_purchase_lines SET labour_eur = $2
					WHERE id = $1 AND owner_id = lh_user_id() AND labour_eur IS NULL`, id, labour)
	return err
}

// LLMLinesSince counts the caller's lines the LLM classified (or failed on: failed) since t.
func (Store) LLMLinesSince(ctx context.Context, tx pgx.Tx, t time.Time, failed string) (int, error) {
	var n int
	err := tx.QueryRow(ctx, `SELECT count(*) FROM tax_purchase_lines WHERE owner_id = lh_user_id()
		AND (classifier LIKE 'llm:%' OR classifier = $2) AND updated_at >= $1`, t, failed).Scan(&n)
	return n, err
}

// NeedsFX are the caller's purchases of years still waiting for an EUR amount.
func (Store) NeedsFX(ctx context.Context, tx pgx.Tx, years []int) ([]port.FXCandidate, error) {
	rows, err := tx.Query(ctx, `SELECT year, currency, paid_on, amount_orig FROM tax_purchases
			WHERE owner_id = lh_user_id() AND amount_eur IS NULL AND 'needs_fx' = ANY(flags) AND year = ANY($1)`, years)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []port.FXCandidate
	for rows.Next() {
		var c port.FXCandidate
		if err := rows.Scan(&c.Year, &c.Currency, &c.PaidOn, &c.Amount); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// ItemsInOtherCurrency are the caller's itemised purchases of years whose item lines and
// difference line (line_no differenceLine) add up to the total while the items alone do not: their
// items were taken in the total's currency although they are in another one. Items is the items'
// sum.
func (Store) ItemsInOtherCurrency(ctx context.Context, tx pgx.Tx, years []int, differenceLine int) ([]port.FXCandidate, error) {
	rows, err := tx.Query(ctx, `SELECT p.year, p.currency, p.paid_on, p.amount_orig,
				sum(l.amount_orig) FILTER (WHERE l.line_no <> $2)
			FROM tax_purchases p JOIN tax_purchase_lines l ON l.purchase_id = p.id
			WHERE p.owner_id = lh_user_id() AND p.year = ANY($1) AND p.amount_eur IS NOT NULL
			  AND p.line_source IN ('receipt', 'invoice', 'order', 'document')
			GROUP BY p.id HAVING bool_or(l.line_no = $2) AND bool_and(l.amount_orig IS NOT NULL)
			  AND NOT bool_or(l.line_no <> $2 AND (l.amount_orig < 0 OR l.amount_estimated))`, years, differenceLine)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []port.FXCandidate
	for rows.Next() {
		var c port.FXCandidate
		var items decimal.NullDecimal
		if err := rows.Scan(&c.Year, &c.Currency, &c.PaidOn, &c.Amount, &items); err != nil {
			return nil, err
		}
		if items.Valid {
			c.Items = &items.Decimal
			out = append(out, c)
		}
	}
	return out, rows.Err()
}

// RestoreLineAmount writes a line's EUR amount and its source flags back (nil: no amount).
func (Store) RestoreLineAmount(ctx context.Context, tx pgx.Tx, id uuid.UUID, amount *decimal.Decimal, user, estimated bool) error {
	_, err := tx.Exec(ctx, `UPDATE tax_purchase_lines SET amount_eur = $2, amount_user = $3, amount_estimated = $4
		WHERE id = $1 AND owner_id = lh_user_id()`, id, amount, user, estimated)
	return err
}

// DeleteDocumentMembers removes the caller's member rows of a document and returns their purchases.
func (Store) DeleteDocumentMembers(ctx context.Context, tx pgx.Tx, doc uuid.UUID) ([]uuid.UUID, error) {
	rows, err := tx.Query(ctx, `DELETE FROM tax_purchase_members WHERE owner_id = lh_user_id()
		AND subject_kind = 'document' AND subject_id = $1 RETURNING purchase_id`, doc)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

// DropEmptyPurchases handles the caller's purchases among ids left without members: kept as
// orphaned when a line was accepted (R019), deleted otherwise.
func (Store) DropEmptyPurchases(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) error {
	if _, err := tx.Exec(ctx, `UPDATE tax_purchases p SET status = 'orphaned', fingerprint = 'orphaned'
		WHERE p.id = ANY($1) AND p.owner_id = lh_user_id()
		  AND NOT EXISTS (SELECT 1 FROM tax_purchase_members m WHERE m.purchase_id = p.id)
		  AND EXISTS (SELECT 1 FROM tax_purchase_lines l WHERE l.purchase_id = p.id AND l.decision = 'accepted')`, ids); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `DELETE FROM tax_purchases p WHERE p.id = ANY($1) AND p.owner_id = lh_user_id()
		AND NOT EXISTS (SELECT 1 FROM tax_purchase_members m WHERE m.purchase_id = p.id)
		AND NOT EXISTS (SELECT 1 FROM tax_purchase_lines l WHERE l.purchase_id = p.id AND l.decision = 'accepted')`, ids)
	return err
}

// SetMemberVisibility moves the caller's member rows of a subject to v and returns their purchases.
func (Store) SetMemberVisibility(ctx context.Context, tx pgx.Tx, kind string, id uuid.UUID, v scope.Visibility) ([]uuid.UUID, error) {
	rows, err := tx.Query(ctx, `UPDATE tax_purchase_members SET visibility = $3
		WHERE owner_id = lh_user_id() AND subject_kind = $1 AND subject_id = $2 RETURNING purchase_id`, kind, id, string(v))
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

// RecomputeVisibility sets each of the caller's purchases and its lines to household exactly when
// every member is household (members keep their own visibility). The fingerprint is reset so the
// next refresh rewrites the purchase whatever it finds.
func (Store) RecomputeVisibility(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) error {
	rows, err := tx.Query(ctx, `SELECT p.id, p.visibility,
			CASE WHEN EXISTS (SELECT 1 FROM tax_purchase_members m WHERE m.purchase_id = p.id)
			      AND NOT EXISTS (SELECT 1 FROM tax_purchase_members m WHERE m.purchase_id = p.id AND m.visibility <> 'household')
			     THEN 'household' ELSE 'private' END
		FROM tax_purchases p WHERE p.id = ANY($1) AND p.owner_id = lh_user_id()`, ids)
	if err != nil {
		return err
	}
	type change struct {
		id  uuid.UUID
		was string
		now string
	}
	cs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (change, error) {
		var c change
		err := r.Scan(&c.id, &c.was, &c.now)
		return c, err
	})
	if err != nil {
		return err
	}
	for _, c := range cs {
		if c.was == c.now {
			continue
		}
		if _, err := tx.Exec(ctx, `UPDATE tax_purchases SET visibility = $2, fingerprint = 'visibility'
			WHERE id = $1 AND owner_id = lh_user_id()`, c.id, c.now); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE tax_purchase_lines SET visibility = $2
			WHERE purchase_id = $1 AND owner_id = lh_user_id() AND visibility <> $2`, c.id, c.now); err != nil {
			return err
		}
	}
	return nil
}

// SetLineDecision mirrors an item decision onto its purchase line (the Items view confirms or
// rejects an item made from a line).
func (Store) SetLineDecision(ctx context.Context, tx pgx.Tx, id uuid.UUID, d port.LineDecision, by uuid.UUID, at time.Time) error {
	var decidedBy, decidedAt any
	if d != port.DecisionPending {
		decidedBy, decidedAt = by, at
	}
	_, err := tx.Exec(ctx, `UPDATE tax_purchase_lines SET decision = $2, decided_by = $3, decided_at = $4 WHERE id = $1`,
		id, string(d), decidedBy, decidedAt)
	return err
}
