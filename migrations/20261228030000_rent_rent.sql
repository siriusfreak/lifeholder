-- Rent («Аренда», ARCHITECTURE.md §9.41): the tenancy (Mietverhältnis) with its rent history, the
-- landlord's Mieterhöhungsverlangen checked against §§ 557a, 557b, 558, 558b BGB (Sperrfrist,
-- Kappungsgrenze, Mietspiegel values the person entered), the §556d hint at the contract start, and
-- the Nebenkosten statements checked against the Betriebskostenspiegel and §12 HeizkostenV.
--
-- Rent is a household matter: a tenancy is household by default and either member edits a shared
-- one (co-owned UPDATE below); only the owner deletes it or changes its visibility (lh_guard_owner).
-- Steps and requests carry their tenancy's visibility; a step proposed from a private account's
-- bookings stays private to its owner until the owner confirms it. A statement read from a document
-- has the document's visibility (rent.DocumentDerived follows a share/unshare; the FK removes it
-- with the document). The contract of the contracts register (subscriptions) is referenced by id
-- only (§9.7); the Mietvertrag document by FK (documents is a foundation table).
-- +goose Up
CREATE TABLE rent_leases (
    id                 uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id           uuid NOT NULL REFERENCES users (id),
    household_id       uuid NOT NULL REFERENCES households (id),
    visibility         text NOT NULL DEFAULT 'household' CHECK (visibility IN ('private', 'household')),
    status             text NOT NULL DEFAULT 'active' CHECK (status IN ('proposed', 'active', 'ended', 'dismissed')),
    title              text NOT NULL DEFAULT '' CHECK (length(title) <= 200),
    landlord           text NOT NULL DEFAULT '' CHECK (length(landlord) <= 200),
    landlord_address   text NOT NULL DEFAULT '' CHECK (length(landlord_address) <= 400),
    landlord_iban      text NOT NULL DEFAULT '' CHECK (landlord_iban ~ '^([A-Z]{2}[0-9A-Z]{13,32})?$'),
    -- The tenants as the contract names them and the flat's address (what a letter needs).
    tenant_names       text NOT NULL DEFAULT '' CHECK (length(tenant_names) <= 300),
    property_address   text NOT NULL DEFAULT '' CHECK (length(property_address) <= 400),
    contract_id        uuid,
    document_id        uuid REFERENCES documents (id) ON DELETE SET NULL,
    city               text NOT NULL DEFAULT 'berlin' CHECK (city IN ('berlin', 'other')),
    start_on           date,
    end_on             date,
    area_m2            numeric(7, 2) CHECK (area_m2 > 0 AND area_m2 < 10000),
    rent_kind          text NOT NULL DEFAULT 'standard' CHECK (rent_kind IN ('standard', 'index', 'staffel')),
    prepay_operating   numeric(14, 2) CHECK (prepay_operating >= 0),
    prepay_heating     numeric(14, 2) CHECK (prepay_heating >= 0),
    -- Mietspiegel values the person read for the flat (€/m² net cold per month): the edition, the
    -- field (Mietspiegelfeld), its lower value, mean and upper value, and the person's own
    -- placement within the range (Spanneneinordnung) when they did it.
    ms_edition         text NOT NULL DEFAULT '' CHECK (length(ms_edition) <= 80),
    ms_field           text NOT NULL DEFAULT '' CHECK (length(ms_field) <= 40),
    ms_lower           numeric(6, 2) CHECK (ms_lower > 0),
    ms_mid             numeric(6, 2) CHECK (ms_mid > 0),
    ms_upper           numeric(6, 2) CHECK (ms_upper > 0),
    ms_own             numeric(6, 2) CHECK (ms_own > 0),
    -- §556d: the local comparative rent (€/m²) at the start, the previous tenant's rent (§556e), and
    -- the exceptions of §556f.
    start_ref          numeric(6, 2) CHECK (start_ref > 0),
    prev_rent          numeric(14, 2) CHECK (prev_rent > 0),
    new_build          boolean NOT NULL DEFAULT false,
    modernised         boolean NOT NULL DEFAULT false,
    -- §557b: the index (VPI, 2020 = 100) the rent was last set on.
    index_base_month   date,
    index_base_value   numeric(8, 2) CHECK (index_base_value > 0),
    source             text NOT NULL DEFAULT 'manual' CHECK (source IN ('manual', 'contract', 'bookings')),
    source_key         text CHECK (length(source_key) <= 120),
    note               text NOT NULL DEFAULT '' CHECK (length(note) <= 2000),
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_at         timestamptz NOT NULL DEFAULT now(),
    CHECK (end_on IS NULL OR start_on IS NULL OR end_on >= start_on)
);
CREATE UNIQUE INDEX rent_leases_source_key_idx ON rent_leases (owner_id, source_key) WHERE source_key IS NOT NULL;
SELECT lh_enable_rls('rent_leases');
CREATE POLICY rent_leases_update_shared ON rent_leases FOR UPDATE
    USING (household_id = (SELECT lh_household_id()) AND visibility = 'household')
    WITH CHECK (household_id = (SELECT lh_household_id()) AND visibility = 'household');
