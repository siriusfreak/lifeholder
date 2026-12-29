-- Broker data (ARCHITECTURE.md §5.4): accounts per person, the broker's own activity as
-- broker_events (idempotent per source id), instruments with their InvStG fund category, price
-- marks for the Vorabpauschale and valuation, derived positions, import runs, annual tax
-- statements from broker PDFs and the IBKR Flex connection (token sealed, §9.5).
--
-- Visibility: an account decides; events, positions, imports and tax statements are derived rows
-- with the account's visibility (changed together by the SetVisibility use case, §9.1).
-- Instruments and price marks are per owner and become household when one of the owner's shared
-- accounts uses them. The IBKR connection is a credential and always private.
-- +goose Up
CREATE TABLE broker_accounts (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id       uuid NOT NULL REFERENCES users (id),
    household_id   uuid NOT NULL REFERENCES households (id),
    visibility     text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    broker         text NOT NULL CHECK (broker IN ('ibkr', 'trade_republic', 'other')),
    -- The broker's account number (IBKR U1234567); '' when the broker has one account per person.
    account_ref    text NOT NULL DEFAULT '' CHECK (length(account_ref) <= 64),
    label          text NOT NULL CHECK (length(label) BETWEEN 1 AND 120),
    -- Domestic brokers withhold Abgeltungsteuer and issue a Jahressteuerbescheinigung; foreign ones
    -- (IBKR) do not, so their income is self-declared on Anlage KAP / KAP-INV.
    domestic       boolean NOT NULL,
    base_currency  char(3) NOT NULL DEFAULT 'EUR' CHECK (base_currency ~ '^[A-Z]{3}$'),
    last_import_at timestamptz,
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, broker, account_ref)
);

CREATE TABLE instruments (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id       uuid NOT NULL REFERENCES users (id),
    household_id   uuid NOT NULL REFERENCES households (id),
    visibility     text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    isin           text NOT NULL CHECK (isin ~ '^[A-Z]{2}[A-Z0-9]{9}[0-9]$'),
    symbol         text NOT NULL DEFAULT '' CHECK (length(symbol) <= 32),
    name           text NOT NULL DEFAULT '' CHECK (length(name) <= 200),
    currency       char(3) CHECK (currency ~ '^[A-Z]{3}$'),
    kind           text NOT NULL DEFAULT 'other' CHECK (kind IN ('stock', 'etf', 'fund', 'bond', 'other')),
    -- InvStG §2 fund category, deciding the Teilfreistellung (§20); NULL for non-funds.
    fund_category  text CHECK (fund_category IN
                   ('aktienfonds', 'mischfonds', 'immobilienfonds', 'auslands_immobilienfonds', 'sonstiger_fonds')),
    -- The user confirmed kind/category (imports never overwrite a confirmed classification).
    confirmed      boolean NOT NULL DEFAULT false,
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, isin),
    CHECK (fund_category IS NULL OR kind IN ('etf', 'fund'))
);

CREATE TABLE instrument_prices (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id       uuid NOT NULL REFERENCES users (id),
    household_id   uuid NOT NULL REFERENCES households (id),
    visibility     text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    instrument_id  uuid NOT NULL REFERENCES instruments (id) ON DELETE CASCADE,
    as_of          date NOT NULL,
    price_eur      numeric(20, 8) NOT NULL CHECK (price_eur >= 0),
    source         text NOT NULL CHECK (source IN ('ibkr_flex', 'manual')),
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (instrument_id, as_of)
);

