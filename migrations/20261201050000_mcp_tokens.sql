-- Read-only MCP server per spouse (backlog #5): personal bearer tokens for /mcp. Only the SHA-256
-- of a token is stored (the token itself is shown once); a revoked token stays as a row so the
-- settings card can show it, and is refused on the next request. Private: neither spouse sees the
-- other's tokens. allow_mail lets the token use the owner's own mail (§9.11), off by default.
-- +goose Up
CREATE TABLE mcp_tokens (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    name         text NOT NULL CHECK (length(name) BETWEEN 1 AND 80),
    token_hash   bytea NOT NULL UNIQUE CHECK (length(token_hash) = 32),
    -- The token's last characters, so the person can tell tokens apart.
    hint         text NOT NULL CHECK (length(hint) BETWEEN 1 AND 8),
    allow_mail   boolean NOT NULL DEFAULT false,
    created_at   timestamptz NOT NULL DEFAULT now(),
    last_used_at timestamptz,
    revoked_at   timestamptz
);
CREATE INDEX mcp_tokens_owner_idx ON mcp_tokens (owner_id, created_at DESC);
SELECT lh_enable_rls('mcp_tokens');
-- Resolving a bearer token happens before there is a scope: the system role finds the row by the
-- hash (not content: the token itself is never stored) and reads only (id, owner_id,
-- household_id) plus whether it is revoked; everything else is read in the owner's scope.
GRANT SELECT (token_hash, revoked_at) ON mcp_tokens TO lifeholder_system;
GRANT SELECT ON mcp_tokens TO lifeholder_backup;

-- +goose Down
DROP TABLE mcp_tokens;
