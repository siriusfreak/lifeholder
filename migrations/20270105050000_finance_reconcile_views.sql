-- Reconciliation checkpoint and lock after filing («Сверка», ARCHITECTURE.md §9.56), bulk edit and
-- saved views (§9.57).
--
-- finance_reconciliations: a person compared an account's balance on a day (as_of) with the bank
-- statement (statement_balance; a CAMT.053 closing balance pre-fills it) against what the stored
-- bookings give (computed_balance). «matched» locks every booking of the account dated on or before
-- as_of (finance_tx_locked); «mismatch» records the attempt and locks nothing; «unlocked» is a
-- matched checkpoint taken back with a reason. Owned by whoever reconciled, with the account's
-- visibility (either member reconciles or unlocks a shared account; the owner's rows follow the
-- account when it is shared or unshared).
-- finance_tx_unlocks: one locked booking opened for a change, with a reason, until it is locked
-- again (relocked_at); the booking's visibility.
-- A locked booking keeps its amount, currency, day and account, and cannot be deleted (trigger,
-- SQLSTATE LH409, the API answers 409 «locked»); category, tax tag, split and pairing changes by a
-- person are refused by the service. Deleting the whole account still removes its bookings.
--
-- finance_bulk_runs / finance_bulk_run_items: one bulk edit of bookings and the state of each booking
-- before it, so the run can be undone as a whole (always private to who ran it).
-- saved_views: named exact filters over bookings or documents, private by default, pinned ones on
-- the overview.
-- tax_filed_snapshots: the state of every booking or document behind a tax item of a filed year
-- (filed, assessed, final) when the filed guard first saw it; a later difference is the tax finding
-- R110 «changed after filing». Household only when the tax year and the record are both shared.
-- +goose Up
-- A statement file's opening balance (CAMT OPBD/PRCD) and the first booking day it precedes: the
-- start of the first reconciliation of an account without a checkpoint.
ALTER TABLE finance_imports ADD COLUMN opening_balance numeric(14, 2), ADD COLUMN opening_from date,
    ADD CONSTRAINT finance_imports_opening_check CHECK ((opening_balance IS NULL) = (opening_from IS NULL));

CREATE TABLE finance_reconciliations (
    id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id          uuid NOT NULL REFERENCES users (id),
    household_id      uuid NOT NULL REFERENCES households (id),
    visibility        text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    account_id        uuid NOT NULL REFERENCES accounts (id) ON DELETE CASCADE,
    import_id         uuid REFERENCES finance_imports (id) ON DELETE SET NULL,
    as_of             date NOT NULL,
    currency          char(3) NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    statement_balance numeric(14, 2) NOT NULL,
    computed_balance  numeric(14, 2) NOT NULL,
    -- What the computed balance starts from: the previous matched checkpoint, the opening balance of
    -- the account's earliest statement file (finance_imports.opening_balance), or zero before the
    -- first booking. Never the closing balance a statement is checked against.
    basis             text NOT NULL CHECK (basis IN ('checkpoint', 'opening', 'zero')),
    -- Every booking of the account dated on or before as_of when it was reconciled (count and sum):
    -- a later difference is drift (a booking stored late, changed or removed since).
    bookings          int NOT NULL CHECK (bookings >= 0),
    bookings_total    numeric(14, 2) NOT NULL,
    status            text NOT NULL CHECK (status IN ('matched', 'mismatch', 'unlocked')),
    source            text NOT NULL CHECK (source IN ('manual', 'camt')),
    note              text CHECK (length(note) BETWEEN 1 AND 300),
    unlock_reason     text CHECK (length(unlock_reason) BETWEEN 1 AND 300),
    unlocked_by       uuid REFERENCES users (id),
    unlocked_at       timestamptz,
    -- The change-history run (§9.55, entity_changes.run_id) of the unlock: the audit of who took
    -- the checkpoint back sits beside the runs that changed its bookings afterwards.
    unlock_run_id     uuid,
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now(),
    CHECK ((status = 'unlocked') = (unlock_reason IS NOT NULL AND unlocked_at IS NOT NULL))
);
CREATE INDEX finance_reconciliations_account_idx ON finance_reconciliations (account_id, as_of DESC);
CREATE INDEX finance_reconciliations_locked_idx ON finance_reconciliations (account_id, as_of) WHERE status = 'matched';
SELECT lh_enable_rls('finance_reconciliations');
-- Written with the account's visibility, on an account the writer sees.
CREATE POLICY finance_reconciliations_insert_account ON finance_reconciliations AS RESTRICTIVE FOR INSERT
    WITH CHECK (EXISTS (SELECT 1 FROM accounts a WHERE a.id = account_id
        AND a.visibility = finance_reconciliations.visibility));
-- Either member unlocks a shared account's checkpoint (lh_guard_owner keeps owner and visibility).
CREATE POLICY finance_reconciliations_update_household ON finance_reconciliations FOR UPDATE
    USING (visibility = 'household' AND household_id = (SELECT lh_household_id()) AND (SELECT lh_user_id()) IS NOT NULL)
    WITH CHECK (visibility = 'household' AND household_id = (SELECT lh_household_id()));
