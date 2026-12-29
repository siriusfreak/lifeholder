-- +goose Up
-- A promo's agreed price step (promo.go promoJump) is recorded as source 'promo', not 'bank': it is
-- the price the customer agreed to, so the fee audit does not count it as a price rise (no
-- Sonderkündigungsrecht) and the bank alarms' upkeep leaves it alone.
ALTER TABLE subscription_events DROP CONSTRAINT subscription_events_source_check;
ALTER TABLE subscription_events ADD CONSTRAINT subscription_events_source_check
    CHECK (source IN ('bank', 'mail', 'terms', 'promo'));

-- +goose Down
ALTER TABLE subscription_events NO FORCE ROW LEVEL SECURITY;
UPDATE subscription_events SET source = 'bank' WHERE source = 'promo';
ALTER TABLE subscription_events FORCE ROW LEVEL SECURITY;
ALTER TABLE subscription_events DROP CONSTRAINT subscription_events_source_check;
ALTER TABLE subscription_events ADD CONSTRAINT subscription_events_source_check
    CHECK (source IN ('bank', 'mail', 'terms'));
