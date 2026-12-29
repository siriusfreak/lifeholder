-- Settle-up between spouses («Кто кому должен», ARCHITECTURE.md §9.54) and the Idempotency-Key store of
-- the phone capture's offline outbox (§9.59).
--
-- A per-member run (job settle.run, in the member's scope) reads the member's own bookings through
-- finance/port and writes only aggregates other members may see:
--   * settle_contributions: per month and category what the member paid for the household (bookings
--     from their private accounts in a counted category, bookings from a shared account they marked
--     «paid by me», deposits into a joint account) — never a booking row, merchant or account name;
--   * settle_entries: settlements (a bank transfer between the spouses the run recognised, or one
--     entered by hand) and manual adjustments with a note;
--   * settle_members: hashes of the member's own IBANs (so the other member's run recognises a
--     transfer to them) and the member's net income sealed for the split «by income» (the page shows
--     the resulting percentage only, never the figure).
-- settle_settings is the household's co-owned split (equal, fixed %, by net income), start month
-- and threshold; the counted categories and the earliest month a member's bookings count are each
-- member's own (settle_members): either member may propose a start, but nobody's run publishes more
-- than its owner agreed to. settle_accounts marks a shared account «joint» (the default:
-- its spending is paid from both members' deposits) or «paid by its owner». settle_overrides is the
-- member's private «count / never count» per booking. No FK to other modules' tables (§9.7).
--
-- http_idempotency_keys: one row per (owner, Idempotency-Key) of a replayed POST (platform/httpx
-- Idempotency middleware): the stored response is replayed for a retry; private to the caller.
-- +goose Up
CREATE TABLE settle_settings (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id      uuid NOT NULL REFERENCES users (id),
    household_id  uuid NOT NULL REFERENCES households (id),
    visibility    text NOT NULL DEFAULT 'household' CHECK (visibility = 'household'),
    mode          text NOT NULL DEFAULT 'equal' CHECK (mode IN ('equal', 'fixed', 'income')),
    -- Fixed split: fixed_user_id carries fixed_pct % of the household costs, the other member the rest.
    fixed_user_id uuid REFERENCES users (id),
    fixed_pct     numeric(5, 2) NOT NULL DEFAULT 50 CHECK (fixed_pct >= 0 AND fixed_pct <= 100),
    -- The running balance starts on this month's first day — at the earliest: a member's run never
    -- reads further back than that member agreed to (settle_members.share_from).
    start_month   date NOT NULL CHECK (extract(day FROM start_month) = 1 AND start_month >= DATE '2000-01-01'),
    -- The start month the row was created with: what a member who never saved the split agreed to.
    created_month date NOT NULL CHECK (extract(day FROM created_month) = 1),
    -- Below this amount (EUR) no settle-up is proposed and no to-do opens.
    threshold     numeric(10, 2) NOT NULL DEFAULT 20 CHECK (threshold >= 0 AND threshold <= 10000),
    -- A member saved the split at least once: only then does the debtor's run open settle-up to-dos
    -- (the defaults a deploy creates never nag anyone).
    configured    boolean NOT NULL DEFAULT false,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    UNIQUE (household_id),
    CHECK (mode <> 'fixed' OR fixed_user_id IS NOT NULL)
);
SELECT lh_enable_rls('settle_settings');
-- Co-owned: either member changes the household's split.
CREATE POLICY settle_settings_update_shared ON settle_settings FOR UPDATE
    USING (household_id = (SELECT lh_household_id()) AND visibility = 'household')
    WITH CHECK (household_id = (SELECT lh_household_id()) AND visibility = 'household');
CREATE TRIGGER settle_settings_touch BEFORE UPDATE ON settle_settings FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

-- How a shared account counts: 'joint' (paid from both members' deposits; its own bookings count for
-- nobody) or 'payer' (the owner's own account, shared for visibility: its bookings are the owner's).
-- Only the account's owner decides (owner_id = the account's owner); no row = joint.
CREATE TABLE settle_accounts (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'household' CHECK (visibility = 'household'),
    account_id   uuid NOT NULL,
    mode         text NOT NULL CHECK (mode IN ('joint', 'payer')),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (household_id, account_id)
);
SELECT lh_enable_rls('settle_accounts');
CREATE TRIGGER settle_accounts_touch BEFORE UPDATE ON settle_accounts FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

-- What the member's run knows about them that the other member's run needs: IBAN hashes
-- (sha256 of household id + IBAN, hex) and the sealed net income (only while the split is by income).
CREATE TABLE settle_members (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id      uuid NOT NULL REFERENCES users (id),
    household_id  uuid NOT NULL REFERENCES households (id),
    visibility    text NOT NULL DEFAULT 'household' CHECK (visibility = 'household'),
    iban_hashes   text[] NOT NULL DEFAULT '{}' CHECK (cardinality(iban_hashes) <= 50),
    -- crypto.Sealer v1 value (AD settle_members|<owner>|<owner>|net_income); NULL = unknown or not needed.
    income_sealed text CHECK (length(income_sealed) <= 400),
    -- How many payslips the income was averaged over (0 = none).
    income_months smallint NOT NULL DEFAULT 0 CHECK (income_months BETWEEN 0 AND 12),
    checked_at    timestamptz,
    -- The member's own choice (saved with the split; NULL = never saved): the category keys they agree
    -- to count (a top-level key covers its children; a key counts only when every member chose it) and
    -- the earliest month their run may publish. The other member never decides what of the owner's
    -- private bookings is shared.
    categories    text[] CHECK (cardinality(categories) <= 80),
    share_from    date CHECK (extract(day FROM share_from) = 1),
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id)
);
SELECT lh_enable_rls('settle_members');
CREATE TRIGGER settle_members_touch BEFORE UPDATE ON settle_members FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

