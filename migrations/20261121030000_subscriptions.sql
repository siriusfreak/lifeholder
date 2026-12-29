-- Subscriptions and recurring payments (module internal/subscriptions).
--
-- subscriptions: one recurring payment, detected from bank bookings (origin bank), from receipts and
-- invoices in mail that no booking paid (origin mail) or added by hand (origin manual). It has the
-- visibility of what it was found in: the account's (a subscription paid from a shared account is
-- shared, like its bookings) or the extraction's for mail; a manual one is private until its owner
-- shares it. account_id, transaction_id and extraction_id have no FK (finance and mail tables are
-- other modules', §9.7); the detection job keeps them in step in the owner's scope.
--
-- Both members edit a shared subscription (status, name, category, terms, tax marks, reminders): the
-- extra UPDATE policy below, with a trigger keeping the spouse off the detector's columns.
--
-- subscription_charges: the bookings (or, for mail subscriptions, the receipts) that paid it, each
-- with the visibility of its source: the spouse never sees a charge from the owner's private account.
-- subscription_signals: what mail says about subscriptions (confirmation, trial end, price change,
-- cancellation, renewal) and receipts naming the merchant behind a PayPal/Klarna booking. A signal
-- from an email is always private (§9.11); one from a receipt has the receipt's visibility.
-- subscription_events: price increases, missing and double charges, cancellation deadlines.
-- subscription_documents: contracts and invoices linked to a subscription (documents viewer).
-- +goose Up
CREATE TABLE subscriptions (
    id                    uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id              uuid NOT NULL REFERENCES users (id),
    household_id          uuid NOT NULL REFERENCES households (id),
    visibility            text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    status                text NOT NULL DEFAULT 'suggested' CHECK (status IN ('suggested', 'active', 'ignored', 'cancelled')),
    origin                text NOT NULL CHECK (origin IN ('bank', 'mail', 'manual')),
    -- The detector's identity of the series (sepa:<creditor>:<mandate>, n:<name>@<cents>, ...); NULL
    -- for a manual subscription the detector has not attached to.
    detect_key            text CHECK (length(detect_key) BETWEEN 1 AND 240),
    name                  text NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
    name_manual           boolean NOT NULL DEFAULT false,
    merchant              text NOT NULL DEFAULT '' CHECK (length(merchant) <= 200),
    creditor_id           text CHECK (length(creditor_id) <= 40),
    mandate_ref           text CHECK (length(mandate_ref) <= 40),
    category              text NOT NULL DEFAULT 'other' CHECK (category IN ('rent', 'insurance', 'telecom', 'streaming',
                              'software', 'news', 'fitness', 'utilities', 'broadcast', 'loan', 'mobility', 'membership', 'other')),
    category_manual       boolean NOT NULL DEFAULT false,
    account_id            uuid,
    amount                numeric(14, 2) NOT NULL CHECK (amount >= 0),
    currency              char(3) NOT NULL DEFAULT 'EUR' CHECK (currency ~ '^[A-Z]{3}$'),
    amount_manual         boolean NOT NULL DEFAULT false,
    cadence               text NOT NULL CHECK (cadence IN ('weekly', 'monthly', 'quarterly', 'halfyearly', 'yearly')),
    cadence_manual        boolean NOT NULL DEFAULT false,
    variable              boolean NOT NULL DEFAULT false,
    confidence            numeric(4, 3) CHECK (confidence BETWEEN 0 AND 1),
    first_charge          date,
    last_charge           date,
    next_charge           date,
    -- Kündigung: contract terms (manual or read from a document/mail by the LLM, confirmed by a person).
    contract_start        date,
    contract_end          date,
    min_term_months       int CHECK (min_term_months BETWEEN 0 AND 120),
    notice_value          int CHECK (notice_value BETWEEN 0 AND 365),
    notice_unit           text CHECK (notice_unit IN ('days', 'weeks', 'months')),
    notice_month_end      boolean NOT NULL DEFAULT false,
    renewal_months        int CHECK (renewal_months BETWEEN 0 AND 60),
    consumer_rules        boolean NOT NULL DEFAULT true,
    terms_source          text CHECK (terms_source IN ('manual', 'document', 'mail')),
    terms_document_id     uuid REFERENCES documents (id) ON DELETE SET NULL,
    -- Computed from the terms (daily): the last day a cancellation reaches the company in time, and
    -- the end it then takes effect at.
    cancel_by             date,
    term_end              date,
    cancel_anytime        boolean NOT NULL DEFAULT false,
    reminder_days         int NOT NULL DEFAULT 14 CHECK (reminder_days BETWEEN 0 AND 90),
    calendar_reminder     boolean NOT NULL DEFAULT true,
    reminded_for          date,
    calendar_proposed_for date,
    -- The pending calendar.create_event proposal for calendar_proposed_for (withdrawn when the
    -- deadline moves or the subscription stops).
    calendar_proposal_id  uuid,
    -- Tax: Vorsorgeaufwand (insurances) or Werbungskosten with a work-use share (phone, internet).
    tax_kind              text CHECK (tax_kind IN ('vorsorge', 'werbungskosten')),
    work_share            numeric(4, 3) CHECK (work_share BETWEEN 0 AND 1),
    notes                 text NOT NULL DEFAULT '' CHECK (length(notes) <= 2000),
    cancelled_on          date,
    created_at            timestamptz NOT NULL DEFAULT now(),
    updated_at            timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, detect_key)
);
CREATE INDEX subscriptions_household_idx ON subscriptions (household_id, status);

