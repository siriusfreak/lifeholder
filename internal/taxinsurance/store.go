package taxinsurance

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	taxport "github.com/siriusfreak/lifeholder/internal/tax/port"
	"github.com/siriusfreak/lifeholder/internal/taxinsurance/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Store layer of the insurance register (tax_insurances, tax_insurance_years,
// tax_insurance_bookings, tax_insurance_docs). RLS decides what the caller sees; detection writes
// are limited to the caller's own rows.

// Store is the SQL of the insurance register (port.Store).
type Store struct{}

var _ port.Store = Store{}

const insuranceColumns = `id, owner_id, household_id, visibility, insurer, insurer_norm, name, ins_type, type_source,
	policyholder_user_id, policy_ref_tail, contract_start, kfz_haftpflicht_share, rechtsschutz_work_share,
	unfall_work_share, pkv_basis_share, subscription_id, creditor_id, mandate_ref, counterparty_iban_hash, status, origin,
	created_at, updated_at`

func scanInsurance(row pgx.Row) (port.Insurance, error) {
	var in port.Insurance
	var vis, status string
	var tail, cred, mandate, iban *string
	err := row.Scan(&in.ID, &in.OwnerID, &in.HouseholdID, &vis, &in.Insurer, &in.InsurerNorm, &in.Name, &in.Type,
		&in.TypeSource, &in.PolicyholderUserID, &tail, &in.ContractStart, &in.KfzHaftpflichtShare,
		&in.RechtsschutzWorkShare, &in.UnfallWorkShare, &in.PKVBasisShare, &in.SubscriptionID, &cred, &mandate, &iban,
		&status, &in.Origin, &in.CreatedAt, &in.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return port.Insurance{}, taxport.ErrNotFound
	}
	in.Visibility, in.Status = scope.Visibility(vis), port.InsuranceStatus(status)
	in.PolicyRefTail, in.CreditorID, in.MandateRef, in.CounterpartyIBANHash = strOr(tail), strOr(cred), strOr(mandate), strOr(iban)
	return in, err
}

