-- Persons and relationships (docs/adr/0008-household-members.md §1): users stays the login table; a person is
-- anybody the household's records talk about (an adult with a login, an adult without one, a child), and a
-- relationship a dated fact between two persons (married, registered partner, cohabiting, parent of), from
-- which tax systems derive their units (ADR 0006 §4).
--
--   household_persons        one row per person; user_id binds a login (unique: a person belongs to one
--                            household, as a users row does); children have no login in R2 (owner decision 12)
--   household_relationships  person_a, person_b, kind, valid_from/valid_to, facts; source 'migrated' for the
--                            one relationship the start's backfill assumes (below), confirmed_at/confirmed_by
--                            once a member confirmed it (the one-time confirmation of owner decision 10)
--
-- Both are household rows by default and co-owned: either member updates them (a confirmation, a corrected
-- name), as tax_core.sql's household rows; owner, household and visibility stay guarded (lh_guard_owner).
-- Triggers keep a person's login and a relationship's two persons inside the row's household.
--
-- Expand only (ADR 0011): two new tables, no data in SQL. The backfill is Go at every start
-- (identity.Service.FillPersons): one adult person per users row without one, written in a member's scope;
-- a household getting its first persons that has exactly two users and at least one tax year also gets a
-- 'married' relationship with source 'migrated', because the German tax code already treats it so
-- (internal/tax/compute.go), which the app asks a member once to confirm. The previous release never reads
-- the tables; a user it creates after a rollback gets a person at the next start. The system role reads
-- household_persons.user_id besides the fan-out columns, to find the users without a person.
-- +goose Up
CREATE TABLE household_persons (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'household' CHECK (visibility IN ('private', 'household')),
    user_id      uuid UNIQUE REFERENCES users (id),
    kind         text NOT NULL CHECK (kind IN ('adult', 'child')),
    display_name text NOT NULL CHECK (length(display_name) BETWEEN 1 AND 100),
    birth_date   date CHECK (birth_date >= DATE '1900-01-01'),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    -- Every login is an adult in R2: a teen login would need an adults-only visibility level in every policy.
    CONSTRAINT household_persons_login_adult CHECK (user_id IS NULL OR kind = 'adult')
);
CREATE INDEX household_persons_household_idx ON household_persons (household_id, created_at);

CREATE TABLE household_relationships (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'household' CHECK (visibility = 'household'),
    person_a     uuid NOT NULL REFERENCES household_persons (id),
    person_b     uuid NOT NULL REFERENCES household_persons (id),
    kind         text NOT NULL CHECK (kind IN ('married', 'registered_partner', 'cohabiting', 'parent_of')),
    valid_from   date,
    valid_to     date,
    facts        jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(facts) = 'object'),
    source       text NOT NULL DEFAULT 'user' CHECK (source IN ('user', 'migrated')),
    confirmed_at timestamptz,
    confirmed_by uuid REFERENCES users (id),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    CHECK (person_a <> person_b),
    CONSTRAINT household_relationships_dates CHECK (valid_to IS NULL OR valid_from IS NULL OR valid_to >= valid_from),
    CONSTRAINT household_relationships_confirmed CHECK ((confirmed_at IS NULL) = (confirmed_by IS NULL))
);
CREATE INDEX household_relationships_household_idx ON household_relationships (household_id, created_at);
CREATE INDEX household_relationships_person_a_idx ON household_relationships (person_a);
CREATE INDEX household_relationships_person_b_idx ON household_relationships (person_b);

SELECT lh_enable_rls('household_persons');
SELECT lh_enable_rls('household_relationships');

-- Co-owned household rows: any member of the household updates them; the row's owner, household and
-- visibility stay guarded (lh_guard_owner), so nobody takes a row over or makes another's row private.
CREATE POLICY household_persons_update_household ON household_persons FOR UPDATE
    USING (visibility = 'household' AND household_id = (SELECT lh_household_id()) AND (SELECT lh_user_id()) IS NOT NULL)
    WITH CHECK (visibility = 'household' AND household_id = (SELECT lh_household_id()));
CREATE POLICY household_relationships_update_household ON household_relationships FOR UPDATE
    USING (household_id = (SELECT lh_household_id()) AND (SELECT lh_user_id()) IS NOT NULL)
    WITH CHECK (household_id = (SELECT lh_household_id()));

CREATE TRIGGER household_persons_touch BEFORE UPDATE ON household_persons
    FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
CREATE TRIGGER household_relationships_touch BEFORE UPDATE ON household_relationships
    FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

-- A person's login is a user of the row's household. The check reads users in the writer's scope (RLS shows
-- a member their own household's users only), so a login of another household is refused as unknown.
-- +goose StatementBegin
CREATE FUNCTION lh_household_persons_check() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF NEW.user_id IS NOT NULL AND NOT EXISTS (
        SELECT 1 FROM users WHERE id = NEW.user_id AND household_id = NEW.household_id) THEN
        RAISE EXCEPTION 'the login of a household person must be a user of its household'
            USING ERRCODE = 'foreign_key_violation';
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER household_persons_check BEFORE INSERT OR UPDATE OF user_id, household_id ON household_persons
    FOR EACH ROW EXECUTE FUNCTION lh_household_persons_check();

-- Both persons of a relationship are persons of its household that the writer sees.
-- +goose StatementBegin
CREATE FUNCTION lh_household_relationships_check() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF (SELECT count(*) FROM household_persons
        WHERE id IN (NEW.person_a, NEW.person_b) AND household_id = NEW.household_id) <> 2 THEN
        RAISE EXCEPTION 'both persons of a relationship must be persons of its household'
            USING ERRCODE = 'foreign_key_violation';
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER household_relationships_check BEFORE INSERT OR UPDATE OF person_a, person_b, household_id
    ON household_relationships FOR EACH ROW EXECUTE FUNCTION lh_household_relationships_check();

-- The start's backfill finds the users without a person as the system role (ids only).
GRANT SELECT (user_id) ON household_persons TO lifeholder_system;

-- +goose Down
DROP TABLE household_relationships;
DROP TABLE household_persons;
DROP FUNCTION lh_household_relationships_check();
DROP FUNCTION lh_household_persons_check();
