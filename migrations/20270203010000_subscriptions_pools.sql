-- Shared subscriptions («в складчину», ARCHITECTURE.md §9.13): the owner of a subscription names the
-- people outside the app who share it (a family plan, a flat's streaming) and how: an equal part, a
-- percentage or a fixed amount per charge. What each owes follows from the subscription's charges;
-- what each paid is the credits the run matched to them (by IBAN, or a name word together with the
-- subscription's name in the purpose), credits a person assigned, cash and charges a participant
-- paid to the provider themselves.
--
-- Participants are personal data of the subscription: they have its visibility and, on a shared
-- subscription, both members manage them (co-owned, like subscriptions: rows stay the subscription
-- owner's, the other member inserts, edits and deletes them while the subscription is shared).
-- Payments are their recorder's: a credit matched or assigned from a booking is household only when
-- the subscription and the booking both are, so the other member never sees a private booking
-- through it; a cash payment has the subscription's visibility. Both members may delete or reject
-- a shared payment.
-- +goose Up
CREATE TABLE subscription_pool_members (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id        uuid NOT NULL REFERENCES users (id),
    household_id    uuid NOT NULL REFERENCES households (id),
    visibility      text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    subscription_id uuid NOT NULL REFERENCES subscriptions (id) ON DELETE CASCADE,
    name            text NOT NULL CHECK (btrim(name) <> '' AND length(name) <= 100),
    -- More words their transfers may carry as the payer's name (a nickname, a partner's name).
    match_words     text NOT NULL DEFAULT '' CHECK (length(match_words) <= 200),
    ibans           text[] NOT NULL DEFAULT '{}' CHECK (cardinality(ibans) <= 5),
    -- equal: a part of what the percentage and fixed shares leave, like the owner; percent: share_value
    -- per cent of each charge; fixed: share_value per charge.
    share_kind      text NOT NULL DEFAULT 'equal' CHECK (share_kind IN ('equal', 'percent', 'fixed')),
    share_value     numeric(14, 2),
    -- Earlier shares, oldest first: [{"until": "YYYY-MM-DD", "kind": …, "value": "…"|null}], each in effect
    -- up to and including its day (after the previous one's); share_kind/share_value hold after the last.
    -- A changed share applies from the next charge unless a person says it applies to the past too.
    share_history   jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(share_history) = 'array'),
    joined_on       date NOT NULL,
    left_on         date,
    position        integer NOT NULL DEFAULT 0,
    -- The first unpaid charge the owner's «behind» to-do was opened for, and its episode (both in its
    -- dedupe key): behind_seq goes up whenever the to-do closes, so behind again for the same charge
    -- opens a new to-do (the tasks module keeps a closed one under its key).
    behind_for      date,
    behind_seq      integer NOT NULL DEFAULT 0 CHECK (behind_seq >= 0),
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    CHECK ((share_kind = 'equal') = (share_value IS NULL)),
    CHECK (share_kind <> 'percent' OR (share_value > 0 AND share_value <= 100)),
    CHECK (share_kind <> 'fixed' OR share_value > 0),
    CHECK (left_on IS NULL OR left_on >= joined_on)
);
CREATE INDEX subscription_pool_members_sub_idx ON subscription_pool_members (subscription_id);

CREATE TABLE subscription_pool_payments (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id        uuid NOT NULL REFERENCES users (id),
    household_id    uuid NOT NULL REFERENCES households (id),
    visibility      text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    subscription_id uuid NOT NULL REFERENCES subscriptions (id) ON DELETE CASCADE,
    -- NULL only on a rejected credit (the person said it is not for this subscription).
    member_id       uuid REFERENCES subscription_pool_members (id) ON DELETE CASCADE,
    -- bank: a credit on a booking; cash: handed over (in: from the participant, out: back to them);
    -- provider: the participant paid a charge to the provider themselves.
    kind            text NOT NULL CHECK (kind IN ('bank', 'cash', 'provider')),
    direction       text NOT NULL DEFAULT 'in' CHECK (direction IN ('in', 'out')),
    -- The credit (finance's booking; no FK across modules).
    transaction_id  uuid,
    paid_on         date NOT NULL,
    amount          numeric(14, 2) NOT NULL CHECK (amount > 0),
    currency        text NOT NULL DEFAULT 'EUR' CHECK (currency ~ '^[A-Z]{3}$'),
    note            text NOT NULL DEFAULT '' CHECK (length(note) <= 200),
    -- A person's decision (assigned or rejected): the run keeps it.
    manual          boolean NOT NULL DEFAULT false,
    rejected        boolean NOT NULL DEFAULT false,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    CHECK ((kind = 'bank') = (transaction_id IS NOT NULL)),
    CHECK (kind = 'cash' OR direction = 'in'),
    CHECK (NOT rejected OR (kind = 'bank' AND manual)),
    CHECK (rejected OR member_id IS NOT NULL)
);
CREATE INDEX subscription_pool_payments_sub_idx ON subscription_pool_payments (subscription_id);
CREATE INDEX subscription_pool_payments_member_idx ON subscription_pool_payments (member_id);
CREATE UNIQUE INDEX subscription_pool_payments_tx_idx ON subscription_pool_payments (owner_id, subscription_id, transaction_id)
    WHERE transaction_id IS NOT NULL;
-- One credit pays one participant of a pool once, whoever recorded it (the two members' runs, a
-- person's assignment): never counted twice.
CREATE UNIQUE INDEX subscription_pool_payments_credit_idx ON subscription_pool_payments (subscription_id, transaction_id)
    WHERE transaction_id IS NOT NULL AND NOT rejected;

-- What a member's private bank payments of a shared subscription add up to per participant: the
-- other member's view (their debts card, the owner's «behind» to-do) counts them without seeing a
-- booking, a day or an account (like inventory_private_totals). Kept by the recorder's run.
CREATE TABLE subscription_pool_private_totals (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id        uuid NOT NULL REFERENCES users (id),
    household_id    uuid NOT NULL REFERENCES households (id),
    visibility      text NOT NULL DEFAULT 'household' CHECK (visibility = 'household'),
    subscription_id uuid NOT NULL REFERENCES subscriptions (id) ON DELETE CASCADE,
    member_id       uuid NOT NULL REFERENCES subscription_pool_members (id) ON DELETE CASCADE,
    amount          numeric(14, 2) NOT NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, member_id)
);
CREATE INDEX subscription_pool_private_totals_sub_idx ON subscription_pool_private_totals (subscription_id);
CREATE INDEX subscription_pool_private_totals_member_idx ON subscription_pool_private_totals (member_id);

SELECT lh_enable_rls('subscription_pool_members');
SELECT lh_enable_rls('subscription_pool_payments');
SELECT lh_enable_rls('subscription_pool_private_totals');
CREATE TRIGGER subscription_pool_members_touch BEFORE UPDATE ON subscription_pool_members
    FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
CREATE TRIGGER subscription_pool_payments_touch BEFORE UPDATE ON subscription_pool_payments
    FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
CREATE TRIGGER subscription_pool_private_totals_touch BEFORE UPDATE ON subscription_pool_private_totals
    FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

-- Co-owned exception (§9.1), as for subscriptions: on a shared subscription both members manage the
-- participants. A row the other member inserts stays the subscription owner's.
CREATE POLICY subscription_pool_members_insert_household ON subscription_pool_members FOR INSERT
    WITH CHECK (household_id = (SELECT lh_household_id()) AND visibility = 'household'
        AND EXISTS (SELECT 1 FROM subscriptions s WHERE s.id = subscription_id AND s.visibility = 'household'
            AND s.owner_id = subscription_pool_members.owner_id));
CREATE POLICY subscription_pool_members_update_household ON subscription_pool_members FOR UPDATE
    USING (household_id = (SELECT lh_household_id()) AND visibility = 'household')
    WITH CHECK (household_id = (SELECT lh_household_id()) AND visibility = 'household');
CREATE POLICY subscription_pool_members_delete_household ON subscription_pool_members FOR DELETE
    USING (household_id = (SELECT lh_household_id()) AND visibility = 'household');
CREATE POLICY subscription_pool_payments_update_household ON subscription_pool_payments FOR UPDATE
    USING (household_id = (SELECT lh_household_id()) AND visibility = 'household')
    WITH CHECK (household_id = (SELECT lh_household_id()) AND visibility = 'household');
CREATE POLICY subscription_pool_payments_delete_household ON subscription_pool_payments FOR DELETE
    USING (household_id = (SELECT lh_household_id()) AND visibility = 'household');
-- A shared payment's settles link (evidence_links, from_kind subscription_pool) is its recorder's:
-- the other member who deletes or reassigns the payment removes the link in the same transaction,
-- or receivables would count the credit as taken. Only household links of a household payment of a
-- household subscription (one both members edit), and only while the payment still exists.
CREATE POLICY evidence_links_delete_subscription_pool ON evidence_links FOR DELETE
    USING (from_kind = 'subscription_pool' AND household_id = (SELECT lh_household_id()) AND visibility = 'household'
        AND EXISTS (SELECT 1 FROM subscription_pool_payments p JOIN subscriptions s ON s.id = p.subscription_id
            WHERE p.id = evidence_links.from_id AND p.visibility = 'household' AND s.visibility = 'household'));

GRANT SELECT, INSERT, UPDATE, DELETE ON subscription_pool_members, subscription_pool_payments, subscription_pool_private_totals
    TO lifeholder_app;
GRANT SELECT ON subscription_pool_members, subscription_pool_payments, subscription_pool_private_totals TO lifeholder_backup;

-- +goose Down
DROP POLICY evidence_links_delete_subscription_pool ON evidence_links;
DROP TABLE subscription_pool_private_totals;
DROP TABLE subscription_pool_payments;
DROP TABLE subscription_pool_members;
