-- An MCP client may name the task its calls belong to (_meta "lifeholder/session_hint", AGENT-FIRST
-- §2.1): calls with the same hint stay one session, another hint starts the next one. The hint only
-- groups calls: the new session starts with the marks of the one before (mail taint, read_untrusted,
-- sources), since the client's context still holds what it read. Owner-only like the rest of the row;
-- never shown to the spouse.
-- +goose Up
ALTER TABLE agent_sessions ADD COLUMN hint text CHECK (length(hint) <= 80);

-- +goose Down
ALTER TABLE agent_sessions DROP COLUMN hint;
