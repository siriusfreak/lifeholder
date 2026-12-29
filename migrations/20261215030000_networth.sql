-- Net worth module (backlog item 9, ARCHITECTURE.md §9.30): ownership shares of household items,
-- the owner's per-account opt-in into the household view, manual assets, liabilities (instalment
-- plans, loans) with a computed schedule, savings terms (Tagesgeld promo rate, Festgeld maturity)
-- and the monthly snapshots. Bank accounts, broker accounts and receivables stay in their modules
-- and are read through ports: item_id / account_id point at them without an FK (§9.7).
-- +goose Up

-- Ownership shares of a household item (joint account, shared depot, shared asset or liability):
-- shares = [{"user_id": "...", "pct": "50.00"}, ...], one entry per household member, summing to
-- 100 (validated by the service). Without a row the item is split equally. Either member edits
-- (co-owned UPDATE/DELETE below); the row is always household-visible.
CREATE TABLE networth_shares (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'household' CHECK (visibility = 'household'),
    item_kind    text NOT NULL CHECK (item_kind IN ('bank', 'broker', 'asset', 'liability')),
    item_id      uuid NOT NULL,
    shares       jsonb NOT NULL CHECK (jsonb_typeof(shares) = 'array'),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (household_id, item_kind, item_id)
);
SELECT lh_enable_rls('networth_shares');
CREATE POLICY networth_shares_update_shared ON networth_shares FOR UPDATE
    USING (household_id = (SELECT lh_household_id()) AND visibility = 'household')
    WITH CHECK (household_id = (SELECT lh_household_id()) AND visibility = 'household');
CREATE POLICY networth_shares_delete_shared ON networth_shares FOR DELETE
    USING (household_id = (SELECT lh_household_id()) AND visibility = 'household');
CREATE TRIGGER networth_shares_touch BEFORE UPDATE ON networth_shares FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

-- The owner's choice to count one of their PRIVATE bank or broker accounts in the household view
-- (default: never). Private to the owner: the spouse only ever sees the opted-in total.
CREATE TABLE networth_prefs (
    id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id          uuid NOT NULL REFERENCES users (id),
    household_id      uuid NOT NULL REFERENCES households (id),
    visibility        text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    item_kind         text NOT NULL CHECK (item_kind IN ('bank', 'broker')),
    item_id           uuid NOT NULL,
    include_household boolean NOT NULL DEFAULT false,
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, item_kind, item_id)
);
SELECT lh_enable_rls('networth_prefs');
CREATE TRIGGER networth_prefs_touch BEFORE UPDATE ON networth_prefs FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

-- Manual assets: the car, the rent deposit (Kaution), a Bausparvertrag, valuables. A linear
-- depreciation runs from the purchase price on acquired_on down to residual_value over
-- depreciation_years; otherwise value is the estimate (counted from acquired_on, else always).
CREATE TABLE networth_assets (
    id                 uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id           uuid NOT NULL REFERENCES users (id),
    household_id       uuid NOT NULL REFERENCES households (id),
    visibility         text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    kind               text NOT NULL CHECK (kind IN ('car', 'deposit', 'bauspar', 'property', 'valuables', 'other')),
    name               text NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
    value              numeric(14, 2) NOT NULL CHECK (value >= 0),
    currency           char(3) NOT NULL DEFAULT 'EUR' CHECK (currency = 'EUR'),
    acquired_on        date,
    disposed_on        date,
    depreciation       text NOT NULL DEFAULT 'none' CHECK (depreciation IN ('none', 'linear')),
    purchase_price     numeric(14, 2) CHECK (purchase_price >= 0),
    depreciation_years smallint CHECK (depreciation_years BETWEEN 1 AND 50),
    residual_value     numeric(14, 2) NOT NULL DEFAULT 0 CHECK (residual_value >= 0),
    -- A private asset counts in the household view only when its owner opts in.
    include_household  boolean NOT NULL DEFAULT false,
    note               text NOT NULL DEFAULT '' CHECK (length(note) <= 500),
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_at         timestamptz NOT NULL DEFAULT now(),
    CHECK (depreciation = 'none' OR (purchase_price IS NOT NULL AND depreciation_years IS NOT NULL AND acquired_on IS NOT NULL)),
    CHECK (disposed_on IS NULL OR acquired_on IS NULL OR disposed_on >= acquired_on)
);
SELECT lh_enable_rls('networth_assets');
CREATE POLICY networth_assets_update_shared ON networth_assets FOR UPDATE
    USING (household_id = (SELECT lh_household_id()) AND visibility = 'household')
    WITH CHECK (household_id = (SELECT lh_household_id()) AND visibility = 'household');
CREATE TRIGGER networth_assets_touch BEFORE UPDATE ON networth_assets FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

