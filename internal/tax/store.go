package tax

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
	"github.com/siriusfreak/lifeholder/sdk/taxsys"
)

// SQL over a scoped transaction; RLS decides what the caller sees. Owner predicates appear only
// where the intent is "mine".

const yearColumns = `id, owner_id, household_id, visibility, year, status, assessment, with_advisor, evaluated_at,
	announced_deadlines, created_at, updated_at, jurisdiction, settings, COALESCE(params_version, ''),
	COALESCE(params_state, '')`

func scanYear(row pgx.Row) (Year, error) {
	var y Year
	var vis, status, assessment string
	var settings []byte
	err := row.Scan(&y.ID, &y.OwnerID, &y.HouseholdID, &vis, &y.Year, &status, &assessment, &y.WithAdvisor,
		&y.EvaluatedAt, &y.Announced, &y.CreatedAt, &y.UpdatedAt, &y.Jurisdiction, &settings, &y.ParamsVersion,
		&y.ParamsState)
	if errors.Is(err, pgx.ErrNoRows) {
		return Year{}, ErrNotFound
	}
	y.Visibility, y.Status, y.Assessment = scope.Visibility(vis), YearStatus(status), AssessmentChoice(assessment)
	y.Settings = settings
	return y, err
}

// findYear returns the household's shared year, else the caller's private one.
func findYear(ctx context.Context, tx pgx.Tx, year int, forUpdate bool) (Year, error) {
	q := `SELECT ` + yearColumns + ` FROM tax_years WHERE year = $1
		AND (visibility = 'household' OR owner_id = lh_user_id())
		ORDER BY (visibility = 'household') DESC LIMIT 1`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	return scanYear(tx.QueryRow(ctx, q, year))
}

func getYearByID(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Year, error) {
	return scanYear(tx.QueryRow(ctx, `SELECT `+yearColumns+` FROM tax_years WHERE id = $1`, id))
}

// ensureYear returns the shared year, creating it for the household on first use with its tax unit
// (tax_years.tax_unit_id is NOT NULL since the contract release, T10). The creation runs under the
// household's unit lock and looks again first, so a concurrent creation by another member waits
// and then finds that member's year; the unit index (tax_unit_id, year) refuses a second one
// anyway. The new year names its jurisdiction. A household whose logins have no persons yet
// (identity fills them at its start, before tax) has no unit to store and gets no year:
// ErrNoUnit.
func ensureYear(ctx context.Context, tx pgx.Tx, s scope.Scope, year int) (Year, bool, error) {
	y, err := findYear(ctx, tx, year, false)
	if err == nil {
		return y, false, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return Year{}, false, err
	}
	if err := lockHouseholdUnits(ctx, tx, s.HouseholdID); err != nil {
		return Year{}, false, err
	}
	if y, err = findYear(ctx, tx, year, false); !errors.Is(err, ErrNotFound) {
		return y, false, err
	}
	persons, err := listPersons(ctx, tx, uuid.Nil)
	if err != nil {
		return Year{}, false, err
	}
	u, err := yearUnit(ctx, tx, year, persons)
	if err != nil {
		return Year{}, false, err
	}
	if !u.Storable() {
		return Year{}, false, ErrNoUnit
	}
	unit, err := storeUnit(ctx, tx, s, s.HouseholdID, scope.Household, u)
	if err != nil {
		return Year{}, false, err
	}
	tag, err := tx.Exec(ctx, `INSERT INTO tax_years (owner_id, household_id, visibility, year, jurisdiction, tax_unit_id)
		VALUES ($1, $2, 'household', $3, $4, $5) ON CONFLICT DO NOTHING`, s.UserID, s.HouseholdID, year, newYearJurisdiction, unit)
	if err != nil {
		return Year{}, false, err
	}
	y, err = findYear(ctx, tx, year, false)
	return y, err == nil && tag.RowsAffected() == 1, err
}