CREATE TRIGGER rent_leases_touch BEFORE UPDATE ON rent_leases FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

-- The rent history: the net cold rent (Nettokaltmiete) from a day on and why it changed. A step the
-- bank data suggests (status proposed, gross = the amount paid) waits for a person to say what it
-- was; the §558 checks read confirmed steps with a net rent only.
CREATE TABLE rent_steps (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id       uuid NOT NULL REFERENCES users (id),
    household_id   uuid NOT NULL REFERENCES households (id),
    visibility     text NOT NULL DEFAULT 'household' CHECK (visibility IN ('private', 'household')),
    lease_id       uuid NOT NULL REFERENCES rent_leases (id) ON DELETE CASCADE,
    effective_from date NOT NULL,
    net_rent       numeric(14, 2) CHECK (net_rent > 0),
    gross_rent     numeric(14, 2) CHECK (gross_rent > 0),
    kind           text NOT NULL DEFAULT 'unknown'
                       CHECK (kind IN ('start', '558', '557a', '557b', '559', '560', 'agreement', 'other', 'unknown')),
    status         text NOT NULL DEFAULT 'confirmed' CHECK (status IN ('proposed', 'confirmed', 'dismissed')),
    source         text NOT NULL DEFAULT 'manual' CHECK (source IN ('manual', 'bank', 'request')),
    source_key     text CHECK (length(source_key) <= 120),
    note           text NOT NULL DEFAULT '' CHECK (length(note) <= 1000),
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    CHECK (status <> 'confirmed' OR net_rent IS NOT NULL OR kind = '560')
);
CREATE UNIQUE INDEX rent_steps_source_key_idx ON rent_steps (owner_id, source_key) WHERE source_key IS NOT NULL;
CREATE INDEX rent_steps_lease_idx ON rent_steps (lease_id, effective_from);
SELECT lh_enable_rls('rent_steps');
CREATE POLICY rent_steps_update_shared ON rent_steps FOR UPDATE
    USING (household_id = (SELECT lh_household_id()) AND visibility = 'household')
    WITH CHECK (household_id = (SELECT lh_household_id()) AND visibility = 'household');
CREATE POLICY rent_steps_delete_shared ON rent_steps FOR DELETE
    USING (household_id = (SELECT lh_household_id()) AND visibility = 'household');
CREATE TRIGGER rent_steps_touch BEFORE UPDATE ON rent_steps FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