CREATE TABLE subscription_charges (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id        uuid NOT NULL REFERENCES users (id),
    household_id    uuid NOT NULL REFERENCES households (id),
    visibility      text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    subscription_id uuid NOT NULL REFERENCES subscriptions (id) ON DELETE CASCADE,
    source          text NOT NULL CHECK (source IN ('bank', 'mail')),
    transaction_id  uuid,
    extraction_id   uuid,
    charged_on      date NOT NULL,
    amount          numeric(14, 2) NOT NULL CHECK (amount >= 0),
    currency        char(3) NOT NULL DEFAULT 'EUR' CHECK (currency ~ '^[A-Z]{3}$'),
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    CHECK ((source = 'bank') = (transaction_id IS NOT NULL)),
    CHECK ((source = 'mail') = (extraction_id IS NOT NULL)),
    UNIQUE (subscription_id, transaction_id),
    UNIQUE (subscription_id, extraction_id)
);
CREATE INDEX subscription_charges_sub_idx ON subscription_charges (subscription_id, charged_on DESC);

CREATE TABLE subscription_signals (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id        uuid NOT NULL REFERENCES users (id),
    household_id    uuid NOT NULL REFERENCES households (id),
    visibility      text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    subscription_id uuid REFERENCES subscriptions (id) ON DELETE SET NULL,
    source          text NOT NULL CHECK (source IN ('email', 'extraction')),
    source_id       uuid NOT NULL,
    kind            text NOT NULL CHECK (kind IN ('confirmation', 'trial_end', 'price_change', 'cancellation',
                        'renewal', 'receipt')),
    sender          text NOT NULL DEFAULT '' CHECK (length(sender) <= 200),
    subject         text NOT NULL DEFAULT '' CHECK (length(subject) <= 300),
    received_on     date NOT NULL,
    amount          numeric(14, 2) CHECK (amount >= 0),
    effective_on    date,
    dismissed       boolean NOT NULL DEFAULT false,
    -- Set by a person (linked by hand): the detection leaves the link alone.
    manual          boolean NOT NULL DEFAULT false,
    task_created    boolean NOT NULL DEFAULT false,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    -- §9.11: what an email says stays its owner's.
    CHECK (source <> 'email' OR visibility = 'private'),
    UNIQUE (owner_id, source, source_id, kind)
);
CREATE INDEX subscription_signals_sub_idx ON subscription_signals (subscription_id) WHERE subscription_id IS NOT NULL;

