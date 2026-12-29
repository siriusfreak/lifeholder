-- Finance (ARCHITECTURE.md §3, §5.3, §9.6): bank connections (Enable Banking), link attempts,
-- accounts, statement imports, transactions, categorisation rules, learned merchants and the log
-- of category corrections. Categories are a fixed taxonomy in Go (internal/finance/category.go),
-- so every table here is user data under the standard RLS.
-- +goose Up

-- One Enable Banking session per bank login. Strictly the linking person's (like Google accounts):
-- the session id is sealed (crypto.Sealer, AD bank_connections|id|owner|session) and never leaves
-- the server.
CREATE TABLE bank_connections (
    id                 uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id           uuid NOT NULL REFERENCES users (id),
    household_id       uuid NOT NULL REFERENCES households (id),
    visibility         text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    provider           text NOT NULL CHECK (provider IN ('enablebanking')),
    aspsp_name         text NOT NULL CHECK (length(aspsp_name) BETWEEN 1 AND 200),
    aspsp_country      char(2) NOT NULL CHECK (aspsp_country ~ '^[A-Z]{2}$'),
    session_sealed     text NOT NULL,
    valid_until        timestamptz NOT NULL,
    status             text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'expired', 'revoked', 'error')),
    expiry_notified_at timestamptz,
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_at         timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX bank_connections_owner_idx ON bank_connections (owner_id, valid_until);

-- Every "connect bank" click (§9.6: kept with retry). state is random and stored hashed; the
-- authorisation code from the callback is sealed until the exchange job has used it.
CREATE TABLE bank_link_attempts (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id         uuid NOT NULL REFERENCES users (id),
    household_id     uuid NOT NULL REFERENCES households (id),
    visibility       text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    provider         text NOT NULL CHECK (provider IN ('enablebanking')),
    aspsp_name       text NOT NULL CHECK (length(aspsp_name) BETWEEN 1 AND 200),
    aspsp_country    char(2) NOT NULL CHECK (aspsp_country ~ '^[A-Z]{2}$'),
    state_hash       bytea NOT NULL UNIQUE CHECK (length(state_hash) = 32),
    authorization_id text CHECK (length(authorization_id) <= 200),
    code_sealed      text,
    valid_until      timestamptz NOT NULL,
    status           text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'authorized', 'completed', 'failed')),
    error            text CHECK (error ~ '^[a-z_]{1,40}$'),
    tries            int NOT NULL DEFAULT 1 CHECK (tries BETWEEN 1 AND 100),
    retry_of         uuid REFERENCES bank_link_attempts (id) ON DELETE SET NULL,
    connection_id    uuid REFERENCES bank_connections (id) ON DELETE SET NULL,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX bank_link_attempts_owner_idx ON bank_link_attempts (owner_id, created_at DESC);

-- Bank accounts. A joint account is shared by its owner (visibility household); its transactions
-- follow in the same transaction (§9.1 derived rows).
CREATE TABLE accounts (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id        uuid NOT NULL REFERENCES users (id),
    household_id    uuid NOT NULL REFERENCES households (id),
    visibility      text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    source          text NOT NULL CHECK (source IN ('enablebanking', 'file')),
    connection_id   uuid REFERENCES bank_connections (id) ON DELETE SET NULL,
    provider_uid    text CHECK (length(provider_uid) BETWEEN 1 AND 200),
    iban            text CHECK (iban ~ '^[A-Z]{2}[0-9]{2}[A-Z0-9]{10,30}$'),
    name            text NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
    bank_name       text CHECK (length(bank_name) <= 200),
    currency        char(3) NOT NULL DEFAULT 'EUR' CHECK (currency ~ '^[A-Z]{3}$'),
    balance         numeric(14, 2),
    balance_at      date,
    last_synced_at  timestamptz,
    last_sync_error text CHECK (last_sync_error ~ '^[a-z_]{1,40}$'),
    -- Latest booking date the bank sync has covered; the next sync starts a week before it.
    synced_through  date,
    -- Scheduled (PSU not present) syncs of the current day; §9.6 allows at most two.
    sched_sync_day  date,
    sched_syncs     int NOT NULL DEFAULT 0 CHECK (sched_syncs >= 0),
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, provider_uid),
    UNIQUE (owner_id, iban)
);
CREATE INDEX accounts_household_idx ON accounts (household_id, iban);
CREATE INDEX accounts_connection_idx ON accounts (connection_id) WHERE connection_id IS NOT NULL;

CREATE TABLE finance_imports (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    account_id   uuid NOT NULL REFERENCES accounts (id) ON DELETE CASCADE,
    format       text NOT NULL CHECK (format ~ '^(camt053|mt940|csv:[a-z0-9_]{1,30})$'),
    filename     text NOT NULL CHECK (length(filename) <= 255),
    sha256       bytea NOT NULL CHECK (length(sha256) = 32),
    imported     int NOT NULL CHECK (imported >= 0),
    duplicates   int NOT NULL CHECK (duplicates >= 0),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, sha256)
);