CREATE TABLE broker_imports (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id       uuid NOT NULL REFERENCES users (id),
    household_id   uuid NOT NULL REFERENCES households (id),
    visibility     text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    -- NULL until an IBKR run learnt which account(s) the statement covers.
    account_id     uuid REFERENCES broker_accounts (id) ON DELETE CASCADE,
    source         text NOT NULL CHECK (source IN ('ibkr_flex', 'tr_csv', 'broker_pdf')),
    status         text NOT NULL DEFAULT 'queued' CHECK (status IN ('queued', 'running', 'done', 'failed')),
    filename       text NOT NULL DEFAULT '' CHECK (length(filename) <= 255),
    document_id    uuid REFERENCES documents (id) ON DELETE SET NULL,
    added          integer NOT NULL DEFAULT 0,
    duplicates     integer NOT NULL DEFAULT 0,
    skipped        integer NOT NULL DEFAULT 0,
    -- Stable code the UI translates (token_invalid, statement_pending, bad_file, ...); never content.
    error_code     text CHECK (error_code ~ '^[a-z][a-z0-9_]{0,63}$'),
    finished_at    timestamptz,
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX broker_imports_household_created_idx ON broker_imports (household_id, created_at DESC);

CREATE TABLE broker_events (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id         uuid NOT NULL REFERENCES users (id),
    household_id     uuid NOT NULL REFERENCES households (id),
    visibility       text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    account_id       uuid NOT NULL REFERENCES broker_accounts (id) ON DELETE CASCADE,
    instrument_id    uuid REFERENCES instruments (id),
    kind             text NOT NULL CHECK (kind IN ('buy', 'sell', 'dividend', 'interest', 'fee', 'tax',
                     'withholding', 'vorabpauschale', 'corporate_action', 'deposit', 'withdrawal')),
    trade_date       date NOT NULL,
    -- Units; for a corporate action the change in units (split: +, reverse split: -).
    quantity         numeric(20, 8),
    price            numeric(20, 8),
    currency         char(3) NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    -- Signed cash effect in the event currency, before fees and taxes (buy < 0, dividend > 0,
    -- withholding < 0).
    amount           numeric(14, 2) NOT NULL,
    fee              numeric(14, 2) NOT NULL DEFAULT 0 CHECK (fee >= 0),
    fx_rate          numeric(20, 10) NOT NULL DEFAULT 1 CHECK (fx_rate > 0),
    amount_eur       numeric(14, 2) NOT NULL,
    fee_eur          numeric(14, 2) NOT NULL DEFAULT 0 CHECK (fee_eur >= 0),
    -- Taxes the broker withheld on this event in EUR (negative = paid, positive = refund).
    -- tax_eur is the total; the split is known only from documents that print it.
    tax_eur          numeric(14, 2) NOT NULL DEFAULT 0,
    kapest_eur       numeric(14, 2),
    soli_eur         numeric(14, 2),
    kist_eur         numeric(14, 2),
    description      text NOT NULL DEFAULT '' CHECK (length(description) <= 300),
    source           text NOT NULL CHECK (source IN ('ibkr_flex', 'tr_csv', 'broker_pdf', 'manual')),
    source_id        text NOT NULL CHECK (length(source_id) BETWEEN 1 AND 200),
    import_id        uuid REFERENCES broker_imports (id) ON DELETE SET NULL,
    document_id      uuid REFERENCES documents (id) ON DELETE SET NULL,
    -- Parsed source record (one XML element / CSV row / extraction item) for re-processing.
    -- Insertion order: imports insert in the source's chronological order, so (trade_date, seq) is the
    -- order FIFO consumes events in.
    seq              bigint GENERATED ALWAYS AS IDENTITY,
    raw              jsonb NOT NULL DEFAULT '{}',
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    UNIQUE (account_id, source, source_id),
    CHECK (kind NOT IN ('buy', 'sell') OR (instrument_id IS NOT NULL AND quantity > 0))
);
CREATE INDEX broker_events_account_date_idx ON broker_events (account_id, trade_date, seq);
CREATE INDEX broker_events_household_date_idx ON broker_events (household_id, trade_date DESC, id DESC);

CREATE TABLE positions (
    id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id          uuid NOT NULL REFERENCES users (id),
    household_id      uuid NOT NULL REFERENCES households (id),
    visibility        text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    account_id        uuid NOT NULL REFERENCES broker_accounts (id) ON DELETE CASCADE,
    instrument_id     uuid NOT NULL REFERENCES instruments (id),
    quantity          numeric(20, 8) NOT NULL,
    cost_eur          numeric(14, 2) NOT NULL,
    price_eur         numeric(20, 8),
    price_as_of       date,
    price_source      text CHECK (price_source IN ('mark', 'trade')),
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now(),
    UNIQUE (account_id, instrument_id)
);

-- Figures of a domestic broker's Jahressteuerbescheinigung (extracted from its PDF and confirmed
-- by the user): the authoritative KAP source for that broker and year.
CREATE TABLE broker_tax_statements (
    id                   uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id             uuid NOT NULL REFERENCES users (id),
    household_id         uuid NOT NULL REFERENCES households (id),
    visibility           text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    account_id           uuid NOT NULL REFERENCES broker_accounts (id) ON DELETE CASCADE,
    year                 integer NOT NULL CHECK (year BETWEEN 2000 AND 2100),
    capital_income       numeric(14, 2) NOT NULL,
    stock_gains          numeric(14, 2) NOT NULL DEFAULT 0,
    stock_losses         numeric(14, 2) NOT NULL DEFAULT 0 CHECK (stock_losses >= 0),
    other_losses         numeric(14, 2) NOT NULL DEFAULT 0 CHECK (other_losses >= 0),
    exemption_used       numeric(14, 2) NOT NULL DEFAULT 0 CHECK (exemption_used >= 0),
    kapest               numeric(14, 2) NOT NULL DEFAULT 0,
    soli                 numeric(14, 2) NOT NULL DEFAULT 0,
    kist                 numeric(14, 2) NOT NULL DEFAULT 0,
    foreign_tax_credited numeric(14, 2) NOT NULL DEFAULT 0,
    document_id          uuid REFERENCES documents (id) ON DELETE SET NULL,
    confirmed            boolean NOT NULL DEFAULT false,
    created_at           timestamptz NOT NULL DEFAULT now(),
    updated_at           timestamptz NOT NULL DEFAULT now(),
    UNIQUE (account_id, year)
);

