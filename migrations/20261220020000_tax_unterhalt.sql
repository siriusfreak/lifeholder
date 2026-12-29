-- Unterhalt §33a Abs. 1 register and donation detection (roadmap #6 / T14 / T17, ARCHITECTURE.md §9.35).
--
-- tax_unterhalt_recipients: persons the owner supports, detected from the owner's OWN bookings (a
-- non-German IBAN in a person's name, or a payment service such as Wise) or added by hand. match_key
-- is "iban:<sha256>" (the IBAN itself is never stored, only its country and last four characters),
-- "remit:<service>[:<name>]" or "manual:<uuid>". The owner classifies the relation (only relatives in
-- the direct line are unterhaltsberechtigt), the country (→ Ländergruppe), the year of birth and a
-- reason not to work (Erwerbsobliegenheit), Kindergeld, the assets (≤ 15,500 €) and the household
-- the person lives in (household_group: recipients sharing one; household_size: everybody living
-- there, also those not entitled, for the per-head split).
-- tax_unterhalt_years: the owner's figures per recipient and year (own income, the Basis-KV/PV paid,
-- what other supporters paid), the checklist (Unterhaltserklärung + document, bank proof,
-- Bedürftigkeit documents, Erwerbsobliegenheit proof) and the household tax item the amount was
-- moved into (accepted_item_id).
-- tax_unterhalt_payments: the transfers (transaction_id: finance's booking, no FK, §9.7) or payments
-- typed by hand; cash and e-wallet payments are kept but never counted from VZ 2025.
-- tax_unterhalt_settings: the owner's year inputs for the Opfergrenze (net income override, children).
--
-- All four are STRICTLY PRIVATE (CHECK visibility = 'private'): the spouse never sees, counts or
-- infers a supported person or a transfer. Only the owner moves the resulting amount into the joint
-- return, as a household tax item (category ag.unterhalt) without names or transfers.
--
-- tax_donations: bookings on the owner's accounts that look like donations (charity name, «Spende»
-- in the purpose, an IBAN that received one). The row has the booking's visibility (a shared
-- account's donation is household, a private account's private); the IBAN is kept as a hash.
--
-- tax_items.category gains 'ag.unterhalt' and tax_findings.form gains 'Unterhalt'. The checks are
-- extended in place (the value is added to whatever list the constraint holds at that moment), so
-- this migration commutes with other migrations that extend the same lists the same way.
-- +goose Up
CREATE TABLE tax_unterhalt_recipients (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id        uuid NOT NULL REFERENCES users (id),
    household_id    uuid NOT NULL REFERENCES households (id),
    visibility      text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    match_key       text NOT NULL CHECK (length(match_key) BETWEEN 3 AND 200),
    label           text NOT NULL CHECK (length(label) BETWEEN 1 AND 120),
    iban_country    text CHECK (iban_country ~ '^[A-Z]{2}$'),
    iban_tail       text CHECK (iban_tail ~ '^[A-Z0-9]{1,4}$'),
    service         text CHECK (service ~ '^[a-z_]{1,40}$'),
    status          text NOT NULL DEFAULT 'candidate' CHECK (status IN ('candidate', 'confirmed', 'dismissed')),
    relation        text NOT NULL DEFAULT '' CHECK (relation IN ('', 'parent', 'grandparent', 'child', 'grandchild',
                        'parent_in_law', 'grandparent_in_law', 'sibling', 'other')),
    country         text CHECK (country ~ '^[A-Z]{2}$'),
    laendergruppe   int CHECK (laendergruppe BETWEEN 1 AND 4),
    birth_year      int CHECK (birth_year BETWEEN 1900 AND 2100),
    exemption       text NOT NULL DEFAULT '' CHECK (exemption IN ('', 'disability', 'illness', 'childcare', 'study', 'care')),
    kindergeld      boolean NOT NULL DEFAULT false,
    assets_ok       boolean,
    household_group text NOT NULL DEFAULT '' CHECK (length(household_group) <= 60),
    household_size  int CHECK (household_size BETWEEN 1 AND 30),
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, match_key)
);

