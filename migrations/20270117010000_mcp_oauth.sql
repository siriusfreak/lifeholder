-- MCP over OAuth (ARCHITECTURE.md §9.70): an MCP client may sign in to /mcp with a Keycloak access
-- token instead of a personal bearer token. Its permissions live in mcp_tokens too, as one row per
-- (member, OAuth client): kind 'oauth', no secret (token_hash NULL, hint ''), client_id = the token's
-- azp. The row is created read-only on the member's first OAuth call to /mcp, so allow_write,
-- allow_mail, the rate limits, the write budget, history attribution, list_changes and plans bound to
-- 'mcp_token:<id>' work as for a personal token. revoked_at on an OAuth row blocks that client for the
-- member until the owner enables it again in the app.
-- +goose Up
ALTER TABLE mcp_tokens ADD COLUMN kind text NOT NULL DEFAULT 'personal' CHECK (kind IN ('personal', 'oauth'));
ALTER TABLE mcp_tokens ADD COLUMN client_id text CHECK (client_id IS NULL OR length(client_id) BETWEEN 1 AND 255);
ALTER TABLE mcp_tokens ALTER COLUMN token_hash DROP NOT NULL;
ALTER TABLE mcp_tokens DROP CONSTRAINT mcp_tokens_hint_check;
ALTER TABLE mcp_tokens ADD CONSTRAINT mcp_tokens_kind_shape_check CHECK (
    (kind = 'personal' AND token_hash IS NOT NULL AND client_id IS NULL AND length(hint) BETWEEN 1 AND 8)
    OR (kind = 'oauth' AND token_hash IS NULL AND client_id IS NOT NULL AND hint = ''));
CREATE UNIQUE INDEX mcp_tokens_oauth_client_idx ON mcp_tokens (owner_id, client_id) WHERE kind = 'oauth';

-- +goose Down
-- OAuth rows go away (their plans stay in the log, origin_ref still names the row). The delete must
-- see every member's rows: lifeholder_owner does not bypass the forced RLS.
ALTER TABLE mcp_tokens NO FORCE ROW LEVEL SECURITY;
DELETE FROM mcp_tokens WHERE kind = 'oauth';
ALTER TABLE mcp_tokens FORCE ROW LEVEL SECURITY;
DROP INDEX mcp_tokens_oauth_client_idx;
ALTER TABLE mcp_tokens DROP CONSTRAINT mcp_tokens_kind_shape_check;
ALTER TABLE mcp_tokens ADD CONSTRAINT mcp_tokens_hint_check CHECK (length(hint) BETWEEN 1 AND 8);
ALTER TABLE mcp_tokens ALTER COLUMN token_hash SET NOT NULL;
ALTER TABLE mcp_tokens DROP COLUMN client_id;
ALTER TABLE mcp_tokens DROP COLUMN kind;
