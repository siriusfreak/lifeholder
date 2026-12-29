-- Tax module (ARCHITECTURE.md §5 flow 5): household tax years, per-year person settings, deductible
-- items (evidence in the platform evidence_links table, from_kind 'tax_item') and rule findings.
-- Parameters, tariff and Kennzahlen are versioned Go data in internal/tax, not tables.
--
-- A tax year is co-owned: its rows are normally visibility = 'household' and both spouses may update
-- them (extra UPDATE policies below; lh_guard_owner still keeps owner_id/household_id fixed and lets
-- only the owner change visibility). Rows derived from a spouse's private data stay private to them.
-- +goose Up
CREATE TABLE tax_years (
    id                  uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id            uuid NOT NULL REFERENCES users (id),
    household_id        uuid NOT NULL REFERENCES households (id),
    visibility          text NOT NULL DEFAULT 'household' CHECK (visibility IN ('private', 'household')),
    year                int  NOT NULL CHECK (year BETWEEN 2020 AND 2100),
    status              text NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'filed', 'assessed', 'final')),
    assessment          text NOT NULL DEFAULT 'auto' CHECK (assessment IN ('auto', 'joint', 'separate')),
    with_advisor        boolean NOT NULL DEFAULT false,
    evaluated_at        timestamptz,
    -- Deadline kinds already announced as tax.deadline_upcoming (tasks pick them up once).
    announced_deadlines text[] NOT NULL DEFAULT '{}',
    created_at          timestamptz NOT NULL DEFAULT now(),
    updated_at          timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, year)
);
-- One shared year per household.
CREATE UNIQUE INDEX tax_years_household_year_idx ON tax_years (household_id, year) WHERE visibility = 'household';

CREATE TABLE tax_persons (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'household' CHECK (visibility IN ('private', 'household')),
    tax_year_id  uuid NOT NULL REFERENCES tax_years (id) ON DELETE CASCADE,
    -- The household member this row describes (either spouse may fill it in).
    user_id      uuid NOT NULL REFERENCES users (id),
    tax_class    text CHECK (tax_class IN ('I', 'II', 'III', 'IV', 'IV_F', 'V', 'VI')),
    church       text NOT NULL DEFAULT 'none' CHECK (church IN ('none', 'ev', 'rk', 'other')),
    state        text CHECK (state IN ('BW', 'BY', 'BE', 'BB', 'HB', 'HH', 'HE', 'MV', 'NI', 'NW', 'RP', 'SL', 'SN', 'ST', 'SH', 'TH')),
    commute_km   numeric(6, 1) CHECK (commute_km >= 0 AND commute_km <= 1000),
    employed     boolean NOT NULL DEFAULT true,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, tax_year_id, user_id)
);
CREATE UNIQUE INDEX tax_persons_household_idx ON tax_persons (tax_year_id, user_id) WHERE visibility = 'household';

