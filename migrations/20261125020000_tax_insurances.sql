-- Tax insurance register (ARCHITECTURE.md §5 flow 5): one row per policy with its type, insurer,
-- Versicherungsnehmer and splits; per-year amounts; the bookings that were counted; and the cached
-- result of the insurance-document pass.
--
-- tax_insurances: default 'household' (a Vorsorge item is part of the joint return); private while
-- any detection source is private (a private mail extraction, document or account, §9.11).
-- subscription_id has no FK (subscriptions is another module's table, §9.7). Only the last
-- characters of a policy number are stored. One insurer (creditor id) may collect several policies:
-- the mandate reference separates them.
-- tax_insurance_years: amounts per year; amount_eur is the value used (manual > certificate >
-- bookings > estimate).
-- tax_insurance_bookings: which outflows (or, as evidence only, mail/document records) were
-- counted. A bundled debit is split by portion; Σ portion per subject ≤ 1 is checked in the store
-- in the same transaction. evidence_only rows prove a booking that counts elsewhere (e.g. on the
-- spouse's insurance) and are never summed.
-- tax_insurance_docs: the insurance-document pass result per document, in its owner's scope.
--
-- Household insurances and their years are co-edited by both spouses (extra UPDATE policies); the
-- detection keys of an insurance stay owner-only (guard trigger below).
-- +goose Up
CREATE TABLE tax_insurances (
    id                      uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id                uuid NOT NULL REFERENCES users (id),
    household_id            uuid NOT NULL REFERENCES households (id),
    visibility              text NOT NULL DEFAULT 'household' CHECK (visibility IN ('private', 'household')),
    insurer                 text NOT NULL CHECK (length(insurer) BETWEEN 1 AND 120),
    insurer_norm            text NOT NULL CHECK (insurer_norm ~ '^[a-z0-9._-]{1,80}$'),
    name                    text NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
    ins_type                text NOT NULL CHECK (ins_type IN ('unknown',
                                'kv_pkv_basis', 'pv_ppv', 'kv_gkv_voluntary', 'kv_zusatz', 'pflege_zusatz', 'reise_kv',
                                'bu', 'unfall', 'haftpflicht', 'tierhalter_hp', 'haus_grund_hp', 'berufshaftpflicht',
                                'kfz', 'risiko_lv', 'kapital_lv_alt', 'rente_alt_kapitalwahl', 'rente_alt', 'kapital_lv_neu',
                                'ruerup', 'riester', 'bav', 'rechtsschutz', 'hausrat', 'wohngebaeude', 'reise', 'geraete',
                                'gkv_statutory')),
    type_source             text NOT NULL DEFAULT 'rule' CHECK (type_source IN ('rule', 'llm', 'document', 'user')),
    -- Versicherungsnehmer; NULL = not known.
    policyholder_user_id    uuid REFERENCES users (id),
    policy_ref_tail         text CHECK (policy_ref_tail ~ '^[A-Za-z0-9-]{1,8}$'),
    -- Needed for kapital_lv_alt / rente_alt (contracts before 2005).
    contract_start          date,
    -- Splits; NULL = not known yet (a rule asks).
    kfz_haftpflicht_share   numeric(5, 4) CHECK (kfz_haftpflicht_share BETWEEN 0 AND 1),
    rechtsschutz_work_share numeric(5, 4) CHECK (rechtsschutz_work_share BETWEEN 0 AND 1),
    unfall_work_share       numeric(5, 4) CHECK (unfall_work_share BETWEEN 0 AND 1),
    pkv_basis_share         numeric(5, 4) CHECK (pkv_basis_share BETWEEN 0 AND 1),
    -- Detection keys (any may be NULL).
    subscription_id         uuid,
    creditor_id             text CHECK (length(creditor_id) <= 40),
    mandate_ref             text CHECK (length(mandate_ref) <= 40),
    counterparty_iban_hash  text CHECK (length(counterparty_iban_hash) = 64),
    status                  text NOT NULL DEFAULT 'detected' CHECK (status IN ('detected', 'confirmed', 'dismissed', 'ended')),
    origin                  text NOT NULL CHECK (origin IN ('subscription', 'transaction', 'mail', 'document', 'manual')),
    created_at              timestamptz NOT NULL DEFAULT now(),
    updated_at              timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX tax_insurances_sub_idx ON tax_insurances (owner_id, subscription_id) WHERE subscription_id IS NOT NULL;
CREATE UNIQUE INDEX tax_insurances_cred_idx ON tax_insurances (owner_id, creditor_id, coalesce(mandate_ref, ''), insurer_norm)
    WHERE creditor_id IS NOT NULL;
CREATE INDEX tax_insurances_insurer_idx ON tax_insurances (household_id, insurer_norm);

CREATE TABLE tax_insurance_years (
    id                    uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id              uuid NOT NULL REFERENCES users (id),
    household_id          uuid NOT NULL REFERENCES households (id),
    visibility            text NOT NULL DEFAULT 'household' CHECK (visibility IN ('private', 'household')),
    insurance_id          uuid NOT NULL REFERENCES tax_insurances (id) ON DELETE CASCADE,
    year                  int  NOT NULL CHECK (year BETWEEN 2020 AND 2100),
    -- Sum of the linked outflows assigned to this year (§11 EStG with the 10-day rule).
    paid_bookings_eur     numeric(14, 2),
    bookings_count        int NOT NULL DEFAULT 0 CHECK (bookings_count >= 0),
    -- Beitragsrückerstattung received in this year.
    refund_eur            numeric(14, 2) NOT NULL DEFAULT 0,
    -- Subscription amount × periods when there are no bookings.
    estimated_eur         numeric(14, 2),
    -- Beitragsbescheinigung / insurer annual statement; the PKV/PPV basic-cover part.
    certified_eur         numeric(14, 2),
    certified_basis_eur   numeric(14, 2),
    certified_document_id uuid REFERENCES documents (id) ON DELETE SET NULL,
    manual_eur            numeric(14, 2),
    amount_source         text NOT NULL CHECK (amount_source IN ('manual', 'certificate', 'bookings', 'estimate', 'none')),
    amount_eur            numeric(14, 2) NOT NULL DEFAULT 0,
    created_at            timestamptz NOT NULL DEFAULT now(),
    updated_at            timestamptz NOT NULL DEFAULT now(),
    UNIQUE (insurance_id, year)
);

CREATE TABLE tax_insurance_bookings (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id      uuid NOT NULL REFERENCES users (id),
    household_id  uuid NOT NULL REFERENCES households (id),
    visibility    text NOT NULL DEFAULT 'household' CHECK (visibility IN ('private', 'household')),
    insurance_id  uuid NOT NULL REFERENCES tax_insurances (id) ON DELETE CASCADE,
    subject_kind  text NOT NULL CHECK (subject_kind IN ('transaction', 'mail_extraction', 'document')),
    subject_id    uuid NOT NULL,
    -- Economic year after the §11 10-day rule.
    year          int NOT NULL CHECK (year BETWEEN 2020 AND 2100),
    portion       numeric(5, 4) NOT NULL DEFAULT 1 CHECK (portion > 0 AND portion <= 1),
    -- Signed (refunds negative), already × portion.
    amount_eur    numeric(14, 2) NOT NULL,
    evidence_only boolean NOT NULL DEFAULT false,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, subject_kind, subject_id, insurance_id)
);
CREATE INDEX tax_insurance_bookings_insurance_idx ON tax_insurance_bookings (insurance_id, year);
CREATE INDEX tax_insurance_bookings_subject_idx ON tax_insurance_bookings (subject_kind, subject_id);

CREATE TABLE tax_insurance_docs (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    document_id  uuid NOT NULL REFERENCES documents (id) ON DELETE CASCADE,
    result       jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(result) = 'object'),
    version      int NOT NULL DEFAULT 1 CHECK (version >= 0),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, document_id)
);

