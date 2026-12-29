-- Contracts register on top of subscriptions (roadmap #9, links G7; ARCHITECTURE.md §9.20).
--
-- A contract is a subscription with Kündigung terms, a contract document, a contract-like category
-- (rent, insurance, telecom, energy, gym, loan, membership) or the «contract» mark a person sets.
-- New columns on subscriptions (both members edit them on a shared one, like the terms):
--   contract           kept in «Договоры» by a person (a manual contract without terms or documents yet);
--   contract_number, customer_number, provider_address: what a Kündigung letter needs (typed, or
--                      taken from a document's terms suggestion by a person);
--   cancel_sent_on/_via/_effective, cancel_confirmed_on: the Kündigung was sent (how, to which end)
--                      and the company confirmed it; the detection then stops the deadline reminders,
--                      waits for the confirmation (to-do) and warns about a charge after the end;
--   cancel_chased_for: the sent day whose «no confirmation» to-do the owner's run opened, so the run
--                      closes it once that Kündigung no longer waits (re-dated, undone, confirmed,
--                      cancelled by hand, also when the other member did it).
--
-- Document links moved to evidence_links (document → subscription, roles contract / invoice /
-- other / cancellation; manual = a person linked it): the detection run links the caller's own
-- contract and insurance documents by creditor id, mandate, contract or customer number or the
-- issuer's name, and moves the caller's rows of the old subscription_documents there (RLS hides
-- them from a migration). A link is household only while the document and the subscription are.
--
-- subscription_terms_suggestions: what the LLM read from a linked document (terms, numbers, the
-- company's address), for a person to accept or dismiss. It has the link's visibility: a private
-- document's text never reaches the spouse through a shared subscription.
-- subscription_link_rejections: a person unlinked an automatic link; the run never makes it again.
-- Always private (only its owner's run reads it).
-- +goose Up
ALTER TABLE subscriptions
    ADD COLUMN contract            boolean NOT NULL DEFAULT false,
    ADD COLUMN contract_number     text CHECK (length(contract_number) BETWEEN 1 AND 60),
    ADD COLUMN customer_number     text CHECK (length(customer_number) BETWEEN 1 AND 60),
    ADD COLUMN provider_address    text CHECK (length(provider_address) BETWEEN 1 AND 400),
    ADD COLUMN cancel_sent_on      date,
    ADD COLUMN cancel_sent_via     text CHECK (cancel_sent_via IN ('letter', 'email', 'fax', 'button', 'other')),
    ADD COLUMN cancel_effective    date,
    ADD COLUMN cancel_confirmed_on date,
    ADD COLUMN cancel_chased_for   date,
    ADD CONSTRAINT subscriptions_cancel_sent_check CHECK ((cancel_sent_on IS NULL) = (cancel_sent_via IS NULL)),
    ADD CONSTRAINT subscriptions_cancel_confirmed_check CHECK (cancel_confirmed_on IS NULL OR cancel_sent_on IS NOT NULL);

ALTER TABLE subscription_events DROP CONSTRAINT subscription_events_kind_check;
ALTER TABLE subscription_events ADD CONSTRAINT subscription_events_kind_check
    CHECK (kind IN ('price_changed', 'charge_missing', 'charged_twice', 'cancellation_due', 'charged_after_cancel'));

CREATE TABLE subscription_terms_suggestions (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id        uuid NOT NULL REFERENCES users (id),
    household_id    uuid NOT NULL REFERENCES households (id),
    -- household only while both the subscription and the document are shared.
    visibility      text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    subscription_id uuid NOT NULL REFERENCES subscriptions (id) ON DELETE CASCADE,
    document_id     uuid NOT NULL REFERENCES documents (id) ON DELETE CASCADE,
    status          text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'accepted', 'dismissed')),
    -- Terms as the extraction read them (contract_start, contract_end, min_term_months, notice_value,
    -- notice_unit, notice_month_end, renewal_months, consumer_rules, any_time).
    terms           jsonb NOT NULL CHECK (jsonb_typeof(terms) = 'object'),
    contract_number text NOT NULL DEFAULT '' CHECK (length(contract_number) <= 60),
    customer_number text NOT NULL DEFAULT '' CHECK (length(customer_number) <= 60),
    provider_name   text NOT NULL DEFAULT '' CHECK (length(provider_name) <= 200),
    provider_address text NOT NULL DEFAULT '' CHECK (length(provider_address) <= 400),
    quote           text NOT NULL DEFAULT '' CHECK (length(quote) <= 400),
    provider        text NOT NULL DEFAULT '',
    model           text NOT NULL DEFAULT '',
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, subscription_id, document_id)
);
CREATE INDEX subscription_terms_suggestions_sub_idx ON subscription_terms_suggestions (subscription_id);
CREATE INDEX subscription_terms_suggestions_doc_idx ON subscription_terms_suggestions (document_id);

CREATE TABLE subscription_link_rejections (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id        uuid NOT NULL REFERENCES users (id),
    household_id    uuid NOT NULL REFERENCES households (id),
    visibility      text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    subscription_id uuid NOT NULL REFERENCES subscriptions (id) ON DELETE CASCADE,
    document_id     uuid NOT NULL REFERENCES documents (id) ON DELETE CASCADE,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, subscription_id, document_id)
);

SELECT lh_enable_rls('subscription_terms_suggestions');
SELECT lh_enable_rls('subscription_link_rejections');
CREATE TRIGGER subscription_terms_suggestions_touch BEFORE UPDATE ON subscription_terms_suggestions
    FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
CREATE TRIGGER subscription_link_rejections_touch BEFORE UPDATE ON subscription_link_rejections
    FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

GRANT SELECT, INSERT, UPDATE, DELETE ON subscription_terms_suggestions, subscription_link_rejections TO lifeholder_app;
GRANT SELECT ON subscription_terms_suggestions, subscription_link_rejections TO lifeholder_backup;

-- +goose Down
DROP TABLE subscription_link_rejections;
DROP TABLE subscription_terms_suggestions;
ALTER TABLE subscription_events DROP CONSTRAINT subscription_events_kind_check;
-- NOT VALID: rows of the new kind are hidden from the migration by RLS and stay as they are.
ALTER TABLE subscription_events ADD CONSTRAINT subscription_events_kind_check
    CHECK (kind IN ('price_changed', 'charge_missing', 'charged_twice', 'cancellation_due')) NOT VALID;
ALTER TABLE subscriptions
    DROP CONSTRAINT subscriptions_cancel_confirmed_check,
    DROP CONSTRAINT subscriptions_cancel_sent_check,
    DROP COLUMN cancel_chased_for,
    DROP COLUMN cancel_confirmed_on,
    DROP COLUMN cancel_effective,
    DROP COLUMN cancel_sent_via,
    DROP COLUMN cancel_sent_on,
    DROP COLUMN provider_address,
    DROP COLUMN customer_number,
    DROP COLUMN contract_number,
    DROP COLUMN contract;
