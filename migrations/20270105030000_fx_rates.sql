-- Euro reference rates (ARCHITECTURE.md §9.53, backlog item 5): the ECB's daily fixings, written by
-- the fx.sync job on the system path. Public data with no owner and no household content (the table
-- is on the schema test's allowlist): per_eur is the ECB quote, units of the currency per euro.
-- RLS: a scoped session (any signed-in member) may read; only the system role writes.
-- +goose Up
CREATE TABLE fx_rates (
    currency   char(3) NOT NULL CHECK (currency ~ '^[A-Z]{3}$' AND currency <> 'EUR'),
    day        date NOT NULL,
    per_eur    numeric(20, 8) NOT NULL CHECK (per_eur > 0),
    fetched_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (currency, day)
);
CREATE INDEX fx_rates_day_idx ON fx_rates (day);

ALTER TABLE fx_rates ENABLE ROW LEVEL SECURITY;
ALTER TABLE fx_rates FORCE ROW LEVEL SECURITY;
CREATE POLICY fx_rates_select ON fx_rates FOR SELECT TO lifeholder_app
    USING ((SELECT lh_user_id()) IS NOT NULL);

REVOKE ALL ON fx_rates FROM lifeholder_app;
GRANT SELECT ON fx_rates TO lifeholder_app;
GRANT SELECT, INSERT, UPDATE ON fx_rates TO lifeholder_system;
GRANT SELECT ON fx_rates TO lifeholder_backup;

-- +goose Down
DROP TABLE fx_rates;
