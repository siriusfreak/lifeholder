-- Foundation identity tables (§4, §9.1, §9.8). The identity module owns their use cases; they live
-- here because every module's FKs point at them.
-- +goose Up
CREATE TABLE households (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name       text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE users (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    household_id uuid NOT NULL REFERENCES households (id),
    -- Bound on first login (verified email matching HOUSEHOLD_MEMBERS), then the only lookup key.
    -- Renamed to oidc_sub by 20270203210000_platform_users_oidc_sub.sql.
    keycloak_sub text UNIQUE,
    email        text NOT NULL CHECK (email = lower(email)),
    display_name text NOT NULL DEFAULT '',
    locale       text NOT NULL DEFAULT 'ru' CHECK (locale IN ('ru', 'en')),
    role         text NOT NULL DEFAULT 'member' CHECK (role IN ('owner', 'member')),
    -- §9.3: the secondary LLM provider may see this user's private mail/document/tax content only
    -- after they opted in (Settings); the DOCUMENTS_LLM_FALLBACK env stays a global kill switch.
    llm_fallback_private boolean NOT NULL DEFAULT false,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (email)
);
CREATE INDEX users_household_idx ON users (household_id);

CREATE TRIGGER households_touch BEFORE UPDATE ON households FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
CREATE TRIGGER users_touch BEFORE UPDATE ON users FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

-- A member sees their household and its members, and edits only their own profile (locale, name).
-- Seeding and sub binding happen before a scope exists and go through the system role.
ALTER TABLE households ENABLE ROW LEVEL SECURITY;
ALTER TABLE households FORCE ROW LEVEL SECURITY;
CREATE POLICY households_select ON households FOR SELECT USING (id = (SELECT lh_household_id()));
CREATE POLICY households_update ON households FOR UPDATE
    USING (id = (SELECT lh_household_id())) WITH CHECK (id = (SELECT lh_household_id()));

ALTER TABLE users ENABLE ROW LEVEL SECURITY;
ALTER TABLE users FORCE ROW LEVEL SECURITY;
CREATE POLICY users_select ON users FOR SELECT USING (household_id = (SELECT lh_household_id()));
CREATE POLICY users_update ON users FOR UPDATE
    USING (id = (SELECT lh_user_id())) WITH CHECK (id = (SELECT lh_user_id()) AND household_id = (SELECT lh_household_id()));

-- Users may not move themselves to another household or rebind their identity. Profile fields
-- (display_name, locale, llm_fallback_private) stay user-editable.
-- +goose StatementBegin
CREATE FUNCTION lh_guard_user() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF lh_user_id() IS NOT NULL AND (
        NEW.household_id IS DISTINCT FROM OLD.household_id OR
        NEW.keycloak_sub IS DISTINCT FROM OLD.keycloak_sub OR
        NEW.email IS DISTINCT FROM OLD.email OR
        NEW.role IS DISTINCT FROM OLD.role) THEN
        RAISE EXCEPTION 'users: only profile fields are user-editable'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER users_guard BEFORE UPDATE ON users FOR EACH ROW EXECUTE FUNCTION lh_guard_user();

-- Explicit grants (default privileges from db-init.sql cover the app's; repeated so a database
-- created without them still works). The app may not create or delete users. The system role seeds
-- members and binds the OIDC sub on first login, so it keeps write access to these two tables.
REVOKE ALL ON households, users FROM lifeholder_app;
GRANT SELECT, UPDATE ON households, users TO lifeholder_app;
GRANT SELECT, INSERT, UPDATE ON households, users TO lifeholder_system;
GRANT SELECT ON households, users TO lifeholder_backup;

-- +goose Down
DROP TABLE users;
DROP FUNCTION lh_guard_user();
DROP TABLE households;
