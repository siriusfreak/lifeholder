-- Bank feed guard (ARCHITECTURE.md §9.24): sync health per account and the debit watchdog.
--
-- finance_account_health is one row per account, written by the account owner's checks (after each
-- bank sync and in the daily upkeep). The balance anchor is the first balance the bank reported
-- after the guard started (anchor_balance at anchor_at, anchor_mark = the database time of that
-- sync's transaction): computed = anchor + every booking dated after anchor_at up to reported_at
-- that is not a confirmed duplicate (both balances are by date); drift = reported − computed. The
-- row has the account's visibility (both members see a joint account's health, only the owner a
-- private one's) and follows it when the account is shared or unshared.
--
-- finance_debit_alerts are the watchdog's findings about direct debits: a creditor or a mandate
-- never seen on the account before, or an amount above 1.5 × the median of the last debits of the
-- same mandate. return_by is the end of the refund right (§675x BGB: 8 weeks with a mandate, else
-- 13 months, §676b BGB). Visibility of the account; only the owner dismisses.
-- +goose Up
CREATE TABLE finance_account_health (
    id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id          uuid NOT NULL REFERENCES users (id),
    household_id      uuid NOT NULL REFERENCES households (id),
    visibility        text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    account_id        uuid NOT NULL UNIQUE REFERENCES accounts (id) ON DELETE CASCADE,
    status            text NOT NULL DEFAULT 'ok' CHECK (status IN ('ok', 'drift', 'stale', 'gap')),
    checked_at        timestamptz NOT NULL,
    -- The debit watchdog judges only bookings from about this time on (not the first import).
    watch_since       timestamptz NOT NULL,
    anchor_balance    numeric(14, 2),
    anchor_at         date,
    anchor_mark       timestamptz,
    reported_balance  numeric(14, 2),
    reported_at       date,
    computed_balance  numeric(14, 2),
    drift             numeric(14, 2),
    -- Consecutive syncs with a drift; the alert goes out at two.
    drift_streak      int NOT NULL DEFAULT 0 CHECK (drift_streak >= 0),
    drift_since       timestamptz,
    drift_alerted     boolean NOT NULL DEFAULT false,
    last_sync_seen    timestamptz,
    stale_since       timestamptz,
    gap_since         date,
    gap_days          int CHECK (gap_days >= 0),
    median_gap_days   numeric(6, 2),
    duplicates        int NOT NULL DEFAULT 0 CHECK (duplicates >= 0),
    -- A live bank feed (linked, consent active and unexpired): only then do stale and gap apply.
    monitored         boolean NOT NULL DEFAULT false,
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now(),
    CHECK ((anchor_balance IS NULL) = (anchor_at IS NULL) AND (anchor_at IS NULL) = (anchor_mark IS NULL))
);
CREATE INDEX finance_account_health_owner_idx ON finance_account_health (owner_id);

SELECT lh_enable_rls('finance_account_health');
CREATE TRIGGER finance_account_health_touch BEFORE UPDATE ON finance_account_health
    FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
GRANT SELECT, INSERT, UPDATE, DELETE ON finance_account_health TO lifeholder_app;
GRANT SELECT ON finance_account_health TO lifeholder_backup;

CREATE TABLE finance_debit_alerts (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id       uuid NOT NULL REFERENCES users (id),
    household_id   uuid NOT NULL REFERENCES households (id),
    visibility     text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    account_id     uuid NOT NULL REFERENCES accounts (id) ON DELETE CASCADE,
    transaction_id uuid NOT NULL REFERENCES transactions (id) ON DELETE CASCADE,
    reason         text NOT NULL CHECK (reason IN ('new_creditor', 'new_mandate', 'amount_jump')),
    return_by      date NOT NULL,
    with_mandate   boolean NOT NULL,
    amount         numeric(14, 2) NOT NULL,
    median         numeric(14, 2),
    status         text NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'dismissed')),
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (transaction_id)
);
CREATE INDEX finance_debit_alerts_account_idx ON finance_debit_alerts (account_id, created_at DESC);

SELECT lh_enable_rls('finance_debit_alerts');
CREATE TRIGGER finance_debit_alerts_touch BEFORE UPDATE ON finance_debit_alerts
    FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
GRANT SELECT, INSERT, UPDATE, DELETE ON finance_debit_alerts TO lifeholder_app;
GRANT SELECT ON finance_debit_alerts TO lifeholder_backup;

-- +goose Down
DROP TABLE finance_debit_alerts;
DROP TABLE finance_account_health;