-- User rules and suggestions learned from corrections. A household rule also categorises the
-- spouse's transactions; a private one only its owner's.
CREATE TABLE finance_rules (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    field        text NOT NULL CHECK (field IN ('merchant', 'counterparty', 'purpose', 'iban', 'creditor_id')),
    op           text NOT NULL CHECK (op IN ('equals', 'contains')),
    value        text NOT NULL CHECK (length(value) BETWEEN 1 AND 120),
    category_key text NOT NULL CHECK (category_key ~ '^[a-z_]+(\.[a-z_]+)?$'),
    tax_tag      text CHECK (tax_tag IN ('werbungskosten', 'vorsorge', 'spende', 'kirchensteuer', 'kinderbetreuung',
                                         'haushaltsnah_35a', 'handwerker_35a', 'krankheitskosten', 'kapital')),
    status       text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'suggested', 'dismissed')),
    hits         bigint NOT NULL DEFAULT 0,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, field, op, value)
);

-- What the owner's corrections and the LLM taught about a merchant: one LLM call per merchant.
CREATE TABLE finance_merchants (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    key          text NOT NULL CHECK (key ~ '^[a-z0-9][a-z0-9 &.+-]{0,79}$'),
    name         text NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
    category_key text NOT NULL CHECK (category_key ~ '^[a-z_]+(\.[a-z_]+)?$'),
    source       text NOT NULL CHECK (source IN ('user', 'llm')),
    confidence   numeric(4, 3) NOT NULL CHECK (confidence BETWEEN 0 AND 1),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, key)
);

CREATE TABLE transactions (
    id                  uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id            uuid NOT NULL REFERENCES users (id),
    household_id        uuid NOT NULL REFERENCES households (id),
    visibility          text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    account_id          uuid NOT NULL REFERENCES accounts (id) ON DELETE CASCADE,
    import_id           uuid REFERENCES finance_imports (id) ON DELETE SET NULL,
    booking_date        date NOT NULL,
    value_date          date,
    amount              numeric(14, 2) NOT NULL,
    currency            char(3) NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    counterparty        text NOT NULL DEFAULT '' CHECK (length(counterparty) <= 200),
    counterparty_iban   text CHECK (length(counterparty_iban) <= 40),
    creditor_id         text CHECK (length(creditor_id) <= 40),
    mandate_ref         text CHECK (length(mandate_ref) <= 40),
    end_to_end_id       text CHECK (length(end_to_end_id) <= 64),
    purpose             text NOT NULL DEFAULT '' CHECK (length(purpose) <= 1000),
    bank_tx_code        text CHECK (length(bank_tx_code) <= 40),
    mcc                 text CHECK (mcc ~ '^[0-9]{4}$'),
    source              text NOT NULL CHECK (source IN ('enablebanking', 'camt053', 'mt940', 'csv')),
    source_tx_id        text CHECK (length(source_tx_id) BETWEEN 1 AND 200),
    -- sha256(account|booking date|amount|normalised purpose|counterparty IBAN|n-th occurrence):
    -- catches the overlap between bank sync and file imports.
    dedupe_hash         text NOT NULL CHECK (dedupe_hash ~ '^[0-9a-f]{64}$'),
    raw                 jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(raw) = 'object'),
    merchant_key        text NOT NULL DEFAULT '' CHECK (length(merchant_key) <= 80),
    merchant_name       text NOT NULL DEFAULT '' CHECK (length(merchant_name) <= 120),
    category_key        text CHECK (category_key ~ '^[a-z_]+(\.[a-z_]+)?$'),
    category_source     text CHECK (category_source IN ('rule', 'merchant', 'user_rule', 'knn', 'llm', 'user')),
    category_confidence numeric(4, 3) CHECK (category_confidence BETWEEN 0 AND 1),
    category_rule_id    uuid REFERENCES finance_rules (id) ON DELETE SET NULL,
    category_model      text CHECK (length(category_model) <= 120),
    suggested_category  text CHECK (suggested_category ~ '^[a-z_]+(\.[a-z_]+)?$'),
    tax_tag             text CHECK (tax_tag IN ('werbungskosten', 'vorsorge', 'spende', 'kirchensteuer', 'kinderbetreuung',
                                                'haushaltsnah_35a', 'handwerker_35a', 'krankheitskosten', 'kapital')),
    tax_tag_manual      boolean NOT NULL DEFAULT false,
    needs_review        boolean NOT NULL DEFAULT false,
    is_transfer         boolean NOT NULL DEFAULT false,
    categorized_at      timestamptz,
    -- Embedding of merchant + purpose for the kNN step (any dimension: the embedder decides).
    embedding           vector,
    created_at          timestamptz NOT NULL DEFAULT now(),
    updated_at          timestamptz NOT NULL DEFAULT now(),
    UNIQUE (account_id, dedupe_hash)
);
CREATE UNIQUE INDEX transactions_source_id_idx ON transactions (account_id, source_tx_id) WHERE source_tx_id IS NOT NULL;
CREATE INDEX transactions_household_date_idx ON transactions (household_id, booking_date DESC, id DESC);
CREATE INDEX transactions_account_date_idx ON transactions (account_id, booking_date DESC);
CREATE INDEX transactions_review_idx ON transactions (household_id) WHERE needs_review;
CREATE INDEX transactions_pending_idx ON transactions (owner_id) WHERE category_source IS NULL AND NOT needs_review;

