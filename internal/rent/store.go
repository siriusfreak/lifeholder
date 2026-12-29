package rent

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

const leaseCols = `id, owner_id, visibility, status, title, landlord, landlord_address, landlord_iban, tenant_names,
	property_address, contract_id, document_id, city, start_on, end_on, area_m2, rent_kind, prepay_operating, prepay_heating,
	ms_edition, ms_field, ms_lower, ms_mid, ms_upper, ms_own, start_ref, prev_rent, new_build, modernised,
	index_base_month, index_base_value, source, COALESCE(source_key, ''), note, created_at, updated_at, edited`

func scanLease(row pgx.Row) (Lease, error) {
	var l Lease
	var vis string
	err := row.Scan(&l.ID, &l.OwnerID, &vis, &l.Status, &l.Title, &l.Landlord, &l.LandlordAddress, &l.LandlordIBAN,
		&l.TenantNames, &l.PropertyAddress, &l.ContractID, &l.DocumentID, &l.City, &l.StartOn, &l.EndOn, &l.AreaM2,
		&l.RentKind, &l.PrepayOperating, &l.PrepayHeating, &l.MS.Edition, &l.MS.Field, &l.MS.Lower, &l.MS.Mid,
		&l.MS.Upper, &l.MS.Own, &l.StartRef, &l.PrevRent, &l.NewBuild, &l.Modernised, &l.IndexBaseMonth,
		&l.IndexBaseValue, &l.Source, &l.SourceKey, &l.Note, &l.CreatedAt, &l.UpdatedAt, &l.Edited)
	l.Visibility = scope.Visibility(vis)
	l.StartOn, l.EndOn, l.IndexBaseMonth = civilPtr(l.StartOn), civilPtr(l.EndOn), civilPtr(l.IndexBaseMonth)
	return l, err
}

const stepCols = `id, owner_id, visibility, lease_id, effective_from, net_rent, gross_rent, kind, status, source,
	COALESCE(source_key, ''), note`

func scanStep(row pgx.Row) (Step, error) {
	var s Step
	var vis string
	err := row.Scan(&s.ID, &s.OwnerID, &vis, &s.LeaseID, &s.From, &s.Net, &s.Gross, &s.Kind, &s.Status, &s.Source,
		&s.SourceKey, &s.Note)
	s.Visibility = scope.Visibility(vis)
	s.From = civil(s.From)
	return s, err
}

const requestCols = `id, owner_id, visibility, lease_id, kind, received_on, letter_date, requested_rent, requested_from,
	basis, landlord_ref, index_old, index_new, decision, decided_on, agreed_rent, note, created_at`

func scanRequest(row pgx.Row) (Request, error) {
	var r Request
	var vis string
	err := row.Scan(&r.ID, &r.OwnerID, &vis, &r.LeaseID, &r.Kind, &r.ReceivedOn, &r.LetterDate, &r.RequestedRent,
		&r.RequestedFrom, &r.Basis, &r.LandlordRef, &r.IndexOld, &r.IndexNew, &r.Decision, &r.DecidedOn, &r.AgreedRent,
		&r.Note, &r.CreatedAt)
	r.Visibility = scope.Visibility(vis)
	r.ReceivedOn = civil(r.ReceivedOn)
	r.LetterDate, r.RequestedFrom, r.DecidedOn = civilPtr(r.LetterDate), civilPtr(r.RequestedFrom), civilPtr(r.DecidedOn)
	return r, err
}

const statementCols = `id, owner_id, visibility, lease_id, document_id, source, title, period_from, period_to, received_on,
	area_m2, lines, lines_manual, heating_mode, heating_manual, remote_readable, monthly_info, balance, advances, dismissed,
	created_at`