func listYears(ctx context.Context, tx pgx.Tx) ([]Year, error) {
	rows, err := tx.Query(ctx, `SELECT `+yearColumns+` FROM tax_years
		WHERE visibility = 'household' OR owner_id = lh_user_id() ORDER BY year DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Year
	for rows.Next() {
		y, err := scanYear(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, y)
	}
	return out, rows.Err()
}

// updateYear stores a year's status and settings (the German codec's columns and the settings
// object).
func updateYear(ctx context.Context, tx pgx.Tx, y Year) error {
	settings := y.Settings
	if len(settings) == 0 {
		settings = json.RawMessage(`{}`)
	}
	_, err := tx.Exec(ctx, `UPDATE tax_years SET status = $2, assessment = $3, with_advisor = $4, settings = $5 WHERE id = $1`,
		y.ID, string(y.Status), string(y.Assessment), y.WithAdvisor, settings)
	return err
}

// markEvaluated records an evaluation: when, the announced deadlines and the parameter set it used.
func markEvaluated(ctx context.Context, tx pgx.Tx, id uuid.UUID, at time.Time, announced []string, params taxsys.YearParams) error {
	_, err := tx.Exec(ctx, `UPDATE tax_years SET evaluated_at = $2, announced_deadlines = $3, params_version = $4,
		params_state = $5 WHERE id = $1`, id, at, announced, params.Version, string(params.State))
	return err
}

// member is a household member as the users table shows them to the caller.
type member struct {
	ID          uuid.UUID
	DisplayName string
	Role        string
	Locale      string
}

func listMembers(ctx context.Context, tx pgx.Tx) ([]member, error) {
	// A member who has not logged in yet has no display name; findings would read ": нет данных".
	rows, err := tx.Query(ctx, `SELECT id, COALESCE(NULLIF(display_name, ''), split_part(email, '@', 1)), role, locale FROM users
		WHERE household_id = lh_household_id() ORDER BY (role = 'owner') DESC, created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []member
	for rows.Next() {
		var m member
		if err := rows.Scan(&m.ID, &m.DisplayName, &m.Role, &m.Locale); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func callerLocale(ctx context.Context, tx pgx.Tx) (Locale, error) {
	var l string
	err := tx.QueryRow(ctx, `SELECT locale FROM users WHERE id = lh_user_id()`).Scan(&l)
	if errors.Is(err, pgx.ErrNoRows) {
		return LocaleEN, nil
	}
	return ParseLocale(l), err
}

// listPersons merges the household members with their stored settings for the year (a household
// row wins over the caller's private one).
func listPersons(ctx context.Context, tx pgx.Tx, yearID uuid.UUID) ([]Person, error) {
	members, err := listMembers(ctx, tx)
	if err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, `SELECT DISTINCT ON (user_id) id, user_id, tax_class, church, state, commute_km, commute_mode, employed, updated_at
		FROM tax_persons WHERE tax_year_id = $1 ORDER BY user_id, (visibility = 'household') DESC`, yearID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	stored := map[uuid.UUID]Person{}
	for rows.Next() {
		var p Person
		var class, state *string
		var church string
		var km *decimal.Decimal
		var mode string
		var updated time.Time
		if err := rows.Scan(&p.ID, &p.UserID, &class, &church, &state, &km, &mode, &p.Employed, &updated); err != nil {
			return nil, err
		}
		p.CommuteMode = CommuteMode(mode)
		p.Church, p.UpdatedAt = Church(church), &updated
		if class != nil {
			p.TaxClass = *class
		}
		if state != nil {
			p.State = *state
		}
		if km != nil {
			p.CommuteKm = *km
		}
		stored[p.UserID] = p
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]Person, 0, len(members))
	for i, m := range members {
		p, ok := stored[m.ID]
		if !ok {
			p = Person{UserID: m.ID, Church: ChurchNone, CommuteMode: CommuteAuto, Employed: true}
		}
		p.DisplayName, p.Role = m.DisplayName, RoleSpouse
		if i == 0 {
			p.Role = RoleOwner
		}
		out = append(out, p)
	}
	return out, nil
}

// upsertPerson stores a person's settings as a household row of the year. The tax class, church and
// state are checked against the German lists first (the columns keep only a shape, vocab.go); the
// person attributes (tax_persons.attrs) are left as they are.
func upsertPerson(ctx context.Context, tx pgx.Tx, s scope.Scope, yearID uuid.UUID, p Person) error {
	if err := checkValues(fieldValue{taxsys.FieldPersonTaxClass, p.TaxClass, true},
		fieldValue{taxsys.FieldPersonChurch, string(p.Church), false},
		fieldValue{taxsys.FieldPersonState, p.State, true}); err != nil {
		return err
	}
	var class, state, km any
	if p.TaxClass != "" {
		class = p.TaxClass
	}
	if p.State != "" {
		state = p.State
	}
	if p.CommuteKm.IsPositive() {
		km = p.CommuteKm
	}
	mode := p.CommuteMode
	if mode == "" {
		mode = CommuteAuto
	}
	tag, err := tx.Exec(ctx, `UPDATE tax_persons SET tax_class = $3, church = $4, state = $5, commute_km = $6, employed = $7,
		commute_mode = $8
		WHERE tax_year_id = $1 AND user_id = $2 AND visibility = 'household'`,
		yearID, p.UserID, class, string(p.Church), state, km, p.Employed, string(mode))
	if err != nil || tag.RowsAffected() > 0 {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO tax_persons (owner_id, household_id, visibility, tax_year_id, user_id, tax_class, church, state,
		commute_km, employed, commute_mode, person_id)
		VALUES ($1, $2, 'household', $3, $4, $5, $6, $7, $8, $9, $10,
			(SELECT id FROM household_persons WHERE user_id = $4 AND household_id = $2))
		ON CONFLICT DO NOTHING`, s.UserID, s.HouseholdID, yearID, p.UserID, class, string(p.Church), state, km, p.Employed,
		string(mode))
	return err
}

// itemColumns read an item. Its form reference is COALESCE(form_ref, kz): the German code writes both
// (form_ref mirrors the Kennzahl), the previous release only kz (ADR 0006 §6).
const itemColumns = `id, owner_id, household_id, visibility, tax_year_id, person_user_id, category, description, amount,
	deductible_share, labour_amount, paid_on, status, origin, coalesce(origin_key, ''), purchase_line_id, asset_id,
	insurance_id, coalesce(form_ref, kz, ''), adjustment, coalesce(dedupe_key, ''), created_at, updated_at`

func scanItem(row pgx.Row) (Item, error) {
	var it Item
	var vis, cat, status string
	err := row.Scan(&it.ID, &it.OwnerID, &it.HouseholdID, &vis, &it.YearID, &it.PersonUserID, &cat, &it.Description,
		&it.Amount, &it.DeductibleShare, &it.LabourAmount, &it.PaidOn, &status, &it.Origin, &it.OriginKey,
		&it.PurchaseLineID, &it.AssetID, &it.InsuranceID, &it.Kz, &it.Adjustment, &it.DedupeKey,
		&it.CreatedAt, &it.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Item{}, ErrNotFound
	}
	it.Visibility, it.Category, it.Status = scope.Visibility(vis), Category(cat), ItemStatus(status)
	it.Origin = localOrigin(it.Origin)
	return it, err
}

func listItems(ctx context.Context, tx pgx.Tx, yearID uuid.UUID) ([]Item, error) {
	rows, err := tx.Query(ctx, `SELECT `+itemColumns+` FROM tax_items WHERE tax_year_id = $1
		ORDER BY created_at DESC, id DESC LIMIT 2000`, yearID)
	if err != nil {
		return nil, err
	}
	var out []Item
	index := map[uuid.UUID]int{}
	for rows.Next() {
		it, err := scanItem(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		index[it.ID] = len(out)
		out = append(out, it)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return out, nil
	}
	ids := make([]uuid.UUID, len(out))
	for i, it := range out {
		ids[i] = it.ID
	}
	links, err := evidenceFor(ctx, tx, ids)
	if err != nil {
		return nil, err
	}
	for id, ls := range links {
		out[index[id]].Evidence = ls
	}
	return out, nil
}

func getItem(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (Item, error) {
	q := `SELECT ` + itemColumns + ` FROM tax_items WHERE id = $1`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	it, err := scanItem(tx.QueryRow(ctx, q, id))
	if err != nil {
		return Item{}, err
	}
	links, err := evidenceFor(ctx, tx, []uuid.UUID{id})
	it.Evidence = links[id]
	return it, err
}

// evidenceFor reads the evidence links of items visible to the caller (evidence_links is under the
// same RLS: a private link of the spouse stays hidden).
func evidenceFor(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) (map[uuid.UUID][]EvidenceLink, error) {
	rows, err := tx.Query(ctx, `SELECT from_id, id, owner_id, to_kind, to_id, role FROM evidence_links
		WHERE from_kind = $1 AND from_id = ANY($2) ORDER BY created_at, id`, SubjectItem, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uuid.UUID][]EvidenceLink{}
	for rows.Next() {
		var from uuid.UUID
		var l EvidenceLink
		if err := rows.Scan(&from, &l.ID, &l.OwnerID, &l.Kind, &l.ToID, &l.Role); err != nil {
			return nil, err
		}
		out[from] = append(out[from], l)
	}
	return out, rows.Err()
}

type newItemRow struct {
	scope      scope.Scope
	visibility scope.Visibility
	yearID     uuid.UUID
	person     *uuid.UUID
	category   Category
	desc       string
	amount     decimal.Decimal
	share      decimal.Decimal
	labour     *decimal.Decimal
	paidOn     *time.Time
	status     ItemStatus
	origin     string
	originKey  string
	// Register links (purchase and insurance registers); zero = none.
	purchaseLine *uuid.UUID
	asset        *uuid.UUID
	insurance    *uuid.UUID
	kz           string
	adjustment   bool
	dedupeKey    string
}

// insertItem inserts unless an item for the same source record exists; ok is false then. The
// category and the Kennzahl are checked first (vocab.go); the Kennzahl is written to kz and, as the
// item's form reference, to form_ref. The origin is written qualified whatever form is given
// ("rule:de:R013", ADR 0006 §3), as upsertFinding writes a rule id, the only form stored since the
// contract release; its unique index refuses a second item of the same source.
func insertItem(ctx context.Context, tx pgx.Tx, n newItemRow) (uuid.UUID, bool, error) {
	n.origin = storedOrigin(n.origin)
	if err := checkValues(fieldValue{taxsys.FieldItemCategory, string(n.category), false},
		fieldValue{taxsys.FieldItemFormRef, n.kz, true}); err != nil {
		return uuid.Nil, false, err
	}
	var key any
	if n.originKey != "" {
		key = n.originKey
	}
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO tax_items (owner_id, household_id, visibility, tax_year_id, person_user_id, category,
		description, amount, deductible_share, labour_amount, paid_on, status, origin, origin_key, purchase_line_id, asset_id,
		insurance_id, kz, form_ref, adjustment, dedupe_key)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $18, $19, $20)
		ON CONFLICT DO NOTHING RETURNING id`,
		n.scope.UserID, n.scope.HouseholdID, string(n.visibility), n.yearID, n.person, string(n.category), n.desc,
		n.amount, n.share, n.labour, n.paidOn, string(n.status), n.origin, key, n.purchaseLine, n.asset, n.insurance,
		nullStr(n.kz), n.adjustment, nullStr(n.dedupeKey)).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, false, nil
	}
	return id, err == nil, err
}

func updateItem(ctx context.Context, tx pgx.Tx, it Item) error {
	_, err := tx.Exec(ctx, `UPDATE tax_items SET status = $2, description = $3, amount = $4, deductible_share = $5,
		labour_amount = $6, visibility = $7 WHERE id = $1`,
		it.ID, string(it.Status), it.Description, it.Amount, it.DeductibleShare, it.LabourAmount, string(it.Visibility))
	return err
}

// setItemEvidenceVisibility keeps the caller's evidence links of an item at the item's visibility
// (derived rows, §9.1).
func setItemEvidenceVisibility(ctx context.Context, tx pgx.Tx, id uuid.UUID, v scope.Visibility) error {
	_, err := tx.Exec(ctx, `UPDATE evidence_links SET visibility = $3
		WHERE from_kind = $1 AND from_id = $2 AND owner_id = lh_user_id()`, SubjectItem, id, string(v))
	return err
}

// insertEvidence links an item to a record; created is false when the link exists already.
func insertEvidence(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility, item uuid.UUID, to EvidenceKey, role string) (uuid.UUID, bool, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO evidence_links (owner_id, household_id, visibility, from_kind, from_id, to_kind, to_id, role)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		ON CONFLICT (owner_id, from_kind, from_id, to_kind, to_id, role) DO NOTHING RETURNING id`,
		s.UserID, s.HouseholdID, string(v), SubjectItem, item, to.Kind, to.ID, role).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, false, nil
	}
	return id, err == nil, err
}

func deleteEvidence(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	_, err := tx.Exec(ctx, `DELETE FROM evidence_links WHERE id = $1 AND owner_id = lh_user_id()`, id)
	return err
}

const findingColumns = `id, owner_id, visibility, tax_year_id, rule_id, rule_version, key, variant, severity, form,
	person_user_id, effect, deadline, params, citations, status, first_seen_at, last_seen_at`

func scanFinding(row pgx.Row) (Finding, error) {
	var f Finding
	var vis, sev, form, status string
	var params, cites []byte
	err := row.Scan(&f.ID, &f.OwnerID, &vis, &f.YearID, &f.RuleID, &f.RuleVersion, &f.Key, &f.Variant, &sev, &form,
		&f.PersonUserID, &f.Effect, &f.Deadline, &params, &cites, &status, &f.FirstSeenAt, &f.LastSeenAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Finding{}, ErrNotFound
	}
	if err != nil {
		return Finding{}, err
	}
	f.Visibility, f.Severity, f.Form, f.Status = scope.Visibility(vis), Severity(sev), Form(form), FindingStatus(status)
	f.RuleID = localRule(f.RuleID)
	if err := json.Unmarshal(params, &f.Params); err != nil {
		return Finding{}, err
	}
	if err := json.Unmarshal(cites, &f.Citations); err != nil {
		return Finding{}, err
	}
	return f, nil
}

// listFindings returns the year's findings visible to the caller; statuses empty = all.
func listFindings(ctx context.Context, tx pgx.Tx, yearID uuid.UUID, statuses []FindingStatus) ([]Finding, error) {
	st := make([]string, len(statuses))
	for i, s := range statuses {
		st[i] = string(s)
	}
	// A shared finding the spouse's evaluation wrote about a key the caller has a live private
	// finding for (R016 of the caller, computed with their private purchases) is the spouse's
	// narrower view of the same thing: the caller sees only their own.
	rows, err := tx.Query(ctx, `SELECT `+findingColumns+` FROM tax_findings f
		WHERE tax_year_id = $1 AND (cardinality($2::text[]) = 0 OR status = ANY($2))
			AND NOT (f.visibility = 'household' AND EXISTS (SELECT 1 FROM tax_findings p
				WHERE p.visibility = 'private' AND p.owner_id = lh_user_id() AND p.tax_year_id = f.tax_year_id
					AND p.rule_id = f.rule_id AND p.key = f.key AND p.status <> 'resolved'))
		ORDER BY CASE severity WHEN 'action' THEN 0 WHEN 'warn' THEN 1 WHEN 'hint' THEN 2 ELSE 3 END,
		         effect DESC NULLS LAST, `+localRuleSQL("rule_id")+`, key`, yearID, st)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Finding
	for rows.Next() {
		f, err := scanFinding(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func getFinding(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Finding, error) {
	return scanFinding(tx.QueryRow(ctx, `SELECT `+findingColumns+` FROM tax_findings WHERE id = $1 FOR UPDATE`, id))
}

func setFindingStatus(ctx context.Context, tx pgx.Tx, id uuid.UUID, st FindingStatus) error {
	_, err := tx.Exec(ctx, `UPDATE tax_findings SET status = $2 WHERE id = $1`, id, string(st))
	return err
}

// upsertFinding stores a draft: an existing finding with the same rule and key (shared, or the
// caller's private one) is refreshed and keeps a user's dismissal; a new one is inserted. created
// reports an insert. Rule ids are stored qualified ("de:R010", ADR 0006 §3). The form
// (Anlage) is checked first (vocab.go).
func upsertFinding(ctx context.Context, tx pgx.Tx, s scope.Scope, yearID uuid.UUID, d Draft, now time.Time) (Finding, bool, error) {
	if err := checkValue(taxsys.FieldFindingForm, string(d.Form)); err != nil {
		return Finding{}, false, err
	}
	vis := scope.Household
	if d.Private {
		vis = scope.Private
	}
	params, err := json.Marshal(nonNilMap(d.Params))
	if err != nil {
		return Finding{}, false, err
	}
	cites, err := json.Marshal(nonNilSlice(d.Cites))
	if err != nil {
		return Finding{}, false, err
	}
	var deadline any
	if d.Deadline != nil {
		deadline = *d.Deadline
	}
	row := tx.QueryRow(ctx, `UPDATE tax_findings SET rule_version = $5, variant = $6, severity = $7, form = $8,
		person_user_id = $9, effect = $10, deadline = $11, params = $12, citations = $13, last_seen_at = $14,
		status = CASE WHEN status = 'resolved' THEN 'open' ELSE status END
		WHERE tax_year_id = $1 AND rule_id = ANY($2) AND key = $3 AND visibility = $4
		  AND (visibility = 'household' OR owner_id = lh_user_id())
		RETURNING `+findingColumns,
		yearID, storedRules(d.RuleID), d.Key, string(vis), RulesVersion, d.Variant, string(d.Severity), string(d.Form), d.Person,
		d.Effect, deadline, params, cites, now)
	f, err := scanFinding(row)
	if err == nil {
		return f, false, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return Finding{}, false, err
	}
	row = tx.QueryRow(ctx, `INSERT INTO tax_findings (owner_id, household_id, visibility, tax_year_id, rule_id, rule_version,
		key, variant, severity, form, person_user_id, effect, deadline, params, citations, first_seen_at, last_seen_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $16)
		ON CONFLICT DO NOTHING RETURNING `+findingColumns,
		s.UserID, s.HouseholdID, string(vis), yearID, storedRule(d.RuleID), RulesVersion, d.Key, d.Variant, string(d.Severity),
		string(d.Form), d.Person, d.Effect, deadline, params, cites, now)
	f, err = scanFinding(row)
	if errors.Is(err, ErrNotFound) {
		// The spouse inserted the same shared finding concurrently; theirs stands.
		return Finding{}, false, nil
	}
	return f, err == nil, err
}

// resolveStale marks the caller's own findings of the year that this evaluation did not produce
// as resolved, and the open shared findings the spouse's evaluation wrote with an older rules
// version that this one did not reproduce: those were computed by rules that no longer exist (a
// key or a visibility that changed with the update) and would otherwise stay open beside the
// current ones until the spouse's next evaluation, which re-opens what its view still produces
// (upsertFinding keeps first_seen_at). The spouse's current findings are left to their own
// evaluation (their view may hold what the caller's lacks), a dismissal stays, and the filed
// guard's (R110) findings belong to the guard.
func resolveStale(ctx context.Context, tx pgx.Tx, yearID uuid.UUID, seen []uuid.UUID) (int, error) {
	tag, err := tx.Exec(ctx, `UPDATE tax_findings SET status = 'resolved'
		WHERE tax_year_id = $1 AND status <> 'resolved' AND NOT (id = ANY($2)) AND NOT (rule_id = ANY($3))
			AND (owner_id = lh_user_id()
				OR visibility = 'household' AND status = 'open' AND rule_version <> $4)`,
		yearID, seen, storedRules(RuleFiledChanged), RulesVersion)
	return int(tag.RowsAffected()), err
}

func nonNilMap(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}

func nonNilSlice(c []Citation) []Citation {
	if c == nil {
		return []Citation{}
	}
	return c
}

// markPrivateDeadlineAnnounced flags the caller's own private findings of rule in a year as
// announced; first is false when one of them already was.
func markPrivateDeadlineAnnounced(ctx context.Context, tx pgx.Tx, yearID uuid.UUID, rule string) (first bool, err error) {
	var already bool
	forms := storedRules(rule)
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tax_findings WHERE tax_year_id = $1 AND rule_id = ANY($2)
		AND visibility = 'private' AND owner_id = lh_user_id() AND deadline_announced)`, yearID, forms).Scan(&already); err != nil {
		return false, err
	}
	if already {
		return false, nil
	}
	_, err = tx.Exec(ctx, `UPDATE tax_findings SET deadline_announced = true WHERE tax_year_id = $1 AND rule_id = ANY($2)
		AND visibility = 'private' AND owner_id = lh_user_id()`, yearID, forms)
	return true, err
}