// Insert stores a new policy owned by the caller.
func (Store) Insert(ctx context.Context, tx pgx.Tx, s scope.Scope, in port.Insurance) (uuid.UUID, error) {
	if in.Status == "" {
		in.Status = port.InsuranceDetected
	}
	if in.TypeSource == "" {
		in.TypeSource = "rule"
	}
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO tax_insurances (owner_id, household_id, visibility, insurer, insurer_norm, name,
		ins_type, type_source, policyholder_user_id, policy_ref_tail, contract_start, kfz_haftpflicht_share,
		rechtsschutz_work_share, unfall_work_share, pkv_basis_share, subscription_id, creditor_id, mandate_ref,
		counterparty_iban_hash, status, origin)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21) RETURNING id`,
		s.UserID, s.HouseholdID, string(in.Visibility), in.Insurer, in.InsurerNorm, in.Name, in.Type, in.TypeSource,
		in.PolicyholderUserID, nullStr(in.PolicyRefTail), in.ContractStart, in.KfzHaftpflichtShare,
		in.RechtsschutzWorkShare, in.UnfallWorkShare, in.PKVBasisShare, in.SubscriptionID, nullStr(in.CreditorID),
		nullStr(in.MandateRef), nullStr(in.CounterpartyIBANHash), string(in.Status), in.Origin).Scan(&id)
	return id, err
}

// Update writes the editable fields of a visible policy (the owner's, or a household one:
// either spouse). The detection keys are left alone (owner-only, see updateInsuranceDetection).
func (Store) Update(ctx context.Context, tx pgx.Tx, in port.Insurance) error {
	tag, err := tx.Exec(ctx, `UPDATE tax_insurances SET insurer = $2, name = $3, ins_type = $4, type_source = $5,
		policyholder_user_id = $6, policy_ref_tail = $7, contract_start = $8, kfz_haftpflicht_share = $9,
		rechtsschutz_work_share = $10, unfall_work_share = $11, pkv_basis_share = $12, status = $13 WHERE id = $1`,
		in.ID, in.Insurer, in.Name, in.Type, in.TypeSource, in.PolicyholderUserID, nullStr(in.PolicyRefTail),
		in.ContractStart, in.KfzHaftpflichtShare, in.RechtsschutzWorkShare, in.UnfallWorkShare, in.PKVBasisShare,
		string(in.Status))
	if err == nil && tag.RowsAffected() == 0 {
		return taxport.ErrNotFound
	}
	return err
}

// UpdateDetection rewrites the detection keys and visibility of the caller's own policy.
func (Store) UpdateDetection(ctx context.Context, tx pgx.Tx, in port.Insurance) error {
	tag, err := tx.Exec(ctx, `UPDATE tax_insurances SET visibility = $2, insurer_norm = $3, subscription_id = $4,
		creditor_id = $5, mandate_ref = $6, counterparty_iban_hash = $7, origin = $8
		WHERE id = $1 AND owner_id = lh_user_id()`,
		in.ID, string(in.Visibility), in.InsurerNorm, in.SubscriptionID, nullStr(in.CreditorID), nullStr(in.MandateRef),
		nullStr(in.CounterpartyIBANHash), in.Origin)
	if err == nil && tag.RowsAffected() == 0 {
		return taxport.ErrNotFound
	}
	return err
}

// SetVisibility moves the caller's policy and its years to v (the "в общую декларацию"
// toggle, §2.2). Booking rows keep the visibility of their own source.
func (Store) SetVisibility(ctx context.Context, tx pgx.Tx, id uuid.UUID, v scope.Visibility) error {
	tag, err := tx.Exec(ctx, `UPDATE tax_insurances SET visibility = $2 WHERE id = $1 AND owner_id = lh_user_id()`, id, string(v))
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return taxport.ErrNotFound
	}
	_, err = tx.Exec(ctx, `UPDATE tax_insurance_years SET visibility = $2
		WHERE insurance_id = $1 AND owner_id = lh_user_id() AND visibility <> $2`, id, string(v))
	return err
}

func (Store) Get(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (port.Insurance, error) {
	q := `SELECT ` + insuranceColumns + ` FROM tax_insurances WHERE id = $1`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	return scanInsurance(tx.QueryRow(ctx, q, id))
}

// List returns the policies visible to the caller (ownOnly: only the caller's).
func (Store) List(ctx context.Context, tx pgx.Tx, ownOnly bool) ([]port.Insurance, error) {
	rows, err := tx.Query(ctx, `SELECT `+insuranceColumns+` FROM tax_insurances
		WHERE NOT $1 OR owner_id = lh_user_id() ORDER BY insurer_norm, name, id`, ownOnly)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []port.Insurance
	for rows.Next() {
		in, err := scanInsurance(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, in)
	}
	return out, rows.Err()
}

// FindBySubscription returns the caller's policy detected from a subscription.
func (Store) FindBySubscription(ctx context.Context, tx pgx.Tx, subscriptionID uuid.UUID) (port.Insurance, error) {
	return scanInsurance(tx.QueryRow(ctx, `SELECT `+insuranceColumns+` FROM tax_insurances
		WHERE owner_id = lh_user_id() AND subscription_id = $1`, subscriptionID))
}

// FindByCreditor returns the caller's policy with this SEPA creditor id, mandate and
// insurer (one insurer may hold several policies under one creditor id).
func (Store) FindByCreditor(ctx context.Context, tx pgx.Tx, creditorID, mandateRef, insurerNorm string) (port.Insurance, error) {
	return scanInsurance(tx.QueryRow(ctx, `SELECT `+insuranceColumns+` FROM tax_insurances
		WHERE owner_id = lh_user_id() AND creditor_id = $1 AND coalesce(mandate_ref, '') = $2 AND insurer_norm = $3`,
		creditorID, mandateRef, insurerNorm))
}

// VisibleByInsurer returns the policies visible in scope (own or household) of an
// insurer: before a mail or document source creates a policy, the refresh attaches it to an
// existing one instead (no twins across spouses, §2.2).
func (Store) VisibleByInsurer(ctx context.Context, tx pgx.Tx, insurerNorm string) ([]port.Insurance, error) {
	rows, err := tx.Query(ctx, `SELECT `+insuranceColumns+` FROM tax_insurances
		WHERE insurer_norm = $1 AND status <> 'dismissed' ORDER BY (owner_id = lh_user_id()) DESC, created_at, id`, insurerNorm)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []port.Insurance
	for rows.Next() {
		in, err := scanInsurance(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, in)
	}
	return out, rows.Err()
}

func (Store) Delete(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	tag, err := tx.Exec(ctx, `DELETE FROM tax_insurances WHERE id = $1 AND owner_id = lh_user_id()`, id)
	if err == nil && tag.RowsAffected() == 0 {
		return taxport.ErrNotFound
	}
	return err
}

const insuranceYearColumns = `id, owner_id, visibility, insurance_id, year, paid_bookings_eur, bookings_count, refund_eur,
	estimated_eur, certified_eur, certified_basis_eur, certified_document_id, manual_eur, amount_source, amount_eur,
	updated_at`

func scanInsuranceYear(row pgx.Row) (port.InsuranceYear, error) {
	var y port.InsuranceYear
	var vis string
	err := row.Scan(&y.ID, &y.OwnerID, &vis, &y.InsuranceID, &y.Year, &y.PaidBookingsEUR, &y.BookingsCount, &y.RefundEUR,
		&y.EstimatedEUR, &y.CertifiedEUR, &y.CertifiedBasisEUR, &y.CertifiedDocumentID, &y.ManualEUR, &y.AmountSource,
		&y.AmountEUR, &y.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return port.InsuranceYear{}, taxport.ErrNotFound
	}
	y.Visibility = scope.Visibility(vis)
	return y, err
}

// UpsertYear stores what the refresh derives for a year (bookings, estimate, refund,
// certificate) and recomputes the amount used. A manual amount entered by a person stays.
func (Store) UpsertYear(ctx context.Context, tx pgx.Tx, s scope.Scope, y port.InsuranceYear) (port.InsuranceYear, error) {
	if cur, err := scanInsuranceYear(tx.QueryRow(ctx, `SELECT `+insuranceYearColumns+` FROM tax_insurance_years
		WHERE insurance_id = $1 AND year = $2 FOR UPDATE`, y.InsuranceID, y.Year)); err == nil {
		y.ID, y.ManualEUR = cur.ID, cur.ManualEUR
		if y.CertifiedEUR == nil {
			// A certificate entered by hand (or read earlier) stays until another replaces it.
			y.CertifiedEUR, y.CertifiedBasisEUR, y.CertifiedDocumentID = cur.CertifiedEUR, cur.CertifiedBasisEUR, cur.CertifiedDocumentID
		}
	} else if !errors.Is(err, taxport.ErrNotFound) {
		return port.InsuranceYear{}, err
	}
	y.ResolveAmount()
	if y.ID != uuid.Nil {
		return scanInsuranceYear(tx.QueryRow(ctx, `UPDATE tax_insurance_years SET visibility = $2, paid_bookings_eur = $3,
			bookings_count = $4, refund_eur = $5, estimated_eur = $6, certified_eur = $7, certified_basis_eur = $8,
			certified_document_id = $9, amount_source = $10, amount_eur = $11
			WHERE id = $1 RETURNING `+insuranceYearColumns,
			y.ID, string(y.Visibility), y.PaidBookingsEUR, y.BookingsCount, y.RefundEUR, y.EstimatedEUR, y.CertifiedEUR,
			y.CertifiedBasisEUR, y.CertifiedDocumentID, y.AmountSource, y.AmountEUR))
	}
	return scanInsuranceYear(tx.QueryRow(ctx, `INSERT INTO tax_insurance_years (owner_id, household_id, visibility,
		insurance_id, year, paid_bookings_eur, bookings_count, refund_eur, estimated_eur, certified_eur, certified_basis_eur,
		certified_document_id, manual_eur, amount_source, amount_eur)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15) RETURNING `+insuranceYearColumns,
		s.UserID, s.HouseholdID, string(y.Visibility), y.InsuranceID, y.Year, y.PaidBookingsEUR, y.BookingsCount,
		y.RefundEUR, y.EstimatedEUR, y.CertifiedEUR, y.CertifiedBasisEUR, y.CertifiedDocumentID, y.ManualEUR,
		y.AmountSource, y.AmountEUR))
}

// SetYearManual stores (or clears, nil) a person's amount for an existing year row and
// recomputes the amount used.
func (Store) SetYearManual(ctx context.Context, tx pgx.Tx, id uuid.UUID, manual *decimal.Decimal) (port.InsuranceYear, error) {
	y, err := scanInsuranceYear(tx.QueryRow(ctx, `SELECT `+insuranceYearColumns+` FROM tax_insurance_years WHERE id = $1 FOR UPDATE`, id))
	if err != nil {
		return port.InsuranceYear{}, err
	}
	y.ManualEUR = manual
	y.ResolveAmount()
	return scanInsuranceYear(tx.QueryRow(ctx, `UPDATE tax_insurance_years SET manual_eur = $2, amount_source = $3,
		amount_eur = $4 WHERE id = $1 RETURNING `+insuranceYearColumns, id, y.ManualEUR, y.AmountSource, y.AmountEUR))
}

// FindYear returns the visible year row of a policy.
func (Store) FindYear(ctx context.Context, tx pgx.Tx, insuranceID uuid.UUID, year int) (port.InsuranceYear, error) {
	return scanInsuranceYear(tx.QueryRow(ctx, `SELECT `+insuranceYearColumns+` FROM tax_insurance_years
		WHERE insurance_id = $1 AND year = $2`, insuranceID, year))
}

// SetYearCertificate stores (or clears, nil) a certified amount entered by a person with
// its document, and recomputes the amount used.
func (Store) SetYearCertificate(ctx context.Context, tx pgx.Tx, id uuid.UUID, cert, basis *decimal.Decimal, doc *uuid.UUID) (port.InsuranceYear, error) {
	y, err := scanInsuranceYear(tx.QueryRow(ctx, `SELECT `+insuranceYearColumns+` FROM tax_insurance_years WHERE id = $1 FOR UPDATE`, id))
	if err != nil {
		return port.InsuranceYear{}, err
	}
	y.CertifiedEUR, y.CertifiedBasisEUR, y.CertifiedDocumentID = cert, basis, doc
	y.ResolveAmount()
	return scanInsuranceYear(tx.QueryRow(ctx, `UPDATE tax_insurance_years SET certified_eur = $2, certified_basis_eur = $3,
		certified_document_id = $4, amount_source = $5, amount_eur = $6 WHERE id = $1 RETURNING `+insuranceYearColumns,
		id, y.CertifiedEUR, y.CertifiedBasisEUR, y.CertifiedDocumentID, y.AmountSource, y.AmountEUR))
}

// DeleteStaleBookings removes the caller's booking rows of a year that the refresh no
// longer wants (keep pairs a record with its policy).
func (Store) DeleteStaleBookings(ctx context.Context, tx pgx.Tx, year int, keep []taxport.EvidenceKey, ins []uuid.UUID) error {
	kinds := make([]string, len(keep))
	ids := make([]uuid.UUID, len(keep))
	for i, k := range keep {
		kinds[i], ids[i] = k.Kind, k.ID
	}
	_, err := tx.Exec(ctx, `DELETE FROM tax_insurance_bookings b WHERE b.owner_id = lh_user_id() AND b.year = $1
		AND NOT EXISTS (SELECT 1 FROM unnest($2::text[], $3::uuid[], $4::uuid[]) AS k(kind, id, ins)
		                WHERE k.kind = b.subject_kind AND k.id = b.subject_id AND k.ins = b.insurance_id)`,
		year, kinds, ids, nonNilIDs(ins))
	return err
}

// ListYears returns the visible year rows of a year (0 = all) for these policies (nil =
// all visible policies).
func (Store) ListYears(ctx context.Context, tx pgx.Tx, year int, insuranceIDs []uuid.UUID) ([]port.InsuranceYear, error) {
	rows, err := tx.Query(ctx, `SELECT `+insuranceYearColumns+` FROM tax_insurance_years
		WHERE ($1 = 0 OR year = $1) AND ($2::uuid[] IS NULL OR insurance_id = ANY($2))
		ORDER BY insurance_id, year`, year, insuranceIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []port.InsuranceYear
	for rows.Next() {
		y, err := scanInsuranceYear(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, y)
	}
	return out, rows.Err()
}

// UpsertBooking counts a record for a policy in the caller's scope. Counted (not
// evidence-only) portions of one record across all visible policies never exceed 1: the record
// is locked for the check, so two concurrent assignments cannot both pass (port.ErrPortionExceeded).
func (Store) UpsertBooking(ctx context.Context, tx pgx.Tx, s scope.Scope, b port.InsuranceBooking) (uuid.UUID, error) {
	if b.Portion.IsZero() {
		b.Portion = decimal.NewFromInt(1)
	}
	if !b.Portion.IsPositive() || b.Portion.GreaterThan(decimal.NewFromInt(1)) {
		return uuid.Nil, taxport.ErrInvalid
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('tax.insurance_booking:' || $1 || ':' || $2::text, 0))`,
		b.SubjectKind, b.SubjectID); err != nil {
		return uuid.Nil, err
	}
	if !b.EvidenceOnly {
		var other decimal.Decimal
		if err := tx.QueryRow(ctx, `SELECT coalesce(sum(portion), 0) FROM tax_insurance_bookings
			WHERE subject_kind = $1 AND subject_id = $2 AND NOT evidence_only
			  AND NOT (owner_id = lh_user_id() AND insurance_id = $3)`,
			b.SubjectKind, b.SubjectID, b.InsuranceID).Scan(&other); err != nil {
			return uuid.Nil, err
		}
		if other.Add(b.Portion).GreaterThan(decimal.NewFromInt(1)) {
			return uuid.Nil, port.ErrPortionExceeded
		}
	}
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO tax_insurance_bookings (owner_id, household_id, visibility, insurance_id,
		subject_kind, subject_id, year, portion, amount_eur, evidence_only)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		ON CONFLICT (owner_id, subject_kind, subject_id, insurance_id) DO UPDATE SET visibility = EXCLUDED.visibility,
			year = EXCLUDED.year, portion = EXCLUDED.portion, amount_eur = EXCLUDED.amount_eur,
			evidence_only = EXCLUDED.evidence_only
		RETURNING id`,
		s.UserID, s.HouseholdID, string(b.Visibility), b.InsuranceID, b.SubjectKind, b.SubjectID, b.Year, b.Portion,
		b.AmountEUR, b.EvidenceOnly).Scan(&id)
	return id, err
}

// DeleteBookingsExcept removes the caller's booking rows of a policy whose record is not
// in keep (the refresh no longer assigns them).
func (Store) DeleteBookingsExcept(ctx context.Context, tx pgx.Tx, insuranceID uuid.UUID, keep []taxport.EvidenceKey) error {
	kinds := make([]string, len(keep))
	ids := make([]uuid.UUID, len(keep))
	for i, k := range keep {
		kinds[i], ids[i] = k.Kind, k.ID
	}
	_, err := tx.Exec(ctx, `DELETE FROM tax_insurance_bookings b WHERE b.insurance_id = $1 AND b.owner_id = lh_user_id()
		AND NOT EXISTS (SELECT 1 FROM unnest($2::text[], $3::uuid[]) AS k(kind, id)
		                WHERE k.kind = b.subject_kind AND k.id = b.subject_id)`, insuranceID, kinds, ids)
	return err
}

// ListBookings returns the visible booking rows of a year (0 = all) for these policies
// (nil = all visible).
func (Store) ListBookings(ctx context.Context, tx pgx.Tx, year int, insuranceIDs []uuid.UUID) ([]port.InsuranceBooking, error) {
	rows, err := tx.Query(ctx, `SELECT id, owner_id, visibility, insurance_id, subject_kind, subject_id, year, portion,
		amount_eur, evidence_only FROM tax_insurance_bookings
		WHERE ($1 = 0 OR year = $1) AND ($2::uuid[] IS NULL OR insurance_id = ANY($2))
		ORDER BY insurance_id, year, subject_kind, subject_id`, year, insuranceIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []port.InsuranceBooking
	for rows.Next() {
		var b port.InsuranceBooking
		var vis string
		if err := rows.Scan(&b.ID, &b.OwnerID, &vis, &b.InsuranceID, &b.SubjectKind, &b.SubjectID, &b.Year, &b.Portion,
			&b.AmountEUR, &b.EvidenceOnly); err != nil {
			return nil, err
		}
		b.Visibility = scope.Visibility(vis)
		out = append(out, b)
	}
	return out, rows.Err()
}

// OwnCountedTransactions maps each of the caller's bank bookings already counted on one of the
// caller's policies (any year) to that policy. The refresh keeps a booking with the policy it was
// first counted on: finance may rename the counterparty later (merchant normalisation), and a new
// name must not start a twin policy.
func (Store) OwnCountedTransactions(ctx context.Context, tx pgx.Tx) (map[uuid.UUID]uuid.UUID, error) {
	rows, err := tx.Query(ctx, `SELECT b.subject_id, b.insurance_id FROM tax_insurance_bookings b
		JOIN tax_insurances i ON i.id = b.insurance_id
		WHERE b.owner_id = lh_user_id() AND i.owner_id = lh_user_id() AND b.subject_kind = 'transaction'
			AND NOT b.evidence_only
		ORDER BY b.year, b.created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uuid.UUID]uuid.UUID{}
	for rows.Next() {
		var sub, ins uuid.UUID
		if err := rows.Scan(&sub, &ins); err != nil {
			return nil, err
		}
		if _, ok := out[sub]; !ok {
			out[sub] = ins
		}
	}
	return out, rows.Err()
}

