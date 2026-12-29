package pension

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Every query runs in the caller's scope and adds owner_id = lh_user_id(): pension rows are private
// (CHECK), so RLS alone already hides the spouse's; the filter keeps the intent visible.

func getProfile(ctx context.Context, tx pgx.Tx) (Profile, error) {
	p := DefaultProfile()
	var share string
	var amount, fep *string
	err := tx.QueryRow(ctx, `SELECT birth_date, retirement_on, target_mode, target_share::text, target_amount::text, future_mode,
			future_ep::text, foreign_countries, foreign_reported, info_reminder, konten_task_seq, konten_task_sig
		FROM pension_profiles WHERE owner_id = lh_user_id()`).
		Scan(&p.BirthDate, &p.RetirementOn, &p.TargetMode, &share, &amount, &p.FutureMode, &fep, &p.ForeignCountries,
			&p.ForeignReported, &p.InfoReminder, &p.kontenSeq, &p.kontenSig)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, nil
	}
	if err != nil {
		return Profile{}, err
	}
	p.TargetShare = d(share)
	p.TargetAmount, p.FutureEP = decPtr(amount), decPtr(fep)
	p.BirthDate, p.RetirementOn = civilPtr(p.BirthDate), civilPtr(p.RetirementOn)
	if p.ForeignCountries == nil {
		p.ForeignCountries = []string{}
	}
	p.Saved = true
	return p, nil
}

func saveProfile(ctx context.Context, tx pgx.Tx, sc scope.Scope, p Profile) error {
	_, err := tx.Exec(ctx, `INSERT INTO pension_profiles (owner_id, household_id, birth_date, retirement_on, target_mode,
			target_share, target_amount, future_mode, future_ep, foreign_countries, foreign_reported, info_reminder)
		VALUES ($1, $2, $3, $4, $5, $6::numeric, $7::numeric, $8, $9::numeric, $10, $11, $12)
		ON CONFLICT (owner_id) DO UPDATE SET birth_date = EXCLUDED.birth_date, retirement_on = EXCLUDED.retirement_on,
			target_mode = EXCLUDED.target_mode, target_share = EXCLUDED.target_share, target_amount = EXCLUDED.target_amount,
			future_mode = EXCLUDED.future_mode, future_ep = EXCLUDED.future_ep, foreign_countries = EXCLUDED.foreign_countries,
			foreign_reported = EXCLUDED.foreign_reported, info_reminder = EXCLUDED.info_reminder`,
		sc.UserID, sc.HouseholdID, p.BirthDate, p.RetirementOn, p.TargetMode, p.TargetShare.String(), decArg(p.TargetAmount),
		p.FutureMode, decArg(p.FutureEP), p.ForeignCountries, p.ForeignReported, p.InfoReminder)
	return err
}

// saveKonten stores the Kontenklärung to-do episode (creating the profile with defaults if needed).
func saveKonten(ctx context.Context, tx pgx.Tx, sc scope.Scope, seq int, sig string) error {
	_, err := tx.Exec(ctx, `INSERT INTO pension_profiles (owner_id, household_id, konten_task_seq, konten_task_sig)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (owner_id) DO UPDATE SET konten_task_seq = EXCLUDED.konten_task_seq, konten_task_sig = EXCLUDED.konten_task_sig`,
		sc.UserID, sc.HouseholdID, seq, sig)
	return err
}

const statementColumns = `id, document_id, kind, issued_on, entitlement::text, projected::text, disability::text,
	entgeltpunkte::text, retirement_on, birth_hint, contributions, status, edited, parser_version, created_at`

func scanStatement(r pgx.Row) (Statement, error) {
	var s Statement
	var ent, proj, dis, ep *string
	var contrib []byte
	var pv int16
	err := r.Scan(&s.ID, &s.DocumentID, &s.Kind, &s.IssuedOn, &ent, &proj, &dis, &ep, &s.RetirementOn, &s.BirthHint, &contrib,
		&s.Status, &s.Edited, &pv, &s.CreatedAt)
	if err != nil {
		return Statement{}, err
	}
	s.Entitlement, s.Projected, s.Disability, s.Entgeltpunkte = decPtr(ent), decPtr(proj), decPtr(dis), decPtr(ep)
	s.IssuedOn, s.RetirementOn, s.BirthHint = civil(s.IssuedOn), civilPtr(s.RetirementOn), civilPtr(s.BirthHint)
	s.ParserVersion = int(pv)
	if err := json.Unmarshal(contrib, &s.Contributions); err != nil {
		return Statement{}, err
	}
	return s, nil
}

