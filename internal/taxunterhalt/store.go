package taxunterhalt

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	taxport "github.com/siriusfreak/lifeholder/internal/tax/port"
	"github.com/siriusfreak/lifeholder/internal/taxunterhalt/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Store is the SQL of the Unterhalt register (port.Store).
type Store struct{}

var _ port.Store = Store{}

// SQL of the Unterhalt register and the donation candidates. Every statement runs in the caller's
// scope: RLS shows the owner their own private rows and nothing of the spouse's.

const recipientColumns = `id, owner_id, household_id, match_key, label, COALESCE(iban_country, ''), COALESCE(iban_tail, ''),
	COALESCE(service, ''), status, relation, COALESCE(country, ''), COALESCE(laendergruppe, 0), COALESCE(birth_year, 0),
	exemption, kindergeld, assets_ok, household_group, COALESCE(household_size, 0), created_at, updated_at`

func scanRecipient(row pgx.Row) (port.UnterhaltRecipient, error) {
	var r port.UnterhaltRecipient
	var rel, ex string
	err := row.Scan(&r.ID, &r.OwnerID, &r.HouseholdID, &r.MatchKey, &r.Label, &r.IBANCountry, &r.IBANTail, &r.Service,
		&r.Status, &rel, &r.Country, &r.Laendergruppe, &r.BirthYear, &ex, &r.Kindergeld, &r.AssetsOK, &r.HouseholdGroup,
		&r.HouseholdSize, &r.CreatedAt, &r.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, taxport.ErrNotFound
	}
	r.Relation, r.Exemption = port.Relation(rel), port.Exemption(ex)
	return r, err
}

// ListRecipients returns the caller's recipients (only the owner's rows exist for them).
func (st Store) ListRecipients(ctx context.Context, tx pgx.Tx) ([]port.UnterhaltRecipient, error) {
	rows, err := tx.Query(ctx, `SELECT `+recipientColumns+` FROM tax_unterhalt_recipients
		WHERE owner_id = lh_user_id() ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []port.UnterhaltRecipient
	for rows.Next() {
		r, err := scanRecipient(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (st Store) GetRecipient(ctx context.Context, tx pgx.Tx, id uuid.UUID) (port.UnterhaltRecipient, error) {
	return scanRecipient(tx.QueryRow(ctx, `SELECT `+recipientColumns+` FROM tax_unterhalt_recipients
		WHERE id = $1 AND owner_id = lh_user_id() FOR UPDATE`, id))
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nullIfZero(n int) any {
	if n == 0 {
		return nil
	}
	return n
}

// UpsertRecipientCandidate records a detected recipient once per match key; a known one keeps what
// the owner decided (the label follows the latest booking only while it is a candidate).
func (st Store) UpsertRecipientCandidate(ctx context.Context, tx pgx.Tx, sc scope.Scope, r port.UnterhaltRecipient) (uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO tax_unterhalt_recipients (owner_id, household_id, match_key, label, iban_country,
			iban_tail, service, country)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		ON CONFLICT (owner_id, match_key) DO UPDATE SET label = CASE WHEN tax_unterhalt_recipients.status = 'candidate'
			THEN EXCLUDED.label ELSE tax_unterhalt_recipients.label END
		RETURNING id`, sc.UserID, sc.HouseholdID, r.MatchKey, r.Label, nullIfEmpty(r.IBANCountry), nullIfEmpty(r.IBANTail),
		nullIfEmpty(r.Service), nullIfEmpty(r.Country)).Scan(&id)
	return id, err
}

