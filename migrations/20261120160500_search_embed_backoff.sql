-- Embedding backlog (ARCHITECTURE.md §3 search): a passage the embedder cannot handle (it times out
-- alone, or the server rejects it) is set aside with a growing delay instead of blocking every later
-- run of its owner at the same place. A changed passage starts over (the index resets both columns).
-- +goose Up
ALTER TABLE chunks
    ADD COLUMN embed_attempts integer NOT NULL DEFAULT 0 CHECK (embed_attempts >= 0),
    ADD COLUMN embed_retry_at timestamptz;

DROP INDEX chunks_pending_idx;
CREATE INDEX chunks_pending_idx ON chunks (owner_id, embed_retry_at) WHERE embed_model IS NULL;

-- +goose Down
DROP INDEX chunks_pending_idx;
CREATE INDEX chunks_pending_idx ON chunks (owner_id) WHERE embed_model IS NULL;
ALTER TABLE chunks DROP COLUMN embed_retry_at, DROP COLUMN embed_attempts;
