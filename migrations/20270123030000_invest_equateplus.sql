-- +goose Up
-- EquatePlus and the RSU cost basis check (tax rule R133): EquatePlus becomes a broker of its own
-- (foreign, no German withholding), and its transaction-history CSV a source of broker events (vest
-- lots as transfer_in at the market value at vest, sell-to-cover and other sales as sell). Payslips
-- keep the tax-free part of the share benefit apart (§3 Nr. 39 EStG, «Aktienfreibetrag», payroll
-- ParserVersion 6): the cost basis is the full value at vest, tax-free part included. The column
-- inherits payslips' RLS; no new table, so no new policies.
ALTER TABLE broker_accounts DROP CONSTRAINT broker_accounts_broker_check;
ALTER TABLE broker_accounts ADD CONSTRAINT broker_accounts_broker_check
    CHECK (broker IN ('ibkr', 'trade_republic', 'equateplus', 'other'));
ALTER TABLE broker_imports DROP CONSTRAINT broker_imports_source_check;
ALTER TABLE broker_imports ADD CONSTRAINT broker_imports_source_check
    CHECK (source IN ('ibkr_flex', 'tr_csv', 'broker_pdf', 'equateplus_csv'));
ALTER TABLE broker_events DROP CONSTRAINT broker_events_source_check;
ALTER TABLE broker_events ADD CONSTRAINT broker_events_source_check
    CHECK (source IN ('ibkr_flex', 'tr_csv', 'broker_pdf', 'manual', 'equateplus_csv'));
ALTER TABLE payslips ADD COLUMN equity_free numeric(14,2) CHECK (equity_free IS NULL OR equity_free >= 0);

-- +goose Down
ALTER TABLE payslips DROP COLUMN IF EXISTS equity_free;
DELETE FROM broker_events WHERE source = 'equateplus_csv';
DELETE FROM broker_imports WHERE source = 'equateplus_csv';
DELETE FROM broker_accounts WHERE broker = 'equateplus';
ALTER TABLE broker_events DROP CONSTRAINT broker_events_source_check;
ALTER TABLE broker_events ADD CONSTRAINT broker_events_source_check
    CHECK (source IN ('ibkr_flex', 'tr_csv', 'broker_pdf', 'manual'));
ALTER TABLE broker_imports DROP CONSTRAINT broker_imports_source_check;
ALTER TABLE broker_imports ADD CONSTRAINT broker_imports_source_check
    CHECK (source IN ('ibkr_flex', 'tr_csv', 'broker_pdf'));
ALTER TABLE broker_accounts DROP CONSTRAINT broker_accounts_broker_check;
ALTER TABLE broker_accounts ADD CONSTRAINT broker_accounts_broker_check
    CHECK (broker IN ('ibkr', 'trade_republic', 'other'));
