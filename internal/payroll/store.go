package payroll

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// SQL over a scoped transaction. RLS decides what is visible; owner predicates appear only where
// the intent is "mine".

// num passes an optional decimal as numeric text (NULL when nil).
func num(d *decimal.Decimal) any {
	if d == nil {
		return nil
	}
	return d.String()
}

// optDec scans numeric::text into an optional decimal.
type optDec struct{ p **decimal.Decimal }

func (o optDec) scan(s *string) error {
	if s == nil {
		*o.p = nil
		return nil
	}
	d, err := decimal.NewFromString(*s)
	if err != nil {
		return err
	}
	*o.p = &d
	return nil
}

type stored struct {
	scope      scope.Scope
	visibility scope.Visibility
	documentID uuid.UUID
	parser     Parser
	provider   string
	model      string
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// upsertPayslip stores (or, for a re-parsed document, replaces) the payslip of a document. A payslip
// the owner fixed by hand (parser manual) is never overwritten: its id comes back unchanged. The
// German values are written as figures and attrs with their totals only; the German columns are
// no longer written since the contract release (ADR 0007 §2, T10): an older row keeps what it had
// until it is replaced, which empties them, so a column never disagrees with the figures.
func upsertPayslip(ctx context.Context, tx pgx.Tx, st stored, p PayslipData) (uuid.UUID, bool, error) {
	benefits, err := json.Marshal(nonNil(p.Benefits))
	if err != nil {
		return uuid.Nil, false, err
	}
	figures, attrs, withheld, social := storedSlipFigures(p)
	kind := p.Kind
	if !kind.Valid() {
		kind = PayslipRegular
	}
	var id uuid.UUID
	var inserted bool
	err = tx.QueryRow(ctx, `INSERT INTO payslips (owner_id, household_id, visibility, document_id, employer, period, currency,
			gross, tax_gross, net, payout, benefits,
			parser, provider, model, one_off, kind, issued_on, equity, ytd_tax_gross, review, parser_version, equity_kind, equity_sold, equity_free, vacation_taken,
			figures, attrs, withheld_tax, social_contrib)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8::numeric, $9::numeric, $10::numeric, $11::numeric, $12,
			$13, $14, $15, $16::numeric, $17, $18, $19::numeric, $20::numeric, NULLIF($21, ''), $22, $23, $24::numeric, $25::numeric, $26::numeric,
			$27::jsonb, $28::jsonb, $29::numeric, $30::numeric)
		ON CONFLICT (owner_id, document_id) DO UPDATE SET employer = EXCLUDED.employer, period = EXCLUDED.period,
			currency = EXCLUDED.currency, gross = EXCLUDED.gross, tax_gross = EXCLUDED.tax_gross,
			net = EXCLUDED.net, payout = EXCLUDED.payout, benefits = EXCLUDED.benefits, parser = EXCLUDED.parser,
			provider = EXCLUDED.provider, model = EXCLUDED.model, one_off = EXCLUDED.one_off, kind = EXCLUDED.kind,
			issued_on = EXCLUDED.issued_on, equity = EXCLUDED.equity, ytd_tax_gross = EXCLUDED.ytd_tax_gross,
			review = EXCLUDED.review, parser_version = EXCLUDED.parser_version,
			equity_kind = EXCLUDED.equity_kind, equity_sold = EXCLUDED.equity_sold,
			equity_free = EXCLUDED.equity_free, vacation_taken = EXCLUDED.vacation_taken, figures = EXCLUDED.figures,
			attrs = EXCLUDED.attrs, withheld_tax = EXCLUDED.withheld_tax, social_contrib = EXCLUDED.social_contrib,
			lohnsteuer = NULL, soli = NULL, kirchensteuer = NULL, kv = NULL, pv = NULL, rv = NULL, av = NULL, bav = NULL,
			bav_employer = NULL, ytd_lohnsteuer = NULL, tax_class = NULL, faktor = NULL
		WHERE payslips.parser <> 'manual'
		RETURNING id, (xmax = 0)`,
		st.scope.UserID, st.scope.HouseholdID, string(st.visibility), st.documentID, truncate(p.Employer, 200), p.Period,
		p.Currency, p.Gross.String(), num(p.TaxGross), p.Net.String(), num(p.Payout), benefits, string(st.parser),
		nullable(st.provider), nullable(st.model), num(p.OneOff), string(kind), p.IssuedOn, num(p.Equity), num(p.YTDTaxGross),
		truncate(checkPayslip(p), 200), ParserVersion, equityKindOf(p), num(equitySoldOf(p)), num(equityFreeOf(p)), num(p.VacationTaken),
		figures, attrs, num(withheld), num(social)).Scan(&id, &inserted)
	if errors.Is(err, pgx.ErrNoRows) {
		// The owner's manual values stay.
		err = tx.QueryRow(ctx, `SELECT id FROM payslips WHERE owner_id = $1 AND document_id = $2`, st.scope.UserID, st.documentID).Scan(&id)
		return id, false, err
	}
	return id, inserted, err
}

func nonNil(b []Benefit) []Benefit {
	if b == nil {
		return []Benefit{}
	}
	return b
}

// upsertCertificate stores (or replaces) the certificate of a document. Its lines are written as
// figures ("de:lstb.<line>") only since the contract release (ADR 0007 §2, T10); a replaced older
// row's line columns are emptied, so they never disagree with the figures.
func upsertCertificate(ctx context.Context, tx pgx.Tx, st stored, c CertificateData) (uuid.UUID, bool, error) {
	var id uuid.UUID
	var inserted bool
	err := tx.QueryRow(ctx, `INSERT INTO wage_certificates (owner_id, household_id, visibility, document_id, employer, year,
			period_from, period_to, gross, parser, provider, model, issued_on, corrected, employer_tax_no,
			unpaid_periods, review, parser_version, figures)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9::numeric, $10, $11, $12, $13, $14, NULLIF($15, ''), NULLIF($16, ''),
			NULLIF($17, ''), $18, $19::jsonb)
		ON CONFLICT (owner_id, document_id) DO UPDATE SET employer = EXCLUDED.employer, year = EXCLUDED.year,
			period_from = EXCLUDED.period_from, period_to = EXCLUDED.period_to, gross = EXCLUDED.gross,
			parser = EXCLUDED.parser, provider = EXCLUDED.provider, model = EXCLUDED.model, issued_on = EXCLUDED.issued_on,
			corrected = EXCLUDED.corrected, employer_tax_no = EXCLUDED.employer_tax_no, unpaid_periods = EXCLUDED.unpaid_periods,
			review = EXCLUDED.review, parser_version = EXCLUDED.parser_version, figures = EXCLUDED.figures,
			lohnsteuer = NULL, soli = NULL, kirchensteuer = NULL, kirchensteuer_spouse = NULL, kirchensteuer_oneoff = NULL,
			kirchensteuer_oneoff_spouse = NULL, wage_replacement = NULL, commute_tax_free = NULL, commute_flat_taxed = NULL,
			rv_employer = NULL, rv_employer_prof = NULL, rv_employee = NULL, rv_employee_prof = NULL, kv_employer_free = NULL,
			pkv_employer_free = NULL, pv_employer_free = NULL, kv_employee = NULL, pv_employee = NULL, av_employee = NULL,
			pkv_reported = NULL
		RETURNING id, (xmax = 0)`,
		st.scope.UserID, st.scope.HouseholdID, string(st.visibility), st.documentID, truncate(c.Employer, 200), c.Year,
		c.PeriodFrom, c.PeriodTo, c.Gross.String(), string(st.parser), nullable(st.provider), nullable(st.model),
		c.IssuedOn, c.Corrected, truncate(c.EmployerTaxNo, 20), truncate(c.UnpaidPeriods, 200), truncate(checkCertificate(c), 200),
		ParserVersion, storedCertificateFigures(c)).Scan(&id, &inserted)
	return id, inserted, err
}

// payslipColumns read the German values from figures and attrs (ADR 0007 §2): the German columns
// are not written since the contract release (T10); every older row's figures equal them (the
// contract's preflight, 20270204230100).
const payslipColumns = `id, owner_id, household_id, visibility, document_id, employer, period, currency, gross::text,
	tax_gross::text, figures->>'de:lohnsteuer', figures->>'de:soli', figures->>'de:kirchensteuer', figures->>'de:kv',
	figures->>'de:pv', figures->>'de:rv', figures->>'de:av', net::text,
	payout::text, COALESCE((attrs->>'de:tax_class')::int, 0), attrs->>'de:faktor', figures->>'de:bav', benefits, parser,
	COALESCE(provider, ''), COALESCE(model, ''), created_at, one_off::text, kind, issued_on, equity::text, ytd_tax_gross::text,
	figures->>'de:ytd_lohnsteuer', COALESCE(review, ''), equity_kind, equity_sold::text, figures->>'de:bav_employer',
	equity_free::text, vacation_taken::text`

func scanPayslip(row pgx.Row) (Payslip, error) {
	var p Payslip
	var vis, gross, net, parser string
	var opts [19]*string
	var benefits []byte
	var kind string
	err := row.Scan(&p.ID, &p.OwnerID, &p.HouseholdID, &vis, &p.DocumentID, &p.Employer, &p.Period, &p.Currency, &gross,
		&opts[0], &opts[1], &opts[2], &opts[3], &opts[4], &opts[5], &opts[6], &opts[7], &net, &opts[8], &p.TaxClass,
		&opts[9], &opts[10], &benefits, &parser, &p.Provider, &p.Model, &p.CreatedAt, &opts[11], &kind, &p.IssuedOn,
		&opts[12], &opts[13], &opts[14], &p.Review, &p.EquityKind, &opts[15], &opts[16], &opts[17], &opts[18])
	if errors.Is(err, pgx.ErrNoRows) {
		return Payslip{}, ErrNotFound
	}
	if err != nil {
		return Payslip{}, err
	}
	p.Visibility, p.Parser, p.Kind = scope.Visibility(vis), Parser(parser), PayslipKind(kind)
	if p.Gross, err = decimal.NewFromString(gross); err != nil {
		return Payslip{}, err
	}
	if p.Net, err = decimal.NewFromString(net); err != nil {
		return Payslip{}, err
	}
	targets := []**decimal.Decimal{&p.TaxGross, &p.Lohnsteuer, &p.Soli, &p.Kirchensteuer, &p.KV, &p.PV, &p.RV, &p.AV, &p.Payout,
		&p.Faktor, &p.BAV, &p.OneOff, &p.Equity, &p.YTDTaxGross, &p.YTDLohnsteuer, &p.EquitySold, &p.BAVEmployer, &p.EquityFree, &p.VacationTaken}
	for i, t := range targets {
		if err := (optDec{t}).scan(opts[i]); err != nil {
			return Payslip{}, err
		}
	}
	p.Period = time.Date(p.Period.Year(), p.Period.Month(), 1, 0, 0, 0, 0, time.UTC)
	return p, json.Unmarshal(benefits, &p.Benefits)
}

// listPayslips returns visible payslips of a year, newest period first.
func listPayslips(ctx context.Context, tx pgx.Tx, year int, ls ListScope) ([]Payslip, error) {
	rows, err := tx.Query(ctx, `SELECT `+payslipColumns+` FROM payslips
		WHERE period >= make_date($1, 1, 1) AND period < make_date($1 + 1, 1, 1)
		  AND ($2 = 'all' OR ($2 = 'mine' AND owner_id = lh_user_id()) OR ($2 = 'household' AND visibility = 'household'))
		ORDER BY period DESC, owner_id, created_at DESC`, year, string(ls))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Payslip
	for rows.Next() {
		p, err := scanPayslip(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// certificateColumns read the lines from figures ("de:lstb.<line>"), as payslipColumns do.
const certificateColumns = `id, owner_id, household_id, visibility, document_id, employer, year, period_from, period_to,
	gross::text, COALESCE(figures->>'de:lstb.4', '0'), figures->>'de:lstb.5', figures->>'de:lstb.6', figures->>'de:lstb.7',
	figures->>'de:lstb.15', figures->>'de:lstb.17', figures->>'de:lstb.18', figures->>'de:lstb.22a', figures->>'de:lstb.23a',
	figures->>'de:lstb.25', figures->>'de:lstb.26', figures->>'de:lstb.27', parser, COALESCE(provider, ''), COALESCE(model, ''),
	figures->>'de:lstb.13', figures->>'de:lstb.14', figures->>'de:lstb.22b', figures->>'de:lstb.23b',
	figures->>'de:lstb.24a', figures->>'de:lstb.24b', figures->>'de:lstb.24c', figures->>'de:lstb.28', created_at, issued_on,
	corrected, COALESCE(employer_tax_no, ''), COALESCE(unpaid_periods, ''), COALESCE(review, '')`

func listCertificates(ctx context.Context, tx pgx.Tx, year int) ([]Certificate, error) {
	rows, err := tx.Query(ctx, `SELECT `+certificateColumns+` FROM wage_certificates WHERE year = $1
		ORDER BY owner_id, employer, period_from NULLS FIRST, created_at`, year)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Certificate
	for rows.Next() {
		c, err := scanCertificate(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func scanCertificate(row pgx.Row) (Certificate, error) {
	var c Certificate
	var vis, gross, lst, parser string
	var opts [19]*string
	if err := row.Scan(&c.ID, &c.OwnerID, &c.HouseholdID, &vis, &c.DocumentID, &c.Employer, &c.Year, &c.PeriodFrom,
		&c.PeriodTo, &gross, &lst, &opts[0], &opts[1], &opts[2], &opts[3], &opts[4], &opts[5], &opts[6], &opts[7], &opts[8],
		&opts[9], &opts[10], &parser, &c.Provider, &c.Model, &opts[11], &opts[12], &opts[13], &opts[14], &opts[15],
		&opts[16], &opts[17], &opts[18], &c.CreatedAt, &c.IssuedOn, &c.Corrected, &c.EmployerTaxNo, &c.UnpaidPeriods,
		&c.Review); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Certificate{}, ErrNotFound
		}
		return Certificate{}, err
	}
	c.Visibility, c.Parser = scope.Visibility(vis), Parser(parser)
	var err error
	if c.Gross, err = decimal.NewFromString(gross); err != nil {
		return Certificate{}, err
	}
	if c.Lohnsteuer, err = decimal.NewFromString(lst); err != nil {
		return Certificate{}, err
	}
	targets := []**decimal.Decimal{&c.Soli, &c.Kirchensteuer, &c.KirchensteuerSpouse, &c.WageReplacement, &c.CommuteTaxFree,
		&c.CommuteFlatTaxed, &c.RVEmployer, &c.RVEmployee, &c.KVEmployee, &c.PVEmployee, &c.AVEmployee, &c.KirchensteuerOneOff,
		&c.KirchensteuerOneOffSpouse, &c.RVEmployerProf, &c.RVEmployeeProf, &c.KVEmployerFree, &c.PKVEmployerFree,
		&c.PVEmployerFree, &c.PKVReported}
	for i, t := range targets {
		if err := (optDec{t}).scan(opts[i]); err != nil {
			return Certificate{}, err
		}
	}
	return c, nil
}

// fixPayslip stores the owner's values for one of their payslips (parser manual: no parser overwrites
// them, and they count although the parsed values were implausible). The figures and totals carry
// the fixed values.
func fixPayslip(ctx context.Context, tx pgx.Tx, id uuid.UUID, f PayslipFix) (scope.Visibility, error) {
	old, err := scanPayslip(tx.QueryRow(ctx, `SELECT `+payslipColumns+` FROM payslips WHERE id = $1 AND owner_id = lh_user_id()
		FOR UPDATE`, id))
	if err != nil {
		return "", err
	}
	fixed := old.PayslipData
	fixed.Gross, fixed.TaxGross, fixed.Lohnsteuer, fixed.Soli, fixed.Kirchensteuer = f.Gross, f.TaxGross, f.Lohnsteuer, f.Soli, f.Kirchensteuer
	fixed.Net, fixed.Payout = f.Net, f.Payout
	figures, attrs, withheld, social := storedSlipFigures(fixed)
	var vis string
	var period any
	if f.Period != nil {
		period = time.Date(f.Period.Year(), f.Period.Month(), 1, 0, 0, 0, 0, time.UTC)
	}
	var employer any
	if f.Employer != nil {
		employer = truncate(*f.Employer, 200)
	}
	err = tx.QueryRow(ctx, `UPDATE payslips SET gross = $2::numeric, tax_gross = $3::numeric,
			net = $4::numeric, payout = $5::numeric, parser = 'manual',
			review = NULL, parser_version = $6, employer = COALESCE($7::text, employer), period = COALESCE($8::date, period),
			figures = $9::jsonb, attrs = $10::jsonb, withheld_tax = $11::numeric, social_contrib = $12::numeric,
			lohnsteuer = NULL, soli = NULL, kirchensteuer = NULL, kv = NULL, pv = NULL, rv = NULL, av = NULL, bav = NULL,
			bav_employer = NULL, ytd_lohnsteuer = NULL, tax_class = NULL, faktor = NULL
		WHERE id = $1 AND owner_id = lh_user_id() RETURNING visibility`, id, f.Gross.String(), num(f.TaxGross),
		f.Net.String(), num(f.Payout), ParserVersion, employer, period,
		figures, attrs, num(withheld), num(social)).Scan(&vis)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	return scope.Visibility(vis), err
}

// stalePayrollDocuments lists the caller's documents whose payslip or certificate an older parser
// read (manual payslips excepted), with the kind stored for them.
// stalePayrollDocuments are the caller's documents whose rows an older parser wrote; year > 0 keeps
// the payslips of that year's periods and that year's certificates.
func stalePayrollDocuments(ctx context.Context, tx pgx.Tx, year int) ([]staleDoc, error) {
	rows, err := tx.Query(ctx, `SELECT document_id, 'payslip', parser FROM payslips
			WHERE owner_id = lh_user_id() AND parser_version < $1 AND parser <> 'manual'
			  AND ($2 = 0 OR extract(year FROM period)::int = $2)
		UNION ALL
		SELECT document_id, 'certificate', parser FROM wage_certificates WHERE owner_id = lh_user_id() AND parser_version < $1
			  AND ($2 = 0 OR year = $2)
		ORDER BY 1`, ParserVersion, year)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (staleDoc, error) {
		var d staleDoc
		var kind, parser string
		err := r.Scan(&d.documentID, &kind, &parser)
		d.kind, d.parser = Kind(kind), Parser(parser)
		return d, err
	})
}

type staleDoc struct {
	documentID uuid.UUID
	kind       Kind
	parser     Parser
}

// ownPayslipOfDocument returns the caller's payslip read from a document.
func ownPayslipOfDocument(ctx context.Context, tx pgx.Tx, documentID uuid.UUID) (Payslip, error) {
	return scanPayslip(tx.QueryRow(ctx, `SELECT `+payslipColumns+` FROM payslips WHERE document_id = $1 AND owner_id = lh_user_id()`,
		documentID))
}

// ownCertificateOfDocument returns the caller's certificate read from a document.
func ownCertificateOfDocument(ctx context.Context, tx pgx.Tx, documentID uuid.UUID) (Certificate, error) {
	return scanCertificate(tx.QueryRow(ctx, `SELECT `+certificateColumns+` FROM wage_certificates
		WHERE document_id = $1 AND owner_id = lh_user_id()`, documentID))
}

// markReviewed stores the review codes and the current parser version on a row whose values stay
// (an LLM reading the deterministic parser cannot replace).
func markReviewed(ctx context.Context, tx pgx.Tx, table string, id uuid.UUID, review string) error {
	q := `UPDATE payslips SET review = NULLIF($2, ''), parser_version = $3 WHERE id = $1 AND owner_id = lh_user_id()`
	if table == "certificate" {
		q = `UPDATE wage_certificates SET review = NULLIF($2, ''), parser_version = $3 WHERE id = $1 AND owner_id = lh_user_id()`
	}
	_, err := tx.Exec(ctx, q, id, truncate(review, 200), ParserVersion)
	return err
}

// deleteOwnPayslipOfDocument removes the caller's payslip of a document (it turned out to be a
// certificate or no payroll document at all), with its salary links.
func deleteOwnPayslipOfDocument(ctx context.Context, tx pgx.Tx, documentID uuid.UUID) error {
	if err := deleteSalaryLinks(ctx, tx, documentID); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `DELETE FROM payslips WHERE document_id = $1 AND owner_id = lh_user_id()`, documentID)
	return err
}

func deleteOwnCertificateOfDocument(ctx context.Context, tx pgx.Tx, documentID uuid.UUID) error {
	_, err := tx.Exec(ctx, `DELETE FROM wage_certificates WHERE document_id = $1 AND owner_id = lh_user_id()`, documentID)
	return err
}

// upsertNotice records a notice mail once and returns it with its current status; inserted is
// false when it was recorded before.
func upsertNotice(ctx context.Context, tx pgx.Tx, sc scope.Scope, emailID uuid.UUID, at time.Time) (Notice, bool, error) {
	n := Notice{EmailID: emailID}
	var inserted bool
	err := tx.QueryRow(ctx, `INSERT INTO payslip_notices (owner_id, household_id, email_id, received_at) VALUES ($1, $2, $3, $4)
		ON CONFLICT (owner_id, email_id) DO UPDATE SET email_id = EXCLUDED.email_id
		RETURNING id, received_at, status, (xmax = 0)`, sc.UserID, sc.HouseholdID, emailID, at).
		Scan(&n.ID, &n.ReceivedAt, &n.Status, &inserted)
	return n, inserted, err
}

func openNotices(ctx context.Context, tx pgx.Tx) ([]Notice, error) {
	rows, err := tx.Query(ctx, `SELECT id, email_id, received_at, status FROM payslip_notices
		WHERE owner_id = lh_user_id() AND status = 'open' ORDER BY received_at DESC LIMIT 24`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Notice, error) {
		var n Notice
		err := r.Scan(&n.ID, &n.EmailID, &n.ReceivedAt, &n.Status)
		return n, err
	})
}

func dismissNotice(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	tag, err := tx.Exec(ctx, `UPDATE payslip_notices SET status = 'dismissed' WHERE id = $1 AND owner_id = lh_user_id()
		AND status = 'open'`, id)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// A notice announces the payslip of the month it arrives in, or of the month before when it comes
// in the first half of a month: noticeFor is that window for a payslip period, in SQL.
const noticeFor = `received_at >= %[1]s AND received_at < %[1]s + interval '1 month 15 days'`

// resolveNotice closes the oldest open notice received for the payslip's month: the PDF it
// announced has arrived. A month whose payslip already resolved a notice (a second copy of the
// payslip) resolves none.
func resolveNotice(ctx context.Context, tx pgx.Tx, payslipID uuid.UUID, period time.Time) (uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `UPDATE payslip_notices SET status = 'done', payslip_id = $1
		WHERE id = (SELECT id FROM payslip_notices WHERE owner_id = lh_user_id() AND status = 'open'
			AND `+fmt.Sprintf(noticeFor, "$2::date")+`
			AND NOT EXISTS (SELECT 1 FROM payslip_notices n JOIN payslips p ON p.id = n.payslip_id
				WHERE n.owner_id = lh_user_id() AND p.period = $2::date)
			ORDER BY received_at LIMIT 1)
		RETURNING id`, payslipID, period).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, nil
	}
	return id, err
}

// resolveNoticeByPayslip closes a new open notice whose payslip is in already (the PDF came before
// the notice was read): the caller's payslip of the notice's month no other notice resolved.
func resolveNoticeByPayslip(ctx context.Context, tx pgx.Tx, noticeID uuid.UUID) (bool, error) {
	tag, err := tx.Exec(ctx, `UPDATE payslip_notices x SET status = 'done', payslip_id = (
			SELECT p.id FROM payslips p WHERE p.owner_id = lh_user_id()
				AND x.received_at >= p.period AND x.received_at < p.period + interval '1 month 15 days'
				AND NOT EXISTS (SELECT 1 FROM payslip_notices n JOIN payslips q ON q.id = n.payslip_id
					WHERE n.owner_id = lh_user_id() AND q.period = p.period)
			ORDER BY p.period DESC, p.created_at LIMIT 1)
		WHERE x.id = $1 AND x.owner_id = lh_user_id() AND x.status = 'open' AND EXISTS (
			SELECT 1 FROM payslips p WHERE p.owner_id = lh_user_id()
				AND x.received_at >= p.period AND x.received_at < p.period + interval '1 month 15 days'
				AND NOT EXISTS (SELECT 1 FROM payslip_notices n JOIN payslips q ON q.id = n.payslip_id
					WHERE n.owner_id = lh_user_id() AND q.period = p.period))`, noticeID)
	return err == nil && tag.RowsAffected() == 1, err
}

// allNotices lists every notice of the caller (the upkeep).
func allNotices(ctx context.Context, tx pgx.Tx) ([]Notice, error) {
	rows, err := tx.Query(ctx, `SELECT id, email_id, received_at, status FROM payslip_notices
		WHERE owner_id = lh_user_id() ORDER BY received_at, id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Notice, error) {
		var n Notice
		err := r.Scan(&n.ID, &n.EmailID, &n.ReceivedAt, &n.Status)
		return n, err
	})
}

// redateNotice dates a notice by its mail; a notice the pairing resolved opens again for a new
// pairing (repairNotices), a dismissed one stays dismissed.
func redateNotice(ctx context.Context, tx pgx.Tx, id uuid.UUID, at time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE payslip_notices SET received_at = $2,
		status = CASE WHEN status = 'done' THEN 'open' ELSE status END,
		payslip_id = CASE WHEN status = 'done' THEN NULL ELSE payslip_id END
		WHERE id = $1 AND owner_id = lh_user_id()`, id, at)
	return err
}

// repairNotices pairs the open notices with the payslips again, month by month (one payslip per
// month: the first stored).
func repairNotices(ctx context.Context, tx pgx.Tx) error {
	rows, err := tx.Query(ctx, `SELECT DISTINCT ON (period) id, period FROM payslips WHERE owner_id = lh_user_id()
		ORDER BY period, created_at, id`)
	if err != nil {
		return err
	}
	type slip struct {
		id     uuid.UUID
		period time.Time
	}
	slips, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (slip, error) {
		var p slip
		err := r.Scan(&p.id, &p.period)
		return p, err
	})
	if err != nil {
		return err
	}
	for _, p := range slips {
		if _, err := resolveNotice(ctx, tx, p.id, p.period); err != nil {
			return err
		}
	}
	return nil
}

// setDerivedVisibility follows a document's visibility change (§9.1, documents.Derived).
func setDerivedVisibility(ctx context.Context, tx pgx.Tx, documentID uuid.UUID, v scope.Visibility) error {
	if _, err := tx.Exec(ctx, `UPDATE payslips SET visibility = $2 WHERE document_id = $1`, documentID, string(v)); err != nil {
		return err
	}
	if err := setMatchesVisibility(ctx, tx, documentID, v); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE wage_certificates SET visibility = $2 WHERE document_id = $1`, documentID, string(v))
	return err
}

func deleteDerived(ctx context.Context, tx pgx.Tx, documentID uuid.UUID) error {
	if err := deleteSalaryLinks(ctx, tx, documentID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM payslips WHERE document_id = $1`, documentID); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `DELETE FROM wage_certificates WHERE document_id = $1`, documentID)
	return err
}
