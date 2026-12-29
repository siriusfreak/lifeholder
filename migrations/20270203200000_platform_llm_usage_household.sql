-- The daily LLM spend per household (§9.2): LLM_DAILY_BUDGET_USD is a limit per household and day,
-- so one household spending its budget no longer stops another's jobs. household_id is the
-- household of the call's scope; NULL is the bucket of calls made without a scope (one row per
-- day: the key treats NULLs as equal). Still platform bookkeeping on the system path only: no
-- owner, no content, no access for the app role (the grants of llm_usage are unchanged).
--
-- Rows from before were the whole installation's: with exactly one household (every installation
-- so far) they are that household's spend, otherwise they stay unattributed.
-- +goose Up
ALTER TABLE llm_usage ADD COLUMN household_id uuid REFERENCES households (id) ON DELETE CASCADE;

-- Counting households must see all of them (lifeholder_owner does not bypass their forced RLS).
ALTER TABLE households NO FORCE ROW LEVEL SECURITY;
UPDATE llm_usage SET household_id = (SELECT id FROM households)
 WHERE (SELECT count(*) FROM households) = 1;
ALTER TABLE households FORCE ROW LEVEL SECURITY;

ALTER TABLE llm_usage DROP CONSTRAINT llm_usage_pkey;
ALTER TABLE llm_usage ADD CONSTRAINT llm_usage_household_day_key UNIQUE NULLS NOT DISTINCT (household_id, day);

-- +goose Down
ALTER TABLE llm_usage DROP CONSTRAINT llm_usage_household_day_key;

-- One row per day again: the day's total over every household.
WITH gone AS (DELETE FROM llm_usage RETURNING day, usd, updated_at)
INSERT INTO llm_usage (day, usd, updated_at)
SELECT day, sum(usd), max(updated_at) FROM gone GROUP BY day;

ALTER TABLE llm_usage DROP COLUMN household_id;
ALTER TABLE llm_usage ADD PRIMARY KEY (day);
