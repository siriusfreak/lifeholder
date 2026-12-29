-- Token scopes and mode (AGENT-FIRST §3.5): a token's rights are now its scopes — records:read
-- (always), records:plan (plan_* tools, discard_plans, list_changes), records:apply (apply_changes,
-- revert_change), jobs:run (retry_jobs, run_job), mail:read:self (the owner's own mail) — and its mode:
-- interactive (a person sits in the client; an agent_apply plan may be applied after their "yes" in
-- the conversation) or autonomous (headless: it plans, the person approves in the app). allow_write
-- and allow_mail stay as the REST API's view of them; a CHECK keeps them equal to the scopes.
-- Existing tokens keep exactly what they could do: allow_write becomes records:plan, records:apply and
-- jobs:run, allow_mail becomes mail:read:self, and every token is interactive.
-- +goose Up
ALTER TABLE mcp_tokens ADD COLUMN scopes text[] NOT NULL DEFAULT '{records:read}';
ALTER TABLE mcp_tokens ADD COLUMN mode text NOT NULL DEFAULT 'interactive' CHECK (mode IN ('interactive', 'autonomous'));

-- The update must see every member's rows (lifeholder_owner does not bypass the forced RLS).
ALTER TABLE mcp_tokens NO FORCE ROW LEVEL SECURITY;
UPDATE mcp_tokens SET scopes = ARRAY['records:read']
    || CASE WHEN allow_write THEN ARRAY['records:plan', 'records:apply', 'jobs:run'] ELSE ARRAY[]::text[] END
    || CASE WHEN allow_mail THEN ARRAY['mail:read:self'] ELSE ARRAY[]::text[] END;
ALTER TABLE mcp_tokens FORCE ROW LEVEL SECURITY;

ALTER TABLE mcp_tokens ADD CONSTRAINT mcp_tokens_scopes_check CHECK (
    scopes <@ ARRAY['records:read', 'records:plan', 'records:apply', 'jobs:run', 'mail:read:self']::text[]
    AND 'records:read' = ANY (scopes)
    -- Applying is applying one's own plans.
    AND (NOT 'records:apply' = ANY (scopes) OR 'records:plan' = ANY (scopes))
    AND allow_mail = ('mail:read:self' = ANY (scopes))
    AND allow_write = (scopes && ARRAY['records:plan', 'records:apply', 'jobs:run']::text[]));

-- +goose Down
ALTER TABLE mcp_tokens DROP CONSTRAINT mcp_tokens_scopes_check;
ALTER TABLE mcp_tokens DROP COLUMN mode;
ALTER TABLE mcp_tokens DROP COLUMN scopes;
