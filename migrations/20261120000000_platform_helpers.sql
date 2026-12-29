-- Shared SQL helpers for row-level security (ARCHITECTURE.md §9.1).
-- +goose Up

-- The BYPASSRLS system role gets no default privileges on new tables (deploy/db-init.sql says the
-- same; repeated here so a database bootstrapped with an older db-init converges). Each table grants
-- it what it needs explicitly; lh_enable_rls grants only (id, owner_id, household_id).
ALTER DEFAULT PRIVILEGES IN SCHEMA public REVOKE ALL ON TABLES FROM lifeholder_system;

-- Scope of the current transaction, set by db.InScope via set_config(..., true). NULLIF + missing_ok
-- make an unset scope (or a pooled connection where it was set before and is now '') read as NULL,
-- so policies match zero rows instead of raising "invalid input syntax for type uuid".
-- +goose StatementBegin
CREATE FUNCTION lh_user_id() RETURNS uuid
LANGUAGE sql STABLE PARALLEL SAFE
AS $$ SELECT NULLIF(current_setting('app.user_id', true), '')::uuid $$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION lh_household_id() RETURNS uuid
LANGUAGE sql STABLE PARALLEL SAFE
AS $$ SELECT NULLIF(current_setting('app.household_id', true), '')::uuid $$;
-- +goose StatementEnd

-- Generic BEFORE UPDATE trigger for user-data tables: owner_id and household_id never change, and only
-- the owner may change visibility. RLS cannot see OLD, which is why this is a trigger.
-- +goose StatementBegin
CREATE FUNCTION lh_guard_owner() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF NEW.owner_id IS DISTINCT FROM OLD.owner_id THEN
        RAISE EXCEPTION 'owner_id of %.% cannot change', TG_TABLE_SCHEMA, TG_TABLE_NAME
            USING ERRCODE = 'check_violation';
    END IF;
    IF NEW.household_id IS DISTINCT FROM OLD.household_id THEN
        RAISE EXCEPTION 'household_id of %.% cannot change', TG_TABLE_SCHEMA, TG_TABLE_NAME
            USING ERRCODE = 'check_violation';
    END IF;
    IF NEW.visibility IS DISTINCT FROM OLD.visibility AND OLD.owner_id IS DISTINCT FROM lh_user_id() THEN
        RAISE EXCEPTION 'only the owner may change visibility of %.%', TG_TABLE_SCHEMA, TG_TABLE_NAME
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd

-- BEFORE UPDATE trigger keeping updated_at honest without every query having to set it.
-- +goose StatementBegin
CREATE FUNCTION lh_touch_updated_at() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    NEW.updated_at := now();
    RETURN NEW;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
-- lh_enable_rls(table) applies the standard split policies of §9.1 to a user-data table with
-- owner_id/household_id/visibility, plus the owner/visibility guard trigger, and limits the BYPASSRLS
-- system role to the fan-out columns (id, owner_id, household_id): AsSystem may enumerate rows but
-- never read or change their content. A module whose fan-out query filters on another non-content
-- column (a status, a due timestamp) grants SELECT on that column explicitly, after this call.
-- Modules call it from their migrations so every table gets exactly the same predicates.
CREATE FUNCTION lh_enable_rls(tbl regclass) RETURNS void
LANGUAGE plpgsql
AS $$
DECLARE
    t text := tbl::text;
    n text := replace(tbl::text, '.', '_');
BEGIN
    EXECUTE format('ALTER TABLE %s ENABLE ROW LEVEL SECURITY', t);
    EXECUTE format('ALTER TABLE %s FORCE ROW LEVEL SECURITY', t);
    EXECUTE format($p$CREATE POLICY %I ON %s FOR SELECT
        USING (household_id = (SELECT lh_household_id())
               AND (visibility = 'household' OR owner_id = (SELECT lh_user_id())))$p$, n || '_select', t);
    EXECUTE format($p$CREATE POLICY %I ON %s FOR INSERT
        WITH CHECK (owner_id = (SELECT lh_user_id()) AND household_id = (SELECT lh_household_id()))$p$, n || '_insert', t);
    EXECUTE format($p$CREATE POLICY %I ON %s FOR UPDATE
        USING (owner_id = (SELECT lh_user_id()) AND household_id = (SELECT lh_household_id()))
        WITH CHECK (owner_id = (SELECT lh_user_id()) AND household_id = (SELECT lh_household_id()))$p$, n || '_update', t);
    EXECUTE format($p$CREATE POLICY %I ON %s FOR DELETE
        USING (owner_id = (SELECT lh_user_id()) AND household_id = (SELECT lh_household_id()))$p$, n || '_delete', t);
    EXECUTE format('CREATE TRIGGER %I BEFORE UPDATE ON %s FOR EACH ROW EXECUTE FUNCTION lh_guard_owner()', n || '_guard_owner', t);
    EXECUTE format('REVOKE ALL ON %s FROM lifeholder_system', t);
    EXECUTE format('GRANT SELECT (id, owner_id, household_id) ON %s TO lifeholder_system', t);
END
$$;
-- +goose StatementEnd

-- +goose Down
ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO lifeholder_system;
DROP FUNCTION lh_enable_rls(regclass);
DROP FUNCTION lh_touch_updated_at();
DROP FUNCTION lh_guard_owner();
DROP FUNCTION lh_household_id();
DROP FUNCTION lh_user_id();
