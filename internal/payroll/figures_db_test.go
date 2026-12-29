package payroll

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/platform/payrollsys"
	"github.com/siriusfreak/lifeholder/migrations"
	"github.com/siriusfreak/lifeholder/sdk/db"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The figures of migration 20270204030000 (ADR 0007 §2): what the backfill wrote for rows of the
// release before them equals their German columns, and since the contract release
// (20270204230400, T10) the store writes and reads the figures alone: the German columns of a new
// row stay empty, an older row keeps columns equal to its figures.

// superConn connects to the test database as the container's superuser, whom RLS does not apply
// to: the checks below read every row of every household.
func superConn(t testing.TB, d *dbtest.DB) *pgx.Conn {
	t.Helper()
	u, err := url.Parse(os.Getenv(dbtest.EnvURL))
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + d.Name
	conn, err := pgx.Connect(context.Background(), u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(context.Background()) })
	return conn
}

// checkStoredFigures: every payslip and certificate in the database carries the figures, attrs and
// totals this package writes for the values it reads back from them (storedSlipFigures,
// storedCertificateFigures), and a row that still has German columns (written before the contract)
// has them equal to its figures (testdata/figures_parity.sql, the rehearsal's query). It returns the
// number of rows it checked.
func checkStoredFigures(t testing.TB, d *dbtest.DB) (slips, certs int) {
	t.Helper()
	ctx := context.Background()
	conn := superConn(t, d)
	rows, err := conn.Query(ctx, `SELECT `+payslipColumns+` FROM payslips ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	var all []Payslip
	for rows.Next() {
		p, err := scanPayslip(rows)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, p)
	}
	if rows.Close(); rows.Err() != nil {
		t.Fatal(rows.Err())
	}
	for _, p := range all {
		figures, attrs, withheld, social := storedSlipFigures(p.PayslipData)
		var ok bool
		var stored [4]*string
		if err := conn.QueryRow(ctx, `SELECT figures = $2::jsonb AND attrs = $3::jsonb
				AND withheld_tax IS NOT DISTINCT FROM $4::numeric AND social_contrib IS NOT DISTINCT FROM $5::numeric,
			figures::text, attrs::text, withheld_tax::text, social_contrib::text
			FROM payslips p WHERE id = $1`, p.ID, figures, attrs, num(withheld), num(social)).
			Scan(&ok, &stored[0], &stored[1], &stored[2], &stored[3]); err != nil {
			t.Fatal(err)
		}
		if !ok {
			t.Errorf("payslip %s (%s %s, parser %s): stored %s %s %v %v; Go %s %s %v %v",
				p.ID, p.Employer, p.Period.Format("2006-01"), p.Parser, deref(stored[0]), deref(stored[1]), deref(stored[2]),
				deref(stored[3]), figures, attrs, withheld, social)
		}
	}
	rows, err = conn.Query(ctx, `SELECT `+certificateColumns+` FROM wage_certificates ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	var cs []Certificate
	for rows.Next() {
		c, err := scanCertificate(rows)
		if err != nil {
			t.Fatal(err)
		}
		cs = append(cs, c)
	}
	if rows.Close(); rows.Err() != nil {
		t.Fatal(rows.Err())
	}
	for _, c := range cs {
		figures := storedCertificateFigures(c.CertificateData)
		var ok bool
		var stored string
		if err := conn.QueryRow(ctx, `SELECT figures = $2::jsonb, figures::text FROM wage_certificates c WHERE id = $1`,
			c.ID, figures).Scan(&ok, &stored); err != nil {
			t.Fatal(err)
		}
		if !ok {
			t.Errorf("certificate %s (%s %d): stored %s, Go %s", c.ID, c.Employer, c.Year, stored, figures)
		}
	}
	// The rows with German columns, written without the functions (the rehearsal's query).
	parity, err := os.ReadFile("testdata/figures_parity.sql")
	if err != nil {
		t.Fatal(err)
	}
	prows, err := conn.Query(ctx, string(parity))
	if err != nil {
		t.Fatal(err)
	}
	for prows.Next() {
		var of string
		var total, filled, mismatched int
		var parsers *string
		if err := prows.Scan(&of, &total, &filled, &mismatched, &parsers); err != nil {
			t.Fatal(err)
		}
		if mismatched != 0 || of == "payslips" && total != len(all) || of == "wage_certificates" && total != len(cs) {
			t.Errorf("figures_parity.sql: %s: %d rows, %d with figures, %d mismatched", of, total, filled, mismatched)
		}
	}
	if prows.Close(); prows.Err() != nil {
		t.Fatal(prows.Err())
	}
	return len(all), len(cs)
}

// checkNoGermanColumns: no payslip or certificate has a German column set, as this release writes
// them (the contract, ADR 0007 §2).
func checkNoGermanColumns(t testing.TB, d *dbtest.DB) {
	t.Helper()
	var slips, certs int
	if err := superConn(t, d).QueryRow(context.Background(), `SELECT
			(SELECT count(*) FROM payslips WHERE num_nonnulls(lohnsteuer, soli, kirchensteuer, kv, pv, rv, av, bav, bav_employer,
				ytd_lohnsteuer, tax_class, faktor) > 0),
			(SELECT count(*) FROM wage_certificates WHERE num_nonnulls(lohnsteuer, soli, kirchensteuer, kirchensteuer_spouse,
				kirchensteuer_oneoff, kirchensteuer_oneoff_spouse, wage_replacement, commute_tax_free, commute_flat_taxed,
				rv_employer, rv_employer_prof, rv_employee, rv_employee_prof, kv_employer_free, pkv_employer_free,
				pv_employer_free, kv_employee, pv_employee, av_employee, pkv_reported) > 0)`).Scan(&slips, &certs); err != nil {
		t.Fatal(err)
	}
	if slips != 0 || certs != 0 {
		t.Errorf("rows with German columns written after the contract: %d payslips, %d certificates", slips, certs)
	}
}

// migrationsAt is the core ledger up to cutoff: an older release's schema.
func migrationsAt(t *testing.T, cutoff string) fs.FS {
	t.Helper()
	out := fstest.MapFS{}
	names, err := fs.Glob(migrations.FS, "*.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		if v, _, _ := strings.Cut(n, "_"); v > cutoff {
			continue
		}
		b, err := fs.ReadFile(migrations.FS, n)
		if err != nil {
			t.Fatal(err)
		}
		out[n] = &fstest.MapFile{Data: b}
	}
	return out
}

