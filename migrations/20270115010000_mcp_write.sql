-- Read-write MCP (ARCHITECTURE.md §9.67): a token may plan and apply corrections when its owner turns
-- on allow_write in the app (off by default, so every existing token stays read-only). Plans are
-- ordinary proposals with origin 'mcp', bound to the token that made them (origin_ref
-- 'mcp_token:<id>'), with the dry-run preview the person saw and its digest, so an apply whose fresh
-- result differs from the plan writes nothing. A change applied over MCP is attributed to the MCP
-- client in the change history (§9.55), also when the person approves an MCP plan in the app.
-- +goose Up
ALTER TABLE mcp_tokens ADD COLUMN allow_write boolean NOT NULL DEFAULT false;

ALTER TABLE proposed_actions DROP CONSTRAINT proposed_actions_origin_check;
ALTER TABLE proposed_actions ADD CONSTRAINT proposed_actions_origin_check
    CHECK (origin IN ('chat', 'rule', 'agent', 'mcp'));
ALTER TABLE proposed_actions ADD CONSTRAINT proposed_actions_mcp_ref_check
    CHECK (origin <> 'mcp' OR (origin_ref IS NOT NULL AND origin_ref LIKE 'mcp_token:%'));
-- summary: what the plan said it would do (the approval text); preview: the dry-run result's
-- changes (ids and before/after values of the person's own rows); preview_digest: SHA-256 of
-- their canonical JSON.
ALTER TABLE proposed_actions ADD COLUMN summary text CHECK (length(summary) <= 2000);
ALTER TABLE proposed_actions ADD COLUMN preview jsonb;
ALTER TABLE proposed_actions ADD COLUMN preview_digest bytea CHECK (preview_digest IS NULL OR length(preview_digest) = 32);
CREATE INDEX proposed_actions_mcp_idx ON proposed_actions (owner_id, created_at DESC) WHERE origin = 'mcp';

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION lh_history_actor(OUT actor text, OUT run uuid, OUT label text)
LANGUAGE plpgsql STABLE
AS $$
DECLARE
    run_s text := current_setting('lh.run_id', true);
BEGIN
    actor := COALESCE(NULLIF(current_setting('lh.actor', true), ''), 'system');
    label := left(NULLIF(current_setting('lh.run_label', true), ''), 120);
    IF run_s ~ '^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$' THEN
        run := run_s::uuid;
    END IF;
    IF actor = 'action' THEN
        -- An approved proposal: the run is the proposal; a rule's proposal is a pipeline, an MCP
        -- client's plan is the MCP client, every other origin (chat, agent) is the agent.
        actor := NULL;
        SELECT CASE p.origin WHEN 'rule' THEN 'pipeline' WHEN 'mcp' THEN 'mcp' ELSE 'agent' END INTO actor
          FROM proposed_actions p WHERE p.id = run;
        actor := COALESCE(actor, 'agent');
    ELSIF actor NOT IN ('user', 'agent', 'mcp', 'pipeline', 'categorizer', 'import', 'system') THEN
        actor := 'system';
    END IF;
END
$$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION lh_history_actor(OUT actor text, OUT run uuid, OUT label text)
LANGUAGE plpgsql STABLE
AS $$
DECLARE
    run_s text := current_setting('lh.run_id', true);
BEGIN
    actor := COALESCE(NULLIF(current_setting('lh.actor', true), ''), 'system');
    label := left(NULLIF(current_setting('lh.run_label', true), ''), 120);
    IF run_s ~ '^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$' THEN
        run := run_s::uuid;
    END IF;
    IF actor = 'action' THEN
        actor := NULL;
        SELECT CASE WHEN p.origin = 'rule' THEN 'pipeline' ELSE 'agent' END INTO actor
          FROM proposed_actions p WHERE p.id = run;
        actor := COALESCE(actor, 'agent');
    ELSIF actor NOT IN ('user', 'agent', 'mcp', 'pipeline', 'categorizer', 'import', 'system') THEN
        actor := 'system';
    END IF;
END
$$;
-- +goose StatementEnd
DROP INDEX proposed_actions_mcp_idx;
ALTER TABLE proposed_actions DROP COLUMN preview_digest;
ALTER TABLE proposed_actions DROP COLUMN preview;
ALTER TABLE proposed_actions DROP COLUMN summary;
ALTER TABLE proposed_actions DROP CONSTRAINT proposed_actions_mcp_ref_check;
ALTER TABLE proposed_actions DROP CONSTRAINT proposed_actions_origin_check;
-- MCP plans and changes stay in the log as agent proposals (the closest older origin). The rewrite
-- must see every member's rows: lifeholder_owner does not bypass the forced RLS.
ALTER TABLE proposed_actions NO FORCE ROW LEVEL SECURITY;
UPDATE proposed_actions SET origin = 'agent', origin_ref = NULL WHERE origin = 'mcp';
ALTER TABLE proposed_actions FORCE ROW LEVEL SECURITY;
ALTER TABLE proposed_actions ADD CONSTRAINT proposed_actions_origin_check CHECK (origin IN ('chat', 'rule', 'agent'));
ALTER TABLE mcp_tokens DROP COLUMN allow_write;