func scanStatement(row pgx.Row) (Statement, error) {
	var s Statement
	var vis string
	var lines []byte
	err := row.Scan(&s.ID, &s.OwnerID, &vis, &s.LeaseID, &s.DocumentID, &s.Source, &s.Title, &s.PeriodFrom, &s.PeriodTo,
		&s.ReceivedOn, &s.AreaM2, &lines, &s.LinesManual, &s.HeatingMode, &s.HeatingManual, &s.RemoteReadable,
		&s.MonthlyInfo, &s.Balance, &s.Advances, &s.Dismissed, &s.CreatedAt)
	if err != nil {
		return s, err
	}
	s.Visibility = scope.Visibility(vis)
	s.PeriodFrom, s.PeriodTo, s.ReceivedOn = civilPtr(s.PeriodFrom), civilPtr(s.PeriodTo), civilPtr(s.ReceivedOn)
	if err := json.Unmarshal(lines, &s.Lines); err != nil {
		return s, err
	}
	return s, nil
}

// query runs q and scans every row with scan.
func query[T any](ctx context.Context, tx pgx.Tx, scan func(pgx.Row) (T, error), q string, args ...any) ([]T, error) {
	rows, err := tx.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (T, error) { return scan(r) })
}

// listLeases reads the visible tenancies with their visible steps and requests. A step or request
// whose tenancy the caller does not see is never shown.
func listLeases(ctx context.Context, tx pgx.Tx) ([]Lease, error) {
	ls, err := query(ctx, tx, scanLease, `SELECT `+leaseCols+` FROM rent_leases ORDER BY start_on NULLS LAST, created_at, id`)
	if err != nil {
		return nil, err
	}
	steps, err := query(ctx, tx, scanStep, `SELECT `+stepCols+` FROM rent_steps ORDER BY effective_from, created_at`)
	if err != nil {
		return nil, err
	}
	reqs, err := query(ctx, tx, scanRequest, `SELECT `+requestCols+` FROM rent_requests ORDER BY received_on, created_at`)
	if err != nil {
		return nil, err
	}
	idx := map[uuid.UUID]int{}
	for i, l := range ls {
		idx[l.ID] = i
	}
	for _, s := range steps {
		if i, ok := idx[s.LeaseID]; ok {
			ls[i].Steps = append(ls[i].Steps, s)
		}
	}
	for _, r := range reqs {
		if i, ok := idx[r.LeaseID]; ok {
			ls[i].Requests = append(ls[i].Requests, r)
		}
	}
	return ls, nil
}