-- Liabilities: an instalment plan (Klarna Ratenkauf, 0 % Finanzierung), a loan, a card debt not
-- connected as an account. The schedule (remaining balance, debt-free day, effective rate) is
-- computed; payments are the bookings that name match_text with the instalment's amount. A plan
-- whose debt an own account already carries (account_id: the Klarna or card account) is shown
-- but never counted twice.
CREATE TABLE networth_liabilities (
    id                 uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id           uuid NOT NULL REFERENCES users (id),
    household_id       uuid NOT NULL REFERENCES households (id),
    visibility         text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    kind               text NOT NULL CHECK (kind IN ('installment', 'loan', 'card', 'other')),
    name               text NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
    creditor           text NOT NULL DEFAULT '' CHECK (length(creditor) <= 120),
    -- Words (or the SEPA creditor id / mandate reference) a payment booking names; '' = assume the
    -- schedule is paid on time.
    match_text         text NOT NULL DEFAULT '' CHECK (length(match_text) <= 120),
    principal          numeric(14, 2) NOT NULL CHECK (principal > 0),
    currency           char(3) NOT NULL DEFAULT 'EUR' CHECK (currency = 'EUR'),
    -- Nominal yearly rate in percent; NULL = implied by the instalment amount.
    annual_rate        numeric(6, 3) CHECK (annual_rate >= 0 AND annual_rate <= 100),
    installments       smallint NOT NULL CHECK (installments BETWEEN 1 AND 600),
    -- The instalment as agreed; NULL = the annuity of principal, rate and term.
    installment_amount numeric(14, 2) CHECK (installment_amount > 0),
    first_due          date NOT NULL,
    opened_on          date,
    closed_on          date,
    account_id         uuid,
    include_household  boolean NOT NULL DEFAULT false,
    note               text NOT NULL DEFAULT '' CHECK (length(note) <= 500),
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_at         timestamptz NOT NULL DEFAULT now(),
    CHECK (annual_rate IS NOT NULL OR installment_amount IS NOT NULL)
);
SELECT lh_enable_rls('networth_liabilities');
CREATE POLICY networth_liabilities_update_shared ON networth_liabilities FOR UPDATE
    USING (household_id = (SELECT lh_household_id()) AND visibility = 'household')
    WITH CHECK (household_id = (SELECT lh_household_id()) AND visibility = 'household');
CREATE TRIGGER networth_liabilities_touch BEFORE UPDATE ON networth_liabilities FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

-- Savings terms of an own savings account (set by the account's owner, the account's visibility):
-- the current rate, a promo rate's end with the rate after it, a Festgeld maturity. A to-do (tasks
-- port) is due 21 days before the promo ends or the deposit matures.
CREATE TABLE networth_savings_terms (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    account_id   uuid NOT NULL,
    rate         numeric(6, 3) NOT NULL CHECK (rate >= 0 AND rate <= 100),
    promo_until  date,
    follow_rate  numeric(6, 3) CHECK (follow_rate >= 0 AND follow_rate <= 100),
    matures_on   date,
    note         text NOT NULL DEFAULT '' CHECK (length(note) <= 500),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, account_id)
);
SELECT lh_enable_rls('networth_savings_terms');
CREATE TRIGGER networth_savings_terms_touch BEFORE UPDATE ON networth_savings_terms FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

-- Monthly snapshots, written by each member's networth.snapshot job in their own scope:
--   view 'personal' (private): the member's private items + their share of household items;
--   view 'household' (household): household items at 100 % (cash … liabilities, net) plus, apart,
--   the member's own opted-in private items (optin_assets / optin_liabilities).
-- The household total of a month is the freshest row's shared part plus every member's opt-in, so
-- a private account the spouse adds (not opted in) never changes it.
CREATE TABLE networth_snapshots (
    id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id          uuid NOT NULL REFERENCES users (id),
    household_id      uuid NOT NULL REFERENCES households (id),
    visibility        text NOT NULL CHECK (visibility IN ('private', 'household')),
    view              text NOT NULL CHECK (view IN ('personal', 'household')),
    month             date NOT NULL CHECK (extract(day FROM month) = 1),
    as_of             date NOT NULL,
    cash              numeric(14, 2) NOT NULL DEFAULT 0,
    savings           numeric(14, 2) NOT NULL DEFAULT 0,
    broker            numeric(14, 2) NOT NULL DEFAULT 0,
    assets            numeric(14, 2) NOT NULL DEFAULT 0,
    receivables       numeric(14, 2) NOT NULL DEFAULT 0,
    liabilities       numeric(14, 2) NOT NULL DEFAULT 0,
    net               numeric(14, 2) NOT NULL DEFAULT 0,
    optin_assets      numeric(14, 2) NOT NULL DEFAULT 0,
    optin_liabilities numeric(14, 2) NOT NULL DEFAULT 0,
    estimated         boolean NOT NULL DEFAULT false,
    computed_at       timestamptz NOT NULL DEFAULT now(),
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, view, month),
    CHECK ((view = 'personal') = (visibility = 'private')),
    CHECK (view = 'household' OR (optin_assets = 0 AND optin_liabilities = 0))
);
CREATE INDEX networth_snapshots_household_idx ON networth_snapshots (household_id, view, month);
SELECT lh_enable_rls('networth_snapshots');
CREATE TRIGGER networth_snapshots_touch BEFORE UPDATE ON networth_snapshots FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

GRANT SELECT, INSERT, UPDATE, DELETE ON networth_shares, networth_prefs, networth_assets, networth_liabilities,
    networth_savings_terms, networth_snapshots TO lifeholder_app;
GRANT SELECT ON networth_shares, networth_prefs, networth_assets, networth_liabilities, networth_savings_terms,
    networth_snapshots TO lifeholder_backup;

-- +goose Down
DROP TABLE networth_snapshots;
DROP TABLE networth_savings_terms;
DROP TABLE networth_liabilities;
DROP TABLE networth_assets;
DROP TABLE networth_prefs;
DROP TABLE networth_shares;
