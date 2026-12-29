-- Chat with the agent (ARCHITECTURE.md §5.6, §9.3): conversations are private to the person who
-- holds them. A turn may read mail and private documents, so neither sessions nor messages can be
-- shared (CHECK visibility = 'private', like mail tables, §9.11).
-- +goose Up
CREATE TABLE chat_sessions (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id        uuid NOT NULL REFERENCES users (id),
    household_id    uuid NOT NULL REFERENCES households (id),
    visibility      text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    title           text NOT NULL DEFAULT '' CHECK (length(title) <= 120),
    -- Bounded memory: older turns are folded into this summary; messages up to and including
    -- summarized_seq are no longer sent to the model verbatim.
    summary         text NOT NULL DEFAULT '' CHECK (length(summary) <= 8000),
    summarized_seq  bigint NOT NULL DEFAULT 0,
    -- Set once a turn called a tool that reads the household's records: from then on a web
    -- search needs the user's confirmation of the exact query (§9.3).
    touched_private boolean NOT NULL DEFAULT false,
    last_message_at timestamptz,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX chat_sessions_owner_recent_idx ON chat_sessions (owner_id, (COALESCE(last_message_at, created_at)) DESC, id DESC);

CREATE TABLE chat_messages (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    session_id   uuid NOT NULL REFERENCES chat_sessions (id) ON DELETE CASCADE,
    seq          bigint NOT NULL CHECK (seq > 0),
    -- user: typed by the person; assistant: the agent's answer; web: results of an approved web
    -- search (untrusted data, shown to the model as such).
    role         text NOT NULL CHECK (role IN ('user', 'assistant', 'web')),
    content      text NOT NULL CHECK (length(content) <= 100000),
    -- [{id, name, label, ok}] tool calls of the turn (no arguments beyond a short label).
    tool_calls   jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(tool_calls) = 'array'),
    -- ["kind:uuid", ...] citation keys found in the answer; resolved for the viewer on read.
    citations    jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(citations) = 'array'),
    -- [{id, summary}] proposed actions created during the turn (status lives in proposed_actions).
    proposals    jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(proposals) = 'array'),
    status       text NOT NULL DEFAULT 'complete' CHECK (status IN ('complete', 'stopped', 'failed')),
    error_code   text CHECK (error_code ~ '^[a-z_]{1,40}$'),
    provider     text,
    model        text,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (session_id, seq)
);

SELECT lh_enable_rls('chat_sessions');
SELECT lh_enable_rls('chat_messages');
CREATE TRIGGER chat_sessions_touch BEFORE UPDATE ON chat_sessions FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
CREATE TRIGGER chat_messages_touch BEFORE UPDATE ON chat_messages FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

GRANT SELECT, INSERT, UPDATE, DELETE ON chat_sessions, chat_messages TO lifeholder_app;
GRANT SELECT ON chat_sessions, chat_messages TO lifeholder_backup;

-- +goose Down
DROP TABLE chat_messages;
DROP TABLE chat_sessions;
