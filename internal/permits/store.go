package permits

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Every query runs in the caller's scope. Holders and trips are private (CHECK), so RLS alone hides the
// spouse's; documents are read with owner_id = lh_user_id() unless the spouse's shared items are wanted.

const holderColumns = `id, name, is_self, aliases, resident_since, blue_card_since, german_level, test_passed_on,
	livelihood_ok, rv_months_manual, rv_manual_through, ne_task_key, review_task_key`

type holderRow struct {
	Holder
	ReviewTaskKey string
}

func scanHolder(r pgx.Row) (holderRow, error) {
	var h holderRow
	var rv int16
	err := r.Scan(&h.ID, &h.Name, &h.IsSelf, &h.Aliases, &h.ResidentSince, &h.BlueCardSince, &h.GermanLevel, &h.TestPassedOn,
		&h.LivelihoodOK, &rv, &h.RVManualThrough, &h.NETaskKey, &h.ReviewTaskKey)
	h.RVMonthsManual = int(rv)
	h.ResidentSince, h.BlueCardSince = civilPtr(h.ResidentSince), civilPtr(h.BlueCardSince)
	h.TestPassedOn, h.RVManualThrough = civilPtr(h.TestPassedOn), civilPtr(h.RVManualThrough)
	if h.Aliases == nil {
		h.Aliases = []string{}
	}
	return h, err
}