// insertOldShapePayslip writes a payslip as the release before the figures did: the German columns
// and nothing of the new ones (upsertPayslip of that release).
func insertOldShapePayslip(t *testing.T, d *dbtest.DB, sc scope.Scope, doc uuid.UUID, parser Parser, p PayslipData) uuid.UUID {
	t.Helper()
	benefits, err := json.Marshal(nonNil(p.Benefits))
	if err != nil {
		t.Fatal(err)
	}
	var taxClass any
	if p.TaxClass >= 1 && p.TaxClass <= 6 {
		taxClass = p.TaxClass
	}
	var id uuid.UUID
	err = d.InScope(context.Background(), sc, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `INSERT INTO payslips (owner_id, household_id, visibility, document_id, employer,
				period, currency, gross, tax_gross, lohnsteuer, soli, kirchensteuer, kv, pv, rv, av, net, payout, tax_class, faktor, bav,
				benefits, parser, provider, model, one_off, kind, issued_on, equity, ytd_tax_gross, ytd_lohnsteuer, review,
				parser_version, equity_kind, equity_sold, bav_employer, equity_free, vacation_taken)
			VALUES ($1, $2, 'private', $3, $4, $5, $6, $7::numeric, $8::numeric, $9::numeric, $10::numeric, $11::numeric, $12::numeric,
				$13::numeric, $14::numeric, $15::numeric, $16::numeric, $17::numeric, $18, $19::numeric, $20::numeric, $21, $22,
				NULLIF($23, ''), NULLIF($23, ''), $24::numeric, $25, $26, $27::numeric, $28::numeric, $29::numeric, NULLIF($30, ''), $31,
				$32, $33::numeric, $34::numeric, $35::numeric, $36::numeric)
			RETURNING id`,
			sc.UserID, sc.HouseholdID, doc, truncate(p.Employer, 200), p.Period, p.Currency, p.Gross.String(), num(p.TaxGross),
			num(p.Lohnsteuer), num(p.Soli), num(p.Kirchensteuer), num(p.KV), num(p.PV), num(p.RV), num(p.AV), p.Net.String(),
			num(p.Payout), taxClass, num(p.Faktor), num(p.BAV), benefits, string(parser), llmProvider(parser), num(p.OneOff),
			string(p.Kind), p.IssuedOn, num(p.Equity), num(p.YTDTaxGross), num(p.YTDLohnsteuer), checkPayslip(p), ParserVersion,
			equityKindOf(p), num(equitySoldOf(p)), num(p.BAVEmployer), num(equityFreeOf(p)), num(p.VacationTaken)).Scan(&id)
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func llmProvider(p Parser) string {
	if p == ParserLLM {
		return "fake"
	}
	return ""
}

// insertOldShapeCertificate writes a certificate's line columns only.
func insertOldShapeCertificate(t *testing.T, d *dbtest.DB, sc scope.Scope, doc uuid.UUID, c CertificateData) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	err := d.InScope(context.Background(), sc, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `INSERT INTO wage_certificates (owner_id, household_id, visibility, document_id,
				employer, year, period_from, period_to, gross, lohnsteuer, soli, kirchensteuer, kirchensteuer_spouse, wage_replacement,
				commute_tax_free, commute_flat_taxed, rv_employer, rv_employee, kv_employee, pv_employee, av_employee, parser,
				kirchensteuer_oneoff, kirchensteuer_oneoff_spouse, rv_employer_prof, rv_employee_prof, kv_employer_free,
				pkv_employer_free, pv_employer_free, pkv_reported, issued_on, corrected, employer_tax_no, unpaid_periods, parser_version)
			VALUES ($1, $2, 'household', $3, $4, $5, $6, $7, $8::numeric, $9::numeric, $10::numeric, $11::numeric, $12::numeric,
				$13::numeric, $14::numeric, $15::numeric, $16::numeric, $17::numeric, $18::numeric, $19::numeric, $20::numeric, 'datev',
				$21::numeric, $22::numeric, $23::numeric, $24::numeric, $25::numeric, $26::numeric, $27::numeric, $28::numeric, $29,
				$30, NULLIF($31, ''), NULLIF($32, ''), $33)
			RETURNING id`,
			sc.UserID, sc.HouseholdID, doc, c.Employer, c.Year, c.PeriodFrom, c.PeriodTo, c.Gross.String(), c.Lohnsteuer.String(),
			num(c.Soli), num(c.Kirchensteuer), num(c.KirchensteuerSpouse), num(c.WageReplacement), num(c.CommuteTaxFree),
			num(c.CommuteFlatTaxed), num(c.RVEmployer), num(c.RVEmployee), num(c.KVEmployee), num(c.PVEmployee), num(c.AVEmployee),
			num(c.KirchensteuerOneOff), num(c.KirchensteuerOneOffSpouse), num(c.RVEmployerProf), num(c.RVEmployeeProf),
			num(c.KVEmployerFree), num(c.PKVEmployerFree), num(c.PVEmployerFree), num(c.PKVReported), c.IssuedOn, c.Corrected,
			truncate(c.EmployerTaxNo, 20), truncate(c.UnpaidPeriods, 200), ParserVersion).Scan(&id)
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// oldShapeRows stores every payroll fixture as the previous release stored it: each payslip as
// read by the layout parser, again as an LLM reading and as the owner's fixed row (parser manual),
// each certificate, and a payslip without any German value. It returns the payslips' and
// certificates' ids.
func oldShapeRows(t *testing.T, db *dbtest.DB, hh dbtest.Household) (slips, certs []uuid.UUID) {
	t.Helper()
	for _, text := range payrollFixtures() {
		switch Detect(text, "payslip") {
		case KindPayslip:
			p, err := ParsePayslip(text)
			if err != nil {
				continue
			}
			for _, parser := range []Parser{ParserDATEV, ParserLLM, ParserManual} {
				doc := addDocument(t, db, hh.A, scope.Private, "payslip", text)
				slips = append(slips, insertOldShapePayslip(t, db, hh.A, doc, parser, p))
			}
		case KindCertificate:
			c, err := ParseCertificate(text)
			if err != nil {
				continue
			}
			doc := addDocument(t, db, hh.B, scope.Household, "payslip", text)
			certs = append(certs, insertOldShapeCertificate(t, db, hh.B, doc, c))
		}
	}
	bare := PayslipData{Period: time.Date(2025, 5, 1, 0, 0, 0, 0, time.UTC), Currency: "EUR", Gross: d("538"), Net: d("538"),
		Kind: PayslipRegular}
	doc := addDocument(t, db, hh.A, scope.Private, "payslip", "Minijob Mai 2025")
	slips = append(slips, insertOldShapePayslip(t, db, hh.A, doc, ParserLLM, bare))
	return slips, certs
}

// An installation upgrading from the release before the figures: the migration fills every stored
// payslip's and certificate's figures from its columns, leaves updated_at and the stored parser
// ids as they were, and the parser CHECKs keep accepting every stored id.
func TestFiguresBackfillOnUpgrade(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t, dbtest.WithMigrations(migrationsAt(t, "20270204010000")))
	hh := d.SeedHousehold(t)
	slipIDs, certIDs := oldShapeRows(t, d, hh)
	conn := superConn(t, d)
	stamps := func() map[uuid.UUID]string {
		rows, err := conn.Query(ctx, `SELECT id, updated_at::text || ' ' || parser FROM payslips
			UNION ALL SELECT id, updated_at::text || ' ' || parser FROM wage_certificates`)
		if err != nil {
			t.Fatal(err)
		}
		out := map[uuid.UUID]string{}
		for rows.Next() {
			var id uuid.UUID
			var s string
			if err := rows.Scan(&id, &s); err != nil {
				t.Fatal(err)
			}
			out[id] = s
		}
		return out
	}
	before := stamps()
	// What the previous release's start filled, so the contract's preflight passes (T10).
	if _, err := conn.Exec(ctx, `UPDATE households SET country = 'DE', timezone = 'Europe/Berlin'`); err != nil {
		t.Fatal(err)
	}

	if err := db.Migrate(ctx, d.OwnerDSN, migrations.FS, discard); err != nil {
		t.Fatal(err)
	}

	after := stamps()
	if len(after) != len(slipIDs)+len(certIDs) || len(after) != len(before) {
		t.Fatalf("rows: %d before, %d after, %d stored", len(before), len(after), len(slipIDs)+len(certIDs))
	}
	for id, s := range before {
		if after[id] != s {
			t.Errorf("row %s: updated_at and parser %q, before %q", id, after[id], s)
		}
	}
	// FORCE ROW LEVEL SECURITY and the touch triggers are back on both tables.
	var forced, touching int
	if err := conn.QueryRow(ctx, `SELECT (SELECT count(*) FROM pg_class WHERE relname IN ('payslips', 'wage_certificates')
			AND relforcerowsecurity AND relrowsecurity),
		(SELECT count(*) FROM pg_trigger WHERE tgname IN ('payslips_touch', 'wage_certificates_touch') AND tgenabled = 'O')`).
		Scan(&forced, &touching); err != nil {
		t.Fatal(err)
	}
	if forced != 2 || touching != 2 {
		t.Errorf("after the migration: %d tables with FORCE RLS, %d touch triggers enabled", forced, touching)
	}
	slips, certs := checkStoredFigures(t, d)
	if slips != len(slipIDs) || certs != len(certIDs) || slips < 60 || certs < 6 {
		t.Errorf("checked %d payslips and %d certificates of %d and %d", slips, certs, len(slipIDs), len(certIDs))
	}
	var empty, filled int
	if err := conn.QueryRow(ctx, `SELECT count(*) FILTER (WHERE figures = '{}'), count(*) FILTER (WHERE figures ? 'de:lohnsteuer')
		FROM payslips`).Scan(&empty, &filled); err != nil {
		t.Fatal(err)
	}
	t.Logf("backfilled %d payslips (%d without any German value) and %d certificates", slips, empty, certs)
	if empty != 1 || filled < 60 {
		t.Errorf("payslips without figures %d (want the bare one), with Lohnsteuer %d", empty, filled)
	}
	// The contract release (T10) took the triggers and the functions away; the rows keep their columns.
	var left int
	if err := conn.QueryRow(ctx, `SELECT (SELECT count(*) FROM pg_proc WHERE proname LIKE 'payroll\_%\_de\_%')
		+ (SELECT count(*) FROM pg_trigger WHERE tgname IN ('payslips_de_figures', 'wage_certificates_de_figures'))`).Scan(&left); err != nil || left != 0 {
		t.Errorf("functions and triggers after the contract: %d %v", left, err)
	}
}

