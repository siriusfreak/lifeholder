-- Brokers and import sources become shapes (ADR 0002 §3, roadmap F5): broker_accounts.broker,
-- broker_imports.source, broker_events.source and instrument_prices.source. Which values exist is
-- the vocabulary registry's (internal/platform/vocab): invest registers exactly the lists these
-- CHECKs had, a broker plugin (EquatePlus, X5) adds its own; the write paths check against it.
-- instruments.fund_category stays closed: InvStG categories of the German capital-tax ledger.
-- Expand only: every value the previous release writes still passes, nothing is rewritten.
-- +goose Up
ALTER TABLE broker_accounts
    DROP CONSTRAINT broker_accounts_broker_check,
    ADD CONSTRAINT broker_accounts_broker_check CHECK (broker ~ '^[a-z][a-z0-9_]{0,39}$');
ALTER TABLE broker_imports
    DROP CONSTRAINT broker_imports_source_check,
    ADD CONSTRAINT broker_imports_source_check CHECK (source ~ '^[a-z][a-z0-9_]{0,39}$');
ALTER TABLE broker_events
    DROP CONSTRAINT broker_events_source_check,
    ADD CONSTRAINT broker_events_source_check CHECK (source ~ '^[a-z][a-z0-9_]{0,39}$');
ALTER TABLE instrument_prices
    DROP CONSTRAINT instrument_prices_source_check,
    ADD CONSTRAINT instrument_prices_source_check CHECK (source ~ '^[a-z][a-z0-9_]{0,39}$');

-- +goose Down
-- Restores the closed lists; fails while a plugin's value is stored, which is the point.
ALTER TABLE instrument_prices
    DROP CONSTRAINT instrument_prices_source_check,
    ADD CONSTRAINT instrument_prices_source_check CHECK (source IN ('ibkr_flex', 'manual'));
ALTER TABLE broker_events
    DROP CONSTRAINT broker_events_source_check,
    ADD CONSTRAINT broker_events_source_check CHECK (source IN ('ibkr_flex', 'tr_csv', 'broker_pdf', 'manual',
        'equateplus_csv'));
ALTER TABLE broker_imports
    DROP CONSTRAINT broker_imports_source_check,
    ADD CONSTRAINT broker_imports_source_check CHECK (source IN ('ibkr_flex', 'tr_csv', 'broker_pdf', 'equateplus_csv'));
ALTER TABLE broker_accounts
    DROP CONSTRAINT broker_accounts_broker_check,
    ADD CONSTRAINT broker_accounts_broker_check CHECK (broker IN ('ibkr', 'trade_republic', 'equateplus', 'other'));