func getLease(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Lease, error) {
	l, err := scanLease(tx.QueryRow(ctx, `SELECT `+leaseCols+` FROM rent_leases WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return l, ErrNotFound
	}
	if err != nil {
		return l, err
	}
	if l.Steps, err = query(ctx, tx, scanStep, `SELECT `+stepCols+` FROM rent_steps WHERE lease_id = $1 ORDER BY effective_from, created_at`, id); err != nil {
		return l, err
	}
	l.Requests, err = query(ctx, tx, scanRequest, `SELECT `+requestCols+` FROM rent_requests WHERE lease_id = $1 ORDER BY received_on, created_at`, id)
	return l, err
}

// insertLease and saveLease mirror city into attrs (rent_leases.attrs, the law's attributes of a
// tenancy, ADR 0004 §5): city stays the column the previous release reads, so it is the one the
// checks read too, until a contract step drops it.
func insertLease(ctx context.Context, tx pgx.Tx, sc scope.Scope, l Lease) (uuid.UUID, error) {
	var id uuid.UUID
	var key *string
	if l.SourceKey != "" {
		key = &l.SourceKey
	}
	err := tx.QueryRow(ctx, `INSERT INTO rent_leases (owner_id, household_id, visibility, status, title, landlord,
		landlord_address, landlord_iban, tenant_names, property_address, contract_id, document_id, city, start_on, end_on,
		area_m2, rent_kind, prepay_operating, prepay_heating, ms_edition, ms_field, ms_lower, ms_mid, ms_upper, ms_own,
		start_ref, prev_rent, new_build, modernised, index_base_month, index_base_value, source, source_key, note, attrs)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23,
		        $24, $25, $26, $27, $28, $29, $30, $31, $32, $33, $34, jsonb_build_object('city', $13::text))
		ON CONFLICT (owner_id, source_key) WHERE source_key IS NOT NULL DO NOTHING RETURNING id`,
		sc.UserID, sc.HouseholdID, string(l.Visibility), l.Status, l.Title, l.Landlord, l.LandlordAddress, l.LandlordIBAN,
		l.TenantNames, l.PropertyAddress, l.ContractID, l.DocumentID, l.City, l.StartOn, l.EndOn, l.AreaM2, l.RentKind,
		l.PrepayOperating, l.PrepayHeating, l.MS.Edition, l.MS.Field, l.MS.Lower, l.MS.Mid, l.MS.Upper, l.MS.Own,
		l.StartRef, l.PrevRent, l.NewBuild, l.Modernised, l.IndexBaseMonth, l.IndexBaseValue, l.Source, key, l.Note).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, nil
	}
	return id, err
}

// saveLease writes the editable fields (not owner, visibility or source).
func saveLease(ctx context.Context, tx pgx.Tx, l Lease) error {
	tag, err := tx.Exec(ctx, `UPDATE rent_leases SET status = $2, title = $3, landlord = $4, landlord_address = $5,
		landlord_iban = $6, tenant_names = $7, property_address = $8, contract_id = $9, document_id = $10, city = $11,
		start_on = $12, end_on = $13, area_m2 = $14, rent_kind = $15, prepay_operating = $16, prepay_heating = $17,
		ms_edition = $18, ms_field = $19, ms_lower = $20, ms_mid = $21, ms_upper = $22, ms_own = $23, start_ref = $24,
		prev_rent = $25, new_build = $26, modernised = $27, index_base_month = $28, index_base_value = $29, note = $30,
		attrs = attrs || jsonb_build_object('city', $11::text)
		WHERE id = $1`,
		l.ID, l.Status, l.Title, l.Landlord, l.LandlordAddress, l.LandlordIBAN, l.TenantNames, l.PropertyAddress,
		l.ContractID, l.DocumentID, l.City, l.StartOn, l.EndOn, l.AreaM2, l.RentKind, l.PrepayOperating, l.PrepayHeating,
		l.MS.Edition, l.MS.Field, l.MS.Lower, l.MS.Mid, l.MS.Upper, l.MS.Own, l.StartRef, l.PrevRent, l.NewBuild,
		l.Modernised, l.IndexBaseMonth, l.IndexBaseValue, l.Note)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

func insertStep(ctx context.Context, tx pgx.Tx, sc scope.Scope, s Step) (uuid.UUID, error) {
	var id uuid.UUID
	var key *string
	if s.SourceKey != "" {
		key = &s.SourceKey
	}
	err := tx.QueryRow(ctx, `INSERT INTO rent_steps (owner_id, household_id, visibility, lease_id, effective_from, net_rent,
		gross_rent, kind, status, source, source_key, note) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		ON CONFLICT (owner_id, source_key) WHERE source_key IS NOT NULL DO NOTHING RETURNING id`,
		sc.UserID, sc.HouseholdID, string(s.Visibility), s.LeaseID, s.From, s.Net, s.Gross, s.Kind, s.Status, s.Source, key,
		s.Note).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, nil
	}
	return id, err
}

func getStep(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Step, error) {
	s, err := scanStep(tx.QueryRow(ctx, `SELECT `+stepCols+` FROM rent_steps WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return s, ErrNotFound
	}
	return s, err
}

func saveStep(ctx context.Context, tx pgx.Tx, s Step) error {
	tag, err := tx.Exec(ctx, `UPDATE rent_steps SET effective_from = $2, net_rent = $3, gross_rent = $4, kind = $5,
		status = $6, note = $7 WHERE id = $1`, s.ID, s.From, s.Net, s.Gross, s.Kind, s.Status, s.Note)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

func insertRequest(ctx context.Context, tx pgx.Tx, sc scope.Scope, r Request) (uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO rent_requests (owner_id, household_id, visibility, lease_id, kind, received_on,
		letter_date, requested_rent, requested_from, basis, landlord_ref, index_old, index_new, decision, decided_on,
		agreed_rent, note) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17) RETURNING id`,
		sc.UserID, sc.HouseholdID, string(r.Visibility), r.LeaseID, r.Kind, r.ReceivedOn, r.LetterDate, r.RequestedRent,
		r.RequestedFrom, r.Basis, r.LandlordRef, r.IndexOld, r.IndexNew, r.Decision, r.DecidedOn, r.AgreedRent, r.Note).Scan(&id)
	return id, err
}

func getRequest(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Request, error) {
	r, err := scanRequest(tx.QueryRow(ctx, `SELECT `+requestCols+` FROM rent_requests WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return r, ErrNotFound
	}
	return r, err
}