// This release writes the figures alone (the triggers went with the contract): every fixture parsed
// by the service, an LLM reading, the owner's fix and a re-parse store figures that read back as
// written, and no German column.
func TestServiceWritesFiguresItself(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	conn := superConn(t, f.db)
	f.ex.err = errors.New("no model in this test")
	parsed := 0
	for name, text := range payrollFixtures() {
		owner := f.hh.A
		if Detect(text, "payslip") == KindCertificate {
			owner = f.hh.B
		}
		_, err := f.svc.ParseDocument(ctx, owner, addDocument(t, f.db, owner, scope.Household, "payslip", text))
		switch {
		case err == nil:
			parsed++
		case errors.Is(err, ErrNotPayroll), errors.Is(err, ErrUnparsed), strings.Contains(err.Error(), "no model"):
		default:
			t.Fatalf("%s: %v", name, err)
		}
	}
	// An LLM reading (the scan the layout parser cannot read).
	f.ex.err = nil
	f.ex.res = llmPayslip(`{"employer": "Muster Werke GmbH", "period": "2025-06", "gross": "9550.00", "tax_gross": "9500.00",
		"lohnsteuer": "1700.00", "soli": "", "kirchensteuer": "153.00", "kv": "", "pv": "120.00", "rv": "748.65", "av": "104.65",
		"net": "6896.70", "payout": "6159.81", "tax_class": "3", "bav": "50.00"}`)
	llmDoc := addDocument(t, f.db, f.hh.A, scope.Private, "payslip", "Lohnabrechnung Juni 2025 (Scan, unleserlich)")
	res, err := f.svc.ParseDocument(ctx, f.hh.A, llmDoc)
	if err != nil || res.Parser != ParserLLM {
		t.Fatalf("llm reading: %+v %v", res, err)
	}
	// A row written before the contract keeps German columns; give this one stale ones, which the
	// owner's fix below must empty rather than leave beside the new figures.
	if _, err := conn.Exec(ctx, `UPDATE payslips SET lohnsteuer = 1, soli = 1, tax_class = 1 WHERE id = $1`, res.RecordID); err != nil {
		t.Fatal(err)
	}
	// The owner's fix: Lohnsteuer and Kirchensteuer change, Soli goes, KV to AV stay.
	lst, kist := d("1800"), d("5.5")
	if err := f.svc.FixPayslip(ctx, f.hh.A, res.RecordID, PayslipFix{Gross: d("9550"), Net: d("6896.70"), Lohnsteuer: &lst,
		Kirchensteuer: &kist}); err != nil {
		t.Fatal(err)
	}
	var figures, attrs, withheld, social string
	if err := conn.QueryRow(ctx, `SELECT figures::text, attrs::text, withheld_tax::text, social_contrib::text FROM payslips WHERE id = $1`,
		res.RecordID).Scan(&figures, &attrs, &withheld, &social); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(figures, `"de:lohnsteuer": 1800.00`) || strings.Contains(figures, "de:soli") || withheld != "1805.50" ||
		social != "973.30" || attrs != `{"de:tax_class": "3"}` {
		t.Errorf("fixed payslip: figures %s attrs %s withheld %s social %s", figures, attrs, withheld, social)
	}
	// A re-parse by an older parser version's rows (ParserVersion moves): the stored rows follow, and
	// German columns a row kept from before the contract (stale here) are emptied.
	if _, err := conn.Exec(ctx, `UPDATE payslips SET parser_version = 1, lohnsteuer = 1, kv = 1, faktor = 1 WHERE parser = 'datev'`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `UPDATE wage_certificates SET parser_version = 1, lohnsteuer = 1, kv_employee = 1, pkv_reported = 1`); err != nil {
		t.Fatal(err)
	}
	for _, sc := range []scope.Scope{f.hh.A, f.hh.B} {
		if _, err := f.svc.Reparse(ctx, sc); err != nil {
			t.Fatal(err)
		}
	}
	checkNoGermanColumns(t, f.db)
	slips, certs := checkStoredFigures(t, f.db)
	if parsed < 25 || slips < 20 || certs < 6 {
		t.Errorf("parsed %d, checked %d payslips and %d certificates", parsed, slips, certs)
	}
}

