-- Mahnungen quality on live data (ARCHITECTURE.md §9.42): an «archived / stale» status the run sets
-- by itself and undoes by itself — a letter nobody paid whose claim is time-barred (§§ 195, 199 BGB),
-- or that is older than 12 months with no newer letter of its case or creditor — plus how the payment
-- was found (the receipt matching, a reference, the IBAN, the name, a debit after a hosting
-- provider's reminder, or an instalment plan whose instalments are counted). keep_open: the owner
-- reopened a letter the run had closed (paid or stale); the run never closes it again by itself.
-- The table stays private to the owner (CHECK visibility = 'private', RLS by lh_enable_rls in
-- 20261228040000); the new columns need no grant of their own (table-level DML for the app role).
-- +goose Up
ALTER TABLE dunning_letters DROP CONSTRAINT dunning_letters_status_check;
ALTER TABLE dunning_letters ADD CONSTRAINT dunning_letters_status_check
    CHECK (status IN ('open', 'paid', 'disputed', 'resolved', 'dismissed', 'stale'));
ALTER TABLE dunning_letters
    ADD COLUMN keep_open     boolean NOT NULL DEFAULT false,
    ADD COLUMN stale_reason  text NOT NULL DEFAULT '' CHECK (stale_reason IN ('', 'time_barred', 'quiet', 'manual')),
    ADD COLUMN payment_basis text NOT NULL DEFAULT ''
        CHECK (payment_basis IN ('', 'receipt', 'reference', 'iban', 'name', 'reminder_debit', 'instalments', 'manual')),
    ADD COLUMN payment_count smallint NOT NULL DEFAULT 0 CHECK (payment_count BETWEEN 0 AND 999);

-- +goose Down
-- Archived letters go back to open (FORCE RLS lifted for the cleanup, as in
-- 20261123010000_finance_receipt_sources.sql).
ALTER TABLE dunning_letters NO FORCE ROW LEVEL SECURITY;
UPDATE dunning_letters SET status = 'open', status_auto = false, status_on = NULL WHERE status = 'stale';
ALTER TABLE dunning_letters FORCE ROW LEVEL SECURITY;
ALTER TABLE dunning_letters
    DROP COLUMN payment_count,
    DROP COLUMN payment_basis,
    DROP COLUMN stale_reason,
    DROP COLUMN keep_open;
ALTER TABLE dunning_letters DROP CONSTRAINT dunning_letters_status_check;
ALTER TABLE dunning_letters ADD CONSTRAINT dunning_letters_status_check
    CHECK (status IN ('open', 'paid', 'disputed', 'resolved', 'dismissed'));
