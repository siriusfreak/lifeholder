-- Payroll wage basis: one canonical payslip per month, several Lohnsteuerbescheinigungen per year.
--
-- Duplicates (the same payslip uploaded twice, its English "Pay Advice" twin, a mail import of a file
-- already uploaded) and corrections are resolved when payroll READS the rows, from what the caller can
-- see (§9.11: the spouse's view is computed from the shared rows only), so nothing here links rows to
-- each other. The columns below are what that resolution and the wage selection need:
--
-- payslips
--   kind            regular | correction (Korrektur-/Rückrechnung replacing a past month) | supplement
--                   (a separate Abrechnung of sonstige Bezüge that adds to the month)
--   issued_on       the print date (newest wins between two different payslips of one month)
--   equity          geldwerter Vorteil from equity compensation (RSU / ESPP vesting) inside the gross
--   ytd_tax_gross   the year-to-date Steuer-Brutto / Lohnsteuer of the Verdienstbescheinigung block
--   ytd_lohnsteuer  (the monthly columns are tax_gross / lohnsteuer)
--   review          why the values look implausible (comma-separated codes); such a payslip feeds no
--                   tax until the owner fixes or confirms it (parser 'manual')
--   parser_version  rows read by an older parser are read again by the payroll.reparse job
--
-- wage_certificates
--   issued_on, corrected, employer_tax_no (Steuernummer of the employer, the identity across name
--   spellings), unpaid_periods (line 2, as printed), review, parser_version.
-- +goose Up
ALTER TABLE payslips
    ADD COLUMN kind           text NOT NULL DEFAULT 'regular' CHECK (kind IN ('regular', 'correction', 'supplement')),
    ADD COLUMN issued_on      date,
    ADD COLUMN equity         numeric(14, 2),
    ADD COLUMN ytd_tax_gross  numeric(14, 2),
    ADD COLUMN ytd_lohnsteuer numeric(14, 2),
    ADD COLUMN review         text CHECK (length(review) <= 200),
    ADD COLUMN parser_version smallint NOT NULL DEFAULT 1;
ALTER TABLE payslips DROP CONSTRAINT payslips_parser_check;
ALTER TABLE payslips ADD CONSTRAINT payslips_parser_check CHECK (parser IN ('datev', 'llm', 'manual'));

ALTER TABLE wage_certificates
    ADD COLUMN issued_on       date,
    ADD COLUMN corrected       boolean NOT NULL DEFAULT false,
    ADD COLUMN employer_tax_no text CHECK (length(employer_tax_no) <= 20),
    ADD COLUMN unpaid_periods  text CHECK (length(unpaid_periods) <= 200),
    ADD COLUMN review          text CHECK (length(review) <= 200),
    ADD COLUMN parser_version  smallint NOT NULL DEFAULT 1;

CREATE INDEX payslips_owner_period_idx ON payslips (owner_id, period);
CREATE INDEX wage_certificates_owner_year_idx ON wage_certificates (owner_id, year);

-- +goose Down
DROP INDEX wage_certificates_owner_year_idx;
DROP INDEX payslips_owner_period_idx;
ALTER TABLE wage_certificates
    DROP COLUMN parser_version,
    DROP COLUMN review,
    DROP COLUMN unpaid_periods,
    DROP COLUMN employer_tax_no,
    DROP COLUMN corrected,
    DROP COLUMN issued_on;
UPDATE payslips SET parser = 'llm' WHERE parser = 'manual';
ALTER TABLE payslips DROP CONSTRAINT payslips_parser_check;
ALTER TABLE payslips ADD CONSTRAINT payslips_parser_check CHECK (parser IN ('datev', 'llm'));
ALTER TABLE payslips
    DROP COLUMN parser_version,
    DROP COLUMN review,
    DROP COLUMN ytd_lohnsteuer,
    DROP COLUMN ytd_tax_gross,
    DROP COLUMN equity,
    DROP COLUMN issued_on,
    DROP COLUMN kind;
