-- Sign-in sessions of AUTH_MODE=login, where the app signs people in itself (authorization code +
-- PKCE with the OpenID provider). The cookie carries a random id sealed with the app's keys; this
-- table holds only its SHA-256. The auth middleware reads it before a scope exists, so only the
-- system role reads and writes it; the app role has no grant and FORCE RLS without a policy would
-- show it nothing anyway. A user's sessions go with the user.
-- +goose Up
CREATE TABLE auth_sessions (
    id_hash         bytea PRIMARY KEY CHECK (length(id_hash) = 32),
    user_id         uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    expires_at      timestamptz NOT NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    last_seen_at    timestamptz NOT NULL DEFAULT now(),
    -- The provider's ID token, sealed (§9.5): the id_token_hint of RP-initiated logout.
    id_token_sealed text NOT NULL DEFAULT ''
);
CREATE INDEX auth_sessions_user_idx ON auth_sessions (user_id);
CREATE INDEX auth_sessions_expires_idx ON auth_sessions (expires_at);

ALTER TABLE auth_sessions ENABLE ROW LEVEL SECURITY;
ALTER TABLE auth_sessions FORCE ROW LEVEL SECURITY;
REVOKE ALL ON auth_sessions FROM lifeholder_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON auth_sessions TO lifeholder_system;
GRANT SELECT ON auth_sessions TO lifeholder_backup;

-- +goose Down
DROP TABLE auth_sessions;
