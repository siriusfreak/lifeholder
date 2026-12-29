-- A subscription's category and tax kind become shapes (ADR 0002 §3, roadmap F5). Which values exist
-- is the vocabulary registry's (internal/platform/vocab): subscriptions registers exactly the lists
-- these CHECKs had; a pack's categories and tax kinds are namespaced ("nl:zorgverzekering"), an
-- unprefixed value is a core category or a legacy German tax kind and is never rewritten.
-- Expand only: every value the previous release writes still passes, nothing is rewritten.
-- +goose Up
ALTER TABLE subscriptions
    DROP CONSTRAINT subscriptions_category_check,
    ADD CONSTRAINT subscriptions_category_check CHECK (category ~ '^([a-z]{2}:)?[a-z][a-z0-9_]{0,39}$'),
    DROP CONSTRAINT subscriptions_tax_kind_check,
    ADD CONSTRAINT subscriptions_tax_kind_check CHECK (tax_kind ~ '^([a-z]{2}:)?[a-z][a-z0-9_]{0,39}$');

-- +goose Down
-- Restores the closed lists; fails while a pack's value is stored, which is the point.
ALTER TABLE subscriptions
    DROP CONSTRAINT subscriptions_tax_kind_check,
    ADD CONSTRAINT subscriptions_tax_kind_check CHECK (tax_kind IN ('vorsorge', 'werbungskosten')),
    DROP CONSTRAINT subscriptions_category_check,
    ADD CONSTRAINT subscriptions_category_check CHECK (category IN ('rent', 'insurance', 'telecom', 'streaming',
        'software', 'news', 'fitness', 'utilities', 'broadcast', 'loan', 'mobility', 'membership', 'other'));