// CategoryFamily is the family of a tax item category (wk, sa, vors, 35a): inside one family a
// payment counts once (I7).
func CategoryFamily(c Category) string {
	f, _, _ := strings.Cut(string(c), ".")
	return f
}

// DedupePrefix is the part of a dedupe key that names the payment ("transaction:<uuid>"), without
// the line suffix.
func DedupePrefix(key string) string {
	p, _, _ := strings.Cut(key, "#")
	return p
}

// itemsByPayment returns the non-rejected items of a year visible to the caller whose dedupe key
// names one of these payments in a category family (the accept-time I7 check; the household index
// only guards shared rows). Items of the bank-transaction rules that came before the register
// (R013/R032/R040: origin_key "transaction:<uuid>", no dedupe key) cover the whole booking, so
// they hold the payment in every family.
func itemsByPayment(ctx context.Context, tx pgx.Tx, yearID uuid.UUID, family string, payments []string) ([]Item, error) {
	if len(payments) == 0 {
		return nil, nil
	}
	rows, err := tx.Query(ctx, `SELECT `+itemColumns+` FROM tax_items
		WHERE tax_year_id = $1 AND status <> 'rejected'
		  AND ((family = $2 AND dedupe_key IS NOT NULL AND split_part(dedupe_key, '#', 1) = ANY($3))
		    OR (dedupe_key IS NULL AND purchase_line_id IS NULL AND origin_key = ANY($3)))
		ORDER BY (visibility = 'household') DESC, created_at, id`, yearID, family, payments)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Item
	for rows.Next() {
		it, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// Freshness is the caller's evaluation state of a year (tax_year_freshness, §9.88): when the year's
// inputs last changed and when the caller's last evaluation started reading.
type Freshness struct {
	ChangedAt   *time.Time
	EvaluatedAt *time.Time
}

// Stale: the inputs changed after the last evaluation started (or the year was never evaluated).
func (f Freshness) Stale() bool {
	return f.ChangedAt != nil && (f.EvaluatedAt == nil || f.ChangedAt.After(*f.EvaluatedAt))
}

// markChanged stamps the caller's freshness row: the year's inputs changed at at.
func markChanged(ctx context.Context, tx pgx.Tx, sc scope.Scope, yearID uuid.UUID, at time.Time) error {
	_, err := tx.Exec(ctx, `INSERT INTO tax_year_freshness (owner_id, household_id, tax_year_id, changed_at)
		VALUES ($1, $2, $3, $4) ON CONFLICT (owner_id, tax_year_id)
		DO UPDATE SET changed_at = GREATEST(tax_year_freshness.changed_at, EXCLUDED.changed_at)`,
		sc.UserID, sc.HouseholdID, yearID, at)
	return err
}

// markFresh stamps the caller's evaluation of the year, started reading at at.
func markFresh(ctx context.Context, tx pgx.Tx, sc scope.Scope, yearID uuid.UUID, at time.Time) error {
	_, err := tx.Exec(ctx, `INSERT INTO tax_year_freshness (owner_id, household_id, tax_year_id, evaluated_at)
		VALUES ($1, $2, $3, $4) ON CONFLICT (owner_id, tax_year_id)
		DO UPDATE SET evaluated_at = GREATEST(tax_year_freshness.evaluated_at, EXCLUDED.evaluated_at)`,
		sc.UserID, sc.HouseholdID, yearID, at)
	return err
}

// markStarted stamps the start of the caller's evaluation of the year, before it reads (§9.88).
// In a transaction of its own: it locks the freshness row only for that moment.
func markStarted(ctx context.Context, tx pgx.Tx, sc scope.Scope, yearID uuid.UUID, at time.Time) error {
	_, err := tx.Exec(ctx, `INSERT INTO tax_year_freshness (owner_id, household_id, tax_year_id, started_at)
		VALUES ($1, $2, $3, $4) ON CONFLICT (owner_id, tax_year_id)
		DO UPDATE SET started_at = GREATEST(tax_year_freshness.started_at, EXCLUDED.started_at)`,
		sc.UserID, sc.HouseholdID, yearID, at)
	return err
}

// supersededSince: an evaluation of the caller's that started after at has stamped its start, so
// one that started at at must not write (the later one read data at least as new). A plain read,
// no row lock: the evaluation's write holds the year lock and must not wait on this row (§9.88).
func supersededSince(ctx context.Context, tx pgx.Tx, yearID uuid.UUID, at time.Time) (bool, error) {
	var later bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tax_year_freshness
		WHERE tax_year_id = $1 AND owner_id = lh_user_id() AND started_at > $2)`, yearID, at).Scan(&later)
	return later, err
}

// markSharedChange stamps the caller's household-visible change row of a shared year: the change
// queued every member's evaluation, and each member's freshness reads it (§9.88).
func markSharedChange(ctx context.Context, tx pgx.Tx, sc scope.Scope, yearID uuid.UUID, at time.Time) error {
	_, err := tx.Exec(ctx, `INSERT INTO tax_year_changes (owner_id, household_id, tax_year_id, changed_at)
		VALUES ($1, $2, $3, $4) ON CONFLICT (owner_id, tax_year_id)
		DO UPDATE SET changed_at = GREATEST(tax_year_changes.changed_at, EXCLUDED.changed_at)`,
		sc.UserID, sc.HouseholdID, yearID, at)
	return err
}

// getFreshness reads the caller's evaluation state of the year (zero when there is none):
// ChangedAt is the later of the caller's own changes and any member's shared change of the year.
func getFreshness(ctx context.Context, tx pgx.Tx, yearID uuid.UUID) (Freshness, error) {
	var f Freshness
	err := tx.QueryRow(ctx, `SELECT
		  GREATEST((SELECT changed_at FROM tax_year_freshness WHERE tax_year_id = $1 AND owner_id = lh_user_id()),
		           (SELECT max(changed_at) FROM tax_year_changes WHERE tax_year_id = $1)),
		  (SELECT evaluated_at FROM tax_year_freshness WHERE tax_year_id = $1 AND owner_id = lh_user_id())`,
		yearID).Scan(&f.ChangedAt, &f.EvaluatedAt)
	return f, err
}

// householdPersons counts the members of the caller's household (a move's persons, §9.38).
func householdPersons(ctx context.Context, tx pgx.Tx) (int, error) {
	n := 1
	err := tx.QueryRow(ctx, `SELECT count(*) FROM users WHERE household_id = lh_household_id()`).Scan(&n)
	return n, err
}

// llmFallbackPrivate reports whether the caller lets the LLM fallback read their private records.
func llmFallbackPrivate(ctx context.Context, tx pgx.Tx) (bool, error) {
	var fallback bool
	err := tx.QueryRow(ctx, `SELECT llm_fallback_private FROM users WHERE id = lh_user_id()`).Scan(&fallback)
	return fallback, err
}

// viewerID is the caller's user id as the database sees it (lh_user_id()).
func viewerID(ctx context.Context, tx pgx.Tx) (uuid.UUID, error) {
	var viewer uuid.UUID
	err := tx.QueryRow(ctx, `SELECT lh_user_id()`).Scan(&viewer)
	return viewer, err
}

// moveItemLine points the caller's items of a purchase line at another line (a merged purchase).
func moveItemLine(ctx context.Context, tx pgx.Tx, from, to uuid.UUID) error {
	_, err := tx.Exec(ctx, `UPDATE tax_items SET purchase_line_id = $2 WHERE purchase_line_id = $1 AND owner_id = lh_user_id()`,
		from, to)
	return err
}

// paymentLinks reads the payment and refund links from the owner's extractions and documents to
// bookings (evidence_links is a foundation table, §9.7), as visible in the caller's scope.
func paymentLinks(ctx context.Context, tx pgx.Tx, extractions, docs []uuid.UUID) ([]paymentLink, error) {
	if len(extractions) == 0 && len(docs) == 0 {
		return nil, nil
	}
	rows, err := tx.Query(ctx, `SELECT from_kind, from_id, to_id, role, visibility FROM evidence_links
		WHERE to_kind = 'transaction' AND role IN ('payment', 'refund')
		  AND ((from_kind = 'mail_extraction' AND from_id = ANY($1)) OR (from_kind = 'document' AND from_id = ANY($2)))
		ORDER BY from_kind, from_id, to_id, role`, nonNilIDs(extractions), nonNilIDs(docs))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []paymentLink
	for rows.Next() {
		var l paymentLink
		var vis string
		if err := rows.Scan(&l.FromKind, &l.FromID, &l.TxID, &l.Role, &vis); err != nil {
			return nil, err
		}
		l.Visibility = scope.Visibility(vis)
		out = append(out, l)
	}
	return out, rows.Err()
}

// refreshYears are the years a member's register is kept for: the supported years from the
// household's "load data since" year up to now, open ones only.
func refreshYears(ctx context.Context, tx pgx.Tx, now time.Time) ([]int, error) {
	var start time.Time
	if err := tx.QueryRow(ctx, `SELECT history_start FROM households WHERE id = lh_household_id()`).Scan(&start); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	stored, err := listYears(ctx, tx)
	if err != nil {
		return nil, err
	}
	var out []int
	for _, y := range SupportedYears() {
		if y < start.Year() || y > now.Year() {
			continue
		}
		open := true
		for _, st := range stored {
			if st.Year == y && st.Status != StatusOpen {
				open = false
			}
		}
		if open {
			out = append(out, y)
		}
	}
	return out, nil
}

// confirmedYears are the years whose backfill estimate the caller confirmed.
func confirmedYears(ctx context.Context, tx pgx.Tx) ([]int, error) {
	rows, err := tx.Query(ctx, `SELECT DISTINCT (payload->>'year')::int FROM events
		WHERE kind = $1 AND owner_id = lh_user_id() AND payload ? 'year' ORDER BY 1`, KindPurchasesBackfill)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int])
}

// fanOutMembersSQL lists every member as a jobs.FanOut target (id, user, household): the
// per-member refreshes (notices, ELSTER mails, purchase FX, the nightly purchase register).
const fanOutMembersSQL = `SELECT id, id, household_id FROM users`

// fanOutOpenYearsSQL lists every open tax year with each member of its household as a jobs.FanOut
// target (year, user, household): the nightly evaluation.
const fanOutOpenYearsSQL = `SELECT y.id, u.id, u.household_id FROM tax_years y JOIN users u ON u.household_id = y.household_id
		  WHERE y.status = 'open'`

// voluntaryHandled reports whether the voluntary return of year vz needs no announcement: the
// year is stored as filed (or later), or another open year already announced it.
func voluntaryHandled(ctx context.Context, tx pgx.Tx, vz int, key string) (bool, error) {
	var done bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tax_years
		WHERE (visibility = 'household' OR owner_id = lh_user_id())
		  AND ((year = $1 AND status <> 'open') OR $2 = ANY (announced_deadlines)))`, vz, key).Scan(&done)
	return done, err
}

