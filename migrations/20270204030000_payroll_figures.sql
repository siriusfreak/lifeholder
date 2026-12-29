-- Payroll figures (ADR 0007 §2, roadmap T3): the expand step. Payslips and wage certificates keep
-- every German column and gain the generic shape next to them:
--
-- payslips
--   withheld_tax    every tax the employer withheld; for a German payslip lohnsteuer + soli +
--                   kirchensteuer, NULL when none of them is printed (numeric(15,2): the sum of three
--                   numeric(14,2) columns always fits)
--   social_contrib  the employee's social insurance shares; German: kv + pv + rv + av, NULL when none
--   figures         the pack's amounts by namespaced key: "de:lohnsteuer", "de:soli",
--                   "de:kirchensteuer", "de:kv", "de:pv", "de:rv", "de:av", "de:bav", "de:bav_employer",
--                   "de:ytd_lohnsteuer"; a column that is NULL has no key
--   attrs           the pack's other values: "de:tax_class" ("1".."6"), "de:faktor" ("0.950")
-- wage_certificates
--   figures         the certificate's lines by key "de:lstb.<line>": 4 (always), 5, 6, 7, 13, 14, 15,
--                   17, 18, 22a, 22b, 23a, 23b, 24a, 24b, 24c, 25, 26, 27, 28 (line 3 is the gross)
--
-- The parser CHECKs widen to the vocabulary shape (ADR 0002): "datev", "llm" and "manual" stay valid
-- and are never rewritten (the previous release branches on "datev", ADR 0011 §1); a new pack's
-- parser has a namespaced key ("nl:nmbrs").
--
-- The payroll_*_de_* functions compute a row's figures from its German columns. They backfill every
-- existing row (all are German: the German pack was the only one), and the triggers below keep a row
-- written in the old shape, by the previous release after a rollback or by a plain INSERT of the
-- German columns (the demo seeder), consistent: on INSERT when the writer set none of the new
-- columns, on UPDATE when it changed a German column but none of the new ones. This release's
-- payroll writes the new columns itself (internal/payroll/pack_de.go, the same values, tested
-- against these functions), so the triggers leave its rows as written. The contract release that stops
-- writing the German columns drops the triggers and functions with them.
--
-- FORCE ROW LEVEL SECURITY hides every row from the migrating owner, so it is lifted for the backfill
-- (ADR 0011 §2); the touch triggers are off around it so updated_at keeps saying when a person or
-- the parser last changed a row (as in 20270203190000_platform_llm_provider_ids.sql).
-- +goose Up
ALTER TABLE payslips
    ADD COLUMN withheld_tax   numeric(15, 2),
    ADD COLUMN social_contrib numeric(15, 2),
    ADD COLUMN figures        jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(figures) = 'object'),
    ADD COLUMN attrs          jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(attrs) = 'object'),
    DROP CONSTRAINT payslips_parser_check,
    ADD CONSTRAINT payslips_parser_check CHECK (parser ~ '^([a-z]{2}:)?[a-z][a-z0-9_]{0,39}$');

ALTER TABLE wage_certificates
    ADD COLUMN figures jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(figures) = 'object'),
    DROP CONSTRAINT wage_certificates_parser_check,
    ADD CONSTRAINT wage_certificates_parser_check CHECK (parser ~ '^([a-z]{2}:)?[a-z][a-z0-9_]{0,39}$');