// InsertManualRecipient adds a person by hand (confirmed).
func (st Store) InsertManualRecipient(ctx context.Context, tx pgx.Tx, sc scope.Scope, label string) (uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO tax_unterhalt_recipients (owner_id, household_id, match_key, label, status)
		VALUES ($1, $2, 'manual:' || gen_random_uuid()::text, $3, 'confirmed') RETURNING id`,
		sc.UserID, sc.HouseholdID, label).Scan(&id)
	return id, err
}

func (st Store) UpdateRecipient(ctx context.Context, tx pgx.Tx, r port.UnterhaltRecipient) error {
	tag, err := tx.Exec(ctx, `UPDATE tax_unterhalt_recipients SET label = $2, status = $3, relation = $4, country = $5,
			laendergruppe = $6, birth_year = $7, exemption = $8, kindergeld = $9, assets_ok = $10, household_group = $11,
			household_size = $12
		WHERE id = $1 AND owner_id = lh_user_id()`, r.ID, r.Label, r.Status, string(r.Relation), nullIfEmpty(r.Country),
		nullIfZero(r.Laendergruppe), nullIfZero(r.BirthYear), string(r.Exemption), r.Kindergeld, r.AssetsOK, r.HouseholdGroup,
		nullIfZero(r.HouseholdSize))
	if err == nil && tag.RowsAffected() == 0 {
		return taxport.ErrNotFound
	}
	return err
}

func (st Store) DeleteRecipient(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	tag, err := tx.Exec(ctx, `DELETE FROM tax_unterhalt_recipients WHERE id = $1 AND owner_id = lh_user_id()`, id)
	if err == nil && tag.RowsAffected() == 0 {
		return taxport.ErrNotFound
	}
	return err
}

const unterhaltYearColumns = `id, recipient_id, year, income_eur, income_kind, kv_pv_eur, co_payers_eur, erklaerung,
	erklaerung_doc_id, proof, beduerftig, erwerb_proof, accepted_item_id`

func scanUnterhaltYear(row pgx.Row) (port.UnterhaltYear, error) {
	var y port.UnterhaltYear
	var kind string
	err := row.Scan(&y.ID, &y.RecipientID, &y.Year, &y.IncomeEUR, &kind, &y.KVPVEUR, &y.CoPayersEUR, &y.Erklaerung,
		&y.ErklaerungDoc, &y.Proof, &y.Beduerftig, &y.ErwerbProof, &y.AcceptedItemID)
	if errors.Is(err, pgx.ErrNoRows) {
		return y, taxport.ErrNotFound
	}
	y.IncomeKind = port.IncomeKind(kind)
	return y, err
}

// ListYears returns the caller's year rows of year by recipient.
func (st Store) ListYears(ctx context.Context, tx pgx.Tx, year int) ([]port.UnterhaltYear, error) {
	rows, err := tx.Query(ctx, `SELECT `+unterhaltYearColumns+` FROM tax_unterhalt_years
		WHERE owner_id = lh_user_id() AND year = $1 ORDER BY recipient_id`, year)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []port.UnterhaltYear
	for rows.Next() {
		y, err := scanUnterhaltYear(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, y)
	}
	return out, rows.Err()
}

func (st Store) GetYear(ctx context.Context, tx pgx.Tx, recipient uuid.UUID, year int) (port.UnterhaltYear, error) {
	y, err := scanUnterhaltYear(tx.QueryRow(ctx, `SELECT `+unterhaltYearColumns+` FROM tax_unterhalt_years
		WHERE owner_id = lh_user_id() AND recipient_id = $1 AND year = $2`, recipient, year))
	if errors.Is(err, taxport.ErrNotFound) {
		return port.UnterhaltYear{RecipientID: recipient, Year: year}, nil
	}
	return y, err
}

// PutYear stores the whole year row (insert or replace).
func (st Store) PutYear(ctx context.Context, tx pgx.Tx, sc scope.Scope, y port.UnterhaltYear) error {
	_, err := tx.Exec(ctx, `INSERT INTO tax_unterhalt_years (owner_id, household_id, recipient_id, year, income_eur,
			income_kind, kv_pv_eur, co_payers_eur, erklaerung, erklaerung_doc_id, proof, beduerftig, erwerb_proof, accepted_item_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
		ON CONFLICT (owner_id, recipient_id, year) DO UPDATE SET income_eur = EXCLUDED.income_eur,
			income_kind = EXCLUDED.income_kind, kv_pv_eur = EXCLUDED.kv_pv_eur, co_payers_eur = EXCLUDED.co_payers_eur,
			erklaerung = EXCLUDED.erklaerung, erklaerung_doc_id = EXCLUDED.erklaerung_doc_id, proof = EXCLUDED.proof,
			beduerftig = EXCLUDED.beduerftig, erwerb_proof = EXCLUDED.erwerb_proof, accepted_item_id = EXCLUDED.accepted_item_id`,
		sc.UserID, sc.HouseholdID, y.RecipientID, y.Year, y.IncomeEUR, string(y.IncomeKind), y.KVPVEUR, y.CoPayersEUR,
		y.Erklaerung, y.ErklaerungDoc, y.Proof, y.Beduerftig, y.ErwerbProof, y.AcceptedItemID)
	return err
}

const unterhaltPaymentColumns = `id, recipient_id, transaction_id, booking_date, amount_eur, channel, excluded, source`

func scanUnterhaltPayment(row pgx.Row) (port.UnterhaltPayment, error) {
	var p port.UnterhaltPayment
	err := row.Scan(&p.ID, &p.RecipientID, &p.TransactionID, &p.BookingDate, &p.AmountEUR, &p.Channel, &p.Excluded, &p.Source)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, taxport.ErrNotFound
	}
	return p, err
}

// ListPayments returns the caller's payments booked in [from, to].
func (st Store) ListPayments(ctx context.Context, tx pgx.Tx, from, to time.Time) ([]port.UnterhaltPayment, error) {
	rows, err := tx.Query(ctx, `SELECT `+unterhaltPaymentColumns+` FROM tax_unterhalt_payments
		WHERE owner_id = lh_user_id() AND booking_date BETWEEN $1 AND $2 ORDER BY booking_date, id`, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []port.UnterhaltPayment
	for rows.Next() {
		p, err := scanUnterhaltPayment(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (st Store) GetPayment(ctx context.Context, tx pgx.Tx, id uuid.UUID) (port.UnterhaltPayment, error) {
	return scanUnterhaltPayment(tx.QueryRow(ctx, `SELECT `+unterhaltPaymentColumns+` FROM tax_unterhalt_payments
		WHERE id = $1 AND owner_id = lh_user_id() FOR UPDATE`, id))
}

// UpsertDetectedPayment records a detected transfer; the owner's exclusion and channel stay.
func (st Store) UpsertDetectedPayment(ctx context.Context, tx pgx.Tx, sc scope.Scope, p port.UnterhaltPayment) error {
	_, err := tx.Exec(ctx, `INSERT INTO tax_unterhalt_payments (owner_id, household_id, recipient_id, transaction_id,
			booking_date, amount_eur, channel, source)
		VALUES ($1, $2, $3, $4, $5, $6, $7, 'detected')
		ON CONFLICT (owner_id, transaction_id) WHERE transaction_id IS NOT NULL
		DO UPDATE SET booking_date = EXCLUDED.booking_date, amount_eur = EXCLUDED.amount_eur`,
		sc.UserID, sc.HouseholdID, p.RecipientID, p.TransactionID, p.BookingDate, p.AmountEUR, p.Channel)
	return err
}

// PruneDetectedPayments drops detected payments in [from, to] whose booking is no longer a hit
// (deleted, recategorised as an own transfer, booked elsewhere).
func (st Store) PruneDetectedPayments(ctx context.Context, tx pgx.Tx, from, to time.Time, keep []uuid.UUID) (int64, error) {
	tag, err := tx.Exec(ctx, `DELETE FROM tax_unterhalt_payments WHERE owner_id = lh_user_id() AND source = 'detected'
		AND booking_date BETWEEN $1 AND $2 AND NOT (transaction_id = ANY($3))`, from, to, keep)
	return tag.RowsAffected(), err
}

func (st Store) InsertManualPayment(ctx context.Context, tx pgx.Tx, sc scope.Scope, p port.UnterhaltPayment) (uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO tax_unterhalt_payments (owner_id, household_id, recipient_id, booking_date,
			amount_eur, channel, source)
		VALUES ($1, $2, $3, $4, $5, $6, 'manual') RETURNING id`,
		sc.UserID, sc.HouseholdID, p.RecipientID, p.BookingDate, p.AmountEUR, p.Channel).Scan(&id)
	return id, err
}