// resolveItemRefs resolves tax_item ids to references (refs registry).
func resolveItemRefs(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) ([]refs.Ref, error) {
	rows, err := tx.Query(ctx, `SELECT i.id, i.category, i.description, i.visibility, y.year FROM tax_items i
		JOIN tax_years y ON y.id = i.tax_year_id WHERE i.id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []refs.Ref
	for rows.Next() {
		var r refs.Ref
		var cat, desc, vis string
		var year int
		if err := rows.Scan(&r.ID, &cat, &desc, &vis, &year); err != nil {
			return nil, err
		}
		r.Kind, r.Visibility = SubjectItem, scope.Visibility(vis)
		r.Title = CategoryLabel(Category(cat)) + ": " + desc
		r.URL = ItemURL(year, r.ID)
		out = append(out, r)
	}
	return out, rows.Err()
}

// findingsByID reads the findings among ids the caller sees.
func findingsByID(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) ([]Finding, error) {
	rows, err := tx.Query(ctx, `SELECT `+findingColumns+` FROM tax_findings WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	var fs []Finding
	for rows.Next() {
		f, err := scanFinding(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		fs = append(fs, f)
	}
	rows.Close()
	return fs, rows.Err()
}

// countItemOrigins counts the items among ids of a year by origin.
func countItemOrigins(ctx context.Context, tx pgx.Tx, ids []uuid.UUID, year int) (map[string]int, error) {
	rows, err := tx.Query(ctx, `SELECT i.origin, count(*) FROM tax_items i JOIN tax_years y ON y.id = i.tax_year_id
					WHERE i.id = ANY($1) AND y.year = $2 GROUP BY i.origin`, ids, year)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var o string
		var n int
		if err := rows.Scan(&o, &n); err != nil {
			return out, err
		}
		out[localOrigin(o)] += n
	}
	return out, rows.Err()
}

// countFindingRules counts the findings among ids by rule.
func countFindingRules(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) (map[string]int, error) {
	rows, err := tx.Query(ctx, `SELECT rule_id, count(*) FROM tax_findings WHERE id = ANY($1) GROUP BY rule_id`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var r string
		var n int
		if err := rows.Scan(&r, &n); err != nil {
			return out, err
		}
		out[localRule(r)] += n
	}
	return out, rows.Err()
}

// restoreFindingStatus sets a finding to status while it still has expected (a plan's revert).
func restoreFindingStatus(ctx context.Context, tx pgx.Tx, id uuid.UUID, status, expected string) error {
	_, err := tx.Exec(ctx, `UPDATE tax_findings SET status = $2 WHERE id = $1 AND status = $3`, id, status, expected)
	return err
}

// ---- tax units (units.go, ADR 0006 §4) ----

// oldYearUniqueSQL reads whether UNIQUE (owner_id, year) of tax_years still exists: the contract
// release (T10) drops it, and only then may a household hold several units in one year.
const oldYearUniqueSQL = `SELECT EXISTS (SELECT 1 FROM pg_constraint
	WHERE conrelid = 'tax_years'::regclass AND conname = 'tax_years_owner_id_year_key')`

func oldYearUnique(ctx context.Context, tx pgx.Tx) (bool, error) {
	var old bool
	err := tx.QueryRow(ctx, oldYearUniqueSQL).Scan(&old)
	return old, err
}

// lockHouseholdUnits serialises the writing of one household's units (two members' evaluations, two
// processes starting at once), so a unit is written once.
func lockHouseholdUnits(ctx context.Context, tx pgx.Tx, household uuid.UUID) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, "lifeholder.tax.units:"+household.String())
	return err
}

