-- Quick cash entry («Наличные», ARCHITECTURE.md §9.48). A cash wallet is an ordinary finance account
-- (source 'cash', kind 'cash', kind_manual so the kind guess never touches it) and every cash
-- movement is an ordinary transaction on it (source 'cash'), so budgets, the review, the tax
-- purchase register, the receipt matcher and the agent read cash like any booking:
--   * a spending entry is a debit with the category the person picked (category_source 'user');
--     source_tx_id 'cash:<client id>' makes the offline queue's retries idempotent (dedupe_hash);
--   * an ATM withdrawal (a bank debit categorised cash.withdrawal) feeds the wallet: a credit on the
--     wallet (source_tx_id 'atm:<bank booking id>') and a manual finance_tx_pairs 'transfer' between
--     the two, so the withdrawal is a transfer between own accounts (counted nowhere) and the cash
--     is spent when the entries say so;
--   * a count («сверить наличные») books the difference as an adjustment ('adj:<count id>').
-- A wallet is private (per person) or household (shared, optional). In a household wallet each
-- member books their own entries (owner = who booked it, visibility household); the wallet's owner
-- may neither unshare nor delete it while the other member has entries there (service check).
--
-- finance_cash_prefs: per member, private: which wallet their own ATM withdrawals feed and from
-- which day (withdrawals before it are history, already spent).
-- finance_cash_skips: a withdrawal the member said is not wallet cash (or whose pair was undone);
-- never fed again.
-- finance_cash_receipts: the receipt photo taken with an entry (a document the member uploaded):
-- once the extraction makes it a receipt, the matcher records it as a manual match to the entry.
-- finance_cash_counts: the counts of a wallet, with the wallet's visibility.
-- +goose Up
ALTER TABLE accounts DROP CONSTRAINT accounts_source_check;
ALTER TABLE accounts ADD CONSTRAINT accounts_source_check CHECK (source IN ('enablebanking', 'file', 'cash'));
ALTER TABLE accounts DROP CONSTRAINT accounts_kind_check;
ALTER TABLE accounts ADD CONSTRAINT accounts_kind_check
    CHECK (kind IN ('checking', 'savings', 'card', 'wallet', 'bnpl', 'other', 'cash'));
-- A cash wallet is cash in every column, or not at all.
ALTER TABLE accounts ADD CONSTRAINT accounts_cash_check CHECK ((source = 'cash') = (kind = 'cash'));
ALTER TABLE transactions DROP CONSTRAINT transactions_source_check;
ALTER TABLE transactions ADD CONSTRAINT transactions_source_check
    CHECK (source IN ('enablebanking', 'camt053', 'mt940', 'csv', 'cash'));

CREATE TABLE finance_cash_prefs (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id       uuid NOT NULL REFERENCES users (id),
    household_id   uuid NOT NULL REFERENCES households (id),
    visibility     text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    -- The wallet the member's own ATM withdrawals feed; NULL = none.
    feed_wallet_id uuid REFERENCES accounts (id) ON DELETE SET NULL,
    feed_since     date NOT NULL,
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id)
);
SELECT lh_enable_rls('finance_cash_prefs');
CREATE TRIGGER finance_cash_prefs_touch BEFORE UPDATE ON finance_cash_prefs
    FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
GRANT SELECT, INSERT, UPDATE, DELETE ON finance_cash_prefs TO lifeholder_app;
GRANT SELECT ON finance_cash_prefs TO lifeholder_backup;

CREATE TABLE finance_cash_skips (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    tx_id        uuid NOT NULL REFERENCES transactions (id) ON DELETE CASCADE,
    created_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, tx_id)
);
SELECT lh_enable_rls('finance_cash_skips');
GRANT SELECT, INSERT, DELETE ON finance_cash_skips TO lifeholder_app;
GRANT SELECT ON finance_cash_skips TO lifeholder_backup;

CREATE TABLE finance_cash_receipts (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    document_id  uuid NOT NULL REFERENCES documents (id) ON DELETE CASCADE,
    tx_id        uuid NOT NULL REFERENCES transactions (id) ON DELETE CASCADE,
    -- When the matcher turned it into the manual match (NULL: the extraction is not done yet).
    applied_at   timestamptz,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, document_id)
);
CREATE INDEX finance_cash_receipts_tx_idx ON finance_cash_receipts (tx_id);
SELECT lh_enable_rls('finance_cash_receipts');
CREATE TRIGGER finance_cash_receipts_touch BEFORE UPDATE ON finance_cash_receipts
    FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
GRANT SELECT, INSERT, UPDATE, DELETE ON finance_cash_receipts TO lifeholder_app;
GRANT SELECT ON finance_cash_receipts TO lifeholder_backup;

CREATE TABLE finance_cash_counts (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id         uuid NOT NULL REFERENCES users (id),
    household_id     uuid NOT NULL REFERENCES households (id),
    -- The wallet's visibility (kept in step when the wallet is shared or unshared).
    visibility       text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    account_id       uuid NOT NULL REFERENCES accounts (id) ON DELETE CASCADE,
    counted          numeric(14, 2) NOT NULL CHECK (counted >= 0),
    expected         numeric(14, 2) NOT NULL,
    adjustment_tx_id uuid REFERENCES transactions (id) ON DELETE SET NULL,
    counted_on       date NOT NULL,
    created_at       timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX finance_cash_counts_account_idx ON finance_cash_counts (account_id, created_at DESC);
SELECT lh_enable_rls('finance_cash_counts');
GRANT SELECT, INSERT, UPDATE, DELETE ON finance_cash_counts TO lifeholder_app;
GRANT SELECT ON finance_cash_counts TO lifeholder_backup;

-- +goose Down
-- Cash wallets and their bookings are invisible to the migration role (FORCE ROW LEVEL SECURITY),
-- so the old checks come back NOT VALID (they bind new rows only; the old code never writes cash).
DROP TABLE finance_cash_counts;
DROP TABLE finance_cash_receipts;
DROP TABLE finance_cash_skips;
DROP TABLE finance_cash_prefs;
ALTER TABLE transactions DROP CONSTRAINT transactions_source_check;
ALTER TABLE transactions ADD CONSTRAINT transactions_source_check
    CHECK (source IN ('enablebanking', 'camt053', 'mt940', 'csv')) NOT VALID;
ALTER TABLE accounts DROP CONSTRAINT accounts_cash_check;
ALTER TABLE accounts DROP CONSTRAINT accounts_kind_check;
ALTER TABLE accounts ADD CONSTRAINT accounts_kind_check
    CHECK (kind IN ('checking', 'savings', 'card', 'wallet', 'bnpl', 'other')) NOT VALID;
ALTER TABLE accounts DROP CONSTRAINT accounts_source_check;
ALTER TABLE accounts ADD CONSTRAINT accounts_source_check CHECK (source IN ('enablebanking', 'file')) NOT VALID;
