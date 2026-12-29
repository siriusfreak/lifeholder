-- Payroll (ARCHITECTURE.md §9.10): monthly DATEV Brutto/Netto-Abrechnungen and annual
-- Lohnsteuerbescheinigungen parsed from documents, plus the "new payslip in DATEV Arbeitnehmer online"
-- notices found in mail. Payslips and certificates are derived from a document and carry its owner and
-- visibility (a visibility change of the document updates them in the same transaction). Notices come
-- from mail and are strictly private (§9.11).
-- +goose Up
CREATE TABLE payslips (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id      uuid NOT NULL REFERENCES users (id),
    household_id  uuid NOT NULL REFERENCES households (id),
    visibility    text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    document_id   uuid NOT NULL REFERENCES documents (id) ON DELETE CASCADE,
    employer      text NOT NULL DEFAULT '' CHECK (length(employer) <= 200),
    -- First day of the month the payslip is for.
    period        date NOT NULL CHECK (extract(day FROM period) = 1),
    currency      char(3) NOT NULL DEFAULT 'EUR' CHECK (currency ~ '^[A-Z]{3}$'),
    gross         numeric(14, 2) NOT NULL,
    tax_gross     numeric(14, 2),
    lohnsteuer    numeric(14, 2),
    soli          numeric(14, 2),
    kirchensteuer numeric(14, 2),
    kv            numeric(14, 2),
    pv            numeric(14, 2),
    rv            numeric(14, 2),
    av            numeric(14, 2),
    net           numeric(14, 2) NOT NULL,
    payout        numeric(14, 2),
    tax_class     smallint CHECK (tax_class BETWEEN 1 AND 6),
    faktor        numeric(4, 3) CHECK (faktor > 0 AND faktor <= 1),
    -- Entgeltumwandlung (bAV) taken from the gross, as a positive amount.
    bav           numeric(14, 2),
    -- Non-cash benefits (geldwerter Vorteil: company car, Jobticket, ...): [{code, label, amount}].
    benefits      jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(benefits) = 'array'),
    -- datev = deterministic layout parser; llm = Extractor fallback (provider/model recorded).
    parser        text NOT NULL CHECK (parser IN ('datev', 'llm')),
    provider      text,
    model         text,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, document_id)
);
CREATE INDEX payslips_household_period_idx ON payslips (household_id, period DESC);
SELECT lh_enable_rls('payslips');
CREATE TRIGGER payslips_touch BEFORE UPDATE ON payslips FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

-- Ausdruck der elektronischen Lohnsteuerbescheinigung; columns named after its lines.
CREATE TABLE wage_certificates (
    id                   uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id             uuid NOT NULL REFERENCES users (id),
    household_id         uuid NOT NULL REFERENCES households (id),
    visibility           text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    document_id          uuid NOT NULL REFERENCES documents (id) ON DELETE CASCADE,
    employer             text NOT NULL DEFAULT '' CHECK (length(employer) <= 200),
    year                 smallint NOT NULL CHECK (year BETWEEN 2000 AND 2100),
    period_from          date,
    period_to            date,
    gross                numeric(14, 2) NOT NULL, -- 3. Bruttoarbeitslohn
    lohnsteuer           numeric(14, 2) NOT NULL, -- 4.
    soli                 numeric(14, 2),          -- 5.
    kirchensteuer        numeric(14, 2),          -- 6.
    kirchensteuer_spouse numeric(14, 2),          -- 7.
    wage_replacement     numeric(14, 2),          -- 15. Kurzarbeitergeld etc.
    commute_tax_free     numeric(14, 2),          -- 17.
    commute_flat_taxed   numeric(14, 2),          -- 18.
    rv_employer          numeric(14, 2),          -- 22a
    rv_employee          numeric(14, 2),          -- 23a
    kv_employee          numeric(14, 2),          -- 25.
    pv_employee          numeric(14, 2),          -- 26.
    av_employee          numeric(14, 2),          -- 27.
    parser               text NOT NULL CHECK (parser IN ('datev', 'llm')),
    provider             text,
    model                text,
    created_at           timestamptz NOT NULL DEFAULT now(),
    updated_at           timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, document_id)
);
CREATE INDEX wage_certificates_household_year_idx ON wage_certificates (household_id, year);
SELECT lh_enable_rls('wage_certificates');
CREATE TRIGGER wage_certificates_touch BEFORE UPDATE ON wage_certificates FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

-- "A new document is waiting in DATEV Arbeitnehmer online" mails. The email id has no FK (mail rows are
-- the mail module's); the notice is closed when a payslip arrives or the person dismisses it.
CREATE TABLE payslip_notices (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    email_id     uuid NOT NULL,
    received_at  timestamptz NOT NULL,
    status       text NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'done', 'dismissed')),
    payslip_id   uuid REFERENCES payslips (id) ON DELETE SET NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, email_id)
);
SELECT lh_enable_rls('payslip_notices');
CREATE TRIGGER payslip_notices_touch BEFORE UPDATE ON payslip_notices FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

GRANT SELECT, INSERT, UPDATE, DELETE ON payslips, wage_certificates, payslip_notices TO lifeholder_app;
GRANT SELECT ON payslips, wage_certificates, payslip_notices TO lifeholder_backup;

-- +goose Down
DROP TABLE payslip_notices;
DROP TABLE wage_certificates;
DROP TABLE payslips;
