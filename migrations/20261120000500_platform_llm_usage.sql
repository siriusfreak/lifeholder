-- Daily LLM spend estimate (§9.2 budget). Household-wide bookkeeping with no owner and no content,
-- kept in the DB so a restart or crash loop does not reset the day's spend. Written on the system
-- path (llm.PGSpend); the app role has no access.
-- +goose Up
CREATE TABLE llm_usage (
    day        date PRIMARY KEY,
    usd        numeric(14, 6) NOT NULL DEFAULT 0 CHECK (usd >= 0),
    updated_at timestamptz NOT NULL DEFAULT now()
);

REVOKE ALL ON llm_usage FROM lifeholder_app;
GRANT SELECT, INSERT, UPDATE ON llm_usage TO lifeholder_system;
GRANT SELECT ON llm_usage TO lifeholder_backup;

-- +goose Down
DROP TABLE llm_usage;