// listStatements returns the caller's statements with their periods, oldest first.
func listStatements(ctx context.Context, tx pgx.Tx) ([]Statement, error) {
	rows, err := tx.Query(ctx, `SELECT `+statementColumns+` FROM pension_statements WHERE owner_id = lh_user_id()
		ORDER BY issued_on, created_at, id`)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Statement, error) { return scanStatement(r) })
	if err != nil {
		return nil, err
	}
	byID := map[uuid.UUID]int{}
	for i, s := range out {
		byID[s.ID] = i
	}
	prows, err := tx.Query(ctx, `SELECT statement_id, from_on, to_on, kind, label, earnings::text, country FROM pension_periods
		WHERE owner_id = lh_user_id() ORDER BY from_on, to_on, id`)
	if err != nil {
		return nil, err
	}
	defer prows.Close()
	for prows.Next() {
		var sid uuid.UUID
		var p Period
		var earn *string
		if err := prows.Scan(&sid, &p.From, &p.To, &p.Kind, &p.Label, &earn, &p.Country); err != nil {
			return nil, err
		}
		p.From, p.To, p.Earnings = civil(p.From), civil(p.To), decPtr(earn)
		if i, ok := byID[sid]; ok {
			out[i].Periods = append(out[i].Periods, p)
		}
	}
	return out, prows.Err()
}

func getStatement(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Statement, error) {
	s, err := scanStatement(tx.QueryRow(ctx, `SELECT `+statementColumns+` FROM pension_statements
		WHERE id = $1 AND owner_id = lh_user_id() FOR UPDATE`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Statement{}, ErrNotFound
	}
	return s, err
}

func contributionsJSON(cs []Contribution) ([]byte, error) {
	if cs == nil {
		cs = []Contribution{}
	}
	return json.Marshal(cs)
}

func insertStatement(ctx context.Context, tx pgx.Tx, sc scope.Scope, s Statement) (Statement, error) {
	contrib, err := contributionsJSON(s.Contributions)
	if err != nil {
		return Statement{}, err
	}
	out, err := scanStatement(tx.QueryRow(ctx, `INSERT INTO pension_statements (owner_id, household_id, document_id, kind,
			issued_on, entitlement, projected, disability, entgeltpunkte, retirement_on, birth_hint, contributions, status, edited,
			parser_version)
		VALUES ($1, $2, $3, $4, $5, $6::numeric, $7::numeric, $8::numeric, $9::numeric, $10, $11, $12, $13, $14, $15)
		RETURNING `+statementColumns, sc.UserID, sc.HouseholdID, s.DocumentID, s.Kind, s.IssuedOn, decArg(s.Entitlement),
		decArg(s.Projected), decArg(s.Disability), decArg(s.Entgeltpunkte), s.RetirementOn, s.BirthHint, contrib, s.Status,
		s.Edited, s.ParserVersion))
	if err != nil {
		return Statement{}, err
	}
	out.Periods = s.Periods
	return out, replacePeriods(ctx, tx, sc, out.ID, s.Periods)
}

func updateStatement(ctx context.Context, tx pgx.Tx, s Statement) error {
	contrib, err := contributionsJSON(s.Contributions)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE pension_statements SET kind = $2, issued_on = $3, entitlement = $4::numeric,
			projected = $5::numeric, disability = $6::numeric, entgeltpunkte = $7::numeric, retirement_on = $8, birth_hint = $9,
			contributions = $10, status = $11, edited = $12, parser_version = $13
		WHERE id = $1 AND owner_id = lh_user_id()`, s.ID, s.Kind, s.IssuedOn, decArg(s.Entitlement), decArg(s.Projected),
		decArg(s.Disability), decArg(s.Entgeltpunkte), s.RetirementOn, s.BirthHint, contrib, s.Status, s.Edited, s.ParserVersion)
	return err
}

func replacePeriods(ctx context.Context, tx pgx.Tx, sc scope.Scope, statementID uuid.UUID, ps []Period) error {
	if _, err := tx.Exec(ctx, `DELETE FROM pension_periods WHERE statement_id = $1 AND owner_id = lh_user_id()`, statementID); err != nil {
		return err
	}
	if len(ps) == 0 {
		return nil
	}
	b := &pgx.Batch{}
	for _, p := range ps {
		b.Queue(`INSERT INTO pension_periods (owner_id, household_id, statement_id, from_on, to_on, kind, label, earnings, country)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8::numeric, $9)`, sc.UserID, sc.HouseholdID, statementID, p.From, p.To, p.Kind,
			firstN(p.Label, 200), decArg(p.Earnings), p.Country)
	}
	return tx.SendBatch(ctx, b).Close()
}

func deleteStatement(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	if _, err := tx.Exec(ctx, `DELETE FROM pension_periods WHERE statement_id = $1 AND owner_id = lh_user_id()`, id); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `DELETE FROM pension_statements WHERE id = $1 AND owner_id = lh_user_id()`, id)
	return err
}

const productColumns = `id, kind, name, provider, source, source_ref, monthly_contribution::text, expected_monthly::text,
	capital::text, as_of, status`

func scanProduct(r pgx.Row) (Product, error) {
	var p Product
	var mc, em, cap *string
	err := r.Scan(&p.ID, &p.Kind, &p.Name, &p.Provider, &p.Source, &p.SourceRef, &mc, &em, &cap, &p.AsOf, &p.Status)
	p.MonthlyContribution, p.ExpectedMonthly, p.Capital, p.AsOf = decPtr(mc), decPtr(em), decPtr(cap), civilPtr(p.AsOf)
	return p, err
}

func listProducts(ctx context.Context, tx pgx.Tx) ([]Product, error) {
	rows, err := tx.Query(ctx, `SELECT `+productColumns+` FROM pension_products WHERE owner_id = lh_user_id()
		ORDER BY status, created_at, id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Product, error) { return scanProduct(r) })
}

