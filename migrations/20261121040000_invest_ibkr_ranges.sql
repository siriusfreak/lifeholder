-- IBKR Flex sync by explicit date ranges (fd/td) instead of the query's saved period.
--
-- ibkr_connections.covered_from/covered_to: the contiguous range of days the connection has
-- imported (statements fetched, or IBKR answered "not available" for days before the account
-- existed). The first sync backfills from the household's history_start; later syncs re-read
-- the last week; a history_start moved earlier backfills only the missing span. The table keeps
-- its RLS (credential, always private): the new columns are as private as the token.
--
-- broker_imports.details: diagnostics of a run (statement count, covered dates, rows read and
-- skipped per section, reconciled positions, a notice code). Counts, dates and enums only.
--
-- broker_events kinds transfer_in / transfer_out: units that arrive or leave without a trade
-- (stock award, transfer between brokers, or history older than the imported range); IBKR sync
-- books them to make holdings equal the statement's open positions. amount/amount_eur hold the
-- value moved at cost basis (no cash effect).
-- +goose Up
ALTER TABLE ibkr_connections
    ADD COLUMN covered_from date,
    ADD COLUMN covered_to   date,
    ADD CONSTRAINT ibkr_connections_covered_check
        CHECK ((covered_from IS NULL) = (covered_to IS NULL) AND (covered_from IS NULL OR covered_from <= covered_to));

ALTER TABLE broker_imports
    ADD COLUMN details jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(details) = 'object');

ALTER TABLE broker_events DROP CONSTRAINT broker_events_kind_check;
ALTER TABLE broker_events ADD CONSTRAINT broker_events_kind_check CHECK (kind IN ('buy', 'sell', 'dividend', 'interest',
    'fee', 'tax', 'withholding', 'vorabpauschale', 'corporate_action', 'deposit', 'withdrawal', 'transfer_in', 'transfer_out'));
ALTER TABLE broker_events DROP CONSTRAINT broker_events_check;
ALTER TABLE broker_events ADD CONSTRAINT broker_events_check
    CHECK (kind NOT IN ('buy', 'sell', 'transfer_in', 'transfer_out') OR (instrument_id IS NOT NULL AND quantity > 0));

-- +goose Down
DELETE FROM broker_events WHERE kind IN ('transfer_in', 'transfer_out');
ALTER TABLE broker_events DROP CONSTRAINT broker_events_check;
ALTER TABLE broker_events ADD CONSTRAINT broker_events_check
    CHECK (kind NOT IN ('buy', 'sell') OR (instrument_id IS NOT NULL AND quantity > 0));
ALTER TABLE broker_events DROP CONSTRAINT broker_events_kind_check;
ALTER TABLE broker_events ADD CONSTRAINT broker_events_kind_check CHECK (kind IN ('buy', 'sell', 'dividend', 'interest',
    'fee', 'tax', 'withholding', 'vorabpauschale', 'corporate_action', 'deposit', 'withdrawal'));
ALTER TABLE broker_imports DROP COLUMN details;
ALTER TABLE ibkr_connections DROP CONSTRAINT ibkr_connections_covered_check,
    DROP COLUMN covered_to,
    DROP COLUMN covered_from;