// unlinkedYear is a year the start's backfill links, as the system role sees it (ids only).
type unlinkedYear struct {
	year, owner, household uuid.UUID
}

// unlinkedYears are the years without a unit or with a tax person without its person, as the system
// role (the grants of migration 20270204160000: ids only).
func unlinkedYears(ctx context.Context, tx pgx.Tx) ([]unlinkedYear, error) {
	rows, err := tx.Query(ctx, `SELECT y.id, y.owner_id, y.household_id FROM tax_years y
		WHERE y.tax_unit_id IS NULL OR EXISTS (SELECT 1 FROM tax_persons p WHERE p.tax_year_id = y.id AND p.person_id IS NULL)
		ORDER BY y.household_id, y.id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (unlinkedYear, error) {
		var u unlinkedYear
		err := r.Scan(&u.year, &u.owner, &u.household)
		return u, err
	})
}

// unitInput reads the household's persons and relationships in tx (RLS: what the caller sees) for
// the unit policy of year. They are identity's tables (ADR 0008 §1), read here rather than through
// identity/port.Persons because a year's unit is derived and linked in the transaction that reads
// or writes the year.
func unitInput(ctx context.Context, tx pgx.Tx, year int) (taxsys.UnitInput, error) {
	in := taxsys.UnitInput{Year: year}
	rows, err := tx.Query(ctx, `SELECT id, user_id, kind = 'adult', birth_date FROM household_persons
		WHERE household_id = lh_household_id() ORDER BY created_at, id`)
	if err != nil {
		return in, err
	}
	in.Persons, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (taxsys.UnitPerson, error) {
		var p taxsys.UnitPerson
		var user *uuid.UUID
		err := r.Scan(&p.ID, &user, &p.Adult, &p.BirthDate)
		if user != nil {
			p.UserID = *user
		}
		return p, err
	})
	if err != nil {
		return in, err
	}
	rows, err = tx.Query(ctx, `SELECT id, person_a, person_b, kind, valid_from, valid_to,
			source = 'migrated' AND confirmed_at IS NULL
		FROM household_relationships WHERE household_id = lh_household_id() ORDER BY created_at, id`)
	if err != nil {
		return in, err
	}
	in.Relationships, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (taxsys.UnitRelationship, error) {
		var x taxsys.UnitRelationship
		err := r.Scan(&x.ID, &x.PersonA, &x.PersonB, &x.Kind, &x.ValidFrom, &x.ValidTo, &x.Pending)
		return x, err
	})
	return in, err
}

// unitMemberKey orders a unit's members for comparing a stored unit with a derived one.
func unitMemberKey(m taxsys.UnitMember) string {
	key := m.Role + "|" + m.PersonID.String()
	if m.From != nil {
		key += "|" + m.From.Format(time.DateOnly)
	}
	if m.To != nil {
		key += "|" + m.To.Format(time.DateOnly)
	}
	return key
}

// linkYearUnit links year y to a stored unit equal to u (jurisdiction, kind, visibility and members
// with their roles), written in sc when the household has none yet, and links the year's tax persons
// to their household persons. A stored unit is never changed. A unit of logins alone (no persons) is
// not stored. linked reports whether the year's link changed.
func linkYearUnit(ctx context.Context, tx pgx.Tx, sc scope.Scope, y Year, u Unit) (bool, error) {
	if y.ID == uuid.Nil || !u.Storable() {
		return false, nil
	}
	unit, err := findUnit(ctx, tx, y.HouseholdID, y.Visibility, u)
	if err != nil {
		return false, err
	}
	current, err := yearLink(ctx, tx, y.ID)
	if err != nil {
		return false, err
	}
	var unlinked bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tax_persons WHERE tax_year_id = $1 AND person_id IS NULL)`,
		y.ID).Scan(&unlinked); err != nil {
		return false, err
	}
	if unit != uuid.Nil && current == unit && !unlinked {
		return false, nil
	}
	// Something to write: again under the household's lock, which a concurrent writer held.
	if err := lockHouseholdUnits(ctx, tx, y.HouseholdID); err != nil {
		return false, err
	}
	if _, err := tx.Exec(ctx, `UPDATE tax_persons tp SET person_id = hp.id FROM household_persons hp
		WHERE tp.tax_year_id = $1 AND tp.person_id IS NULL AND hp.user_id = tp.user_id AND hp.household_id = tp.household_id`,
		y.ID); err != nil {
		return false, err
	}
	if unit, err = storeUnit(ctx, tx, sc, y.HouseholdID, y.Visibility, u); err != nil {
		return false, err
	}
	if current, err = yearLink(ctx, tx, y.ID); err != nil || current == unit {
		return false, err
	}
	_, err = tx.Exec(ctx, `UPDATE tax_years SET tax_unit_id = $2 WHERE id = $1`, y.ID, unit)
	return true, err
}