SELECT lh_enable_rls('tax_insurances');
SELECT lh_enable_rls('tax_insurance_years');
SELECT lh_enable_rls('tax_insurance_bookings');
SELECT lh_enable_rls('tax_insurance_docs');

-- Co-edited household rows (either spouse), like tax_items.
CREATE POLICY tax_insurances_update_household ON tax_insurances FOR UPDATE
    USING (visibility = 'household' AND household_id = (SELECT lh_household_id()) AND (SELECT lh_user_id()) IS NOT NULL)
    WITH CHECK (visibility = 'household' AND household_id = (SELECT lh_household_id()));
CREATE POLICY tax_insurance_years_update_household ON tax_insurance_years FOR UPDATE
    USING (visibility = 'household' AND household_id = (SELECT lh_household_id()) AND (SELECT lh_user_id()) IS NOT NULL)
    WITH CHECK (visibility = 'household' AND household_id = (SELECT lh_household_id()));

-- The spouse edits a shared policy (type, name, splits, status) but not how it was detected.
-- +goose StatementBegin
CREATE FUNCTION tax_insurances_coowner_guard() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF OLD.owner_id IS DISTINCT FROM lh_user_id() AND (
        NEW.insurer_norm, NEW.subscription_id, NEW.creditor_id, NEW.mandate_ref, NEW.counterparty_iban_hash, NEW.origin
    ) IS DISTINCT FROM (
        OLD.insurer_norm, OLD.subscription_id, OLD.creditor_id, OLD.mandate_ref, OLD.counterparty_iban_hash, OLD.origin
    ) THEN
        RAISE EXCEPTION 'only the owner may change how an insurance was detected'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER tax_insurances_coowner_guard BEFORE UPDATE ON tax_insurances
    FOR EACH ROW EXECUTE FUNCTION tax_insurances_coowner_guard();

CREATE TRIGGER tax_insurances_touch BEFORE UPDATE ON tax_insurances FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
CREATE TRIGGER tax_insurance_years_touch BEFORE UPDATE ON tax_insurance_years FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
CREATE TRIGGER tax_insurance_bookings_touch BEFORE UPDATE ON tax_insurance_bookings FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
CREATE TRIGGER tax_insurance_docs_touch BEFORE UPDATE ON tax_insurance_docs FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

GRANT SELECT ON tax_insurances, tax_insurance_years, tax_insurance_bookings, tax_insurance_docs TO lifeholder_backup;

-- +goose Down
DROP TABLE tax_insurance_docs;
DROP TABLE tax_insurance_bookings;
DROP TABLE tax_insurance_years;
DROP TABLE tax_insurances;
DROP FUNCTION tax_insurances_coowner_guard();