-- Per member, month, kind and category: what the member paid for the household. kind 'cost' carries
-- the category key, 'deposit' (money moved into a joint account) the empty key.
CREATE TABLE settle_contributions (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'household' CHECK (visibility = 'household'),
    month        date NOT NULL CHECK (extract(day FROM month) = 1),
    kind         text NOT NULL CHECK (kind IN ('cost', 'deposit')),
    category_key text NOT NULL DEFAULT '' CHECK (category_key ~ '^([a-z_]{1,40}(\.[a-z_]{1,40})?)?$'),
    amount       numeric(14, 2) NOT NULL CHECK (amount > -10000000 AND amount < 10000000),
    count        integer NOT NULL DEFAULT 0 CHECK (count >= 0),
    created_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, month, kind, category_key),
    CHECK ((kind = 'deposit') = (category_key = ''))
);
CREATE INDEX settle_contributions_household_idx ON settle_contributions (household_id, month);
SELECT lh_enable_rls('settle_contributions');

-- A settlement or an adjustment: payer_id's balance goes up by amount, payee_id's down. A transfer
-- B → A of 400 € is (payer B, payee A); an adjustment «A is owed 25 € more» is (payer A, payee B).
-- source 'bank': the owner's run recognised the owner's own booking tx_id (rewritten by every run);
-- 'manual': entered by the owner on the page.
CREATE TABLE settle_entries (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'household' CHECK (visibility = 'household'),
    kind         text NOT NULL CHECK (kind IN ('transfer', 'adjustment')),
    source       text NOT NULL CHECK (source IN ('bank', 'manual')),
    payer_id     uuid NOT NULL REFERENCES users (id),
    payee_id     uuid NOT NULL REFERENCES users (id),
    amount       numeric(14, 2) NOT NULL CHECK (amount > 0 AND amount < 10000000),
    day          date NOT NULL,
    note         text NOT NULL DEFAULT '' CHECK (length(note) <= 300),
    -- The owner's booking a bank entry was recognised from (no FK, §9.7).
    tx_id        uuid,
    -- The owner said this bank transfer is not a settlement (a gift, say): it counts nowhere, and neither
    -- does the other member's record of the same transfer.
    voided       boolean NOT NULL DEFAULT false,
    created_at   timestamptz NOT NULL DEFAULT now(),
    CHECK (payer_id <> payee_id),
    CHECK ((source = 'bank') = (tx_id IS NOT NULL)),
    CHECK (source = 'manual' OR kind = 'transfer'),
    CHECK (source = 'bank' OR NOT voided)
);
CREATE UNIQUE INDEX settle_entries_tx_idx ON settle_entries (owner_id, tx_id) WHERE tx_id IS NOT NULL;
CREATE INDEX settle_entries_household_idx ON settle_entries (household_id, day);
SELECT lh_enable_rls('settle_entries');

-- The member's own decision on one of their bookings: include = count it as a household cost (or a
-- settlement) whatever its category; include = false = never count it. Private.
CREATE TABLE settle_overrides (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    tx_id        uuid NOT NULL,
    include      boolean NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, tx_id)
);
SELECT lh_enable_rls('settle_overrides');
CREATE TRIGGER settle_overrides_touch BEFORE UPDATE ON settle_overrides FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

CREATE TABLE http_idempotency_keys (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    key          text NOT NULL CHECK (key ~ '^[A-Za-z0-9_.:-]{8,100}$'),
    -- METHOD + path: the same key on another endpoint is refused.
    fingerprint  text NOT NULL CHECK (length(fingerprint) <= 300),
    -- NULL while the first request is running.
    status       smallint CHECK (status BETWEEN 100 AND 599),
    content_type text NOT NULL DEFAULT '' CHECK (length(content_type) <= 200),
    body         bytea,
    created_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, key),
    CHECK (body IS NULL OR length(body) <= 262144)
);
CREATE INDEX http_idempotency_keys_created_idx ON http_idempotency_keys (owner_id, created_at);
SELECT lh_enable_rls('http_idempotency_keys');

GRANT SELECT, INSERT, UPDATE, DELETE ON settle_settings, settle_accounts, settle_members, settle_contributions,
    settle_entries, settle_overrides, http_idempotency_keys TO lifeholder_app;
GRANT SELECT ON settle_settings, settle_accounts, settle_members, settle_contributions, settle_entries,
    settle_overrides TO lifeholder_backup;

-- +goose Down
DROP TABLE http_idempotency_keys;
DROP TABLE settle_overrides;
DROP TABLE settle_entries;
DROP TABLE settle_contributions;
DROP TABLE settle_members;
DROP TABLE settle_accounts;
DROP TABLE settle_settings;