func llmPayslip(js string) *llm.Extraction {
	return &llm.Extraction{Provider: "fake", Model: "m", JSON: json.RawMessage(js)}
}

// The parser columns accept the vocabulary shape: the stored ids, a pack's namespaced id; nothing
// else.
func TestParserShapeCheck(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	for _, tc := range []struct {
		parser string
		ok     bool
	}{
		{"datev", true}, {"llm", true}, {"manual", true}, {"nl:nmbrs", true}, {"nl:loket_nl", true},
		{"", false}, {"NL:nmbrs", false}, {"nl:", false}, {"nl:1x", false}, {"nl:nm-brs", false}, {"a:b:c", false},
		{"x" + strings.Repeat("y", 40), false},
	} {
		doc := addDocument(t, f.db, f.hh.A, scope.Private, "payslip", "x")
		err := f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO payslips (owner_id, household_id, document_id, period, gross, net, parser)
				VALUES ($1, $2, $3, '2026-10-01', 1, 1, $4)`, f.hh.A.UserID, f.hh.A.HouseholdID, doc, tc.parser)
			if err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `INSERT INTO wage_certificates (owner_id, household_id, document_id, year, gross, figures, parser)
				VALUES ($1, $2, $3, 2025, 1, '{"de:lstb.4": 1}', $4)`, f.hh.A.UserID, f.hh.A.HouseholdID, doc, tc.parser)
			return err
		})
		if (err == nil) != tc.ok {
			t.Errorf("parser %q: %v", tc.parser, err)
		}
		if tc.ok != payrollsys.ValidParserID(tc.parser) {
			t.Errorf("parser %q: the CHECK says %v, payrollsys.ValidParserID the opposite", tc.parser, tc.ok)
		}
	}
}