CREATE TABLE tax_items (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id         uuid NOT NULL REFERENCES users (id),
    household_id     uuid NOT NULL REFERENCES households (id),
    visibility       text NOT NULL DEFAULT 'household' CHECK (visibility IN ('private', 'household')),
    tax_year_id      uuid NOT NULL REFERENCES tax_years (id) ON DELETE CASCADE,
    person_user_id   uuid REFERENCES users (id),
    category         text NOT NULL CHECK (category IN ('wk.arbeitsmittel', 'wk.fortbildung', 'wk.gewerkschaft', 'wk.other',
                     'sa.spende', 'vors.ruerup', 'vors.versicherung', '35a.haushaltsnah', '35a.handwerker', '35a.minijob')),
    description      text NOT NULL CHECK (length(description) BETWEEN 1 AND 300),
    amount           numeric(14, 2) NOT NULL CHECK (amount >= 0),
    deductible_share numeric(5, 4) NOT NULL DEFAULT 1 CHECK (deductible_share BETWEEN 0 AND 1),
    -- §35a: only the labour cost counts; NULL = not entered yet.
    labour_amount    numeric(14, 2) CHECK (labour_amount >= 0 AND labour_amount <= amount),
    paid_on          date,
    status           text NOT NULL DEFAULT 'suggested' CHECK (status IN ('suggested', 'confirmed', 'rejected')),
    origin           text NOT NULL CHECK (origin ~ '^(manual|rule:R[0-9]{3})$'),
    -- Source record of a rule suggestion ("transaction:<uuid>"); keeps re-evaluation idempotent.
    origin_key       text CHECK (length(origin_key) <= 200),
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX tax_items_year_idx ON tax_items (tax_year_id, created_at DESC);
CREATE UNIQUE INDEX tax_items_private_origin_idx ON tax_items (owner_id, tax_year_id, origin, origin_key)
    WHERE origin_key IS NOT NULL AND visibility = 'private';
CREATE UNIQUE INDEX tax_items_household_origin_idx ON tax_items (tax_year_id, origin, origin_key)
    WHERE origin_key IS NOT NULL AND visibility = 'household';

CREATE TABLE tax_findings (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id       uuid NOT NULL REFERENCES users (id),
    household_id   uuid NOT NULL REFERENCES households (id),
    visibility     text NOT NULL DEFAULT 'household' CHECK (visibility IN ('private', 'household')),
    tax_year_id    uuid NOT NULL REFERENCES tax_years (id) ON DELETE CASCADE,
    rule_id        text NOT NULL CHECK (rule_id ~ '^R[0-9]{3}$'),
    rule_version   text NOT NULL CHECK (length(rule_version) <= 40),
    key            text NOT NULL CHECK (length(key) BETWEEN 1 AND 300),
    variant        text NOT NULL DEFAULT '' CHECK (variant ~ '^[a-z0-9_]{0,40}$'),
    severity       text NOT NULL CHECK (severity IN ('info', 'hint', 'warn', 'action')),
    form           text NOT NULL CHECK (form IN ('main', 'N', 'KAP', 'KAP-INV', 'Vorsorgeaufwand', 'Sonderausgaben', 'Haushaltsnahe')),
    person_user_id uuid REFERENCES users (id),
    effect         numeric(14, 2),
    deadline       date,
    params         jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(params) = 'object'),
    citations      jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(citations) = 'array'),
    status         text NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'dismissed', 'resolved')),
    first_seen_at  timestamptz NOT NULL DEFAULT now(),
    last_seen_at   timestamptz NOT NULL DEFAULT now(),
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX tax_findings_year_idx ON tax_findings (tax_year_id, status);
CREATE UNIQUE INDEX tax_findings_private_key_idx ON tax_findings (owner_id, tax_year_id, rule_id, key) WHERE visibility = 'private';
CREATE UNIQUE INDEX tax_findings_household_key_idx ON tax_findings (tax_year_id, rule_id, key) WHERE visibility = 'household';

SELECT lh_enable_rls('tax_years');
SELECT lh_enable_rls('tax_persons');
SELECT lh_enable_rls('tax_items');
SELECT lh_enable_rls('tax_findings');

-- Co-owned household rows: either spouse may update them (owner/household/visibility stay guarded).
CREATE POLICY tax_years_update_household ON tax_years FOR UPDATE
    USING (visibility = 'household' AND household_id = (SELECT lh_household_id()) AND (SELECT lh_user_id()) IS NOT NULL)
    WITH CHECK (visibility = 'household' AND household_id = (SELECT lh_household_id()));
CREATE POLICY tax_persons_update_household ON tax_persons FOR UPDATE
    USING (visibility = 'household' AND household_id = (SELECT lh_household_id()) AND (SELECT lh_user_id()) IS NOT NULL)
    WITH CHECK (visibility = 'household' AND household_id = (SELECT lh_household_id()));
CREATE POLICY tax_items_update_household ON tax_items FOR UPDATE
    USING (visibility = 'household' AND household_id = (SELECT lh_household_id()) AND (SELECT lh_user_id()) IS NOT NULL)
    WITH CHECK (visibility = 'household' AND household_id = (SELECT lh_household_id()));
CREATE POLICY tax_findings_update_household ON tax_findings FOR UPDATE
    USING (visibility = 'household' AND household_id = (SELECT lh_household_id()) AND (SELECT lh_user_id()) IS NOT NULL)
    WITH CHECK (visibility = 'household' AND household_id = (SELECT lh_household_id()));

CREATE TRIGGER tax_years_touch BEFORE UPDATE ON tax_years FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
CREATE TRIGGER tax_persons_touch BEFORE UPDATE ON tax_persons FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
CREATE TRIGGER tax_items_touch BEFORE UPDATE ON tax_items FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
CREATE TRIGGER tax_findings_touch BEFORE UPDATE ON tax_findings FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

-- The nightly evaluation fans out over open years: status is a non-content column (§9.1).
GRANT SELECT (status) ON tax_years TO lifeholder_system;

-- Findings are produced by rules, never deleted by the app (resolved instead); years cascade.
REVOKE DELETE ON tax_findings FROM lifeholder_app;

GRANT SELECT ON tax_years, tax_persons, tax_items, tax_findings TO lifeholder_backup;

-- +goose Down
DROP TABLE tax_findings;
DROP TABLE tax_items;
DROP TABLE tax_persons;
DROP TABLE tax_years;
