-- Tax units (docs/adr/0006-tax-system-seam.md §4; roadmap T8): who files together, stored explicitly and separate
-- from the household. A tax system derives a unit from the household's persons and relationships (ADR 0008 §1); the
-- engine records the result here and links every tax year and tax person to it.
--
--   tax_units         one unit: jurisdiction, kind ("de:couple", "de:single"), the visibility of the years it
--                     serves; a unit row never changes once written: a year whose derivation changes is linked
--                     to another unit (found or written), so a correction never rewrites what an earlier year
--                     was computed with
--   tax_unit_members  its persons with their roles ("de:taxpayer", "de:spouse"); from_date/to_date for a part of a
--                     period (NL part-year partnerships), NULL for whole-period members
--   tax_years.tax_unit_id    the unit the year is computed for; unique per unit and year where set
--   tax_persons.person_id    the household person the row describes (tax_persons.user_id stays authoritative)
--
-- Expand only (ADR 0011): two new tables, two nullable columns, a partial unique index that only rows with a unit
-- reach. The backfill is Go at every start (tax.Module.Start, internal/tax/units.go): every year without its unit,
-- and every tax person without its person, is linked in the scope of the year's owner, idempotently, so a year the
-- previous release creates after a rollback is linked at the next start. The previous release never reads the
-- tables: it creates years with INSERT … ON CONFLICT DO NOTHING against UNIQUE (owner_id, year) and the household
-- index, which both stay until the contract release (T10), so it cannot create a duplicate year; its rows leave
-- tax_unit_id and person_id NULL. While UNIQUE (owner_id, year) exists the engine keeps one unit per household year
-- (the multi-unit features stay off, units.go reads the constraint at start).
--
-- The system role finds the unlinked rows (ids only: tax_years.tax_unit_id, tax_persons.tax_year_id/person_id).
-- +goose Up
CREATE TABLE tax_units (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'household' CHECK (visibility IN ('private', 'household')),
    jurisdiction text NOT NULL CHECK (jurisdiction ~ '^[A-Z]{2}$'),
    kind         text NOT NULL CHECK (kind ~ '^[a-z]{2}:[a-z_]{1,40}$'),
    valid_from   date,
    valid_to     date,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT tax_units_dates CHECK (valid_to IS NULL OR valid_from IS NULL OR valid_to >= valid_from)
);
CREATE INDEX tax_units_household_idx ON tax_units (household_id, created_at);

CREATE TABLE tax_unit_members (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'household' CHECK (visibility IN ('private', 'household')),
    tax_unit_id  uuid NOT NULL REFERENCES tax_units (id) ON DELETE CASCADE,
    person_id    uuid NOT NULL REFERENCES household_persons (id),
    role         text NOT NULL CHECK (role ~ '^[a-z]{2}:[a-z_]{1,40}$'),
    from_date    date,
    to_date      date,
    CONSTRAINT tax_unit_members_dates CHECK (to_date IS NULL OR from_date IS NULL OR to_date >= from_date),
    UNIQUE NULLS NOT DISTINCT (tax_unit_id, person_id, from_date)
);
CREATE INDEX tax_unit_members_person_idx ON tax_unit_members (person_id);

SELECT lh_enable_rls('tax_units');
SELECT lh_enable_rls('tax_unit_members');

-- A member's unit and person are of the member row's household, as the writer sees them (RLS: another household's
-- ids are unknown).
-- +goose StatementBegin
CREATE FUNCTION lh_tax_unit_members_check() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM tax_units WHERE id = NEW.tax_unit_id AND household_id = NEW.household_id) THEN
        RAISE EXCEPTION 'tax_unit_members: the unit must be of the member row''s household'
            USING ERRCODE = 'foreign_key_violation';
    END IF;
    IF NOT EXISTS (SELECT 1 FROM household_persons WHERE id = NEW.person_id AND household_id = NEW.household_id) THEN
        RAISE EXCEPTION 'tax_unit_members: the person must be a person of the member row''s household'
            USING ERRCODE = 'foreign_key_violation';
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER tax_unit_members_check BEFORE INSERT OR UPDATE OF tax_unit_id, person_id, household_id
    ON tax_unit_members FOR EACH ROW EXECUTE FUNCTION lh_tax_unit_members_check();
CREATE TRIGGER tax_units_touch BEFORE UPDATE ON tax_units FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

ALTER TABLE tax_years ADD COLUMN tax_unit_id uuid REFERENCES tax_units (id);
CREATE UNIQUE INDEX tax_years_unit_year_idx ON tax_years (tax_unit_id, year) WHERE tax_unit_id IS NOT NULL;
ALTER TABLE tax_persons ADD COLUMN person_id uuid REFERENCES household_persons (id);
CREATE INDEX tax_persons_person_idx ON tax_persons (person_id) WHERE person_id IS NOT NULL;

-- A year's unit and a tax person's person are of the row's household (the co-owned UPDATE policies let any member
-- link them).
-- +goose StatementBegin
CREATE FUNCTION lh_tax_unit_links_check() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF TG_TABLE_NAME = 'tax_years' THEN
        IF NEW.tax_unit_id IS NOT NULL AND NOT EXISTS (
            SELECT 1 FROM tax_units WHERE id = NEW.tax_unit_id AND household_id = NEW.household_id) THEN
            RAISE EXCEPTION 'tax_years: the unit must be of the year''s household' USING ERRCODE = 'foreign_key_violation';
        END IF;
    ELSIF NEW.person_id IS NOT NULL AND NOT EXISTS (
        SELECT 1 FROM household_persons WHERE id = NEW.person_id AND household_id = NEW.household_id
            AND user_id = NEW.user_id) THEN
        RAISE EXCEPTION 'tax_persons: the person must be the household person of the row''s login'
            USING ERRCODE = 'foreign_key_violation';
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER tax_years_unit_check BEFORE INSERT OR UPDATE OF tax_unit_id ON tax_years
    FOR EACH ROW EXECUTE FUNCTION lh_tax_unit_links_check();
CREATE TRIGGER tax_persons_person_check BEFORE INSERT OR UPDATE OF person_id, user_id ON tax_persons
    FOR EACH ROW EXECUTE FUNCTION lh_tax_unit_links_check();

-- The start's backfill finds the unlinked rows as the system role (ids only).
GRANT SELECT (tax_unit_id) ON tax_years TO lifeholder_system;
GRANT SELECT (tax_year_id, person_id) ON tax_persons TO lifeholder_system;

-- +goose Down
REVOKE SELECT (tax_year_id, person_id) ON tax_persons FROM lifeholder_system;
REVOKE SELECT (tax_unit_id) ON tax_years FROM lifeholder_system;
DROP TRIGGER tax_persons_person_check ON tax_persons;
DROP TRIGGER tax_years_unit_check ON tax_years;
DROP FUNCTION lh_tax_unit_links_check();
DROP INDEX tax_persons_person_idx;
ALTER TABLE tax_persons DROP COLUMN person_id;
DROP INDEX tax_years_unit_year_idx;
ALTER TABLE tax_years DROP COLUMN tax_unit_id;
DROP TABLE tax_unit_members;
DROP TABLE tax_units;
DROP FUNCTION lh_tax_unit_members_check();
