-- Supplier switch for electricity and gas (ARCHITECTURE.md §9.71), extending «Счётчики» (§9.60).
--
-- utility_meters: the physical meter or market location (Marktlokation). A contract is one supplier on one
-- meter for one supply period, so a switch old → (Grundversorgung) → new is three contracts on one meter and
-- a reading on a boundary day serves both sides. Every existing contract gets a meter of its own number
-- (one per owner, kind and normalised number); the contract's meter_number, unit and conversion stay as
-- read-only mirrors for one release.
-- utility_contracts gains the supply period, the supply type (normal, basic_supply = Grundversorgung,
-- substitute_supply = Ersatzversorgung), confirmation/withdrawal, minimum term, notice, guarantee scope, bonus,
-- final bill and where it came from. Its status is derived on read, never stored.
-- utility_prices: price steps per contract (initial, Preisanpassung, levy change).
-- utility_readings move to the meter: unique per (meter, day), contract_id stays as a hint.
-- utility_switches / utility_switch_steps: the switch and the person's manual marks; its state and steps are
-- computed on read.
-- utility_letters: the cache of the energy-letter pass (energy_letter.v1) over a document (or, later, an email:
-- always private, §9.11). A row belongs to the document's owner and mirrors its visibility (DocumentDerived).
-- utility_member_state: per member, when the one-time letters backfill ran; the payer's debit_after_end to-do keys.
-- Receivables gain the kind 'refund' (Guthaben/Erstattung from a final bill).
-- +goose Up
CREATE TABLE utility_meters (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'household' CHECK (visibility IN ('private', 'household')),
    kind         text NOT NULL CHECK (kind IN ('electricity', 'gas', 'water', 'heat')),
    meter_number text NOT NULL DEFAULT '' CHECK (length(meter_number) <= 40),
    -- meter_number without spaces, lower case (normNumber): the matching key.
    meter_norm   text NOT NULL DEFAULT '' CHECK (length(meter_norm) <= 40),
    malo_id      text CHECK (malo_id ~ '^[0-9]{11}$'),
    unit         text NOT NULL DEFAULT 'kwh' CHECK (unit IN ('kwh', 'm3')),
    conversion   numeric(8, 4) CHECK (conversion IS NULL OR conversion > 0),
    label        text NOT NULL DEFAULT '' CHECK (length(label) <= 80),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX utility_meters_norm_idx ON utility_meters (owner_id, kind, meter_norm) WHERE meter_norm <> '';
CREATE UNIQUE INDEX utility_meters_malo_idx ON utility_meters (owner_id, malo_id) WHERE malo_id IS NOT NULL;
CREATE INDEX utility_meters_household_idx ON utility_meters (household_id);
SELECT lh_enable_rls('utility_meters');
CREATE POLICY utility_meters_update_shared ON utility_meters FOR UPDATE
    USING (household_id = (SELECT lh_household_id()) AND visibility = 'household')
    WITH CHECK (household_id = (SELECT lh_household_id()) AND visibility = 'household');
CREATE TRIGGER utility_meters_touch BEFORE UPDATE ON utility_meters FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
GRANT SELECT, INSERT, UPDATE, DELETE ON utility_meters TO lifeholder_app;
GRANT SELECT ON utility_meters TO lifeholder_backup;

-- The backfill runs as the migration role, which FORCE ROW LEVEL SECURITY would otherwise hold to zero rows.
ALTER TABLE utility_contracts NO FORCE ROW LEVEL SECURITY;
ALTER TABLE utility_meters NO FORCE ROW LEVEL SECURITY;
ALTER TABLE utility_readings NO FORCE ROW LEVEL SECURITY;
ALTER TABLE utility_contracts ADD COLUMN meter_id uuid REFERENCES utility_meters (id) ON DELETE RESTRICT;
-- One meter per owner, kind and number (household when any of its contracts is: the spouse sees that contract,
-- so the meter too; number, unit and factor of the oldest contract)…
INSERT INTO utility_meters (owner_id, household_id, visibility, kind, meter_number, meter_norm, unit, conversion)
SELECT owner_id, (array_agg(household_id))[1],
       CASE WHEN bool_or(visibility = 'household') THEN 'household' ELSE 'private' END, kind,
       (array_agg(meter_number ORDER BY created_at, id))[1], lower(regexp_replace(meter_number, '\s+', '', 'g')),
       (array_agg(unit ORDER BY created_at, id))[1], (array_agg(conversion ORDER BY created_at, id))[1]
FROM utility_contracts WHERE regexp_replace(meter_number, '\s+', '', 'g') <> ''
GROUP BY owner_id, kind, lower(regexp_replace(meter_number, '\s+', '', 'g'));
UPDATE utility_contracts c SET meter_id = m.id FROM utility_meters m
WHERE m.owner_id = c.owner_id AND m.kind = c.kind AND m.meter_norm <> ''
  AND m.meter_norm = lower(regexp_replace(c.meter_number, '\s+', '', 'g'));
-- …and one meter for every contract without a number.
-- +goose StatementBegin
DO $$
DECLARE
    r record;
    mid uuid;
BEGIN
    FOR r IN SELECT id, owner_id, household_id, visibility, kind, unit, conversion FROM utility_contracts WHERE meter_id IS NULL LOOP
        INSERT INTO utility_meters (owner_id, household_id, visibility, kind, unit, conversion)
        VALUES (r.owner_id, r.household_id, r.visibility, r.kind, r.unit, r.conversion) RETURNING id INTO mid;
        UPDATE utility_contracts SET meter_id = mid WHERE id = r.id;
    END LOOP;
END
$$;
-- +goose StatementEnd
ALTER TABLE utility_contracts ALTER COLUMN meter_id SET NOT NULL;
CREATE INDEX utility_contracts_meter_idx ON utility_contracts (meter_id);

ALTER TABLE utility_contracts
    ADD COLUMN supply_type            text NOT NULL DEFAULT 'normal'
                                      CHECK (supply_type IN ('normal', 'basic_supply', 'substitute_supply')),
    -- The supply period: first and last day (inclusive); NULL = open (a legacy contract is open-ended).
    ADD COLUMN supply_from            date,
    ADD COLUMN supply_to              date,
    ADD COLUMN confirmed_on           date,
    -- The supplier refused the switch, or the person cancelled it.
    ADD COLUMN withdrawn_on           date,
    ADD COLUMN contract_number        text NOT NULL DEFAULT '' CHECK (length(contract_number) <= 60),
    ADD COLUMN min_term_until         date,
    ADD COLUMN notice_value           integer CHECK (notice_value IS NULL OR notice_value BETWEEN 0 AND 400),
    ADD COLUMN notice_unit            text CHECK (notice_unit IN ('day', 'week', 'month')),
    ADD COLUMN notice_month_end       boolean NOT NULL DEFAULT false,
    ADD COLUMN notice_anytime         boolean NOT NULL DEFAULT false,
    ADD COLUMN price_guarantee_scope  text CHECK (price_guarantee_scope IN ('full', 'excluding_levies')),
    ADD COLUMN bonus_amount           numeric(10, 2) CHECK (bonus_amount IS NULL OR bonus_amount > 0),
    ADD COLUMN bonus_kind             text CHECK (bonus_kind IN ('instant', 'new_customer', 'switch')),
    ADD COLUMN bonus_condition_months integer CHECK (bonus_condition_months IS NULL OR bonus_condition_months BETWEEN 0 AND 60),
    ADD COLUMN bonus_due_on           date,
    ADD COLUMN bonus_paid_on          date,
    ADD COLUMN final_bill_document_id uuid REFERENCES documents (id) ON DELETE SET NULL,
    ADD COLUMN final_bill_on          date,
    -- Signed: > 0 a refund to the household (Guthaben), < 0 a Nachzahlung.
    ADD COLUMN final_balance          numeric(12, 2),
    ADD COLUMN origin                 text NOT NULL DEFAULT 'manual' CHECK (origin IN ('manual', 'letter', 'mail')),
    ADD COLUMN source_letter_id       uuid,
    -- The to-dos and receivables of the switch run, so a changed key closes the old one.
    ADD COLUMN switch_task_keys       text[] NOT NULL DEFAULT '{}',
    -- Debits booked after the supply end (each member's run writes its own: {payer, booking, on, amount}).
    ADD COLUMN late_debits            jsonb NOT NULL DEFAULT '[]',
    ADD CONSTRAINT utility_contracts_supply_period_check CHECK (supply_to IS NULL OR supply_from IS NULL OR supply_to >= supply_from),
    -- Mail-derived facts stay their owner's (§9.11) until the owner shares the contract explicitly.
    ADD CONSTRAINT utility_contracts_notice_check CHECK ((notice_value IS NULL) = (notice_unit IS NULL));

-- Price steps.
CREATE TABLE utility_prices (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id         uuid NOT NULL REFERENCES users (id),
    household_id     uuid NOT NULL REFERENCES households (id),
    visibility       text NOT NULL DEFAULT 'household' CHECK (visibility IN ('private', 'household')),
    contract_id      uuid NOT NULL REFERENCES utility_contracts (id) ON DELETE CASCADE,
    valid_from       date NOT NULL,
    unit_price_ct    numeric(8, 4) CHECK (unit_price_ct IS NULL OR unit_price_ct >= 0),
    base_price_month numeric(10, 2) CHECK (base_price_month IS NULL OR base_price_month >= 0),
    gross            boolean NOT NULL DEFAULT true,
    cause            text NOT NULL DEFAULT 'initial' CHECK (cause IN ('initial', 'adjustment', 'levy')),
    document_id      uuid REFERENCES documents (id) ON DELETE SET NULL,
    -- The letter's date (a Preisanpassung must come a month ahead, six weeks in the Grundversorgung).
    notified_on      date,
    -- The last day of the Sonderkündigungsrecht the letter names (NULL: the day before valid_from).
    special_until    date,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    UNIQUE (contract_id, valid_from),
    CHECK (unit_price_ct IS NOT NULL OR base_price_month IS NOT NULL)
);
SELECT lh_enable_rls('utility_prices');
CREATE POLICY utility_prices_insert_shared ON utility_prices FOR INSERT
    WITH CHECK (household_id = (SELECT lh_household_id()) AND visibility = 'household'
                AND EXISTS (SELECT 1 FROM utility_contracts c WHERE c.id = contract_id AND c.owner_id = utility_prices.owner_id
                                                                AND c.visibility = 'household'));
CREATE POLICY utility_prices_update_shared ON utility_prices FOR UPDATE
    USING (household_id = (SELECT lh_household_id()) AND visibility = 'household')
    WITH CHECK (household_id = (SELECT lh_household_id()) AND visibility = 'household');
CREATE POLICY utility_prices_delete_shared ON utility_prices FOR DELETE
    USING (household_id = (SELECT lh_household_id()) AND visibility = 'household');
CREATE TRIGGER utility_prices_touch BEFORE UPDATE ON utility_prices FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
-- The contract's own price becomes its initial step (from its billing year, else from when it was added).
ALTER TABLE utility_prices NO FORCE ROW LEVEL SECURITY;
INSERT INTO utility_prices (owner_id, household_id, visibility, contract_id, valid_from, unit_price_ct, base_price_month)
SELECT owner_id, household_id, visibility, id, COALESCE(period_start, created_at::date), unit_price_ct, round(base_price_year / 12, 2)
FROM utility_contracts WHERE unit_price_ct IS NOT NULL OR base_price_year IS NOT NULL;
ALTER TABLE utility_prices FORCE ROW LEVEL SECURITY;

-- Readings move to the meter.
ALTER TABLE utility_readings ADD COLUMN meter_id uuid REFERENCES utility_meters (id) ON DELETE CASCADE;
UPDATE utility_readings r SET meter_id = c.meter_id FROM utility_contracts c WHERE c.id = r.contract_id;
-- Two contracts on one meter may each have had a reading that day: the newest stays.
DELETE FROM utility_readings r WHERE EXISTS (SELECT 1 FROM utility_readings o WHERE o.meter_id = r.meter_id AND o.read_on = r.read_on
    AND (o.updated_at, o.id) > (r.updated_at, r.id));
-- A meter's readings belong to the meter's owner, who owned the contract (the backfill keeps owners apart).
ALTER TABLE utility_readings ALTER COLUMN meter_id SET NOT NULL;
ALTER TABLE utility_readings ALTER COLUMN contract_id DROP NOT NULL;
ALTER TABLE utility_readings DROP CONSTRAINT utility_readings_contract_id_read_on_key;
ALTER TABLE utility_readings ADD CONSTRAINT utility_readings_meter_day_key UNIQUE (meter_id, read_on);
ALTER TABLE utility_readings DROP CONSTRAINT utility_readings_contract_id_fkey;
ALTER TABLE utility_readings ADD CONSTRAINT utility_readings_contract_id_fkey
    FOREIGN KEY (contract_id) REFERENCES utility_contracts (id) ON DELETE SET NULL;
ALTER TABLE utility_readings DROP CONSTRAINT utility_readings_source_check;
ALTER TABLE utility_readings ADD CONSTRAINT utility_readings_source_check
    CHECK (source IN ('manual', 'photo', 'bill', 'letter', 'portal'));
ALTER TABLE utility_readings ADD COLUMN kind text NOT NULL DEFAULT 'actual'
    CHECK (kind IN ('actual', 'estimated', 'supplier_estimate'));
DROP POLICY utility_readings_insert_shared ON utility_readings;
CREATE POLICY utility_readings_insert_shared ON utility_readings FOR INSERT
    WITH CHECK (household_id = (SELECT lh_household_id()) AND visibility = 'household'
                AND entered_by = (SELECT lh_user_id())
                AND EXISTS (SELECT 1 FROM utility_meters m WHERE m.id = meter_id AND m.owner_id = utility_readings.owner_id
                                                             AND m.visibility = 'household'));
CREATE INDEX utility_readings_meter_idx ON utility_readings (meter_id, read_on);
ALTER TABLE utility_contracts FORCE ROW LEVEL SECURITY;
ALTER TABLE utility_meters FORCE ROW LEVEL SECURITY;
ALTER TABLE utility_readings FORCE ROW LEVEL SECURITY;

-- Switches.
CREATE TABLE utility_switches (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id         uuid NOT NULL REFERENCES users (id),
    household_id     uuid NOT NULL REFERENCES households (id),
    visibility       text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    meter_id         uuid NOT NULL REFERENCES utility_meters (id) ON DELETE CASCADE,
    from_contract_id uuid REFERENCES utility_contracts (id) ON DELETE SET NULL,
    -- The Grundversorgung or Ersatzversorgung in between (NULL: none).
    via_contract_id  uuid REFERENCES utility_contracts (id) ON DELETE SET NULL,
    -- NULL until a new supplier is picked.
    to_contract_id   uuid REFERENCES utility_contracts (id) ON DELETE SET NULL,
    requested_on     date,
    channel          text NOT NULL DEFAULT 'unknown' CHECK (channel IN ('portal', 'direct', 'unknown')),
    expected_start   date,
    origin           text NOT NULL DEFAULT 'manual' CHECK (origin IN ('manual', 'letter')),
    -- Made from a letter and not yet confirmed by the person.
    suggested        boolean NOT NULL DEFAULT false,
    -- Dedupe key of a suggestion (letter id), so a dismissed suggestion is not made again.
    suggested_by     uuid,
    -- The to-dos the owner's run opened for the steps (a step done or gone closes its key).
    task_keys        text[] NOT NULL DEFAULT '{}',
    closed_at        timestamptz,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX utility_switches_suggested_idx ON utility_switches (owner_id, suggested_by) WHERE suggested_by IS NOT NULL;
CREATE INDEX utility_switches_meter_idx ON utility_switches (meter_id);
SELECT lh_enable_rls('utility_switches');
CREATE POLICY utility_switches_update_shared ON utility_switches FOR UPDATE
    USING (household_id = (SELECT lh_household_id()) AND visibility = 'household')
    WITH CHECK (household_id = (SELECT lh_household_id()) AND visibility = 'household');
CREATE TRIGGER utility_switches_touch BEFORE UPDATE ON utility_switches FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

CREATE TABLE utility_switch_steps (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    switch_id    uuid NOT NULL REFERENCES utility_switches (id) ON DELETE CASCADE,
    step         text NOT NULL CHECK (step ~ '^[a-z][a-z0-9_]{0,39}$'),
    done_on      date,
    dismissed    boolean NOT NULL DEFAULT false,
    note         text NOT NULL DEFAULT '' CHECK (length(note) <= 500),
    document_id  uuid REFERENCES documents (id) ON DELETE SET NULL,
    entered_by   uuid NOT NULL REFERENCES users (id),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (switch_id, step),
    CHECK (done_on IS NOT NULL OR dismissed)
);
SELECT lh_enable_rls('utility_switch_steps');
CREATE POLICY utility_switch_steps_insert_shared ON utility_switch_steps FOR INSERT
    WITH CHECK (household_id = (SELECT lh_household_id()) AND visibility = 'household'
                AND entered_by = (SELECT lh_user_id())
                AND EXISTS (SELECT 1 FROM utility_switches s WHERE s.id = switch_id AND s.owner_id = utility_switch_steps.owner_id
                                                               AND s.visibility = 'household'));
CREATE POLICY utility_switch_steps_update_shared ON utility_switch_steps FOR UPDATE
    USING (household_id = (SELECT lh_household_id()) AND visibility = 'household')
    WITH CHECK (household_id = (SELECT lh_household_id()) AND visibility = 'household');
CREATE POLICY utility_switch_steps_delete_shared ON utility_switch_steps FOR DELETE
    USING (household_id = (SELECT lh_household_id()) AND visibility = 'household');
CREATE TRIGGER utility_switch_steps_touch BEFORE UPDATE ON utility_switch_steps FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

-- The energy-letter pass.
CREATE TABLE utility_letters (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id       uuid NOT NULL REFERENCES users (id),
    household_id   uuid NOT NULL REFERENCES households (id),
    visibility     text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    source         text NOT NULL CHECK (source IN ('document', 'email')),
    document_id    uuid REFERENCES documents (id) ON DELETE CASCADE,
    -- No FK: mail is another module; an email letter is private only.
    email_id       uuid,
    text_sha256    text NOT NULL CHECK (text_sha256 ~ '^[0-9a-f]{64}$'),
    task           text NOT NULL CHECK (length(task) <= 40),
    version        integer NOT NULL DEFAULT 1,
    provider       text NOT NULL DEFAULT '' CHECK (length(provider) <= 40),
    model          text NOT NULL DEFAULT '' CHECK (length(model) <= 80),
    extracted_at   timestamptz NOT NULL DEFAULT now(),
    -- The validated facts (energy_letter.v1: no address, no names but the supplier's).
    facts          jsonb NOT NULL DEFAULT '{}',
    kind           text NOT NULL DEFAULT 'other' CHECK (kind ~ '^[a-z_]{1,40}$'),
    commodity      text CHECK (commodity IN ('electricity', 'gas')),
    title          text NOT NULL DEFAULT '' CHECK (length(title) <= 200),
    letter_date    date,
    meter_id       uuid REFERENCES utility_meters (id) ON DELETE SET NULL,
    contract_id    uuid REFERENCES utility_contracts (id) ON DELETE SET NULL,
    switch_id      uuid REFERENCES utility_switches (id) ON DELETE SET NULL,
    status         text NOT NULL DEFAULT 'new'
                   CHECK (status IN ('new', 'applied', 'partially_applied', 'ignored', 'unmatched', 'not_energy')),
    applied_fields text[] NOT NULL DEFAULT '{}',
    -- The model and the bill regex disagree on a bill field (the regex value was kept).
    conflict       boolean NOT NULL DEFAULT false,
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    CHECK (source <> 'email' OR visibility = 'private'),
    CHECK ((source = 'document') = (document_id IS NOT NULL)),
    CHECK ((source = 'email') = (email_id IS NOT NULL))
);
CREATE UNIQUE INDEX utility_letters_source_idx ON utility_letters
    (source, COALESCE(document_id, email_id), text_sha256, version);
CREATE INDEX utility_letters_document_idx ON utility_letters (document_id) WHERE document_id IS NOT NULL;
SELECT lh_enable_rls('utility_letters');
-- Either member applies or ignores a shared letter (the guard trigger keeps visibility the owner's).
CREATE POLICY utility_letters_update_shared ON utility_letters FOR UPDATE
    USING (household_id = (SELECT lh_household_id()) AND visibility = 'household')
    WITH CHECK (household_id = (SELECT lh_household_id()) AND visibility = 'household');
CREATE TRIGGER utility_letters_touch BEFORE UPDATE ON utility_letters FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

CREATE TABLE utility_member_state (
    id                  uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id            uuid NOT NULL UNIQUE REFERENCES users (id),
    household_id        uuid NOT NULL REFERENCES households (id),
    visibility          text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    letters_backfill_at timestamptz,
    -- The member's open debit_after_end to-dos on contracts of the other member (the payer's, closed by their run).
    debit_task_keys     text[] NOT NULL DEFAULT '{}',
    created_at          timestamptz NOT NULL DEFAULT now(),
    updated_at          timestamptz NOT NULL DEFAULT now()
);
SELECT lh_enable_rls('utility_member_state');
CREATE TRIGGER utility_member_state_touch BEFORE UPDATE ON utility_member_state FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
-- The start-up fan-out picks the members whose backfill never ran (no content).
GRANT SELECT (letters_backfill_at) ON utility_member_state TO lifeholder_system;

GRANT SELECT, INSERT, UPDATE, DELETE ON utility_prices, utility_switches, utility_switch_steps, utility_letters,
    utility_member_state TO lifeholder_app;
GRANT SELECT ON utility_prices, utility_switches, utility_switch_steps, utility_letters, utility_member_state TO lifeholder_backup;

-- Receivables: a refund (Guthaben/Erstattung) from a final bill.
ALTER TABLE receivables DROP CONSTRAINT receivables_kind_check;
ALTER TABLE receivables ADD CONSTRAINT receivables_kind_check CHECK (kind IN ('deposit', 'loan_to_person', 'rail_comp',
    'flight_comp', 'reimbursement', 'insurance_payout', 'bonus', 'refund', 'other'));

-- +goose Down
ALTER TABLE receivables NO FORCE ROW LEVEL SECURITY;
UPDATE receivables SET kind = 'other' WHERE kind = 'refund';
ALTER TABLE receivables FORCE ROW LEVEL SECURITY;
ALTER TABLE receivables DROP CONSTRAINT receivables_kind_check;
ALTER TABLE receivables ADD CONSTRAINT receivables_kind_check CHECK (kind IN ('deposit', 'loan_to_person', 'rail_comp',
    'flight_comp', 'reimbursement', 'insurance_payout', 'bonus', 'other'));
DROP TABLE utility_member_state;
DROP TABLE utility_letters;
DROP TABLE utility_switch_steps;
DROP TABLE utility_switches;
ALTER TABLE utility_readings NO FORCE ROW LEVEL SECURITY;
ALTER TABLE utility_contracts NO FORCE ROW LEVEL SECURITY;
-- Readings without a contract (a meter's own) cannot go back.
DELETE FROM utility_readings WHERE contract_id IS NULL;
DELETE FROM utility_readings r WHERE EXISTS (SELECT 1 FROM utility_readings o WHERE o.contract_id = r.contract_id
    AND o.read_on = r.read_on AND o.id > r.id);
DROP INDEX utility_readings_meter_idx;
DROP POLICY utility_readings_insert_shared ON utility_readings;
CREATE POLICY utility_readings_insert_shared ON utility_readings FOR INSERT
    WITH CHECK (household_id = (SELECT lh_household_id()) AND visibility = 'household'
                AND entered_by = (SELECT lh_user_id())
                AND EXISTS (SELECT 1 FROM utility_contracts c WHERE c.id = contract_id AND c.owner_id = utility_readings.owner_id
                                                                AND c.visibility = 'household'));
ALTER TABLE utility_readings DROP COLUMN kind;
UPDATE utility_readings SET source = 'manual' WHERE source IN ('letter', 'portal');
ALTER TABLE utility_readings DROP CONSTRAINT utility_readings_source_check;
ALTER TABLE utility_readings ADD CONSTRAINT utility_readings_source_check CHECK (source IN ('manual', 'photo', 'bill'));
ALTER TABLE utility_readings DROP CONSTRAINT utility_readings_contract_id_fkey;
ALTER TABLE utility_readings ADD CONSTRAINT utility_readings_contract_id_fkey
    FOREIGN KEY (contract_id) REFERENCES utility_contracts (id) ON DELETE CASCADE;
ALTER TABLE utility_readings DROP CONSTRAINT utility_readings_meter_day_key;
ALTER TABLE utility_readings ALTER COLUMN contract_id SET NOT NULL;
ALTER TABLE utility_readings ADD CONSTRAINT utility_readings_contract_id_read_on_key UNIQUE (contract_id, read_on);
ALTER TABLE utility_readings DROP COLUMN meter_id;
ALTER TABLE utility_readings FORCE ROW LEVEL SECURITY;
DROP TABLE utility_prices;
ALTER TABLE utility_contracts DROP CONSTRAINT utility_contracts_supply_period_check,
    DROP CONSTRAINT utility_contracts_notice_check,
    DROP COLUMN late_debits, DROP COLUMN switch_task_keys, DROP COLUMN source_letter_id, DROP COLUMN origin, DROP COLUMN final_balance,
    DROP COLUMN final_bill_on, DROP COLUMN final_bill_document_id, DROP COLUMN bonus_paid_on, DROP COLUMN bonus_due_on,
    DROP COLUMN bonus_condition_months, DROP COLUMN bonus_kind, DROP COLUMN bonus_amount, DROP COLUMN price_guarantee_scope,
    DROP COLUMN notice_anytime, DROP COLUMN notice_month_end, DROP COLUMN notice_unit, DROP COLUMN notice_value,
    DROP COLUMN min_term_until, DROP COLUMN contract_number, DROP COLUMN withdrawn_on, DROP COLUMN confirmed_on,
    DROP COLUMN supply_to, DROP COLUMN supply_from, DROP COLUMN supply_type;
ALTER TABLE utility_contracts DROP COLUMN meter_id;
ALTER TABLE utility_contracts FORCE ROW LEVEL SECURITY;
DROP TABLE utility_meters;
