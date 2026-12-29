-- Budget module (backlog item 11, ARCHITECTURE.md §9.32): payday budget periods, category envelopes
-- with rollover, saving pots and a private allowance per spouse. Spending itself is never stored: it is
-- computed on read from finance's bookings in the caller's scope. account_id / account_ids point at
-- finance accounts without an FK (§9.7).
-- +goose Up

-- One row per household: how the budget period is cut. 'month' = calendar month; 'day' = from a fixed
-- day of the month; 'payday' = from the pay day the payday person's salary credits show (learnt by that
-- person's check run and stored here, so both members see the same period). Co-owned: either member edits.
CREATE TABLE budget_settings (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id         uuid NOT NULL REFERENCES users (id),
    household_id     uuid NOT NULL REFERENCES households (id),
    visibility       text NOT NULL DEFAULT 'household' CHECK (visibility = 'household'),
    period_mode      text NOT NULL DEFAULT 'month' CHECK (period_mode IN ('month', 'day', 'payday')),
    anchor_day       smallint NOT NULL DEFAULT 1 CHECK (anchor_day BETWEEN 1 AND 31),
    payday_person_id uuid REFERENCES users (id),
    -- When the payday person's run last learnt anchor_day from their salary credits (NULL: not yet).
    learned_on       date,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    UNIQUE (household_id),
    CHECK (period_mode <> 'payday' OR payday_person_id IS NOT NULL)
);
SELECT lh_enable_rls('budget_settings');
CREATE POLICY budget_settings_update_shared ON budget_settings FOR UPDATE
    USING (household_id = (SELECT lh_household_id()) AND visibility = 'household')
    WITH CHECK (household_id = (SELECT lh_household_id()) AND visibility = 'household');
CREATE TRIGGER budget_settings_touch BEFORE UPDATE ON budget_settings FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

-- A spending cap for one category (a top-level key covers its children) per period. A household
-- envelope counts bookings on shared accounts only (both members see the same figure) and is
-- co-owned; a private one counts the owner's own private accounts ('mine') or everything they see ('all').
CREATE TABLE budget_envelopes (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL CHECK (visibility IN ('private', 'household')),
    category_key text NOT NULL CHECK (category_key ~ '^[a-z_]{1,40}(\.[a-z_]{1,40})?$'),
    amount       numeric(12, 2) NOT NULL CHECK (amount > 0 AND amount <= 1000000),
    rollover     boolean NOT NULL DEFAULT false,
    source       text NOT NULL CHECK (source IN ('shared', 'mine', 'all')),
    -- First period start the rollover counts from (the period the envelope was created in).
    since        date NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    CHECK (visibility = 'private' OR source = 'shared')
);
CREATE UNIQUE INDEX budget_envelopes_household_idx ON budget_envelopes (household_id, category_key) WHERE visibility = 'household';
CREATE UNIQUE INDEX budget_envelopes_private_idx ON budget_envelopes (owner_id, category_key) WHERE visibility = 'private';
SELECT lh_enable_rls('budget_envelopes');
CREATE POLICY budget_envelopes_update_shared ON budget_envelopes FOR UPDATE
    USING (household_id = (SELECT lh_household_id()) AND visibility = 'household')
    WITH CHECK (household_id = (SELECT lh_household_id()) AND visibility = 'household');
CREATE POLICY budget_envelopes_delete_shared ON budget_envelopes FOR DELETE
    USING (household_id = (SELECT lh_household_id()) AND visibility = 'household');
CREATE TRIGGER budget_envelopes_touch BEFORE UPDATE ON budget_envelopes FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