CREATE TABLE subscription_events (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id        uuid NOT NULL REFERENCES users (id),
    household_id    uuid NOT NULL REFERENCES households (id),
    visibility      text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    subscription_id uuid NOT NULL REFERENCES subscriptions (id) ON DELETE CASCADE,
    kind            text NOT NULL CHECK (kind IN ('price_changed', 'charge_missing', 'charged_twice', 'cancellation_due')),
    on_date         date NOT NULL,
    old_amount      numeric(14, 2),
    new_amount      numeric(14, 2),
    source          text NOT NULL DEFAULT 'bank' CHECK (source IN ('bank', 'mail', 'terms')),
    status          text NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'dismissed', 'resolved')),
    task_key        text CHECK (length(task_key) <= 200),
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, subscription_id, kind, on_date)
);
CREATE INDEX subscription_events_sub_idx ON subscription_events (subscription_id, on_date DESC);

CREATE TABLE subscription_documents (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id        uuid NOT NULL REFERENCES users (id),
    household_id    uuid NOT NULL REFERENCES households (id),
    -- household only while both the subscription and the document are shared.
    visibility      text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    subscription_id uuid NOT NULL REFERENCES subscriptions (id) ON DELETE CASCADE,
    document_id     uuid NOT NULL REFERENCES documents (id) ON DELETE CASCADE,
    role            text NOT NULL DEFAULT 'contract' CHECK (role IN ('contract', 'invoice', 'other')),
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, subscription_id, document_id)
);
CREATE INDEX subscription_documents_doc_idx ON subscription_documents (document_id);

SELECT lh_enable_rls('subscriptions');
SELECT lh_enable_rls('subscription_charges');
SELECT lh_enable_rls('subscription_signals');
SELECT lh_enable_rls('subscription_events');
SELECT lh_enable_rls('subscription_documents');
CREATE TRIGGER subscriptions_touch BEFORE UPDATE ON subscriptions FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
CREATE TRIGGER subscription_charges_touch BEFORE UPDATE ON subscription_charges FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
CREATE TRIGGER subscription_signals_touch BEFORE UPDATE ON subscription_signals FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
CREATE TRIGGER subscription_events_touch BEFORE UPDATE ON subscription_events FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
CREATE TRIGGER subscription_documents_touch BEFORE UPDATE ON subscription_documents FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

-- Co-owned exception (§9.1): both members manage a shared subscription.
CREATE POLICY subscriptions_update_household ON subscriptions FOR UPDATE
    USING (household_id = (SELECT lh_household_id()) AND visibility = 'household')
    WITH CHECK (household_id = (SELECT lh_household_id()) AND visibility = 'household');

-- +goose StatementBegin
CREATE FUNCTION subscriptions_coowner_guard() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF OLD.owner_id IS DISTINCT FROM lh_user_id() AND (
        NEW.origin, NEW.detect_key, NEW.merchant, NEW.creditor_id, NEW.mandate_ref, NEW.account_id, NEW.variable,
        NEW.confidence, NEW.first_charge, NEW.last_charge, NEW.next_charge, NEW.reminded_for, NEW.calendar_proposed_for,
        NEW.calendar_proposal_id
    ) IS DISTINCT FROM (
        OLD.origin, OLD.detect_key, OLD.merchant, OLD.creditor_id, OLD.mandate_ref, OLD.account_id, OLD.variable,
        OLD.confidence, OLD.first_charge, OLD.last_charge, OLD.next_charge, OLD.reminded_for, OLD.calendar_proposed_for,
        OLD.calendar_proposal_id
    ) THEN
        RAISE EXCEPTION 'only the owner may change what the detector found'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER subscriptions_coowner_guard BEFORE UPDATE ON subscriptions
    FOR EACH ROW EXECUTE FUNCTION subscriptions_coowner_guard();

GRANT SELECT, INSERT, UPDATE, DELETE ON subscriptions, subscription_charges, subscription_signals, subscription_events,
    subscription_documents TO lifeholder_app;
GRANT SELECT ON subscriptions, subscription_charges, subscription_signals, subscription_events, subscription_documents
    TO lifeholder_backup;

-- +goose Down
DROP TABLE subscription_documents;
DROP TABLE subscription_events;
DROP TABLE subscription_signals;
DROP TABLE subscription_charges;
DROP TRIGGER subscriptions_coowner_guard ON subscriptions;
DROP FUNCTION subscriptions_coowner_guard();
DROP TABLE subscriptions;