func (st Store) UpdatePayment(ctx context.Context, tx pgx.Tx, p port.UnterhaltPayment) error {
	_, err := tx.Exec(ctx, `UPDATE tax_unterhalt_payments SET recipient_id = $2, channel = $3, excluded = $4
		WHERE id = $1 AND owner_id = lh_user_id()`, p.ID, p.RecipientID, p.Channel, p.Excluded)
	return err
}

func (st Store) DeleteManualPayment(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	tag, err := tx.Exec(ctx, `DELETE FROM tax_unterhalt_payments WHERE id = $1 AND owner_id = lh_user_id() AND source = 'manual'`, id)
	if err == nil && tag.RowsAffected() == 0 {
		return taxport.ErrNotFound
	}
	return err
}

func (Store) GetSettings(ctx context.Context, tx pgx.Tx, year int) (port.UnterhaltSettings, error) {
	st := port.UnterhaltSettings{Year: year}
	err := tx.QueryRow(ctx, `SELECT net_income_eur, children FROM tax_unterhalt_settings
		WHERE owner_id = lh_user_id() AND year = $1`, year).Scan(&st.NetIncomeEUR, &st.Children)
	if errors.Is(err, pgx.ErrNoRows) {
		return st, nil
	}
	return st, err
}

func (Store) PutSettings(ctx context.Context, tx pgx.Tx, sc scope.Scope, st port.UnterhaltSettings) error {
	_, err := tx.Exec(ctx, `INSERT INTO tax_unterhalt_settings (owner_id, household_id, year, net_income_eur, children)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (owner_id, year) DO UPDATE SET net_income_eur = EXCLUDED.net_income_eur, children = EXCLUDED.children`,
		sc.UserID, sc.HouseholdID, st.Year, st.NetIncomeEUR, st.Children)
	return err
}

