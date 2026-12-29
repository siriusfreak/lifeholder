-- users.keycloak_sub becomes oidc_sub: the subject of any OpenID provider, not only Keycloak's.
-- Same values, same uniqueness, same binding (first login with a verified email from
-- HOUSEHOLD_MEMBERS). lh_guard_user() names the column, so it is replaced with the new name.
-- +goose Up
ALTER TABLE users RENAME COLUMN keycloak_sub TO oidc_sub;
ALTER TABLE users RENAME CONSTRAINT users_keycloak_sub_key TO users_oidc_sub_key;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION lh_guard_user() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF lh_user_id() IS NOT NULL AND (
        NEW.household_id IS DISTINCT FROM OLD.household_id OR
        NEW.oidc_sub IS DISTINCT FROM OLD.oidc_sub OR
        NEW.email IS DISTINCT FROM OLD.email OR
        NEW.role IS DISTINCT FROM OLD.role) THEN
        RAISE EXCEPTION 'users: only profile fields are user-editable'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd

-- +goose Down
ALTER TABLE users RENAME CONSTRAINT users_oidc_sub_key TO users_keycloak_sub_key;
ALTER TABLE users RENAME COLUMN oidc_sub TO keycloak_sub;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION lh_guard_user() RETURNS trigger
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