func saveRequest(ctx context.Context, tx pgx.Tx, r Request) error {
	tag, err := tx.Exec(ctx, `UPDATE rent_requests SET kind = $2, received_on = $3, letter_date = $4, requested_rent = $5,
		requested_from = $6, basis = $7, landlord_ref = $8, index_old = $9, index_new = $10, decision = $11,
		decided_on = $12, agreed_rent = $13, note = $14 WHERE id = $1`,
		r.ID, r.Kind, r.ReceivedOn, r.LetterDate, r.RequestedRent, r.RequestedFrom, r.Basis, r.LandlordRef, r.IndexOld,
		r.IndexNew, r.Decision, r.DecidedOn, r.AgreedRent, r.Note)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

func listStatements(ctx context.Context, tx pgx.Tx) ([]Statement, error) {
	return query(ctx, tx, scanStatement, `SELECT `+statementCols+` FROM rent_statements
		ORDER BY period_to DESC NULLS LAST, created_at DESC, id`)
}

func getStatement(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Statement, error) {
	s, err := scanStatement(tx.QueryRow(ctx, `SELECT `+statementCols+` FROM rent_statements WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return s, ErrNotFound
	}
	return s, err
}

func linesJSON(ls []CostLine) ([]byte, error) {
	if ls == nil {
		ls = []CostLine{}
	}
	return json.Marshal(ls)
}

func insertStatement(ctx context.Context, tx pgx.Tx, sc scope.Scope, s Statement) (uuid.UUID, error) {
	lines, err := linesJSON(s.Lines)
	if err != nil {
		return uuid.Nil, err
	}
	var id uuid.UUID
	err = tx.QueryRow(ctx, `INSERT INTO rent_statements (owner_id, household_id, visibility, lease_id, document_id, source,
		title, period_from, period_to, received_on, area_m2, lines, lines_manual, heating_mode, heating_manual,
		remote_readable, monthly_info, balance, advances)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19) RETURNING id`,
		sc.UserID, sc.HouseholdID, string(s.Visibility), s.LeaseID, s.DocumentID, s.Source, s.Title, s.PeriodFrom,
		s.PeriodTo, s.ReceivedOn, s.AreaM2, lines, s.LinesManual, s.HeatingMode, s.HeatingManual, s.RemoteReadable,
		s.MonthlyInfo, s.Balance, s.Advances).Scan(&id)
	return id, err
}

func saveStatement(ctx context.Context, tx pgx.Tx, s Statement) error {
	lines, err := linesJSON(s.Lines)
	if err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `UPDATE rent_statements SET lease_id = $2, title = $3, period_from = $4, period_to = $5,
		received_on = $6, area_m2 = $7, lines = $8, lines_manual = $9, heating_mode = $10, heating_manual = $11,
		remote_readable = $12, monthly_info = $13, balance = $14, advances = $15, dismissed = $16 WHERE id = $1`,
		s.ID, s.LeaseID, s.Title, s.PeriodFrom, s.PeriodTo, s.ReceivedOn, s.AreaM2, lines, s.LinesManual, s.HeatingMode,
		s.HeatingManual, s.RemoteReadable, s.MonthlyInfo, s.Balance, s.Advances, s.Dismissed)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// userLocale is the caller's UI locale as stored (users.locale, ADR 0009 §3); the texts pick it
// with the fallback chain, so a locale without a text of its own reads English.
func userLocale(ctx context.Context, tx pgx.Tx) (string, error) {
	var l string
	err := tx.QueryRow(ctx, `SELECT locale FROM users WHERE id = lh_user_id()`).Scan(&l)
	if l == "" {
		l = "en"
	}
	return l, err
}

func decPtr(v decimal.Decimal) *decimal.Decimal { return &v }

func dayPtr(t time.Time) *time.Time { return &t }