CREATE TRIGGER finance_reconciliations_touch BEFORE UPDATE ON finance_reconciliations
    FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
GRANT SELECT, INSERT, UPDATE ON finance_reconciliations TO lifeholder_app;
GRANT SELECT ON finance_reconciliations TO lifeholder_backup;

CREATE TABLE finance_tx_unlocks (
    id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id          uuid NOT NULL REFERENCES users (id),
    household_id      uuid NOT NULL REFERENCES households (id),
    visibility        text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    tx_id             uuid NOT NULL REFERENCES transactions (id) ON DELETE CASCADE,
    reconciliation_id uuid NOT NULL REFERENCES finance_reconciliations (id) ON DELETE CASCADE,
    reason            text NOT NULL CHECK (length(reason) BETWEEN 1 AND 300),
    relocked_at       timestamptz,
    relocked_by       uuid REFERENCES users (id),
    -- The change-history runs (§9.55) of the unlock and of the relock (NULL for a relock by a new
    -- checkpoint without a run, or an unlock outside a request).
    run_id            uuid,
    relock_run_id     uuid,
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX finance_tx_unlocks_tx_idx ON finance_tx_unlocks (tx_id) WHERE relocked_at IS NULL;
SELECT lh_enable_rls('finance_tx_unlocks');
CREATE POLICY finance_tx_unlocks_insert_booking ON finance_tx_unlocks AS RESTRICTIVE FOR INSERT
    WITH CHECK (EXISTS (SELECT 1 FROM transactions x WHERE x.id = tx_id AND x.visibility = finance_tx_unlocks.visibility));
CREATE POLICY finance_tx_unlocks_update_household ON finance_tx_unlocks FOR UPDATE
    USING (visibility = 'household' AND household_id = (SELECT lh_household_id()) AND (SELECT lh_user_id()) IS NOT NULL)
    WITH CHECK (visibility = 'household' AND household_id = (SELECT lh_household_id()));
CREATE TRIGGER finance_tx_unlocks_touch BEFORE UPDATE ON finance_tx_unlocks
    FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
GRANT SELECT, INSERT, UPDATE ON finance_tx_unlocks TO lifeholder_app;
GRANT SELECT ON finance_tx_unlocks TO lifeholder_backup;

-- A booking is locked when a matched checkpoint of its account covers its day and it is not
-- unlocked. Read under the caller's RLS (the checkpoints follow the account's visibility).
-- +goose StatementBegin
CREATE FUNCTION finance_tx_locked(p_tx uuid, p_account uuid, p_day date) RETURNS boolean
LANGUAGE sql STABLE
AS $$
    SELECT EXISTS (SELECT 1 FROM finance_reconciliations r
                   WHERE r.account_id = p_account AND r.status = 'matched' AND r.as_of >= p_day)
       AND NOT EXISTS (SELECT 1 FROM finance_tx_unlocks u WHERE u.tx_id = p_tx AND u.relocked_at IS NULL)
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION finance_tx_lock_guard() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        -- The account itself going away (ON DELETE CASCADE) takes its bookings along.
        IF finance_tx_locked(OLD.id, OLD.account_id, OLD.booking_date) THEN
            IF EXISTS (SELECT 1 FROM accounts WHERE id = OLD.account_id) THEN
                RAISE EXCEPTION 'finance: the booking is locked by a reconciliation' USING ERRCODE = 'LH409';
            END IF;
        END IF;
        RETURN OLD;
    END IF;
    -- Nested, so the lock is only looked up when a guarded column changes (categorisation runs
    -- update many bookings and never touch these).
    IF (NEW.account_id, NEW.booking_date, NEW.amount, NEW.currency)
        IS DISTINCT FROM (OLD.account_id, OLD.booking_date, OLD.amount, OLD.currency) THEN
        IF finance_tx_locked(OLD.id, OLD.account_id, OLD.booking_date) THEN
            RAISE EXCEPTION 'finance: the booking is locked by a reconciliation' USING ERRCODE = 'LH409';
        END IF;
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER transactions_lock_guard BEFORE UPDATE OR DELETE ON transactions
    FOR EACH ROW EXECUTE FUNCTION finance_tx_lock_guard();

-- The owner's checkpoints and unlocks follow the account when it is shared or unshared, so the
-- spouse's edits of a newly shared account's bookings meet the same lock.
-- +goose StatementBegin
CREATE FUNCTION finance_reconcile_follow_account() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF NEW.visibility IS DISTINCT FROM OLD.visibility THEN
        UPDATE finance_reconciliations SET visibility = NEW.visibility
            WHERE account_id = NEW.id AND owner_id = lh_user_id() AND visibility <> NEW.visibility;
        UPDATE finance_tx_unlocks u SET visibility = NEW.visibility
            FROM transactions t WHERE t.id = u.tx_id AND t.account_id = NEW.id
                AND u.owner_id = lh_user_id() AND u.visibility <> NEW.visibility;
    END IF;
    RETURN NULL;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER accounts_reconcile_follow AFTER UPDATE OF visibility ON accounts
    FOR EACH ROW EXECUTE FUNCTION finance_reconcile_follow_account();