const donationColumns = `id, owner_id, visibility, transaction_id, booking_date, amount_eur, payee, reason, status`

func scanDonation(row pgx.Row) (port.Donation, error) {
	var d port.Donation
	var vis string
	err := row.Scan(&d.ID, &d.OwnerID, &vis, &d.TransactionID, &d.BookingDate, &d.AmountEUR, &d.Payee, &d.Reason, &d.Status)
	if errors.Is(err, pgx.ErrNoRows) {
		return d, taxport.ErrNotFound
	}
	d.Visibility = scope.Visibility(vis)
	return d, err
}

// ListDonations returns the donation candidates booked in [from, to] the caller sees (own, and the
// spouse's on a shared account).
func (st Store) ListDonations(ctx context.Context, tx pgx.Tx, from, to time.Time) ([]port.Donation, error) {
	rows, err := tx.Query(ctx, `SELECT `+donationColumns+` FROM tax_donations
		WHERE booking_date BETWEEN $1 AND $2 ORDER BY booking_date, id`, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []port.Donation
	for rows.Next() {
		d, err := scanDonation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// UpsertDonation records a detected donation; a dismissal stays.
func (st Store) UpsertDonation(ctx context.Context, tx pgx.Tx, sc scope.Scope, d port.Donation, ibanHash string) error {
	_, err := tx.Exec(ctx, `INSERT INTO tax_donations (owner_id, household_id, visibility, transaction_id, booking_date,
			amount_eur, payee, iban_hash, reason)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		ON CONFLICT (owner_id, transaction_id) DO UPDATE SET visibility = EXCLUDED.visibility,
			booking_date = EXCLUDED.booking_date, amount_eur = EXCLUDED.amount_eur, payee = EXCLUDED.payee,
			iban_hash = EXCLUDED.iban_hash, reason = EXCLUDED.reason`,
		sc.UserID, sc.HouseholdID, string(d.Visibility), d.TransactionID, d.BookingDate, d.AmountEUR, d.Payee,
		nullIfEmpty(ibanHash), d.Reason)
	return err
}

func (st Store) PruneDonations(ctx context.Context, tx pgx.Tx, from, to time.Time, keep []uuid.UUID) error {
	_, err := tx.Exec(ctx, `DELETE FROM tax_donations WHERE owner_id = lh_user_id() AND status = 'detected'
		AND booking_date BETWEEN $1 AND $2 AND NOT (transaction_id = ANY($3))`, from, to, keep)
	return err
}

func (st Store) SetDonationStatus(ctx context.Context, tx pgx.Tx, id uuid.UUID, status string) (port.Donation, error) {
	d, err := scanDonation(tx.QueryRow(ctx, `UPDATE tax_donations SET status = $2 WHERE id = $1 AND owner_id = lh_user_id()
		RETURNING `+donationColumns, id, status))
	return d, err
}

// Facts reads the caller's register for a snapshot of year.
func (st Store) Facts(ctx context.Context, tx pgx.Tx, year int) (port.UnterhaltFacts, error) {
	var f port.UnterhaltFacts
	var err error
	if f.Recipients, err = st.ListRecipients(ctx, tx); err != nil {
		return f, err
	}
	if f.Years, err = st.ListYears(ctx, tx, year); err != nil {
		return f, err
	}
	from, to := port.YearBounds(year)
	if f.Payments, err = st.ListPayments(ctx, tx, from, to); err != nil {
		return f, err
	}
	if f.Settings, err = st.GetSettings(ctx, tx, year); err != nil {
		return f, err
	}
	f.Donations, err = st.ListDonations(ctx, tx, from, to)
	return f, err
}

// LockRefresh serialises the owner's refreshes for the rest of the transaction.
func (Store) LockRefresh(ctx context.Context, tx pgx.Tx, owner uuid.UUID) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('tax.unterhalt:' || $1::text, 0))`, owner)
	return err
}

// AcceptedItems are the accepted items a recipient's year rows point at (all years).
func (Store) AcceptedItems(ctx context.Context, tx pgx.Tx, recipient uuid.UUID) ([]port.AcceptedItem, error) {
	rows, err := tx.Query(ctx, `SELECT DISTINCT accepted_item_id, year FROM tax_unterhalt_years
		WHERE owner_id = lh_user_id() AND recipient_id = $1 AND accepted_item_id IS NOT NULL`, recipient)
	if err != nil {
		return nil, err
	}
	var list []port.AcceptedItem
	for rows.Next() {
		var a port.AcceptedItem
		if err := rows.Scan(&a.Item, &a.Year); err != nil {
			rows.Close()
			return nil, err
		}
		list = append(list, a)
	}
	rows.Close()
	return list, rows.Err()
}

// ClearAccepted unlinks every year row of the caller from an accepted item.
func (Store) ClearAccepted(ctx context.Context, tx pgx.Tx, item uuid.UUID) error {
	_, err := tx.Exec(ctx, `UPDATE tax_unterhalt_years SET accepted_item_id = NULL
			WHERE owner_id = lh_user_id() AND accepted_item_id = $1`, item)
	return err
}

// DocumentVisible reports whether the caller can open a document (RLS).
func (Store) DocumentVisible(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
	var ok bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM documents WHERE id = $1)`, id).Scan(&ok)
	return ok, err
}

// PrivatiseDonations makes the caller's donations of these bookings private.
func (Store) PrivatiseDonations(ctx context.Context, tx pgx.Tx, transactionIDs []uuid.UUID) error {
	_, err := tx.Exec(ctx, `UPDATE tax_donations SET visibility = 'private'
		WHERE owner_id = lh_user_id() AND transaction_id = ANY($1) AND visibility <> 'private'`, transactionIDs)
	return err
}

// DeleteDonations removes the caller's donations of these bookings.
func (Store) DeleteDonations(ctx context.Context, tx pgx.Tx, transactionIDs []uuid.UUID) error {
	_, err := tx.Exec(ctx, `DELETE FROM tax_donations WHERE owner_id = lh_user_id() AND transaction_id = ANY($1)`, transactionIDs)
	return err
}
