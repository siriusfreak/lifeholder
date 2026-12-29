package taxextras

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	taxport "github.com/siriusfreak/lifeholder/internal/tax/port"
	"github.com/siriusfreak/lifeholder/internal/taxextras/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Store is the SQL of the Nebenkosten statements (tax_nebenkosten) and the care entries
// (tax_medical_care) (port.Store). Every statement runs in the caller's scope.
type Store struct{}

var _ port.Store = Store{}

const nkColumns = `id, owner_id, visibility, document_id, title, landlord, issued_on, received_on, received_manual,
	period_from, period_to, balance, advances, has_certificate, lines, allocation, updated_at`

func scanNK(row pgx.Row) (port.NKStatement, error) {
	var st port.NKStatement
	var vis, alloc string
	var lines []byte
	err := row.Scan(&st.ID, &st.OwnerID, &vis, &st.DocumentID, &st.Title, &st.Landlord, &st.IssuedOn, &st.ReceivedOn,
		&st.ReceivedManual, &st.PeriodFrom, &st.PeriodTo, &st.Balance, &st.Advances, &st.HasCertificate, &lines, &alloc,
		&st.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return st, taxport.ErrNotFound
	}
	if err != nil {
		return st, err
	}
	st.Visibility, st.Allocation = scope.Visibility(vis), port.NKAllocation(alloc)
	if err := json.Unmarshal(lines, &st.Lines); err != nil {
		return st, fmt.Errorf("tax: nebenkosten lines of %s: %w", st.ID, err)
	}
	for _, t := range []**time.Time{&st.IssuedOn, &st.ReceivedOn, &st.ReceivedManual, &st.PeriodFrom, &st.PeriodTo} {
		if *t != nil {
			d := time.Date((*t).Year(), (*t).Month(), (*t).Day(), 0, 0, 0, 0, time.UTC)
			*t = &d
		}
	}
	return st, nil
}

// ListStatements returns the statements the caller sees, oldest first.
func (Store) ListStatements(ctx context.Context, tx pgx.Tx) ([]port.NKStatement, error) {
	rows, err := tx.Query(ctx, `SELECT `+nkColumns+` FROM tax_nebenkosten
		ORDER BY COALESCE(period_to, issued_on, received_on), created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []port.NKStatement
	for rows.Next() {
		st, err := scanNK(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, rows.Err()
}

// GetStatement reads one visible statement.
func (Store) GetStatement(ctx context.Context, tx pgx.Tx, id uuid.UUID) (port.NKStatement, error) {
	return scanNK(tx.QueryRow(ctx, `SELECT `+nkColumns+` FROM tax_nebenkosten WHERE id = $1`, id))
}

// nkDay turns a time into a date argument (nil stays NULL).
func nkDay(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.Format(time.DateOnly)
}

// UpsertStatement stores a parsed document for its owner; the person's choices (allocation, Zugang)
// stay. changed reports an insert or a change of what the rules read.
func (Store) UpsertStatement(ctx context.Context, tx pgx.Tx, sc scope.Scope, d port.NKUpsert, p port.NKParsed) (bool, error) {
	lines := p.Lines
	if lines == nil {
		lines = []port.NKLine{}
	}
	js, err := json.Marshal(lines)
	if err != nil {
		return false, err
	}
	received := d.CreatedAt
	tag, err := tx.Exec(ctx, `INSERT INTO tax_nebenkosten (owner_id, household_id, visibility, document_id, title, landlord,
			issued_on, received_on, period_from, period_to, balance, advances, has_certificate, lines, parser_version)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)
		ON CONFLICT (owner_id, document_id) DO UPDATE SET visibility = EXCLUDED.visibility, title = EXCLUDED.title,
			landlord = EXCLUDED.landlord, issued_on = EXCLUDED.issued_on, received_on = EXCLUDED.received_on,
			period_from = EXCLUDED.period_from, period_to = EXCLUDED.period_to, balance = EXCLUDED.balance,
			advances = EXCLUDED.advances, has_certificate = EXCLUDED.has_certificate, lines = EXCLUDED.lines,
			parser_version = EXCLUDED.parser_version
		WHERE (tax_nebenkosten.visibility, tax_nebenkosten.title, tax_nebenkosten.landlord, tax_nebenkosten.issued_on,
			tax_nebenkosten.received_on, tax_nebenkosten.period_from, tax_nebenkosten.period_to, tax_nebenkosten.balance,
			tax_nebenkosten.advances, tax_nebenkosten.has_certificate, tax_nebenkosten.lines, tax_nebenkosten.parser_version)
			IS DISTINCT FROM (EXCLUDED.visibility, EXCLUDED.title, EXCLUDED.landlord, EXCLUDED.issued_on, EXCLUDED.received_on,
			EXCLUDED.period_from, EXCLUDED.period_to, EXCLUDED.balance, EXCLUDED.advances, EXCLUDED.has_certificate,
			EXCLUDED.lines, EXCLUDED.parser_version)`,
		sc.UserID, sc.HouseholdID, string(d.Visibility), d.ID, truncate(d.Title, 300), truncate(d.Issuer, 200),
		nkDay(d.IssuedOn), nkDay(&received), nkDay(p.PeriodFrom), nkDay(p.PeriodTo), p.Balance, p.Advances,
		p.HasCertificate, js, port.NKParserVersion)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

// SetStatementVisibility moves the caller's statement of a document to v.
func (Store) SetStatementVisibility(ctx context.Context, tx pgx.Tx, doc uuid.UUID, v scope.Visibility) error {
	_, err := tx.Exec(ctx, `UPDATE tax_nebenkosten SET visibility = $2 WHERE owner_id = lh_user_id() AND document_id = $1`,
		doc, string(v))
	return err
}

// DeleteStatement removes the caller's statement of a document.
func (Store) DeleteStatement(ctx context.Context, tx pgx.Tx, doc uuid.UUID) error {
	_, err := tx.Exec(ctx, `DELETE FROM tax_nebenkosten WHERE owner_id = lh_user_id() AND document_id = $1`, doc)
	return err
}

// PruneStatements removes the caller's statements whose document is not in keep and returns those
// documents.
func (Store) PruneStatements(ctx context.Context, tx pgx.Tx, keep []uuid.UUID) ([]uuid.UUID, error) {
	rows, err := tx.Query(ctx, `DELETE FROM tax_nebenkosten WHERE owner_id = lh_user_id() AND NOT (document_id = ANY($1))
			RETURNING document_id`, keep)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

// SetAllocation stores the person's allocation and Zugang of a statement.
func (Store) SetAllocation(ctx context.Context, tx pgx.Tx, id uuid.UUID, a port.NKAllocation, receivedManual *time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE tax_nebenkosten SET allocation = $2, received_manual = $3 WHERE id = $1`,
		id, string(a), nkDay(receivedManual))
	return err
}

