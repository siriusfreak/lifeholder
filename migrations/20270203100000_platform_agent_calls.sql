-- The call journal of agents (AGENT-FIRST §3.5, «Система → Агенты → Журнал вызовов»): one row per tool
-- call of an MCP client or the in-app assistant — who (token or conversation, the agent session), on
-- which surface, which tool, a summary of the arguments, how it ended, how long it took and which
-- plans it made or acted on. The arguments are a summary built by the server: ids, numbers, dates
-- and short enum values only; every other string (free text, names, anything a mail or scan may
-- have put there) is reduced to its length, so no secret or untrusted text is stored. Results are
-- never stored, only their size. Private to the owner: the spouse never sees another member's calls,
-- their arguments or tokens. Rows older than the retention (180 days) are pruned by the owner's own
-- writes, once a day.
-- +goose Up
CREATE TABLE agent_calls (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    surface      text NOT NULL CHECK (surface IN ('mcp', 'chat', 'schedule')),
    -- The MCP token (mcp_tokens.id) of an MCP call; a module table, so no foreign key.
    token_id     uuid,
    client_label text NOT NULL DEFAULT '' CHECK (length(client_label) <= 80),
    session_id   uuid REFERENCES agent_sessions (id),
    tool         text NOT NULL CHECK (tool ~ '^[a-z][a-z0-9_]{0,63}$'),
    -- The tool's base class (R reads, P plans or proposes, C1.. applies); empty when unknown.
    risk         text NOT NULL DEFAULT '' CHECK (risk IN ('', 'R', 'P', 'C1', 'C2', 'C3', 'X')),
    args         jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(args) = 'object' AND pg_column_size(args) <= 4096),
    status       text NOT NULL CHECK (status IN ('ok', 'error')),
    -- The envelope's error code (invalid_argument, needs_approval, ...); never a message.
    error_code   text NOT NULL DEFAULT '' CHECK (error_code ~ '^[a-z_]{0,40}$'),
    duration_ms  integer NOT NULL DEFAULT 0 CHECK (duration_ms >= 0),
    plan_ids     uuid[] NOT NULL DEFAULT '{}' CHECK (cardinality(plan_ids) <= 50),
    result_bytes integer NOT NULL DEFAULT 0 CHECK (result_bytes >= 0),
    -- The call ran in a mail-tainted session (or is a mail tool).
    mail_taint   boolean NOT NULL DEFAULT false,
    created_at   timestamptz NOT NULL DEFAULT now(),
    CHECK (surface <> 'mcp' OR token_id IS NOT NULL)
);
CREATE INDEX agent_calls_owner_idx ON agent_calls (owner_id, created_at DESC, id);
CREATE INDEX agent_calls_token_idx ON agent_calls (owner_id, token_id, created_at DESC) WHERE token_id IS NOT NULL;
CREATE INDEX agent_calls_session_idx ON agent_calls (session_id) WHERE session_id IS NOT NULL;

SELECT lh_enable_rls('agent_calls');

-- Append-only for the app role, except the owner's pruning of old rows.
GRANT SELECT, INSERT, DELETE ON agent_calls TO lifeholder_app;
REVOKE UPDATE ON agent_calls FROM lifeholder_app;
GRANT SELECT ON agent_calls TO lifeholder_backup;

-- +goose Down
DROP TABLE agent_calls;