-- A saving pot (Urlaub, Weihnachten): a target, optionally by a date, and either linked to an own
-- savings account / Vivid pocket (progress = its balance) or virtual (progress = the moves below).
CREATE TABLE budget_pots (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL CHECK (visibility IN ('private', 'household')),
    name         text NOT NULL CHECK (length(name) BETWEEN 1 AND 80),
    target       numeric(12, 2) NOT NULL CHECK (target > 0 AND target <= 10000000),
    target_date  date,
    -- A fixed monthly contribution when there is no target date (NULL: none planned).
    monthly      numeric(12, 2) CHECK (monthly > 0 AND monthly <= 1000000),
    account_id   uuid,
    archived     boolean NOT NULL DEFAULT false,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX budget_pots_account_idx ON budget_pots (owner_id, account_id) WHERE account_id IS NOT NULL AND NOT archived;
SELECT lh_enable_rls('budget_pots');
CREATE POLICY budget_pots_update_shared ON budget_pots FOR UPDATE
    USING (household_id = (SELECT lh_household_id()) AND visibility = 'household')
    WITH CHECK (household_id = (SELECT lh_household_id()) AND visibility = 'household');
CREATE POLICY budget_pots_delete_shared ON budget_pots FOR DELETE
    USING (household_id = (SELECT lh_household_id()) AND visibility = 'household');
CREATE TRIGGER budget_pots_touch BEFORE UPDATE ON budget_pots FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

-- Money put into (or taken out of) a virtual pot. It is earmarking, not spending: no booking moves.
-- A move has its pot's visibility; whoever made it owns it.
CREATE TABLE budget_pot_moves (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL CHECK (visibility IN ('private', 'household')),
    pot_id       uuid NOT NULL REFERENCES budget_pots (id) ON DELETE CASCADE,
    day          date NOT NULL,
    amount       numeric(12, 2) NOT NULL CHECK (amount <> 0 AND abs(amount) <= 10000000),
    note         text NOT NULL DEFAULT '' CHECK (length(note) <= 200),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX budget_pot_moves_pot_idx ON budget_pot_moves (pot_id, day);
SELECT lh_enable_rls('budget_pot_moves');
CREATE TRIGGER budget_pot_moves_touch BEFORE UPDATE ON budget_pot_moves FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

-- A member's private allowance («Taschengeld»): what they may spend per period without explaining.
-- Always private; the spent amount is computed in the owner's scope only.
CREATE TABLE budget_allowances (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    amount       numeric(12, 2) NOT NULL CHECK (amount > 0 AND amount <= 1000000),
    -- The owner's own private accounts whose spending counts (empty: all of them).
    account_ids  uuid[] NOT NULL DEFAULT '{}',
    -- The owner's opt-in: the partner sees the total «X of Y» (budget_allowance_shares), nothing else.
    share_total  boolean NOT NULL DEFAULT false,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id)
);
SELECT lh_enable_rls('budget_allowances');
CREATE TRIGGER budget_allowances_touch BEFORE UPDATE ON budget_allowances FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

-- The allowance total the owner shares with the partner: exists only while share_total is on, written
-- by the owner's own runs (only the owner may write it), never a single booking.
CREATE TABLE budget_allowance_shares (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'household' CHECK (visibility = 'household'),
    period_start date NOT NULL,
    period_end   date NOT NULL CHECK (period_end > period_start),
    amount       numeric(12, 2) NOT NULL CHECK (amount > 0),
    spent        numeric(12, 2) NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id)
);
SELECT lh_enable_rls('budget_allowance_shares');
CREATE TRIGGER budget_allowance_shares_touch BEFORE UPDATE ON budget_allowance_shares FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

-- The alert to-dos a member's runs opened (their tasks dedupe keys), so a run closes every one that is
-- no longer current: an earlier period under a changed period rule, a deleted envelope, the other level.
CREATE TABLE budget_alert_keys (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    dedupe_key   text NOT NULL CHECK (length(dedupe_key) <= 200),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, dedupe_key)
);
SELECT lh_enable_rls('budget_alert_keys');
CREATE TRIGGER budget_alert_keys_touch BEFORE UPDATE ON budget_alert_keys FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

GRANT SELECT, INSERT, UPDATE, DELETE ON budget_settings, budget_envelopes, budget_pots, budget_pot_moves,
    budget_allowances, budget_allowance_shares, budget_alert_keys TO lifeholder_app;
GRANT SELECT ON budget_settings, budget_envelopes, budget_pots, budget_pot_moves, budget_allowances,
    budget_allowance_shares, budget_alert_keys TO lifeholder_backup;

-- +goose Down
DROP TABLE budget_alert_keys;
DROP TABLE budget_allowance_shares;
DROP TABLE budget_allowances;
DROP TABLE budget_pot_moves;
DROP TABLE budget_pots;
DROP TABLE budget_envelopes;
DROP TABLE budget_settings;
