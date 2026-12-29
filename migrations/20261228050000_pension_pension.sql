-- Pension module («Пенсия», ARCHITECTURE.md §9.43): the DRV Renteninformation / Rentenauskunft /
-- Versicherungsverlauf read from the person's own documents, the yearly track of Entgeltpunkte and the
-- projected Regelaltersrente, the Versicherungsverlauf gap check against payroll RV contributions,
-- bAV / Riester / Rürup products and the Rentenlücke against a target. Pension data is strictly private
-- per spouse: every table is CHECK (visibility = 'private'), there is no SetVisibility use case.
-- document_id and source_ref point at other modules' rows without an FK (§9.7; the run drops a
-- statement whose document is gone).
-- +goose Up
CREATE TABLE pension_profiles (
    id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id          uuid NOT NULL REFERENCES users (id),
    household_id      uuid NOT NULL REFERENCES households (id),
    visibility        text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    -- Optional: the age-27 rule of §109 SGB VI and the Regelaltersgrenze (§35, §235 SGB VI).
    birth_date        date CHECK (birth_date BETWEEN '1930-01-01' AND '2015-12-31'),
    -- The person's own retirement start (overrides the statement's and the computed one).
    retirement_on     date,
    -- Target: a share of today's net pay, or a monthly amount in today's money.
    target_mode       text NOT NULL DEFAULT 'share' CHECK (target_mode IN ('share', 'amount')),
    target_share      numeric(4, 3) NOT NULL DEFAULT 0.800 CHECK (target_share > 0 AND target_share <= 1.5),
    target_amount     numeric(10, 2) CHECK (target_amount > 0),
    -- Future Entgeltpunkte per year: auto (payroll, else the statement), statement, payroll, manual, none.
    future_mode       text NOT NULL DEFAULT 'auto' CHECK (future_mode IN ('auto', 'statement', 'payroll', 'manual', 'none')),
    future_ep         numeric(6, 4) CHECK (future_ep >= 0 AND future_ep <= 3),
    -- ISO 3166-1 alpha-2 codes of countries the person worked (was insured) in before Germany.
    foreign_countries text[] NOT NULL DEFAULT '{}' CHECK (array_to_string(foreign_countries, ',') ~ '^([A-Z]{2}(,[A-Z]{2})*)?$'
                                                        AND cardinality(foreign_countries) <= 20),
    -- The person told the DRV about the foreign periods (Kontenklärung): no more notice.
    foreign_reported  boolean NOT NULL DEFAULT false,
    info_reminder     boolean NOT NULL DEFAULT true,
    -- The Kontenklärung to-do episode: the findings' signature and the sequence in its dedupe key.
    konten_task_seq   integer NOT NULL DEFAULT 0,
    konten_task_sig   text NOT NULL DEFAULT '',
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id)
);
SELECT lh_enable_rls('pension_profiles');
CREATE TRIGGER pension_profiles_touch BEFORE UPDATE ON pension_profiles FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

-- One DRV statement: read from a document (parser) or entered by hand. Amounts are monthly EUR.
CREATE TABLE pension_statements (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id       uuid NOT NULL REFERENCES users (id),
    household_id   uuid NOT NULL REFERENCES households (id),
    visibility     text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    document_id    uuid,
    kind           text NOT NULL CHECK (kind IN ('renteninformation', 'rentenauskunft', 'versicherungsverlauf')),
    issued_on      date NOT NULL CHECK (issued_on >= '1990-01-01'),
    -- «bereits erreichte Rentenanwartschaft» (no further contributions).
    entitlement    numeric(10, 2) CHECK (entitlement >= 0),
    -- «wie im Durchschnitt der letzten fünf Kalenderjahre» until the Regelaltersgrenze.
    projected      numeric(10, 2) CHECK (projected >= 0),
    disability     numeric(10, 2) CHECK (disability >= 0),
    entgeltpunkte  numeric(8, 4) CHECK (entgeltpunkte >= 0),
    retirement_on  date,
    -- Birth date the Versicherungsnummer carries (digits 3–8), a hint only.
    birth_hint     date,
    -- [{year, employee, employer}] «Beitragszahlungen der letzten fünf Kalenderjahre».
    contributions  jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(contributions) = 'array'),
    status         text NOT NULL DEFAULT 'parsed' CHECK (status IN ('parsed', 'review', 'manual', 'dismissed')),
    -- The person corrected the values: a re-parse leaves them alone.
    edited         boolean NOT NULL DEFAULT false,
    parser_version smallint NOT NULL DEFAULT 0,
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    CHECK ((document_id IS NULL) = (status = 'manual'))
);
CREATE UNIQUE INDEX pension_statements_doc_idx ON pension_statements (owner_id, document_id) WHERE document_id IS NOT NULL;
CREATE INDEX pension_statements_owner_idx ON pension_statements (owner_id, issued_on);
SELECT lh_enable_rls('pension_statements');
CREATE TRIGGER pension_statements_touch BEFORE UPDATE ON pension_statements FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