CREATE TABLE tax_unterhalt_years (
    id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id          uuid NOT NULL REFERENCES users (id),
    household_id      uuid NOT NULL REFERENCES households (id),
    visibility        text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    recipient_id      uuid NOT NULL REFERENCES tax_unterhalt_recipients (id) ON DELETE CASCADE,
    year              int NOT NULL CHECK (year BETWEEN 2020 AND 2100),
    income_eur        numeric(14, 2) NOT NULL DEFAULT 0 CHECK (income_eur >= 0),
    income_kind       text NOT NULL DEFAULT '' CHECK (income_kind IN ('', 'pension', 'wages', 'business', 'other')),
    kv_pv_eur         numeric(14, 2) NOT NULL DEFAULT 0 CHECK (kv_pv_eur >= 0),
    co_payers_eur     numeric(14, 2) NOT NULL DEFAULT 0 CHECK (co_payers_eur >= 0),
    erklaerung        boolean NOT NULL DEFAULT false,
    erklaerung_doc_id uuid REFERENCES documents (id) ON DELETE SET NULL,
    proof             boolean NOT NULL DEFAULT false,
    beduerftig        boolean NOT NULL DEFAULT false,
    erwerb_proof      boolean NOT NULL DEFAULT false,
    accepted_item_id  uuid REFERENCES tax_items (id) ON DELETE SET NULL,
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, recipient_id, year)
);

CREATE TABLE tax_unterhalt_payments (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id       uuid NOT NULL REFERENCES users (id),
    household_id   uuid NOT NULL REFERENCES households (id),
    visibility     text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    recipient_id   uuid NOT NULL REFERENCES tax_unterhalt_recipients (id) ON DELETE CASCADE,
    transaction_id uuid,
    booking_date   date NOT NULL,
    amount_eur     numeric(14, 2) NOT NULL CHECK (amount_eur > 0),
    channel        text NOT NULL CHECK (channel IN ('bank', 'remittance', 'cash', 'ewallet')),
    excluded       boolean NOT NULL DEFAULT false,
    source         text NOT NULL CHECK (source IN ('detected', 'manual')),
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    CHECK ((source = 'detected') = (transaction_id IS NOT NULL))
);
CREATE UNIQUE INDEX tax_unterhalt_payments_tx_idx ON tax_unterhalt_payments (owner_id, transaction_id)
    WHERE transaction_id IS NOT NULL;
CREATE INDEX tax_unterhalt_payments_recipient_idx ON tax_unterhalt_payments (recipient_id, booking_date);

CREATE TABLE tax_unterhalt_settings (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id       uuid NOT NULL REFERENCES users (id),
    household_id   uuid NOT NULL REFERENCES households (id),
    visibility     text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    year           int NOT NULL CHECK (year BETWEEN 2020 AND 2100),
    net_income_eur numeric(14, 2) CHECK (net_income_eur >= 0),
    children       int NOT NULL DEFAULT 0 CHECK (children BETWEEN 0 AND 20),
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, year)
);

CREATE TABLE tax_donations (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id       uuid NOT NULL REFERENCES users (id),
    household_id   uuid NOT NULL REFERENCES households (id),
    visibility     text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    transaction_id uuid NOT NULL,
    booking_date   date NOT NULL,
    amount_eur     numeric(14, 2) NOT NULL CHECK (amount_eur > 0),
    payee          text NOT NULL CHECK (length(payee) BETWEEN 1 AND 120),
    iban_hash      text CHECK (length(iban_hash) = 64),
    reason         text NOT NULL CHECK (reason IN ('name', 'purpose', 'iban')),
    status         text NOT NULL DEFAULT 'detected' CHECK (status IN ('detected', 'dismissed')),
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, transaction_id)
);
CREATE INDEX tax_donations_date_idx ON tax_donations (owner_id, booking_date);

SELECT lh_enable_rls('tax_unterhalt_recipients');
SELECT lh_enable_rls('tax_unterhalt_years');
SELECT lh_enable_rls('tax_unterhalt_payments');
SELECT lh_enable_rls('tax_unterhalt_settings');
SELECT lh_enable_rls('tax_donations');

CREATE TRIGGER tax_unterhalt_recipients_touch BEFORE UPDATE ON tax_unterhalt_recipients FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
CREATE TRIGGER tax_unterhalt_years_touch BEFORE UPDATE ON tax_unterhalt_years FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
CREATE TRIGGER tax_unterhalt_payments_touch BEFORE UPDATE ON tax_unterhalt_payments FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
CREATE TRIGGER tax_unterhalt_settings_touch BEFORE UPDATE ON tax_unterhalt_settings FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
CREATE TRIGGER tax_donations_touch BEFORE UPDATE ON tax_donations FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

GRANT SELECT ON tax_unterhalt_recipients, tax_unterhalt_years, tax_unterhalt_payments, tax_unterhalt_settings,
    tax_donations TO lifeholder_backup;