// ensureSelf returns the member's own holder row, made on first use with their display name.
func ensureSelf(ctx context.Context, tx pgx.Tx, sc scope.Scope) (holderRow, error) {
	h, err := scanHolder(tx.QueryRow(ctx, `SELECT `+holderColumns+` FROM permit_holders WHERE owner_id = lh_user_id() AND is_self`))
	if !errors.Is(err, pgx.ErrNoRows) {
		return h, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO permit_holders (owner_id, household_id, is_self, name)
		SELECT $1, $2, true, left(COALESCE(display_name, ''), 120) FROM users WHERE id = $1
		ON CONFLICT (owner_id) WHERE is_self DO NOTHING`, sc.UserID, sc.HouseholdID)
	if err != nil {
		return holderRow{}, err
	}
	return scanHolder(tx.QueryRow(ctx, `SELECT `+holderColumns+` FROM permit_holders WHERE owner_id = lh_user_id() AND is_self`))
}

func listHolders(ctx context.Context, tx pgx.Tx) ([]holderRow, error) {
	rows, err := tx.Query(ctx, `SELECT `+holderColumns+` FROM permit_holders WHERE owner_id = lh_user_id()
		ORDER BY is_self DESC, created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []holderRow
	for rows.Next() {
		h, err := scanHolder(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

func getHolder(ctx context.Context, tx pgx.Tx, id uuid.UUID) (holderRow, error) {
	h, err := scanHolder(tx.QueryRow(ctx, `SELECT `+holderColumns+` FROM permit_holders WHERE id = $1 AND owner_id = lh_user_id()`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return holderRow{}, ErrNotFound
	}
	return h, err
}

func insertHolder(ctx context.Context, tx pgx.Tx, sc scope.Scope, in HolderInput, aliases []string) (uuid.UUID, error) {
	if aliases == nil {
		aliases = []string{}
	}
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO permit_holders (owner_id, household_id, name, aliases, resident_since, blue_card_since,
			german_level, test_passed_on, livelihood_ok, rv_months_manual, rv_manual_through)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11) RETURNING id`,
		sc.UserID, sc.HouseholdID, in.Name, aliases, in.ResidentSince, in.BlueCardSince, in.GermanLevel, in.TestPassedOn,
		in.LivelihoodOK, in.RVMonthsManual, in.RVManualThrough).Scan(&id)
	return id, err
}

func updateHolder(ctx context.Context, tx pgx.Tx, id uuid.UUID, in HolderInput) error {
	tag, err := tx.Exec(ctx, `UPDATE permit_holders SET name = $2, resident_since = $3, blue_card_since = $4, german_level = $5,
			test_passed_on = $6, livelihood_ok = $7, rv_months_manual = $8, rv_manual_through = $9
		WHERE id = $1 AND owner_id = lh_user_id()`,
		id, in.Name, in.ResidentSince, in.BlueCardSince, in.GermanLevel, in.TestPassedOn, in.LivelihoodOK, in.RVMonthsManual,
		in.RVManualThrough)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	_, err = tx.Exec(ctx, `UPDATE permit_documents SET holder_name = $2 WHERE holder_id = $1 AND owner_id = lh_user_id()
		AND holder_name IS DISTINCT FROM $2`, id, in.Name)
	return err
}

func setHolderName(ctx context.Context, tx pgx.Tx, id uuid.UUID, name string) error {
	if _, err := tx.Exec(ctx, `UPDATE permit_holders SET name = $2 WHERE id = $1 AND owner_id = lh_user_id()`, id, name); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE permit_documents SET holder_name = $2 WHERE holder_id = $1 AND owner_id = lh_user_id()`, id, name)
	return err
}

func addAlias(ctx context.Context, tx pgx.Tx, id uuid.UUID, alias string) error {
	_, err := tx.Exec(ctx, `UPDATE permit_holders SET aliases = array_append(aliases, $2)
		WHERE id = $1 AND owner_id = lh_user_id() AND NOT ($2 = ANY(aliases)) AND cardinality(aliases) < 20`, id, alias)
	return err
}

func setHolderTaskKeys(ctx context.Context, tx pgx.Tx, id uuid.UUID, ne, review string) error {
	_, err := tx.Exec(ctx, `UPDATE permit_holders SET ne_task_key = $2, review_task_key = $3 WHERE id = $1 AND owner_id = lh_user_id()`,
		id, ne, review)
	return err
}

func deleteHolder(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	tag, err := tx.Exec(ctx, `DELETE FROM permit_holders WHERE id = $1 AND owner_id = lh_user_id() AND NOT is_self`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

const documentColumns = `id, owner_id, visibility, holder_id, holder_name, holder_hint, kind, title, country, number_tail, issued_on,
	expires_on, title_valid_until, unlimited, legal_basis, document_id, source, COALESCE(doc_key, ''), status, notes, task_key, created_at`

func scanDocument(r pgx.Row) (Document, error) {
	var d Document
	var vis, kind string
	err := r.Scan(&d.ID, &d.OwnerID, &vis, &d.HolderID, &d.HolderName, &d.HolderHint, &kind, &d.Title, &d.Country, &d.NumberTail,
		&d.IssuedOn, &d.ExpiresOn, &d.TitleValidUntil, &d.Unlimited, &d.LegalBasis, &d.DocumentID, &d.Source, &d.DocKey, &d.Status,
		&d.Notes, &d.TaskKey, &d.CreatedAt)
	d.Visibility, d.Kind = scope.Visibility(vis), Kind(kind)
	d.IssuedOn, d.ExpiresOn, d.TitleValidUntil = civilPtr(d.IssuedOn), civilPtr(d.ExpiresOn), civilPtr(d.TitleValidUntil)
	return d, err
}

// listDocuments returns the caller's own documents (own) or the household items the spouse shared.
func listDocuments(ctx context.Context, tx pgx.Tx, own bool) ([]Document, error) {
	q := `SELECT ` + documentColumns + ` FROM permit_documents WHERE owner_id = lh_user_id() ORDER BY created_at, id`
	if !own {
		q = `SELECT ` + documentColumns + ` FROM permit_documents WHERE owner_id <> lh_user_id() AND visibility = 'household'
			AND status = 'confirmed' ORDER BY created_at, id`
	}
	rows, err := tx.Query(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Document
	for rows.Next() {
		d, err := scanDocument(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func getDocument(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Document, error) {
	d, err := scanDocument(tx.QueryRow(ctx, `SELECT `+documentColumns+` FROM permit_documents WHERE id = $1 AND owner_id = lh_user_id()`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Document{}, ErrNotFound
	}
	return d, err
}

func insertDocument(ctx context.Context, tx pgx.Tx, sc scope.Scope, in DocumentInput, holderName string) (uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO permit_documents (owner_id, household_id, holder_id, holder_name, kind, title, country,
			number_tail, issued_on, expires_on, title_valid_until, unlimited, legal_basis, document_id, source, notes)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, 'manual', $15) RETURNING id`,
		sc.UserID, sc.HouseholdID, in.HolderID, holderName, string(in.Kind), in.Title, in.Country, in.NumberTail, in.IssuedOn,
		in.ExpiresOn, in.TitleValidUntil, in.Unlimited, in.LegalBasis, in.DocumentID, in.Notes).Scan(&id)
	return id, err
}

// updateDocument replaces the editable fields; a proposal becomes confirmed.
func updateDocument(ctx context.Context, tx pgx.Tx, id uuid.UUID, in DocumentInput, holderName string) error {
	tag, err := tx.Exec(ctx, `UPDATE permit_documents SET holder_id = $2, holder_name = $3, kind = $4, title = $5, country = $6,
			number_tail = $7, issued_on = $8, expires_on = $9, title_valid_until = $10, unlimited = $11, legal_basis = $12,
			document_id = $13, notes = $14, status = 'confirmed'
		WHERE id = $1 AND owner_id = lh_user_id()`,
		id, in.HolderID, holderName, string(in.Kind), in.Title, in.Country, in.NumberTail, in.IssuedOn, in.ExpiresOn,
		in.TitleValidUntil, in.Unlimited, in.LegalBasis, in.DocumentID, in.Notes)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// insertProposal stores a candidate read from a document unless its key is known (any status).
func insertProposal(ctx context.Context, tx pgx.Tx, sc scope.Scope, c Candidate, doc uuid.UUID, holder *holderRow) (bool, error) {
	var hid *uuid.UUID
	name := ""
	if holder != nil {
		hid, name = &holder.ID, holder.Name
	}
	tag, err := tx.Exec(ctx, `INSERT INTO permit_documents (owner_id, household_id, holder_id, holder_name, holder_hint, kind, title,
			country, issued_on, expires_on, title_valid_until, unlimited, legal_basis, document_id, source, doc_key, status)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, 'document', $15, 'proposed')
		ON CONFLICT (owner_id, doc_key) WHERE doc_key IS NOT NULL DO NOTHING`,
		sc.UserID, sc.HouseholdID, hid, name, truncate(c.HolderHint, 120), string(c.Kind), truncate(c.Title, 200), c.Country,
		c.IssuedOn, c.ExpiresOn, c.TitleValidUntil, c.Unlimited, truncate(c.LegalBasis, 80), doc, c.Key(doc))
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func assignProposal(ctx context.Context, tx pgx.Tx, id uuid.UUID, h holderRow, confirm bool) error {
	status := StatusProposed
	if confirm {
		status = StatusConfirmed
	}
	_, err := tx.Exec(ctx, `UPDATE permit_documents SET holder_id = $2, holder_name = $3, status = $4
		WHERE id = $1 AND owner_id = lh_user_id()`, id, h.ID, h.Name, status)
	return err
}

func setDocumentStatus(ctx context.Context, tx pgx.Tx, id uuid.UUID, status string) error {
	_, err := tx.Exec(ctx, `UPDATE permit_documents SET status = $2,
			visibility = CASE WHEN $2 = 'dismissed' THEN 'private' ELSE visibility END
		WHERE id = $1 AND owner_id = lh_user_id()`, id, status)
	return err
}

func setDocumentVisibility(ctx context.Context, tx pgx.Tx, id uuid.UUID, v scope.Visibility) error {
	_, err := tx.Exec(ctx, `UPDATE permit_documents SET visibility = $2 WHERE id = $1 AND owner_id = lh_user_id()`, id, string(v))
	return err
}

func setDocumentTaskKey(ctx context.Context, tx pgx.Tx, id uuid.UUID, key string) error {
	_, err := tx.Exec(ctx, `UPDATE permit_documents SET task_key = $2 WHERE id = $1 AND owner_id = lh_user_id()`, id, key)
	return err
}

func deleteDocument(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	_, err := tx.Exec(ctx, `DELETE FROM permit_documents WHERE id = $1 AND owner_id = lh_user_id()`, id)
	return err
}

const tripColumns = `id, holder_id, left_on, returned_on, destination, source, COALESCE(calendar_ref, ''), status, task_key`

func scanTrip(r pgx.Row) (Trip, error) {
	var t Trip
	err := r.Scan(&t.ID, &t.HolderID, &t.LeftOn, &t.ReturnedOn, &t.Destination, &t.Source, &t.CalendarRef, &t.Status, &t.TaskKey)
	t.LeftOn, t.ReturnedOn = civil(t.LeftOn), civilPtr(t.ReturnedOn)
	return t, err
}

func listTrips(ctx context.Context, tx pgx.Tx) ([]Trip, error) {
	rows, err := tx.Query(ctx, `SELECT `+tripColumns+` FROM permit_trips WHERE owner_id = lh_user_id() ORDER BY left_on DESC, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Trip
	for rows.Next() {
		t, err := scanTrip(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func getTrip(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Trip, error) {
	t, err := scanTrip(tx.QueryRow(ctx, `SELECT `+tripColumns+` FROM permit_trips WHERE id = $1 AND owner_id = lh_user_id()`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Trip{}, ErrNotFound
	}
	return t, err
}

func insertTrip(ctx context.Context, tx pgx.Tx, sc scope.Scope, in TripInput) (uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO permit_trips (owner_id, household_id, holder_id, left_on, returned_on, destination, source)
		VALUES ($1, $2, $3, $4, $5, $6, 'manual') RETURNING id`,
		sc.UserID, sc.HouseholdID, in.HolderID, in.LeftOn, in.ReturnedOn, in.Destination).Scan(&id)
	return id, err
}

func updateTrip(ctx context.Context, tx pgx.Tx, id uuid.UUID, in TripInput) error {
	tag, err := tx.Exec(ctx, `UPDATE permit_trips SET holder_id = $2, left_on = $3, returned_on = $4, destination = $5,
			status = 'confirmed' WHERE id = $1 AND owner_id = lh_user_id()`, id, in.HolderID, in.LeftOn, in.ReturnedOn, in.Destination)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func insertTripProposal(ctx context.Context, tx pgx.Tx, sc scope.Scope, holder uuid.UUID, p TripProposal) (bool, error) {
	tag, err := tx.Exec(ctx, `INSERT INTO permit_trips (owner_id, household_id, holder_id, left_on, returned_on, destination, source,
			calendar_ref, status)
		VALUES ($1, $2, $3, $4, $5, $6, 'calendar', $7, 'proposed')
		ON CONFLICT (owner_id, calendar_ref) WHERE calendar_ref IS NOT NULL DO NOTHING`,
		sc.UserID, sc.HouseholdID, holder, p.LeftOn, p.ReturnedOn, truncate(p.Destination, 120), p.Ref)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// updateTripProposal follows a still undecided proposal to its calendar events (a return added later).
func updateTripProposal(ctx context.Context, tx pgx.Tx, p TripProposal) error {
	_, err := tx.Exec(ctx, `UPDATE permit_trips SET left_on = $2, returned_on = $3, destination = $4
		WHERE owner_id = lh_user_id() AND calendar_ref = $1 AND status = 'proposed'
		  AND (left_on, returned_on, destination) IS DISTINCT FROM ($2, $3, $4)`,
		p.Ref, p.LeftOn, p.ReturnedOn, truncate(p.Destination, 120))
	return err
}

// dropTripProposals removes undecided calendar proposals whose events are gone.
func dropTripProposals(ctx context.Context, tx pgx.Tx, keep []string, from time.Time) (int, error) {
	tag, err := tx.Exec(ctx, `DELETE FROM permit_trips WHERE owner_id = lh_user_id() AND source = 'calendar' AND status = 'proposed'
		AND left_on >= $2 AND NOT (calendar_ref = ANY($1))`, keep, from)
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

func setTripStatus(ctx context.Context, tx pgx.Tx, id uuid.UUID, status string) error {
	_, err := tx.Exec(ctx, `UPDATE permit_trips SET status = $2 WHERE id = $1 AND owner_id = lh_user_id()`, id, status)
	return err
}

func setTripTaskKey(ctx context.Context, tx pgx.Tx, id uuid.UUID, key string) error {
	_, err := tx.Exec(ctx, `UPDATE permit_trips SET task_key = $2 WHERE id = $1 AND owner_id = lh_user_id()`, id, key)
	return err
}

func deleteTrip(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	_, err := tx.Exec(ctx, `DELETE FROM permit_trips WHERE id = $1 AND owner_id = lh_user_id()`, id)
	return err
}

func userLocale(ctx context.Context, tx pgx.Tx) (string, error) {
	var l string
	err := tx.QueryRow(ctx, `SELECT locale FROM users WHERE id = lh_user_id()`).Scan(&l)
	if l != "ru" {
		l = "en"
	}
	return l, err
}