// GetDoc returns the cached insurance-document result of the caller's document and the
// version it was produced with; taxport.ErrNotFound when there is none.
func (Store) GetDoc(ctx context.Context, tx pgx.Tx, documentID uuid.UUID, into any) (int, error) {
	var raw []byte
	var version int
	err := tx.QueryRow(ctx, `SELECT result, version FROM tax_insurance_docs WHERE owner_id = lh_user_id() AND document_id = $1`,
		documentID).Scan(&raw, &version)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, taxport.ErrNotFound
	}
	if err != nil {
		return 0, err
	}
	return version, json.Unmarshal(raw, into)
}

// PutDoc caches the insurance-document result for the caller's document.
func (Store) PutDoc(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility, documentID uuid.UUID, version int, result any) error {
	raw, err := json.Marshal(result)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO tax_insurance_docs (owner_id, household_id, visibility, document_id, result, version)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (owner_id, document_id) DO UPDATE SET visibility = EXCLUDED.visibility, result = EXCLUDED.result,
			version = EXCLUDED.version`,
		s.UserID, s.HouseholdID, string(v), documentID, raw, version)
	return err
}

// LockRefresh serialises the owner's insurance refreshes for the rest of the transaction.
func (Store) LockRefresh(ctx context.Context, tx pgx.Tx, owner uuid.UUID) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('tax.insurances:' || $1::text, 0))`, owner)
	return err
}

