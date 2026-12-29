-- Agent sessions (AGENT-FIRST §2.1, «Поручение»): one unit of an agent's work — a conversation of the
-- in-app assistant, a run of MCP calls of one token (a new session after 30 minutes without a call),
-- later one scheduled run. A session groups plans for the queue and for «revert the whole
-- session», and it carries what the server learnt about the text its agent read (§1.4, §1.6):
-- read_untrusted and the sources (mail, scan, statement, web, user) of the tool results, and
-- mail_taint when anything came from the owner's mail. The marks are computed by the server from
-- the tools that ran, never from what the agent claims, and they only ever go up: the trigger keeps
-- them once set, and a session of a token that may read mail starts tainted (the token's taint is
-- permanent, mcp_tokens.mail_tainted_at). Private to the owner: the spouse sees at most the
-- template line of a shared change (action_shared), never a session.
-- +goose Up
CREATE TABLE agent_sessions (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id         uuid NOT NULL REFERENCES users (id),
    household_id     uuid NOT NULL REFERENCES households (id),
    visibility       text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    surface          text NOT NULL CHECK (surface IN ('mcp', 'chat', 'schedule', 'rule')),
    -- The MCP token (mcp_tokens.id) or chat conversation (agent_sessions of the agent module) the
    -- session belongs to; module tables, so no foreign key (migrations/README.md).
    token_id         uuid,
    conversation_id  uuid,
    schedule_id      uuid,
    -- The client's name as the owner gave it (token name, "Claude Code (OAuth)"); no content.
    client_label     text NOT NULL DEFAULT '' CHECK (length(client_label) <= 80),
    state            text NOT NULL DEFAULT 'active'
                     CHECK (state IN ('active', 'waiting_for_human', 'done', 'error', 'cancelled')),
    mail_taint       boolean NOT NULL DEFAULT false,
    read_untrusted   boolean NOT NULL DEFAULT false,
    sources          text[] NOT NULL DEFAULT '{}'
                     CHECK (sources <@ ARRAY['mail', 'scan', 'statement', 'web', 'user']::text[]),
    calls            integer NOT NULL DEFAULT 0 CHECK (calls >= 0),
    started_at       timestamptz NOT NULL DEFAULT now(),
    last_activity_at timestamptz NOT NULL DEFAULT now(),
    ended_at         timestamptz,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    CHECK (surface <> 'mcp' OR token_id IS NOT NULL),
    CHECK (surface <> 'chat' OR conversation_id IS NOT NULL)
);
CREATE UNIQUE INDEX agent_sessions_conversation_idx ON agent_sessions (conversation_id) WHERE conversation_id IS NOT NULL;
CREATE INDEX agent_sessions_token_idx ON agent_sessions (owner_id, token_id, last_activity_at DESC) WHERE surface = 'mcp';
CREATE INDEX agent_sessions_owner_idx ON agent_sessions (owner_id, last_activity_at DESC);

SELECT lh_enable_rls('agent_sessions');
CREATE TRIGGER agent_sessions_touch BEFORE UPDATE ON agent_sessions FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

-- +goose StatementBegin
-- The marks of what a session read never go down: a later write cannot clear them.
CREATE FUNCTION lh_agent_session_sticky() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    NEW.mail_taint := OLD.mail_taint OR NEW.mail_taint;
    NEW.read_untrusted := OLD.read_untrusted OR NEW.read_untrusted;
    NEW.sources := ARRAY(SELECT DISTINCT s FROM unnest(OLD.sources || NEW.sources) AS s ORDER BY s);
    RETURN NEW;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER agent_sessions_sticky BEFORE UPDATE ON agent_sessions FOR EACH ROW EXECUTE FUNCTION lh_agent_session_sticky();

GRANT SELECT, INSERT, UPDATE ON agent_sessions TO lifeholder_app;
REVOKE DELETE ON agent_sessions FROM lifeholder_app;
GRANT SELECT ON agent_sessions TO lifeholder_backup;

-- +goose Down
DROP TABLE agent_sessions;
DROP FUNCTION lh_agent_session_sticky();