const careColumns = `id, owner_id, year, cared_name, pflegegrad, helpless, carers, document_id, shared, created_at, updated_at`

func scanCare(row pgx.Row) (port.CareEntry, error) {
	var e port.CareEntry
	var pg, carers int16
	err := row.Scan(&e.ID, &e.OwnerID, &e.Year, &e.CaredName, &pg, &e.Helpless, &carers, &e.DocumentID, &e.Shared,
		&e.CreatedAt, &e.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return e, taxport.ErrNotFound
	}
	e.Pflegegrad, e.Carers = int(pg), int(carers)
	return e, err
}

// ListCare returns the caller's care entries of year (RLS: private rows, the caller's own).
func (Store) ListCare(ctx context.Context, tx pgx.Tx, year int) ([]port.CareEntry, error) {
	rows, err := tx.Query(ctx, `SELECT `+careColumns+` FROM tax_medical_care WHERE year = $1 ORDER BY created_at, id`, year)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []port.CareEntry
	for rows.Next() {
		e, err := scanCare(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// GetCare reads one of the caller's care entries FOR UPDATE.
func (Store) GetCare(ctx context.Context, tx pgx.Tx, id uuid.UUID) (port.CareEntry, error) {
	return scanCare(tx.QueryRow(ctx, `SELECT `+careColumns+` FROM tax_medical_care WHERE id = $1 AND owner_id = lh_user_id()
		FOR UPDATE`, id))
}

// InsertCare stores a confirmed care entry (at home, unpaid) and returns its id.
func (Store) InsertCare(ctx context.Context, tx pgx.Tx, sc scope.Scope, year int, e port.CareEntry) (uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO tax_medical_care (owner_id, household_id, year, cared_name, pflegegrad, helpless,
			carers, at_home, unpaid, document_id, shared) VALUES ($1, $2, $3, $4, $5, $6, $7, true, true, $8, $9) RETURNING id`,
		sc.UserID, sc.HouseholdID, year, e.CaredName, e.Pflegegrad, e.Helpless, e.Carers, e.DocumentID, e.Shared).Scan(&id)
	return id, err
}

// UpdateCare writes a care entry's fields.
func (Store) UpdateCare(ctx context.Context, tx pgx.Tx, id uuid.UUID, e port.CareEntry) error {
	_, err := tx.Exec(ctx, `UPDATE tax_medical_care SET cared_name = $2, pflegegrad = $3, helpless = $4, carers = $5,
			document_id = $6, shared = $7 WHERE id = $1 AND owner_id = lh_user_id()`,
		id, e.CaredName, e.Pflegegrad, e.Helpless, e.Carers, e.DocumentID, e.Shared)
	return err
}

// DeleteCare removes one of the caller's care entries.
func (Store) DeleteCare(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	_, err := tx.Exec(ctx, `DELETE FROM tax_medical_care WHERE id = $1 AND owner_id = lh_user_id()`, id)
	return err
}

// DocumentVisible reports whether the caller can open a document (RLS).
func (Store) DocumentVisible(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
	var ok bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM documents WHERE id = $1)`, id).Scan(&ok)
	return ok, err
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}
