-- Promo and intro-price expiry (backlog item 8, ARCHITECTURE.md §9.29). A subscription or contract
-- may run at an introductory price («die ersten 6 Monate 19,95 €, danach 49,95 €», «Aktionspreis bis
-- 31.03.2027», «ab dem 13. Monat 44,99 €») or promise a Neukundenbonus. Mail signals get the new kind
-- promo_end (always private, §9.11). subscription_promos keeps one promo per member, subscription and
-- source (email | document | manual): from mail it is private to the mailbox owner (CHECK), from a
-- contract document it has the link's visibility, typed by a person it is shared unless they keep it
-- private. A spouse never sees a promo read from the other's mail; on a shared subscription they see
-- only the bank's own facts (charges, a price step).
-- +goose Up
ALTER TABLE subscription_signals DROP CONSTRAINT subscription_signals_kind_check;
ALTER TABLE subscription_signals ADD CONSTRAINT subscription_signals_kind_check CHECK (kind IN ('confirmation', 'trial_end',
    'price_change', 'cancellation', 'renewal', 'receipt', 'promo_end'));

CREATE TABLE subscription_promos (
    id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id          uuid NOT NULL REFERENCES users (id),
    household_id      uuid NOT NULL REFERENCES households (id),
    visibility        text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    subscription_id   uuid NOT NULL REFERENCES subscriptions (id) ON DELETE CASCADE,
    source            text NOT NULL CHECK (source IN ('email', 'document', 'manual')),
    -- The email or document the facts were read from (no FK: mail and documents are other modules);
    -- NULL for a manual promo.
    source_id         uuid,
    promo_price       numeric(14, 2) CHECK (promo_price >= 0),
    regular_price     numeric(14, 2) CHECK (regular_price >= 0),
    -- The last day of the promo price (NULL: only a bonus is known).
    promo_until       date,
    bonus_amount      numeric(14, 2) CHECK (bonus_amount > 0),
    bonus_expected_on date,
    bonus_paid_on     date,
    -- running → ended (the regular price started, or the promo passed without a step) | dismissed (a
    -- person said it is wrong: the scan does not bring it back from the same source).
    status            text NOT NULL DEFAULT 'running' CHECK (status IN ('running', 'ended', 'dismissed')),
    -- The promo end the expiry to-do was opened for, the bonus day its to-do was opened for.
    task_for          date,
    bonus_task_for    date,
    -- Bumped when the expiry to-do is closed because the subscription stopped counting (cancelled,
    -- ignored): reactivated, it gets a new to-do under a new key.
    task_gen          integer NOT NULL DEFAULT 0,
    -- The first charge at the regular price.
    jump_on           date,
    jump_amount       numeric(14, 2),
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now(),
    -- §9.11: what an email says stays its owner's.
    CHECK (source <> 'email' OR visibility = 'private'),
    CHECK (source = 'manual' OR source_id IS NOT NULL),
    CHECK (promo_until IS NOT NULL OR bonus_amount IS NOT NULL),
    UNIQUE (owner_id, subscription_id, source)
);
CREATE INDEX subscription_promos_sub_idx ON subscription_promos (subscription_id);

SELECT lh_enable_rls('subscription_promos');
CREATE TRIGGER subscription_promos_touch BEFORE UPDATE ON subscription_promos FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

GRANT SELECT, INSERT, UPDATE, DELETE ON subscription_promos TO lifeholder_app;
GRANT SELECT ON subscription_promos TO lifeholder_backup;

-- +goose Down
DROP TABLE subscription_promos;
-- RLS hides every row from the migration role: lift it for the delete only.
ALTER TABLE subscription_signals NO FORCE ROW LEVEL SECURITY;
ALTER TABLE subscription_signals DISABLE ROW LEVEL SECURITY;
DELETE FROM subscription_signals WHERE kind = 'promo_end';
ALTER TABLE subscription_signals ENABLE ROW LEVEL SECURITY;
ALTER TABLE subscription_signals FORCE ROW LEVEL SECURITY;
ALTER TABLE subscription_signals DROP CONSTRAINT subscription_signals_kind_check;
ALTER TABLE subscription_signals ADD CONSTRAINT subscription_signals_kind_check CHECK (kind IN ('confirmation', 'trial_end',
    'price_change', 'cancellation', 'renewal', 'receipt'));
