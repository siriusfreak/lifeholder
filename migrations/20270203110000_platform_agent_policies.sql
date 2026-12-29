-- Autonomy policies (AGENT-FIRST §1.2, ARCH-V2 §4.6, be-Q15; «Система → Агенты → Автономия»): what a
-- member lets agents do with an action kind or a whole risk class, per surface (MCP, the in-app
-- assistant) and optionally per MCP token. mode is agent_apply (an MCP client may apply after the
-- person agreed in its conversation), human_in_app (only the person, in the app) or forbidden (no
-- agent may plan it). The defaults come from the tool registry (proto method options); a row
-- overrides them. The server takes the strictest of the class ceiling, the member's rows (for a
-- shared record also the spouse's), the token's rights and mode and the surface, so a row can never
-- let an agent do more than its class allows. Conditions narrow agent_apply: a plan over
-- max_amount (EUR), touching another member's or a shared record (only_own) or without a confidence
-- of at least min_confidence goes to the app instead. Policies are private to their owner: the
-- spouse's rows only ever make a shared record's plan stricter, they are never shown.
--
-- agent_policy_changes is the owner's log of every change («Изменения политики»): append-only.
-- +goose Up
CREATE TABLE agent_policies (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id       uuid NOT NULL REFERENCES users (id),
    household_id   uuid NOT NULL REFERENCES households (id),
    visibility     text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    action_kind    text CHECK (action_kind ~ '^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$'),
    risk_class     text CHECK (risk_class IN ('C1', 'C2', 'C3', 'X')),
    -- NULL: every surface.
    surface        text CHECK (surface IN ('mcp', 'chat', 'schedule')),
    -- The MCP token (mcp_tokens.id) the row is for; NULL: every token. A module table: no FK.
    token_id       uuid,
    mode           text NOT NULL CHECK (mode IN ('agent_apply', 'human_in_app', 'forbidden')),
    max_amount     numeric(14, 2) CHECK (max_amount IS NULL OR max_amount >= 0),
    only_own       boolean NOT NULL DEFAULT false,
    min_confidence numeric(3, 2) CHECK (min_confidence IS NULL OR min_confidence BETWEEN 0 AND 1),
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    CHECK (num_nonnulls(action_kind, risk_class) = 1),
    CHECK (token_id IS NULL OR surface = 'mcp')
);
CREATE UNIQUE INDEX agent_policies_subject_idx ON agent_policies (owner_id, COALESCE(action_kind, ''), COALESCE(risk_class, ''),
    COALESCE(surface, ''), COALESCE(token_id, '00000000-0000-0000-0000-000000000000'::uuid));
SELECT lh_enable_rls('agent_policies');
CREATE TRIGGER agent_policies_touch BEFORE UPDATE ON agent_policies FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
GRANT SELECT, INSERT, UPDATE, DELETE ON agent_policies TO lifeholder_app;
GRANT SELECT ON agent_policies TO lifeholder_backup;

CREATE TABLE agent_policy_changes (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    action_kind  text,
    risk_class   text,
    surface      text,
    token_id     uuid,
    -- NULL before: the default applied; NULL after: the row was removed (back to the default).
    before_mode  text CHECK (before_mode IN ('agent_apply', 'human_in_app', 'forbidden')),
    after_mode   text CHECK (after_mode IN ('agent_apply', 'human_in_app', 'forbidden')),
    -- {max_amount, only_own, min_confidence} before and after.
    before_conditions jsonb NOT NULL DEFAULT '{}',
    after_conditions  jsonb NOT NULL DEFAULT '{}',
    changed_at   timestamptz NOT NULL DEFAULT now(),
    CHECK (num_nonnulls(action_kind, risk_class) = 1)
);
CREATE INDEX agent_policy_changes_owner_idx ON agent_policy_changes (owner_id, changed_at DESC, id);
SELECT lh_enable_rls('agent_policy_changes');
GRANT SELECT, INSERT ON agent_policy_changes TO lifeholder_app;
REVOKE UPDATE, DELETE ON agent_policy_changes FROM lifeholder_app;
GRANT SELECT ON agent_policy_changes TO lifeholder_backup;

-- +goose Down
DROP TABLE agent_policy_changes;
DROP TABLE agent_policies;