func getProduct(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Product, error) {
	p, err := scanProduct(tx.QueryRow(ctx, `SELECT `+productColumns+` FROM pension_products WHERE id = $1 AND owner_id = lh_user_id()
		FOR UPDATE`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Product{}, ErrNotFound
	}
	return p, err
}

func insertProduct(ctx context.Context, tx pgx.Tx, sc scope.Scope, p Product) (Product, error) {
	return scanProduct(tx.QueryRow(ctx, `INSERT INTO pension_products (owner_id, household_id, kind, name, provider, source,
			source_ref, monthly_contribution, expected_monthly, capital, as_of, status)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8::numeric, $9::numeric, $10::numeric, $11, $12) RETURNING `+productColumns,
		sc.UserID, sc.HouseholdID, p.Kind, p.Name, p.Provider, p.Source, p.SourceRef, decArg(p.MonthlyContribution),
		decArg(p.ExpectedMonthly), decArg(p.Capital), p.AsOf, p.Status))
}

func updateProduct(ctx context.Context, tx pgx.Tx, p Product) error {
	_, err := tx.Exec(ctx, `UPDATE pension_products SET kind = $2, name = $3, provider = $4, monthly_contribution = $5::numeric,
			expected_monthly = $6::numeric, capital = $7::numeric, as_of = $8, status = $9
		WHERE id = $1 AND owner_id = lh_user_id()`, p.ID, p.Kind, p.Name, p.Provider, decArg(p.MonthlyContribution),
		decArg(p.ExpectedMonthly), decArg(p.Capital), p.AsOf, p.Status)
	return err
}

func deleteProduct(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	_, err := tx.Exec(ctx, `DELETE FROM pension_products WHERE id = $1 AND owner_id = lh_user_id()`, id)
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

func decPtr(s *string) *decimal.Decimal {
	if s == nil {
		return nil
	}
	v, err := decimal.NewFromString(*s)
	if err != nil {
		return nil
	}
	return &v
}

// decArg is a nullable numeric argument (cast with ::numeric in SQL).
func decArg(v *decimal.Decimal) any {
	if v == nil {
		return nil
	}
	return v.String()
}
