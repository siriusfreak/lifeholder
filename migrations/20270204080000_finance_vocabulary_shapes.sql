-- Finance's open value sets become shapes (ADR 0002 §3, roadmap F5): the bank provider of a
-- connection and a link attempt, the source of an account and of a booking, and the tax tag of a
-- booking, a rule and a split part. Which values exist is the vocabulary registry's
-- (internal/platform/vocab), which finance fills with exactly the lists these CHECKs had and a
-- plugin or pack extends; the write paths check against it. The database keeps the shape:
--   provider, source   a provider's or format's name (^[a-z][a-z0-9_]{0,39}$)
--   tax_tag            ^([a-z]{2}:)?[a-z0-9_]{1,40}$: a pack's tags are namespaced ("nl:zorgkosten"),
--                      an unprefixed tag is a legacy German one and is never rewritten (transactions
--                      keeps its history and touch triggers untouched)
-- Expand only: every value the previous release writes still passes, nothing is rewritten.
-- accounts_cash_check ((source = 'cash') = (kind = 'cash')) stays as it is.
-- +goose Up
ALTER TABLE bank_connections
    DROP CONSTRAINT bank_connections_provider_check,
    ADD CONSTRAINT bank_connections_provider_check CHECK (provider ~ '^[a-z][a-z0-9_]{0,39}$');
ALTER TABLE bank_link_attempts
    DROP CONSTRAINT bank_link_attempts_provider_check,
    ADD CONSTRAINT bank_link_attempts_provider_check CHECK (provider ~ '^[a-z][a-z0-9_]{0,39}$');
ALTER TABLE accounts
    DROP CONSTRAINT accounts_source_check,
    ADD CONSTRAINT accounts_source_check CHECK (source ~ '^[a-z][a-z0-9_]{0,39}$');
ALTER TABLE transactions
    DROP CONSTRAINT transactions_source_check,
    ADD CONSTRAINT transactions_source_check CHECK (source ~ '^[a-z][a-z0-9_]{0,39}$'),
    DROP CONSTRAINT transactions_tax_tag_check,
    ADD CONSTRAINT transactions_tax_tag_check CHECK (tax_tag ~ '^([a-z]{2}:)?[a-z0-9_]{1,40}$');
ALTER TABLE finance_rules
    DROP CONSTRAINT finance_rules_tax_tag_check,
    ADD CONSTRAINT finance_rules_tax_tag_check CHECK (tax_tag ~ '^([a-z]{2}:)?[a-z0-9_]{1,40}$');
ALTER TABLE finance_tx_split_parts
    DROP CONSTRAINT finance_tx_split_parts_tax_tag_check,
    ADD CONSTRAINT finance_tx_split_parts_tax_tag_check CHECK (tax_tag ~ '^([a-z]{2}:)?[a-z0-9_]{1,40}$');

-- +goose Down
-- Restores the closed lists; fails while a plugin's or pack's value is stored, which is the point.
ALTER TABLE finance_tx_split_parts
    DROP CONSTRAINT finance_tx_split_parts_tax_tag_check,
    ADD CONSTRAINT finance_tx_split_parts_tax_tag_check CHECK (tax_tag IN ('werbungskosten', 'vorsorge', 'spende',
        'kirchensteuer', 'kinderbetreuung', 'haushaltsnah_35a', 'handwerker_35a', 'krankheitskosten', 'kapital'));
ALTER TABLE finance_rules
    DROP CONSTRAINT finance_rules_tax_tag_check,
    ADD CONSTRAINT finance_rules_tax_tag_check CHECK (tax_tag IN ('werbungskosten', 'vorsorge', 'spende',
        'kirchensteuer', 'kinderbetreuung', 'haushaltsnah_35a', 'handwerker_35a', 'krankheitskosten', 'kapital'));
ALTER TABLE transactions
    DROP CONSTRAINT transactions_tax_tag_check,
    ADD CONSTRAINT transactions_tax_tag_check CHECK (tax_tag IN ('werbungskosten', 'vorsorge', 'spende',
        'kirchensteuer', 'kinderbetreuung', 'haushaltsnah_35a', 'handwerker_35a', 'krankheitskosten', 'kapital')),
    DROP CONSTRAINT transactions_source_check,
    ADD CONSTRAINT transactions_source_check CHECK (source IN ('enablebanking', 'camt053', 'mt940', 'csv', 'cash'));
ALTER TABLE accounts
    DROP CONSTRAINT accounts_source_check,
    ADD CONSTRAINT accounts_source_check CHECK (source IN ('enablebanking', 'file', 'cash'));
ALTER TABLE bank_link_attempts
    DROP CONSTRAINT bank_link_attempts_provider_check,
    ADD CONSTRAINT bank_link_attempts_provider_check CHECK (provider = 'enablebanking');
ALTER TABLE bank_connections
    DROP CONSTRAINT bank_connections_provider_check,
    ADD CONSTRAINT bank_connections_provider_check CHECK (provider = 'enablebanking');