-- +goose StatementBegin
CREATE FUNCTION payroll_payslip_de_figures(p payslips) RETURNS jsonb
LANGUAGE sql IMMUTABLE PARALLEL SAFE
AS $$
    SELECT jsonb_strip_nulls(jsonb_build_object(
        'de:lohnsteuer', p.lohnsteuer, 'de:soli', p.soli, 'de:kirchensteuer', p.kirchensteuer,
        'de:kv', p.kv, 'de:pv', p.pv, 'de:rv', p.rv, 'de:av', p.av,
        'de:bav', p.bav, 'de:bav_employer', p.bav_employer, 'de:ytd_lohnsteuer', p.ytd_lohnsteuer))
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION payroll_payslip_de_attrs(p payslips) RETURNS jsonb
LANGUAGE sql IMMUTABLE PARALLEL SAFE
AS $$
    SELECT jsonb_strip_nulls(jsonb_build_object('de:tax_class', p.tax_class::text, 'de:faktor', p.faktor::text))
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION payroll_payslip_de_withheld_tax(p payslips) RETURNS numeric
LANGUAGE sql IMMUTABLE PARALLEL SAFE
AS $$
    SELECT CASE WHEN num_nonnulls(p.lohnsteuer, p.soli, p.kirchensteuer) = 0 THEN NULL
                ELSE coalesce(p.lohnsteuer, 0) + coalesce(p.soli, 0) + coalesce(p.kirchensteuer, 0) END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION payroll_payslip_de_social_contrib(p payslips) RETURNS numeric
LANGUAGE sql IMMUTABLE PARALLEL SAFE
AS $$
    SELECT CASE WHEN num_nonnulls(p.kv, p.pv, p.rv, p.av) = 0 THEN NULL
                ELSE coalesce(p.kv, 0) + coalesce(p.pv, 0) + coalesce(p.rv, 0) + coalesce(p.av, 0) END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION payroll_certificate_de_figures(c wage_certificates) RETURNS jsonb
LANGUAGE sql IMMUTABLE PARALLEL SAFE
AS $$
    SELECT jsonb_strip_nulls(jsonb_build_object(
        'de:lstb.4', c.lohnsteuer, 'de:lstb.5', c.soli, 'de:lstb.6', c.kirchensteuer,
        'de:lstb.7', c.kirchensteuer_spouse, 'de:lstb.13', c.kirchensteuer_oneoff,
        'de:lstb.14', c.kirchensteuer_oneoff_spouse, 'de:lstb.15', c.wage_replacement,
        'de:lstb.17', c.commute_tax_free, 'de:lstb.18', c.commute_flat_taxed,
        'de:lstb.22a', c.rv_employer, 'de:lstb.22b', c.rv_employer_prof,
        'de:lstb.23a', c.rv_employee, 'de:lstb.23b', c.rv_employee_prof,
        'de:lstb.24a', c.kv_employer_free, 'de:lstb.24b', c.pkv_employer_free, 'de:lstb.24c', c.pv_employer_free,
        'de:lstb.25', c.kv_employee, 'de:lstb.26', c.pv_employee, 'de:lstb.27', c.av_employee,
        'de:lstb.28', c.pkv_reported))
$$;
-- +goose StatementEnd

ALTER TABLE payslips NO FORCE ROW LEVEL SECURITY;
ALTER TABLE payslips DISABLE TRIGGER payslips_touch;
UPDATE payslips p SET figures = payroll_payslip_de_figures(p), attrs = payroll_payslip_de_attrs(p),
       withheld_tax = payroll_payslip_de_withheld_tax(p), social_contrib = payroll_payslip_de_social_contrib(p)
 WHERE p.figures = '{}' AND p.attrs = '{}' AND p.withheld_tax IS NULL AND p.social_contrib IS NULL;
ALTER TABLE payslips ENABLE TRIGGER payslips_touch;
ALTER TABLE payslips FORCE ROW LEVEL SECURITY;

ALTER TABLE wage_certificates NO FORCE ROW LEVEL SECURITY;
ALTER TABLE wage_certificates DISABLE TRIGGER wage_certificates_touch;
UPDATE wage_certificates c SET figures = payroll_certificate_de_figures(c) WHERE c.figures = '{}';
ALTER TABLE wage_certificates ENABLE TRIGGER wage_certificates_touch;
ALTER TABLE wage_certificates FORCE ROW LEVEL SECURITY;