// storeUnit is the stored unit of household and visibility equal to u, written in sc (the unit and
// its members, in one transaction: the only writer of members the database trusts,
// 20270204230600_tax_unit_members_guard.sql) when there is none. The caller holds the household's
// unit lock.
func storeUnit(ctx context.Context, tx pgx.Tx, sc scope.Scope, household uuid.UUID, vis scope.Visibility, u Unit) (uuid.UUID, error) {
	unit, err := findUnit(ctx, tx, household, vis, u)
	if err != nil || unit != uuid.Nil {
		return unit, err
	}
	if err := tx.QueryRow(ctx, `INSERT INTO tax_units (owner_id, household_id, visibility, jurisdiction, kind)
		VALUES ($1, $2, $3, $4, $5) RETURNING id`, sc.UserID, household, string(vis), u.Jurisdiction, u.Kind).
		Scan(&unit); err != nil {
		return uuid.Nil, err
	}
	for _, m := range u.Members {
		if _, err := tx.Exec(ctx, `INSERT INTO tax_unit_members (owner_id, household_id, visibility, tax_unit_id, person_id,
			role, from_date, to_date) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`, sc.UserID, household, string(vis),
			unit, m.PersonID, m.Role, m.From, m.To); err != nil {
			return uuid.Nil, err
		}
	}
	return unit, nil
}