CREATE TABLE finance_bulk_runs (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    op           jsonb NOT NULL CHECK (jsonb_typeof(op) = 'object'),
    matched      int NOT NULL CHECK (matched >= 0),
    changed      int NOT NULL CHECK (changed >= 0),
    undone_at    timestamptz,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX finance_bulk_runs_owner_idx ON finance_bulk_runs (owner_id, created_at DESC);
SELECT lh_enable_rls('finance_bulk_runs');
CREATE TRIGGER finance_bulk_runs_touch BEFORE UPDATE ON finance_bulk_runs
    FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
GRANT SELECT, INSERT, UPDATE ON finance_bulk_runs TO lifeholder_app;
GRANT SELECT ON finance_bulk_runs TO lifeholder_backup;

CREATE TABLE finance_bulk_run_items (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    run_id       uuid NOT NULL REFERENCES finance_bulk_runs (id) ON DELETE CASCADE,
    tx_id        uuid NOT NULL REFERENCES transactions (id) ON DELETE CASCADE,
    before       jsonb NOT NULL CHECK (jsonb_typeof(before) = 'object'),
    after        jsonb NOT NULL CHECK (jsonb_typeof(after) = 'object'),
    UNIQUE (run_id, tx_id)
);
SELECT lh_enable_rls('finance_bulk_run_items');
GRANT SELECT, INSERT ON finance_bulk_run_items TO lifeholder_app;
GRANT SELECT ON finance_bulk_run_items TO lifeholder_backup;

CREATE TABLE saved_views (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    module       text NOT NULL CHECK (module IN ('bookings', 'documents')),
    name         text NOT NULL CHECK (length(name) BETWEEN 1 AND 80),
    filter       jsonb NOT NULL CHECK (jsonb_typeof(filter) = 'object' AND length(filter::text) <= 4000),
    pinned       boolean NOT NULL DEFAULT false,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, module, name)
);
SELECT lh_enable_rls('saved_views');
CREATE TRIGGER saved_views_touch BEFORE UPDATE ON saved_views FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
GRANT SELECT, INSERT, UPDATE, DELETE ON saved_views TO lifeholder_app;
GRANT SELECT ON saved_views TO lifeholder_backup;

CREATE TABLE tax_filed_snapshots (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    tax_year_id  uuid NOT NULL REFERENCES tax_years (id) ON DELETE CASCADE,
    subject_kind text NOT NULL CHECK (subject_kind IN ('transaction', 'document')),
    subject_id   uuid NOT NULL,
    -- Who owns the record (owner_id is who took the snapshot): only the owner's run reports a record
    -- it no longer sees as removed; the spouse cannot tell removed from made private.
    record_owner_id uuid NOT NULL REFERENCES users (id),
    state        jsonb NOT NULL CHECK (jsonb_typeof(state) = 'object'),
    created_at   timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX tax_filed_snapshots_household_idx ON tax_filed_snapshots (tax_year_id, subject_kind, subject_id)
    WHERE visibility = 'household';
CREATE UNIQUE INDEX tax_filed_snapshots_private_idx ON tax_filed_snapshots (owner_id, tax_year_id, subject_kind, subject_id)
    WHERE visibility = 'private';
SELECT lh_enable_rls('tax_filed_snapshots');
-- A year re-opened drops its baseline: either member clears the shared rows.
CREATE POLICY tax_filed_snapshots_delete_household ON tax_filed_snapshots FOR DELETE
    USING (visibility = 'household' AND household_id = (SELECT lh_household_id()) AND (SELECT lh_user_id()) IS NOT NULL);
GRANT SELECT, INSERT, DELETE ON tax_filed_snapshots TO lifeholder_app;
GRANT SELECT ON tax_filed_snapshots TO lifeholder_backup;

-- +goose Down
DROP TABLE tax_filed_snapshots;
DROP TABLE saved_views;
DROP TABLE finance_bulk_run_items;
DROP TABLE finance_bulk_runs;
DROP TRIGGER accounts_reconcile_follow ON accounts;
DROP FUNCTION finance_reconcile_follow_account();
DROP TRIGGER transactions_lock_guard ON transactions;
DROP FUNCTION finance_tx_lock_guard();
DROP FUNCTION finance_tx_locked(uuid, uuid, date);
DROP TABLE finance_tx_unlocks;
DROP TABLE finance_reconciliations;
ALTER TABLE finance_imports DROP CONSTRAINT finance_imports_opening_check, DROP COLUMN opening_from,
    DROP COLUMN opening_balance;
