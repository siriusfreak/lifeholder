-- Row-by-row parity of the German columns and the figures of payslips and wage certificates (T3,
-- ADR 0007 §2), written without the migration's functions. Run as a role that sees every row (the
-- superuser of a rehearsal copy): psql -X -A -F' | ' -d lifeholder -f figures_parity.sql. Every row's
-- mismatched must be 0. internal/payroll checks the same file after every database test. Since the
-- contract release (T10) the German columns are no longer written: only the rows that still have one
-- (written before it) are compared; a newer row's figures are the only record of its values.
SELECT 'payslips' AS rows_of, count(*) AS total,
       count(*) FILTER (WHERE figures <> '{}') AS with_figures,
       count(*) FILTER (WHERE num_nonnulls(lohnsteuer, soli, kirchensteuer, kv, pv, rv, av, bav, bav_employer, ytd_lohnsteuer,
                                           tax_class, faktor) > 0 AND (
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
                THEN coalesce(kv, 0) + coalesce(pv, 0) + coalesce(rv, 0) + coalesce(av, 0) END)) AS mismatched,
       string_agg(DISTINCT parser, ',' ORDER BY parser) AS parsers
  FROM payslips
UNION ALL
SELECT 'wage_certificates', count(*), count(*) FILTER (WHERE figures <> '{}'),
       count(*) FILTER (WHERE num_nonnulls(lohnsteuer, soli, kirchensteuer, kirchensteuer_spouse, kirchensteuer_oneoff,
                kirchensteuer_oneoff_spouse, wage_replacement, commute_tax_free, commute_flat_taxed, rv_employer, rv_employer_prof,
                rv_employee, rv_employee_prof, kv_employer_free, pkv_employer_free, pv_employer_free, kv_employee, pv_employee,
                av_employee, pkv_reported) > 0 AND (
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
                pv_employer_free, kv_employee, pv_employee, av_employee, pkv_reported))),
       string_agg(DISTINCT parser, ',' ORDER BY parser)
  FROM wage_certificates;
