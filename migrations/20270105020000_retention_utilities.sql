-- Retention schedule «Хранить до» (ARCHITECTURE.md §9.52) and energy/utilities «Счётчики» (§9.60).
--
-- retention_shreds: a paper original that was shredded (the digital copy stays). The row belongs to the
-- document's owner (owner_id) and has the document's visibility, so the documents module's Derived hook
-- moves it with a share/unshare; shredded_by names who did it. Either member may mark a shared document
-- shredded (or undo it) without the other's consent (co-owned INSERT/DELETE for household rows of a document
-- the caller sees as household). Which rule applies is computed on read and never stored.
--
-- utility_contracts: electricity, gas, water or district heating with the tariff, the monthly Abschlag, the
-- billing year and the Preisgarantie end; subscription_id points at a «Договоры» contract (§9.20) without an
-- FK (§9.7). A household contract is co-edited by both members; only its owner shares, unshares or deletes it.
-- utility_readings and utility_payments belong to the contract's owner and carry its visibility (kept in step
-- by the service); entered_by / payer_id say which member wrote them. utility_payments holds only monthly
-- sums of the Abschläge a member paid: a contract paid from a private account shows the sum, never the account.
-- +goose Up
CREATE TABLE retention_shreds (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    document_id  uuid NOT NULL UNIQUE REFERENCES documents (id) ON DELETE CASCADE,
    shredded_by  uuid NOT NULL REFERENCES users (id),
    shredded_on  date NOT NULL,
    -- The rule that allowed it (for the record; the page recomputes rules on read).
    rule         text NOT NULL CHECK (rule ~ '^[a-z0-9_]{1,40}$'),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now()
);
SELECT lh_enable_rls('retention_shreds');
CREATE POLICY retention_shreds_insert_shared ON retention_shreds FOR INSERT
    WITH CHECK (household_id = (SELECT lh_household_id()) AND visibility = 'household'
                AND shredded_by = (SELECT lh_user_id())
                AND EXISTS (SELECT 1 FROM documents d WHERE d.id = document_id AND d.owner_id = retention_shreds.owner_id
                                                        AND d.visibility = 'household'));
CREATE POLICY retention_shreds_delete_shared ON retention_shreds FOR DELETE
    USING (household_id = (SELECT lh_household_id()) AND visibility = 'household');
CREATE TRIGGER retention_shreds_touch BEFORE UPDATE ON retention_shreds FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