// ConfirmDetected marks the caller's detected policy confirmed (its items were decided).
func (Store) ConfirmDetected(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	_, err := tx.Exec(ctx, `UPDATE tax_insurances SET status = 'confirmed'
				WHERE id = $1 AND status = 'detected' AND owner_id = lh_user_id()`, id)
	return err
}

// DocumentVisible reports whether the caller can open a document (RLS), for a certificate.
func (Store) DocumentVisible(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
	var ok bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM documents WHERE id = $1)`, id).Scan(&ok)
	return ok, err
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

func nonNilIDs(ids []uuid.UUID) []uuid.UUID {
	if ids == nil {
		return []uuid.UUID{}
	}
	return ids
}

// VisibleIDs are the policies among ids the caller sees.
func (Store) VisibleIDs(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) ([]uuid.UUID, error) {
	rows, err := tx.Query(ctx, `SELECT id FROM tax_insurances WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

// PoliciesOfType lists the policies of an ins_type the caller sees, dismissed and ended ones aside.
func (Store) PoliciesOfType(ctx context.Context, tx pgx.Tx, insType string) ([]port.HausratInsurance, error) {
	var out []port.HausratInsurance
	rows, err := tx.Query(ctx, `SELECT id, owner_id, visibility, insurer, name, COALESCE(policy_ref_tail, ''), subscription_id
			FROM tax_insurances WHERE ins_type = $1 AND status NOT IN ('dismissed', 'ended') ORDER BY created_at, id`, insType)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var h port.HausratInsurance
		var vis string
		if err := rows.Scan(&h.ID, &h.OwnerID, &vis, &h.Insurer, &h.Name, &h.PolicyRefTail, &h.SubscriptionID); err != nil {
			return nil, err
		}
		h.Visibility = scope.Visibility(vis)
		out = append(out, h)
	}
	return out, rows.Err()
}

