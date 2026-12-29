-- Broker accounts are valued anew (§9.30, §9.75): a share plan holds no cash (a sell-to-cover's
-- proceeds paid the wage tax), an account whose records carry no deposits or withdrawals counts its
-- securities only, and shares moved from the plan to IBKR leave the plan on the IBKR day even before
-- the plan's record arrives. The stored months were computed the old way and a snapshot run only
-- recomputes the last two months, so they are dropped: the daily run (it also runs on start) and
-- the page's own request fill every month without a row again, with today's code. One-off and
-- idempotent; FORCE RLS is lifted for the statement, as in 20270131012000_tasks_drift_title_amounts.sql.
-- +goose Up
ALTER TABLE networth_snapshots NO FORCE ROW LEVEL SECURITY;
DELETE FROM networth_snapshots;
ALTER TABLE networth_snapshots FORCE ROW LEVEL SECURITY;

-- +goose Down
-- Data only: the months are recomputed, not restored.
SELECT 1;
