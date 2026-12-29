-- Payroll ↔ bank (roadmap #8 / G6): every payslip's Auszahlungsbetrag is matched to the salary credit
-- from the employer, and the Lohnsteuerbescheinigung keeps the lines tax needs beyond the first cut.
--
-- payslip_salary_matches holds the matcher's verdict per payslip (matched / differs / missing /
-- pending / no_data / no_payout / superseded / dismissed) and employer credits no payslip explains
-- (status extra: bonus, Nachzahlung, Reisekosten). The link itself is an evidence_links row
-- payslip → transaction (role salary). Both live in the PAYSLIP OWNER's scope; visibility is
-- household only when the payslip and the booking are both shared (a link with a private end is
-- private, roadmap §4), and an extra credit — an inference about the owner's employer — is always
-- private. transaction_id has no FK (transactions is the finance module's table, §9.7).
-- +goose Up
ALTER TABLE payslips
    -- Einmalbezüge in the month's gross (Urlaubsgeld, Weihnachtsgeld, Bonus, Prämie, ...).
    ADD COLUMN one_off numeric(14, 2);

ALTER TABLE wage_certificates
    ADD COLUMN kirchensteuer_oneoff        numeric(14, 2), -- 13. KiSt des Arbeitnehmers von 9. und 10.
    ADD COLUMN kirchensteuer_oneoff_spouse numeric(14, 2), -- 14. KiSt des Ehegatten von 9. und 10.
    ADD COLUMN rv_employer_prof            numeric(14, 2), -- 22b an berufsständische Versorgungseinrichtungen
    ADD COLUMN rv_employee_prof            numeric(14, 2), -- 23b
    ADD COLUMN kv_employer_free            numeric(14, 2), -- 24a steuerfreie AG-Zuschüsse zur gesetzlichen KV
    ADD COLUMN pkv_employer_free           numeric(14, 2), -- 24b zur privaten KV
    ADD COLUMN pv_employer_free            numeric(14, 2), -- 24c zur gesetzlichen PV
    ADD COLUMN pkv_reported                numeric(14, 2); -- 28. Beiträge zur privaten Kranken- und Pflege-Pflichtversicherung

CREATE TABLE payslip_salary_matches (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id       uuid NOT NULL REFERENCES users (id),
    household_id   uuid NOT NULL REFERENCES households (id),
    visibility     text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    -- NULL for an extra employer credit.
    payslip_id     uuid REFERENCES payslips (id) ON DELETE CASCADE,
    transaction_id uuid,
    -- Whether the booking was on a shared account when matched (visibility follows the payslip's).
    booking_shared boolean NOT NULL DEFAULT false,
    status         text NOT NULL CHECK (status IN ('matched', 'differs', 'missing', 'pending', 'no_data', 'no_payout',
                       'superseded', 'dismissed', 'extra')),
    -- Set by the owner (linked by hand, or «it is fine»): the matcher keeps the row as it is.
    manual         boolean NOT NULL DEFAULT false,
    employer       text NOT NULL DEFAULT '' CHECK (length(employer) <= 200),
    expected       numeric(14, 2),
    received       numeric(14, 2),
    booking_date   date,
    confidence     numeric(4, 3) CHECK (confidence BETWEEN 0 AND 1),
    -- A month with Einmalbezüge or a payout well above the usual one; an extra credit is a one-off too.
    bonus          boolean NOT NULL DEFAULT false,
    -- The «Зарплата не совпадает» episode: its number (part of the to-do's dedupe key, so a problem
    -- after a resolved one gets a new to-do) and what it is about (status and credit; '' = none).
    task_seq       integer NOT NULL DEFAULT 0 CHECK (task_seq >= 0),
    task_sig       text NOT NULL DEFAULT '' CHECK (length(task_sig) <= 100),
    checked_at     timestamptz NOT NULL DEFAULT now(),
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    CHECK ((payslip_id IS NULL) = (status = 'extra')),
    CHECK (status NOT IN ('matched', 'differs', 'extra') OR transaction_id IS NOT NULL),
    CHECK (status <> 'extra' OR visibility = 'private')
);
CREATE UNIQUE INDEX payslip_salary_matches_payslip_idx ON payslip_salary_matches (owner_id, payslip_id)
    WHERE payslip_id IS NOT NULL;
CREATE UNIQUE INDEX payslip_salary_matches_extra_idx ON payslip_salary_matches (owner_id, transaction_id)
    WHERE payslip_id IS NULL;
CREATE INDEX payslip_salary_matches_tx_idx ON payslip_salary_matches (household_id, transaction_id)
    WHERE transaction_id IS NOT NULL;

SELECT lh_enable_rls('payslip_salary_matches');
CREATE TRIGGER payslip_salary_matches_touch BEFORE UPDATE ON payslip_salary_matches
    FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

GRANT SELECT, INSERT, UPDATE, DELETE ON payslip_salary_matches TO lifeholder_app;
GRANT SELECT ON payslip_salary_matches TO lifeholder_backup;

-- +goose Down
DROP TABLE payslip_salary_matches;
ALTER TABLE wage_certificates
    DROP COLUMN pkv_reported, DROP COLUMN pv_employer_free, DROP COLUMN pkv_employer_free, DROP COLUMN kv_employer_free,
    DROP COLUMN rv_employee_prof, DROP COLUMN rv_employer_prof, DROP COLUMN kirchensteuer_oneoff_spouse,
    DROP COLUMN kirchensteuer_oneoff;
ALTER TABLE payslips DROP COLUMN one_off;