// OwnPensionPolicies lists the caller's own policies of the three pension types (bav, riester,
// ruerup: those whose Versicherungsnehmer is the caller, or without one that the caller owns;
// dismissed ones aside) with the amount of their latest year up to currentYear.
func (Store) OwnPensionPolicies(ctx context.Context, tx pgx.Tx, currentYear int, bav, riester, ruerup string) ([]port.PensionPolicy, error) {
	var out []port.PensionPolicy
	rows, err := tx.Query(ctx, `SELECT i.id, i.ins_type, i.insurer, i.name,
				(SELECT y.amount_eur::text FROM tax_insurance_years y
				  WHERE y.insurance_id = i.id AND y.amount_eur > 0 AND y.year <= $1
				  ORDER BY (y.year = $1), y.year DESC LIMIT 1)
			FROM tax_insurances i
			WHERE i.ins_type IN ($2, $3, $4) AND i.status <> 'dismissed'
			  AND (i.policyholder_user_id = lh_user_id() OR (i.policyholder_user_id IS NULL AND i.owner_id = lh_user_id()))
			ORDER BY i.created_at, i.id`, currentYear, bav, riester, ruerup)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var p port.PensionPolicy
		var amount *string
		if err := rows.Scan(&p.ID, &p.Type, &p.Insurer, &p.Name, &amount); err != nil {
			return nil, err
		}
		if amount != nil {
			if v, err := decimal.NewFromString(*amount); err == nil {
				p.Yearly = &v
			}
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// DeleteDocumentBookings removes the caller's booking rows of a deleted document.
func (Store) DeleteDocumentBookings(ctx context.Context, tx pgx.Tx, doc uuid.UUID) error {
	_, err := tx.Exec(ctx, `DELETE FROM tax_insurance_bookings WHERE owner_id = lh_user_id()
		AND subject_kind = 'document' AND subject_id = $1`, doc)
	return err
}

// SourceVisibility moves the caller's booking rows of a mail extraction or document to v. On
// unshare, a household policy of the caller that was detected from that source (mail or document
// origin) goes private with its years; the owner shares it again by hand.
func (Store) SourceVisibility(ctx context.Context, tx pgx.Tx, kind string, id uuid.UUID, v scope.Visibility) error {
	rows, err := tx.Query(ctx, `UPDATE tax_insurance_bookings SET visibility = $3
		WHERE owner_id = lh_user_id() AND subject_kind = $1 AND subject_id = $2 AND visibility <> $3
		RETURNING insurance_id`, kind, id, string(v))
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil || len(ids) == 0 || v != scope.Private {
		return err
	}
	priv, err := tx.Query(ctx, `UPDATE tax_insurances SET visibility = 'private'
		WHERE id = ANY($1) AND owner_id = lh_user_id() AND visibility = 'household' AND origin IN ('mail', 'document')
		RETURNING id`, ids)
	if err != nil {
		return err
	}
	moved, err := pgx.CollectRows(priv, pgx.RowTo[uuid.UUID])
	if err != nil || len(moved) == 0 {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE tax_insurance_years SET visibility = 'private'
		WHERE insurance_id = ANY($1) AND owner_id = lh_user_id()`, moved)
	return err
}