-- Freistellungsauftrag filed with one broker for one year (joint orders: one per account of the
-- filing spouse, joint = true).
CREATE TABLE exemption_orders (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id       uuid NOT NULL REFERENCES users (id),
    household_id   uuid NOT NULL REFERENCES households (id),
    visibility     text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    account_id     uuid NOT NULL REFERENCES broker_accounts (id) ON DELETE CASCADE,
    year           integer NOT NULL CHECK (year BETWEEN 2000 AND 2100),
    amount         numeric(14, 2) NOT NULL CHECK (amount >= 0 AND amount <= 2000),
    joint          boolean NOT NULL DEFAULT false,
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (account_id, year)
);

-- IBKR Flex Web Service credentials of one person (§9.5): the token is sealed with AD
-- ibkr_connections|<id>|<owner>|flex_token and never leaves the server.
CREATE TABLE ibkr_connections (
    id             uuid PRIMARY KEY,
    owner_id       uuid NOT NULL REFERENCES users (id),
    household_id   uuid NOT NULL REFERENCES households (id),
    visibility     text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    token_sealed   text NOT NULL,
    query_id       text NOT NULL CHECK (query_id ~ '^[0-9]{1,20}$'),
    status         text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'needs_token', 'error')),
    error_code     text CHECK (error_code ~ '^[a-z0-9_]{1,64}$'),
    last_sync_at   timestamptz,
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id)
);

SELECT lh_enable_rls('broker_accounts');
SELECT lh_enable_rls('instruments');
SELECT lh_enable_rls('instrument_prices');
SELECT lh_enable_rls('broker_imports');
SELECT lh_enable_rls('broker_events');
SELECT lh_enable_rls('positions');
SELECT lh_enable_rls('broker_tax_statements');
SELECT lh_enable_rls('exemption_orders');
SELECT lh_enable_rls('ibkr_connections');
-- The daily fan-out skips connections that wait for a new token.
GRANT SELECT (status) ON ibkr_connections TO lifeholder_system;

CREATE TRIGGER broker_accounts_touch BEFORE UPDATE ON broker_accounts FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
CREATE TRIGGER instruments_touch BEFORE UPDATE ON instruments FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
CREATE TRIGGER instrument_prices_touch BEFORE UPDATE ON instrument_prices FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
CREATE TRIGGER broker_imports_touch BEFORE UPDATE ON broker_imports FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
CREATE TRIGGER broker_events_touch BEFORE UPDATE ON broker_events FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
CREATE TRIGGER positions_touch BEFORE UPDATE ON positions FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
CREATE TRIGGER broker_tax_statements_touch BEFORE UPDATE ON broker_tax_statements FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
CREATE TRIGGER exemption_orders_touch BEFORE UPDATE ON exemption_orders FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
CREATE TRIGGER ibkr_connections_touch BEFORE UPDATE ON ibkr_connections FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

GRANT SELECT ON broker_accounts, instruments, instrument_prices, broker_imports, broker_events, positions,
    broker_tax_statements, exemption_orders TO lifeholder_backup;
-- The sealed token is backed up too: it opens only with SEAL_KEYS, which the dump does not hold.
GRANT SELECT ON ibkr_connections TO lifeholder_backup;

-- +goose Down
DROP TABLE ibkr_connections;
DROP TABLE exemption_orders;
DROP TABLE broker_tax_statements;
DROP TABLE positions;
DROP TABLE broker_events;
DROP TABLE broker_imports;
DROP TABLE instrument_prices;
DROP TABLE instruments;
DROP TABLE broker_accounts;
