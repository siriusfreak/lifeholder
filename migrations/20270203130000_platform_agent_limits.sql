-- Agent rate limits in Postgres (AGENT-FIRST §3.5): the call and write budgets of MCP tokens and of
-- every member across surfaces (MCP and the in-app assistant) are token buckets here, not in one
-- process's memory, so they survive a restart and hold across replicas. A row is one bucket
-- (key = 'token:<id>:calls', 'member:<id>:writes', ...): the tokens left at updated_at; the server
-- refills it by the elapsed time on every take, in one UPDATE, so two replicas never both spend the
-- last token. Private to the owner (the member, or the token's owner); rows untouched for a day are
-- pruned by the owner's own takes.
--
-- agent_calls: status needs_approval (an apply_changes call whose plans the policy sent to the app:
-- nothing was applied, the person decides) and masked, the counts of what the token's masking hid
-- in the result, per class ({"iban": 2, "amount": 5}); never the values.
-- +goose Up
CREATE TABLE agent_rate_buckets (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    key          text NOT NULL CHECK (key ~ '^[a-z]+:[0-9a-f-]{36}:[a-z_]+$'),
    tokens       double precision NOT NULL,
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, key)
);
SELECT lh_enable_rls('agent_rate_buckets');
GRANT SELECT, INSERT, UPDATE, DELETE ON agent_rate_buckets TO lifeholder_app;

ALTER TABLE agent_calls DROP CONSTRAINT agent_calls_status_check;
ALTER TABLE agent_calls ADD CONSTRAINT agent_calls_status_check CHECK (status IN ('ok', 'error', 'needs_approval'));
ALTER TABLE agent_calls ADD COLUMN masked jsonb NOT NULL DEFAULT '{}'
    CHECK (jsonb_typeof(masked) = 'object' AND pg_column_size(masked) <= 1024);

-- +goose Down
ALTER TABLE agent_calls DROP COLUMN masked;
DELETE FROM agent_calls WHERE status = 'needs_approval';
ALTER TABLE agent_calls DROP CONSTRAINT agent_calls_status_check;
ALTER TABLE agent_calls ADD CONSTRAINT agent_calls_status_check CHECK (status IN ('ok', 'error'));
DROP TABLE agent_rate_buckets;