CREATE TABLE utility_contracts (
    id                    uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id              uuid NOT NULL REFERENCES users (id),
    household_id          uuid NOT NULL REFERENCES households (id),
    visibility            text NOT NULL DEFAULT 'household' CHECK (visibility IN ('private', 'household')),
    kind                  text NOT NULL CHECK (kind IN ('electricity', 'gas', 'water', 'heat')),
    provider              text NOT NULL CHECK (length(provider) BETWEEN 1 AND 120),
    -- What the supplier's debits carry (name, creditor id or mandate); '' = the provider's name.
    payee                 text NOT NULL DEFAULT '' CHECK (length(payee) <= 120),
    customer_number       text NOT NULL DEFAULT '' CHECK (length(customer_number) <= 60),
    meter_number          text NOT NULL DEFAULT '' CHECK (length(meter_number) <= 40),
    -- The meter's unit; gas meters count m³ and bills convert with Brennwert × Zustandszahl (kWh per m³).
    unit                  text NOT NULL DEFAULT 'kwh' CHECK (unit IN ('kwh', 'm3')),
    conversion            numeric(8, 4) CHECK (conversion IS NULL OR conversion > 0),
    -- Arbeitspreis in ct per billed unit (kWh; m³ for water), Grundpreis in € per year, Abschlag in € per month.
    unit_price_ct         numeric(10, 4) CHECK (unit_price_ct IS NULL OR unit_price_ct >= 0),
    base_price_year       numeric(10, 2) CHECK (base_price_year IS NULL OR base_price_year >= 0),
    abschlag              numeric(10, 2) CHECK (abschlag IS NULL OR abschlag >= 0),
    -- First day of a billing year (Abrechnungszeitraum); the projection runs to its anniversary.
    period_start          date,
    price_guarantee_until date,
    subscription_id       uuid,
    -- Monthly reading reminder (recurring to-do on the 1st, §9.23).
    reminders             boolean NOT NULL DEFAULT true,
    notes                 text NOT NULL DEFAULT '' CHECK (length(notes) <= 1000),
    -- To-dos the owner's run opened ('' = none): the Preisgarantie deadline and the Abschlag gap.
    guarantee_task_key    text NOT NULL DEFAULT '' CHECK (length(guarantee_task_key) <= 200),
    gap_task_key          text NOT NULL DEFAULT '' CHECK (length(gap_task_key) <= 200),
    checked_at            timestamptz,
    created_at            timestamptz NOT NULL DEFAULT now(),
    updated_at            timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX utility_contracts_household_idx ON utility_contracts (household_id);
SELECT lh_enable_rls('utility_contracts');
-- Both members edit a shared contract (the guard trigger keeps visibility the owner's).
CREATE POLICY utility_contracts_update_shared ON utility_contracts FOR UPDATE
    USING (household_id = (SELECT lh_household_id()) AND visibility = 'household')
    WITH CHECK (household_id = (SELECT lh_household_id()) AND visibility = 'household');
CREATE TRIGGER utility_contracts_touch BEFORE UPDATE ON utility_contracts FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

CREATE TABLE utility_readings (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'household' CHECK (visibility IN ('private', 'household')),
    contract_id  uuid NOT NULL REFERENCES utility_contracts (id) ON DELETE CASCADE,
    entered_by   uuid NOT NULL REFERENCES users (id),
    read_on      date NOT NULL,
    value        numeric(14, 3) NOT NULL CHECK (value >= 0),
    source       text NOT NULL CHECK (source IN ('manual', 'photo', 'bill')),
    document_id  uuid REFERENCES documents (id) ON DELETE SET NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (contract_id, read_on)
);
SELECT lh_enable_rls('utility_readings');
CREATE POLICY utility_readings_insert_shared ON utility_readings FOR INSERT
    WITH CHECK (household_id = (SELECT lh_household_id()) AND visibility = 'household'
                AND entered_by = (SELECT lh_user_id())
                AND EXISTS (SELECT 1 FROM utility_contracts c WHERE c.id = contract_id AND c.owner_id = utility_readings.owner_id
                                                                AND c.visibility = 'household'));
CREATE POLICY utility_readings_update_shared ON utility_readings FOR UPDATE
    USING (household_id = (SELECT lh_household_id()) AND visibility = 'household')
    WITH CHECK (household_id = (SELECT lh_household_id()) AND visibility = 'household');
CREATE POLICY utility_readings_delete_shared ON utility_readings FOR DELETE
    USING (household_id = (SELECT lh_household_id()) AND visibility = 'household');
CREATE TRIGGER utility_readings_touch BEFORE UPDATE ON utility_readings FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

CREATE TABLE utility_payments (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'household' CHECK (visibility IN ('private', 'household')),
    contract_id  uuid NOT NULL REFERENCES utility_contracts (id) ON DELETE CASCADE,
    payer_id     uuid NOT NULL REFERENCES users (id),
    month        date NOT NULL CHECK (extract(day FROM month) = 1),
    -- Net Abschläge of the month in EUR (payments positive, refunds subtract).
    amount       numeric(14, 2) NOT NULL,
    count        integer NOT NULL CHECK (count > 0),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (contract_id, payer_id, month),
    CHECK (visibility = 'household' OR payer_id = owner_id)
);
SELECT lh_enable_rls('utility_payments');
CREATE POLICY utility_payments_insert_shared ON utility_payments FOR INSERT
    WITH CHECK (household_id = (SELECT lh_household_id()) AND visibility = 'household'
                AND payer_id = (SELECT lh_user_id())
                AND EXISTS (SELECT 1 FROM utility_contracts c WHERE c.id = contract_id AND c.owner_id = utility_payments.owner_id
                                                                AND c.visibility = 'household'));
CREATE POLICY utility_payments_delete_payer ON utility_payments FOR DELETE
    USING (household_id = (SELECT lh_household_id()) AND visibility = 'household' AND payer_id = (SELECT lh_user_id()));
CREATE TRIGGER utility_payments_touch BEFORE UPDATE ON utility_payments FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

GRANT SELECT, INSERT, UPDATE, DELETE ON retention_shreds, utility_contracts, utility_readings, utility_payments TO lifeholder_app;
GRANT SELECT ON retention_shreds, utility_contracts, utility_readings, utility_payments TO lifeholder_backup;

-- +goose Down
DROP TABLE utility_payments;
DROP TABLE utility_readings;
DROP TABLE utility_contracts;
DROP TABLE retention_shreds;