-- Add 'ag.unterhalt' / 'Unterhalt' to the current lists of the two checks.
-- +goose StatementBegin
DO $$
DECLARE
    def  text;
    vals text[];
BEGIN
    -- pg_get_constraintdef prints the list as ARRAY['a'::text, ...] (as first created) or as
    -- '{a,b}'::text[] (once rebuilt from an array literal): both are read.
    SELECT pg_get_constraintdef(oid) INTO def FROM pg_constraint
     WHERE conrelid = 'tax_items'::regclass AND conname = 'tax_items_category_check';
    vals := CASE WHEN def ~ '''\{' THEN substring(def FROM '''(\{[^'']*\})''')::text[]
        ELSE ARRAY(SELECT DISTINCT m[1] FROM regexp_matches(def, '''([^'']+)''', 'g') AS m) END;
    vals := ARRAY(SELECT DISTINCT unnest(vals || ARRAY['ag.unterhalt']) ORDER BY 1);
    ALTER TABLE tax_items DROP CONSTRAINT tax_items_category_check;
    EXECUTE format('ALTER TABLE tax_items ADD CONSTRAINT tax_items_category_check CHECK (category = ANY (%L::text[]))', vals);

    SELECT pg_get_constraintdef(oid) INTO def FROM pg_constraint
     WHERE conrelid = 'tax_findings'::regclass AND conname = 'tax_findings_form_check';
    vals := CASE WHEN def ~ '''\{' THEN substring(def FROM '''(\{[^'']*\})''')::text[]
        ELSE ARRAY(SELECT DISTINCT m[1] FROM regexp_matches(def, '''([^'']+)''', 'g') AS m) END;
    vals := ARRAY(SELECT DISTINCT unnest(vals || ARRAY['Unterhalt']) ORDER BY 1);
    ALTER TABLE tax_findings DROP CONSTRAINT tax_findings_form_check;
    EXECUTE format('ALTER TABLE tax_findings ADD CONSTRAINT tax_findings_form_check CHECK (form = ANY (%L::text[]))', vals);
END $$;
-- +goose StatementEnd

-- +goose Down
-- Rows written since (accepted Unterhalt items, Unterhalt findings) cannot be seen by the migration
-- role under FORCE RLS; the restored checks are NOT VALID so the rollback does not fail on them.
-- +goose StatementBegin
DO $$
DECLARE
    def  text;
    vals text[];
BEGIN
    -- pg_get_constraintdef prints the list as ARRAY['a'::text, ...] (as first created) or as
    -- '{a,b}'::text[] (once rebuilt from an array literal): both are read.
    SELECT pg_get_constraintdef(oid) INTO def FROM pg_constraint
     WHERE conrelid = 'tax_items'::regclass AND conname = 'tax_items_category_check';
    vals := CASE WHEN def ~ '''\{' THEN substring(def FROM '''(\{[^'']*\})''')::text[]
        ELSE ARRAY(SELECT DISTINCT m[1] FROM regexp_matches(def, '''([^'']+)''', 'g') AS m) END;
    vals := ARRAY(SELECT v FROM unnest(vals) AS v WHERE v NOT IN ('ag.unterhalt') ORDER BY 1);
    ALTER TABLE tax_items DROP CONSTRAINT tax_items_category_check;
    EXECUTE format('ALTER TABLE tax_items ADD CONSTRAINT tax_items_category_check CHECK (category = ANY (%L::text[])) NOT VALID', vals);

    SELECT pg_get_constraintdef(oid) INTO def FROM pg_constraint
     WHERE conrelid = 'tax_findings'::regclass AND conname = 'tax_findings_form_check';
    vals := CASE WHEN def ~ '''\{' THEN substring(def FROM '''(\{[^'']*\})''')::text[]
        ELSE ARRAY(SELECT DISTINCT m[1] FROM regexp_matches(def, '''([^'']+)''', 'g') AS m) END;
    vals := ARRAY(SELECT v FROM unnest(vals) AS v WHERE v NOT IN ('Unterhalt') ORDER BY 1);
    ALTER TABLE tax_findings DROP CONSTRAINT tax_findings_form_check;
    EXECUTE format('ALTER TABLE tax_findings ADD CONSTRAINT tax_findings_form_check CHECK (form = ANY (%L::text[])) NOT VALID', vals);
END $$;
-- +goose StatementEnd
DROP TABLE tax_donations;
DROP TABLE tax_unterhalt_settings;
DROP TABLE tax_unterhalt_payments;
DROP TABLE tax_unterhalt_years;
DROP TABLE tax_unterhalt_recipients;
