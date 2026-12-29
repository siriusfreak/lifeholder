-- The contract release's preflight (roadmap T10, ADR 0011 §1): it changes nothing, it only refuses to go on. The
-- files after it are the rollback boundary (the previous release's image does not run on what they leave), so
-- every row they would reject is found here first, while the database is still the previous release's: a refusal
-- rolls this transaction back and the previous release starts as before. Every problem is reported at once.
--
-- What must hold:
--   * every tax year is linked to its tax unit (20270204230200 makes tax_years.tax_unit_id NOT NULL). The previous
--     release links every year at its start (tax: tax units linked) and on every evaluation; a year whose household
--     has no persons yet (identity fills them at its start, before tax) stays unlinked;
--   * every household has its country and time zone (20270204230300 makes both NOT NULL). The previous release
--     fills them at its start (identity: household settings filled) for every household with a member;
--   * every payslip's and wage certificate's figures, attrs and totals equal its German columns
--     (20270204230400 drops the triggers that kept them so, and the code reads only the figures from now on). The
--     query is internal/payroll/testdata/figures_parity.sql's, without the migration's functions.
--
-- FORCE ROW LEVEL SECURITY hides every row from the migrating owner (NOBYPASSRLS), so it is lifted on the tables
-- read and put back (ADR 0011 §2).
-- +goose Up
ALTER TABLE tax_years NO FORCE ROW LEVEL SECURITY;
ALTER TABLE households NO FORCE ROW LEVEL SECURITY;
ALTER TABLE payslips NO FORCE ROW LEVEL SECURITY;
ALTER TABLE wage_certificates NO FORCE ROW LEVEL SECURITY;

-- +goose StatementBegin
DO $$
DECLARE
    years integer;
    homes integer;
    slips integer;
    certs integer;
    problems text[] := '{}';
BEGIN
    SELECT count(*) INTO years FROM tax_years WHERE tax_unit_id IS NULL;
    IF years > 0 THEN
        problems := problems || format('%s tax year(s) without a tax unit (SELECT id, household_id, year FROM tax_years WHERE tax_unit_id IS NULL): start the previous release once, so its start links them ("tax: tax units linked"); a household without persons gets them from identity''s start first', years);
    END IF;

    SELECT count(*) INTO homes FROM households WHERE country IS NULL OR timezone IS NULL;
    IF homes > 0 THEN
        problems := problems || format('%s household(s) without a country or time zone (SELECT id, name FROM households WHERE country IS NULL OR timezone IS NULL): start the previous release once, so its start fills them ("identity: household settings filled"); a household without any member is never filled: give it a member, delete it, or set both columns by hand', homes);
    END IF;

    SELECT count(*) INTO slips FROM payslips WHERE
            (figures->>'de:lohnsteuer')::numeric     IS DISTINCT FROM lohnsteuer
         OR (figures->>'de:soli')::numeric           IS DISTINCT FROM soli
         OR (figures->>'de:kirchensteuer')::numeric  IS DISTINCT FROM kirchensteuer
         OR (figures->>'de:kv')::numeric             IS DISTINCT FROM kv
         OR (figures->>'de:pv')::numeric             IS DISTINCT FROM pv
         OR (figures->>'de:rv')::numeric             IS DISTINCT FROM rv
         OR (figures->>'de:av')::numeric             IS DISTINCT FROM av
         OR (figures->>'de:bav')::numeric            IS DISTINCT FROM bav
         OR (figures->>'de:bav_employer')::numeric   IS DISTINCT FROM bav_employer
         OR (figures->>'de:ytd_lohnsteuer')::numeric IS DISTINCT FROM ytd_lohnsteuer
         OR (SELECT count(*) FROM jsonb_object_keys(figures)) <> num_nonnulls(lohnsteuer, soli, kirchensteuer, kv, pv, rv, av, bav,
                                                                             bav_employer, ytd_lohnsteuer)
         OR (attrs->>'de:tax_class')::smallint       IS DISTINCT FROM tax_class
         OR (attrs->>'de:faktor')::numeric           IS DISTINCT FROM faktor
         OR (SELECT count(*) FROM jsonb_object_keys(attrs)) <> num_nonnulls(tax_class, faktor)
         OR withheld_tax IS DISTINCT FROM CASE WHEN num_nonnulls(lohnsteuer, soli, kirchensteuer) > 0
                THEN coalesce(lohnsteuer, 0) + coalesce(soli, 0) + coalesce(kirchensteuer, 0) END
         OR social_contrib IS DISTINCT FROM CASE WHEN num_nonnulls(kv, pv, rv, av) > 0
                THEN coalesce(kv, 0) + coalesce(pv, 0) + coalesce(rv, 0) + coalesce(av, 0) END;
    SELECT count(*) INTO certs FROM wage_certificates WHERE
            (figures->>'de:lstb.4')::numeric   IS DISTINCT FROM lohnsteuer
         OR (figures->>'de:lstb.5')::numeric   IS DISTINCT FROM soli
         OR (figures->>'de:lstb.6')::numeric   IS DISTINCT FROM kirchensteuer
         OR (figures->>'de:lstb.7')::numeric   IS DISTINCT FROM kirchensteuer_spouse
         OR (figures->>'de:lstb.13')::numeric  IS DISTINCT FROM kirchensteuer_oneoff
         OR (figures->>'de:lstb.14')::numeric  IS DISTINCT FROM kirchensteuer_oneoff_spouse
         OR (figures->>'de:lstb.15')::numeric  IS DISTINCT FROM wage_replacement
         OR (figures->>'de:lstb.17')::numeric  IS DISTINCT FROM commute_tax_free
         OR (figures->>'de:lstb.18')::numeric  IS DISTINCT FROM commute_flat_taxed
         OR (figures->>'de:lstb.22a')::numeric IS DISTINCT FROM rv_employer
         OR (figures->>'de:lstb.22b')::numeric IS DISTINCT FROM rv_employer_prof
         OR (figures->>'de:lstb.23a')::numeric IS DISTINCT FROM rv_employee
         OR (figures->>'de:lstb.23b')::numeric IS DISTINCT FROM rv_employee_prof
         OR (figures->>'de:lstb.24a')::numeric IS DISTINCT FROM kv_employer_free
         OR (figures->>'de:lstb.24b')::numeric IS DISTINCT FROM pkv_employer_free
         OR (figures->>'de:lstb.24c')::numeric IS DISTINCT FROM pv_employer_free
         OR (figures->>'de:lstb.25')::numeric  IS DISTINCT FROM kv_employee
         OR (figures->>'de:lstb.26')::numeric  IS DISTINCT FROM pv_employee
         OR (figures->>'de:lstb.27')::numeric  IS DISTINCT FROM av_employee
         OR (figures->>'de:lstb.28')::numeric  IS DISTINCT FROM pkv_reported
         OR (SELECT count(*) FROM jsonb_object_keys(figures)) <> num_nonnulls(lohnsteuer, soli, kirchensteuer, kirchensteuer_spouse,
                kirchensteuer_oneoff, kirchensteuer_oneoff_spouse, wage_replacement, commute_tax_free, commute_flat_taxed,
                rv_employer, rv_employer_prof, rv_employee, rv_employee_prof, kv_employer_free, pkv_employer_free,
                pv_employer_free, kv_employee, pv_employee, av_employee, pkv_reported);
    IF slips > 0 OR certs > 0 THEN
        problems := problems || format('%s payslip(s) and %s wage certificate(s) whose figures differ from their German columns (internal/payroll/testdata/figures_parity.sql lists the counts): a re-parse of their documents writes both again; report it, the triggers of 20270204030000 should have made this impossible', slips, certs);
    END IF;

    IF cardinality(problems) > 0 THEN
        RAISE EXCEPTION 'contract release (T10): this database cannot take the contract migrations yet: %', array_to_string(problems, '; ')
            USING ERRCODE = 'check_violation',
                  DETAIL = 'Nothing was changed (rule ids may have been qualified by 20270204230000, which the previous release reads); the previous release still starts on this database.',
                  HINT = 'Fix what is listed, then start this release again (CHANGELOG.md, the R2 contract release).';
    END IF;
END
$$;
-- +goose StatementEnd

ALTER TABLE wage_certificates FORCE ROW LEVEL SECURITY;
ALTER TABLE payslips FORCE ROW LEVEL SECURITY;
ALTER TABLE households FORCE ROW LEVEL SECURITY;
ALTER TABLE tax_years FORCE ROW LEVEL SECURITY;

-- +goose Down
SELECT 1;
