-- Health module (backlog item 6, ARCHITECTURE.md §9.27): Krankenkasse Zusatzbeitrag watch, bonus
-- programme checklist and the dental Bonusheft reminder. Health data is strictly private per spouse:
-- every table is CHECK (visibility = 'private'), so the other member never sees a row (no
-- SetVisibility use case). The Zusatzbeitrag itself is derived on read from payroll (payroll/port),
-- the yearly averages and Beitragsbemessungsgrenzen are a parameter table in code (health/params.go).
-- payout_tx_ids point at finance transactions without an FK (§9.7).
-- +goose Up
CREATE TABLE health_profiles (
    id                   uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id             uuid NOT NULL REFERENCES users (id),
    household_id         uuid NOT NULL REFERENCES households (id),
    visibility           text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    -- The person's Krankenkasse as they name it, and its IBAN (both optional): the bonus payout is
    -- matched by them.
    insurer_name         text NOT NULL DEFAULT '' CHECK (length(insurer_name) <= 120),
    insurer_iban         text NOT NULL DEFAULT '' CHECK (insurer_iban ~ '^([A-Z]{2}[0-9A-Z]{13,32})?$'),
    -- The Krankenversichertennummer (optional): tells the person's payout from the spouse's on a joint
    -- account, where the booking itself says nothing about whose it is.
    member_no            text NOT NULL DEFAULT '' CHECK (member_no ~ '^([A-Z][0-9]{9})?$'),
    watch_zusatz         boolean NOT NULL DEFAULT true,
    bonus_programme      boolean NOT NULL DEFAULT false,
    -- Last day to hand in the year's bonus booklet, in the following year (often 31 March).
    bonus_deadline_month smallint NOT NULL DEFAULT 3 CHECK (bonus_deadline_month BETWEEN 1 AND 12),
    bonus_deadline_day   smallint NOT NULL DEFAULT 31 CHECK (bonus_deadline_day BETWEEN 1 AND 31),
    bonusheft            boolean NOT NULL DEFAULT true,
    created_at           timestamptz NOT NULL DEFAULT now(),
    updated_at           timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id)
);
SELECT lh_enable_rls('health_profiles');
CREATE TRIGGER health_profiles_touch BEFORE UPDATE ON health_profiles FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

-- Bonus programme activities: entered by hand or proposed from a calendar event (dentist, check-up,
-- vaccination, screening). A dismissed proposal stays as a tombstone so it is not proposed again.
CREATE TABLE health_bonus_entries (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    kind         text NOT NULL CHECK (kind IN ('dentist', 'checkup', 'vaccination', 'screening', 'sports', 'course', 'other')),
    done_on      date NOT NULL,
    title        text NOT NULL DEFAULT '' CHECK (length(title) <= 200),
    source       text NOT NULL CHECK (source IN ('manual', 'calendar')),
    -- sha256 hex of the calendar event (event id + day); NULL for manual entries.
    calendar_ref text CHECK (calendar_ref ~ '^[0-9a-f]{64}$'),
    status       text NOT NULL DEFAULT 'confirmed' CHECK (status IN ('proposed', 'confirmed', 'dismissed')),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    CHECK ((source = 'calendar') = (calendar_ref IS NOT NULL))
);
CREATE UNIQUE INDEX health_bonus_entries_ref_idx ON health_bonus_entries (owner_id, calendar_ref) WHERE calendar_ref IS NOT NULL;
CREATE INDEX health_bonus_entries_owner_day_idx ON health_bonus_entries (owner_id, done_on);
SELECT lh_enable_rls('health_bonus_entries');
CREATE TRIGGER health_bonus_entries_touch BEFORE UPDATE ON health_bonus_entries FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

-- One row per person and programme year: when the booklet was handed in and the payout the matcher
-- (or the person) found.
CREATE TABLE health_bonus_years (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id      uuid NOT NULL REFERENCES users (id),
    household_id  uuid NOT NULL REFERENCES households (id),
    visibility    text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    year          smallint NOT NULL CHECK (year BETWEEN 2000 AND 2100),
    submitted_on  date,
    payout_amount numeric(10, 2) CHECK (payout_amount > 0),
    paid_on       date,
    payout_tx_ids uuid[] NOT NULL DEFAULT '{}',
    -- Set by the person: the matcher leaves the payout alone.
    payout_manual boolean NOT NULL DEFAULT false,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, year),
    CHECK ((payout_amount IS NULL) = (paid_on IS NULL))
);
SELECT lh_enable_rls('health_bonus_years');
CREATE TRIGGER health_bonus_years_touch BEFORE UPDATE ON health_bonus_years FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

GRANT SELECT, INSERT, UPDATE, DELETE ON health_profiles, health_bonus_entries, health_bonus_years TO lifeholder_app;
GRANT SELECT ON health_profiles, health_bonus_entries, health_bonus_years TO lifeholder_backup;

-- +goose Down
DROP TABLE health_bonus_years;
DROP TABLE health_bonus_entries;
DROP TABLE health_profiles;
