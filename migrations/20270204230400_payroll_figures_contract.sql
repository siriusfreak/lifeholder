-- Payroll figures, contract step (docs/adr/0007-payroll-pack.md §2; roadmap T10, wave 1's T3 named it). A rollback
-- boundary: the German parser no longer writes the German columns of payslips and wage certificates (lohnsteuer,
-- soli, kirchensteuer, kv, pv, rv, av, bav, bav_employer, ytd_lohnsteuer, tax_class, faktor; the certificate's line
-- columns 4 … 28) and the code reads the German values from figures and attrs. The triggers that filled the figures of
-- a row written in the old shape, and their functions, go; the preflight (20270204230100) found every stored row's
-- figures equal to its columns. The columns stay, nullable, with the values the rows had; dropping them is a later
-- cleanup. wage_certificates.lohnsteuer loses its NOT NULL (line 4 is figures' "de:lstb.4" from now on).
-- +goose Up
DROP TRIGGER wage_certificates_de_figures ON wage_certificates;
DROP TRIGGER payslips_de_figures ON payslips;
DROP FUNCTION payroll_certificates_de_follow();
DROP FUNCTION payroll_payslips_de_follow();
DROP FUNCTION payroll_certificate_de_figures(wage_certificates);
DROP FUNCTION payroll_payslip_de_social_contrib(payslips);
DROP FUNCTION payroll_payslip_de_withheld_tax(payslips);
DROP FUNCTION payroll_payslip_de_attrs(payslips);
DROP FUNCTION payroll_payslip_de_figures(payslips);
ALTER TABLE wage_certificates ALTER COLUMN lohnsteuer DROP NOT NULL;

-- +goose Down
-- The functions and triggers of 20270204030000 again (rows this release wrote keep their figures; their German
-- columns stay empty, so the previous release reads them without values). Fails while a certificate has no line 4
-- column.
ALTER TABLE wage_certificates ALTER COLUMN lohnsteuer SET NOT NULL;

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

-- +goose StatementBegin
CREATE FUNCTION payroll_payslips_de_follow() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF TG_OP = 'INSERT' THEN
        IF NEW.figures <> '{}' OR NEW.attrs <> '{}' OR NEW.withheld_tax IS NOT NULL OR NEW.social_contrib IS NOT NULL THEN
            RETURN NEW;
        END IF;
    ELSIF (NEW.figures, NEW.attrs, NEW.withheld_tax, NEW.social_contrib)
              IS DISTINCT FROM (OLD.figures, OLD.attrs, OLD.withheld_tax, OLD.social_contrib)
          OR (NEW.lohnsteuer, NEW.soli, NEW.kirchensteuer, NEW.kv, NEW.pv, NEW.rv, NEW.av, NEW.bav, NEW.bav_employer,
              NEW.ytd_lohnsteuer, NEW.tax_class, NEW.faktor)
              IS NOT DISTINCT FROM (OLD.lohnsteuer, OLD.soli, OLD.kirchensteuer, OLD.kv, OLD.pv, OLD.rv, OLD.av, OLD.bav,
              OLD.bav_employer, OLD.ytd_lohnsteuer, OLD.tax_class, OLD.faktor) THEN
        RETURN NEW;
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