-- Versicherungsverlauf rows of a statement.
CREATE TABLE pension_periods (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    statement_id uuid NOT NULL REFERENCES pension_statements (id) ON DELETE CASCADE,
    from_on      date NOT NULL,
    to_on        date NOT NULL CHECK (to_on >= from_on),
    kind         text NOT NULL CHECK (kind IN ('contribution', 'credit', 'child', 'unemployment', 'school', 'illness',
                                               'foreign', 'gap', 'other')),
    label        text NOT NULL DEFAULT '' CHECK (length(label) <= 200),
    earnings     numeric(12, 2),
    country      text NOT NULL DEFAULT '' CHECK (country ~ '^([A-Z]{2})?$'),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX pension_periods_statement_idx ON pension_periods (statement_id, from_on);
SELECT lh_enable_rls('pension_periods');
CREATE TRIGGER pension_periods_touch BEFORE UPDATE ON pension_periods FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

-- bAV / Riester / Rürup / private pension products: from the tax insurance register, from payroll's
-- Entgeltumwandlung, or by hand. The Standmitteilung's values are the person's (never overwritten).
CREATE TABLE pension_products (
    id                   uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id             uuid NOT NULL REFERENCES users (id),
    household_id         uuid NOT NULL REFERENCES households (id),
    visibility           text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    kind                 text NOT NULL CHECK (kind IN ('bav', 'riester', 'ruerup', 'private', 'other')),
    name                 text NOT NULL DEFAULT '' CHECK (length(name) <= 120),
    provider             text NOT NULL DEFAULT '' CHECK (length(provider) <= 120),
    source               text NOT NULL CHECK (source IN ('register', 'payroll', 'manual')),
    source_ref           text NOT NULL DEFAULT '' CHECK (length(source_ref) <= 200),
    monthly_contribution numeric(10, 2) CHECK (monthly_contribution >= 0),
    expected_monthly     numeric(10, 2) CHECK (expected_monthly >= 0),
    capital              numeric(12, 2) CHECK (capital >= 0),
    as_of                date,
    status               text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'dismissed')),
    created_at           timestamptz NOT NULL DEFAULT now(),
    updated_at           timestamptz NOT NULL DEFAULT now(),
    CHECK ((source = 'manual') = (source_ref = ''))
);
CREATE UNIQUE INDEX pension_products_ref_idx ON pension_products (owner_id, source, source_ref) WHERE source <> 'manual';
SELECT lh_enable_rls('pension_products');
CREATE TRIGGER pension_products_touch BEFORE UPDATE ON pension_products FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

GRANT SELECT, INSERT, UPDATE, DELETE ON pension_profiles, pension_statements, pension_periods, pension_products TO lifeholder_app;
GRANT SELECT ON pension_profiles, pension_statements, pension_periods, pension_products TO lifeholder_backup;

-- +goose Down
DROP TABLE pension_products;
DROP TABLE pension_periods;
DROP TABLE pension_statements;
DROP TABLE pension_profiles;