-- Corrections by hand or through approved finance.set_category proposals: the learning signal
-- and what Revert restores. Private to whoever made the change.
CREATE TABLE finance_category_changes (
    id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id          uuid NOT NULL REFERENCES users (id),
    household_id      uuid NOT NULL REFERENCES households (id),
    visibility        text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    transaction_id    uuid NOT NULL REFERENCES transactions (id) ON DELETE CASCADE,
    proposal_id       uuid UNIQUE,
    previous_category text,
    previous_source   text,
    previous_tax_tag  text,
    previous_review   boolean NOT NULL,
    new_category      text NOT NULL,
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX finance_category_changes_tx_idx ON finance_category_changes (transaction_id);

SELECT lh_enable_rls('bank_connections');
SELECT lh_enable_rls('bank_link_attempts');
SELECT lh_enable_rls('accounts');
SELECT lh_enable_rls('finance_imports');
SELECT lh_enable_rls('finance_rules');
SELECT lh_enable_rls('finance_merchants');
SELECT lh_enable_rls('transactions');
SELECT lh_enable_rls('finance_category_changes');
CREATE TRIGGER bank_connections_touch BEFORE UPDATE ON bank_connections FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
CREATE TRIGGER bank_link_attempts_touch BEFORE UPDATE ON bank_link_attempts FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
CREATE TRIGGER accounts_touch BEFORE UPDATE ON accounts FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
CREATE TRIGGER finance_imports_touch BEFORE UPDATE ON finance_imports FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
CREATE TRIGGER finance_rules_touch BEFORE UPDATE ON finance_rules FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
CREATE TRIGGER finance_merchants_touch BEFORE UPDATE ON finance_merchants FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
CREATE TRIGGER transactions_touch BEFORE UPDATE ON transactions FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
CREATE TRIGGER finance_category_changes_touch BEFORE UPDATE ON finance_category_changes FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

-- Co-owned exception (§9.1): both members categorise shared transactions. The trigger below keeps
-- the spouse to the categorisation columns.
CREATE POLICY transactions_update_household ON transactions FOR UPDATE
    USING (household_id = (SELECT lh_household_id()) AND visibility = 'household')
    WITH CHECK (household_id = (SELECT lh_household_id()) AND visibility = 'household');

-- +goose StatementBegin
CREATE FUNCTION finance_transactions_coowner_guard() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF OLD.owner_id IS DISTINCT FROM lh_user_id() AND (
        NEW.account_id, NEW.import_id, NEW.booking_date, NEW.value_date, NEW.amount, NEW.currency, NEW.counterparty,
        NEW.counterparty_iban, NEW.creditor_id, NEW.mandate_ref, NEW.end_to_end_id, NEW.purpose, NEW.bank_tx_code,
        NEW.mcc, NEW.source, NEW.source_tx_id, NEW.dedupe_hash, NEW.raw, NEW.merchant_key, NEW.merchant_name,
        NEW.is_transfer, NEW.embedding
    ) IS DISTINCT FROM (
        OLD.account_id, OLD.import_id, OLD.booking_date, OLD.value_date, OLD.amount, OLD.currency, OLD.counterparty,
        OLD.counterparty_iban, OLD.creditor_id, OLD.mandate_ref, OLD.end_to_end_id, OLD.purpose, OLD.bank_tx_code,
        OLD.mcc, OLD.source, OLD.source_tx_id, OLD.dedupe_hash, OLD.raw, OLD.merchant_key, OLD.merchant_name,
        OLD.is_transfer, OLD.embedding
    ) THEN
        RAISE EXCEPTION 'only the owner may change a transaction beyond its category'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER transactions_coowner_guard BEFORE UPDATE ON transactions
    FOR EACH ROW EXECUTE FUNCTION finance_transactions_coowner_guard();

GRANT SELECT ON bank_connections, bank_link_attempts, accounts, finance_imports, finance_rules, finance_merchants,
    transactions, finance_category_changes TO lifeholder_backup;

-- +goose Down
DROP TABLE finance_category_changes;
DROP TABLE transactions;
DROP FUNCTION finance_transactions_coowner_guard();
DROP TABLE finance_merchants;
DROP TABLE finance_rules;
DROP TABLE finance_imports;
DROP TABLE accounts;
DROP TABLE bank_link_attempts;
DROP TABLE bank_connections;