-- A landlord's Mieterhöhungsverlangen (§558) or Indexmiete declaration (§557b) and the household's
-- answer. The check itself is computed on read from the tenancy and its history.
CREATE TABLE rent_requests (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id       uuid NOT NULL REFERENCES users (id),
    household_id   uuid NOT NULL REFERENCES households (id),
    visibility     text NOT NULL DEFAULT 'household' CHECK (visibility IN ('private', 'household')),
    lease_id       uuid NOT NULL REFERENCES rent_leases (id) ON DELETE CASCADE,
    kind           text NOT NULL DEFAULT '558' CHECK (kind IN ('558', '557b')),
    received_on    date NOT NULL,
    letter_date    date,
    requested_rent numeric(14, 2) NOT NULL CHECK (requested_rent > 0),
    requested_from date,
    basis          text NOT NULL DEFAULT 'mietspiegel' CHECK (basis IN ('mietspiegel', 'gutachten', 'vergleich', 'index', 'other')),
    -- The €/m² the landlord's letter names (its Mietspiegel field or comparison value).
    landlord_ref   numeric(6, 2) CHECK (landlord_ref > 0),
    index_old      numeric(8, 2) CHECK (index_old > 0),
    index_new      numeric(8, 2) CHECK (index_new > 0),
    decision       text NOT NULL DEFAULT 'open' CHECK (decision IN ('open', 'agreed', 'partial', 'rejected')),
    decided_on     date,
    agreed_rent    numeric(14, 2) CHECK (agreed_rent > 0),
    note           text NOT NULL DEFAULT '' CHECK (length(note) <= 1000),
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    CHECK (decision <> 'partial' OR agreed_rent IS NOT NULL)
);
CREATE INDEX rent_requests_lease_idx ON rent_requests (lease_id, received_on);
SELECT lh_enable_rls('rent_requests');
CREATE POLICY rent_requests_update_shared ON rent_requests FOR UPDATE
    USING (household_id = (SELECT lh_household_id()) AND visibility = 'household')
    WITH CHECK (household_id = (SELECT lh_household_id()) AND visibility = 'household');
CREATE POLICY rent_requests_delete_shared ON rent_requests FOR DELETE
    USING (household_id = (SELECT lh_household_id()) AND visibility = 'household');
CREATE TRIGGER rent_requests_touch BEFORE UPDATE ON rent_requests FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

-- A Betriebs-/Heizkostenabrechnung as cost lines per BetrKV category: read from the owner's own
-- statement document (source document, the document's visibility) or entered by hand. A person's
-- edit of the lines (lines_manual) or the heating facts is kept by later reads.
CREATE TABLE rent_statements (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id        uuid NOT NULL REFERENCES users (id),
    household_id    uuid NOT NULL REFERENCES households (id),
    visibility      text NOT NULL DEFAULT 'household' CHECK (visibility IN ('private', 'household')),
    lease_id        uuid REFERENCES rent_leases (id) ON DELETE SET NULL,
    document_id     uuid REFERENCES documents (id) ON DELETE CASCADE,
    source          text NOT NULL DEFAULT 'manual' CHECK (source IN ('manual', 'document')),
    title           text NOT NULL DEFAULT '' CHECK (length(title) <= 200),
    period_from     date,
    period_to       date,
    received_on     date,
    area_m2         numeric(7, 2) CHECK (area_m2 > 0 AND area_m2 < 10000),
    lines           jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(lines) = 'array'),
    lines_manual    boolean NOT NULL DEFAULT false,
    heating_mode    text NOT NULL DEFAULT 'unknown' CHECK (heating_mode IN ('unknown', 'consumption', 'flat')),
    heating_manual  boolean NOT NULL DEFAULT false,
    remote_readable text NOT NULL DEFAULT 'unknown' CHECK (remote_readable IN ('unknown', 'yes', 'no')),
    monthly_info    text NOT NULL DEFAULT 'unknown' CHECK (monthly_info IN ('unknown', 'yes', 'no')),
    balance         numeric(14, 2),
    advances        numeric(14, 2),
    dismissed       boolean NOT NULL DEFAULT false,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    CHECK ((source = 'document') = (document_id IS NOT NULL)),
    CHECK (period_to IS NULL OR period_from IS NULL OR period_to >= period_from)
);
CREATE UNIQUE INDEX rent_statements_document_idx ON rent_statements (owner_id, document_id) WHERE document_id IS NOT NULL;
SELECT lh_enable_rls('rent_statements');
CREATE POLICY rent_statements_update_shared ON rent_statements FOR UPDATE
    USING (household_id = (SELECT lh_household_id()) AND visibility = 'household')
    WITH CHECK (household_id = (SELECT lh_household_id()) AND visibility = 'household');
CREATE TRIGGER rent_statements_touch BEFORE UPDATE ON rent_statements FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

GRANT SELECT, INSERT, UPDATE, DELETE ON rent_leases, rent_steps, rent_requests, rent_statements TO lifeholder_app;
GRANT SELECT ON rent_leases, rent_steps, rent_requests, rent_statements TO lifeholder_backup;

-- +goose Down
DROP TABLE rent_statements;
DROP TABLE rent_requests;
DROP TABLE rent_steps;
DROP TABLE rent_leases;