-- +goose StatementBegin
CREATE FUNCTION payroll_payslips_de_follow() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF TG_OP = 'INSERT' THEN
        IF NEW.figures <> '{}' OR NEW.attrs <> '{}' OR NEW.withheld_tax IS NOT NULL OR NEW.social_contrib IS NOT NULL THEN
            RETURN NEW; -- the writer filled the new columns
        END IF;
    ELSIF (NEW.figures, NEW.attrs, NEW.withheld_tax, NEW.social_contrib)
              IS DISTINCT FROM (OLD.figures, OLD.attrs, OLD.withheld_tax, OLD.social_contrib)
          OR (NEW.lohnsteuer, NEW.soli, NEW.kirchensteuer, NEW.kv, NEW.pv, NEW.rv, NEW.av, NEW.bav, NEW.bav_employer,
              NEW.ytd_lohnsteuer, NEW.tax_class, NEW.faktor)
              IS NOT DISTINCT FROM (OLD.lohnsteuer, OLD.soli, OLD.kirchensteuer, OLD.kv, OLD.pv, OLD.rv, OLD.av, OLD.bav,
              OLD.bav_employer, OLD.ytd_lohnsteuer, OLD.tax_class, OLD.faktor) THEN
        RETURN NEW; -- the writer updated the new columns, or no German column changed
    END IF;
    NEW.figures := payroll_payslip_de_figures(NEW);
    NEW.attrs := payroll_payslip_de_attrs(NEW);
    NEW.withheld_tax := payroll_payslip_de_withheld_tax(NEW);
    NEW.social_contrib := payroll_payslip_de_social_contrib(NEW);
    RETURN NEW;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER payslips_de_figures BEFORE INSERT OR UPDATE ON payslips
    FOR EACH ROW EXECUTE FUNCTION payroll_payslips_de_follow();

-- +goose StatementBegin
CREATE FUNCTION payroll_certificates_de_follow() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF TG_OP = 'INSERT' THEN
        IF NEW.figures <> '{}' THEN
            RETURN NEW;
        END IF;
    ELSIF NEW.figures IS DISTINCT FROM OLD.figures
          OR payroll_certificate_de_figures(NEW) = payroll_certificate_de_figures(OLD) THEN
        RETURN NEW;
    END IF;
    NEW.figures := payroll_certificate_de_figures(NEW);
    RETURN NEW;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER wage_certificates_de_figures BEFORE INSERT OR UPDATE ON wage_certificates
    FOR EACH ROW EXECUTE FUNCTION payroll_certificates_de_follow();

-- +goose Down
-- Only parser ids this release writes exist ("datev", "llm", "manual"), so the old CHECKs hold again.
DROP TRIGGER wage_certificates_de_figures ON wage_certificates;
DROP TRIGGER payslips_de_figures ON payslips;
DROP FUNCTION payroll_certificates_de_follow();
DROP FUNCTION payroll_payslips_de_follow();
DROP FUNCTION payroll_certificate_de_figures(wage_certificates);
DROP FUNCTION payroll_payslip_de_social_contrib(payslips);
DROP FUNCTION payroll_payslip_de_withheld_tax(payslips);
DROP FUNCTION payroll_payslip_de_attrs(payslips);
DROP FUNCTION payroll_payslip_de_figures(payslips);
ALTER TABLE wage_certificates
    DROP CONSTRAINT wage_certificates_parser_check,
    ADD CONSTRAINT wage_certificates_parser_check CHECK (parser IN ('datev', 'llm')),
    DROP COLUMN figures;
ALTER TABLE payslips
    DROP CONSTRAINT payslips_parser_check,
    ADD CONSTRAINT payslips_parser_check CHECK (parser IN ('datev', 'llm', 'manual')),
    DROP COLUMN attrs,
    DROP COLUMN figures,
    DROP COLUMN social_contrib,
    DROP COLUMN withheld_tax;