// yearLink is the unit year id links (uuid.Nil: none, a year from before the contract release's
// tests only).
func yearLink(ctx context.Context, tx pgx.Tx, id uuid.UUID) (uuid.UUID, error) {
	var cur *uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT tax_unit_id FROM tax_years WHERE id = $1`, id).Scan(&cur); err != nil || cur == nil {
		return uuid.Nil, err
	}
	return *cur, nil
}

// findUnit is the stored unit of household and visibility equal to u that a year may link
// (uuid.Nil: none).
func findUnit(ctx context.Context, tx pgx.Tx, household uuid.UUID, vis scope.Visibility, u Unit) (uuid.UUID, error) {
	want := make([]string, len(u.Members))
	for i, m := range u.Members {
		want[i] = unitMemberKey(m)
	}
	slices.Sort(want)
	rows, err := tx.Query(ctx, `SELECT u.id, COALESCE(array_agg(m.role || '|' || m.person_id::text
			|| COALESCE('|' || to_char(m.from_date, 'YYYY-MM-DD'), '') || COALESCE('|' || to_char(m.to_date, 'YYYY-MM-DD'), '')
			) FILTER (WHERE m.id IS NOT NULL), '{}')
		FROM tax_units u LEFT JOIN tax_unit_members m ON m.tax_unit_id = u.id
		WHERE u.household_id = $1 AND u.jurisdiction = $2 AND u.kind = $3 AND u.visibility = $4
			AND (u.visibility = 'household' OR u.owner_id = lh_user_id())
		GROUP BY u.id, u.created_at ORDER BY u.created_at, u.id`, household, u.Jurisdiction, u.Kind, string(vis))
	if err != nil {
		return uuid.Nil, err
	}
	type stored struct {
		id      uuid.UUID
		members []string
	}
	units, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (stored, error) {
		var s stored
		err := r.Scan(&s.id, &s.members)
		return s, err
	})
	if err != nil {
		return uuid.Nil, err
	}
	for _, s := range units {
		slices.Sort(s.members)
		if slices.Equal(s.members, want) {
			return s.id, nil
		}
	}
	return uuid.Nil, nil
}
