-- Fee audit («Комиссии», ARCHITECTURE.md §9.46): what the household paid in fees over the last 12 months,
-- found by a per-member run in the member's scope from their own bank bookings (finance/port.FeeBookings),
-- broker events (invest/port.FeeReader), dunning letters (dunning, private) and subscriptions (price rises,
-- Ratenzuschlag of insurances paid in instalments). Every row has the visibility of its source: a fee on a
-- shared account is household, a dunning letter's fees are private (§9.42), a private account's fees are
-- private. source_id points at other modules' rows without an FK (§9.7; the run prunes rows whose
-- source is gone).
-- +goose Up
CREATE TABLE fee_items (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id      uuid NOT NULL REFERENCES users (id),
    household_id  uuid NOT NULL REFERENCES households (id),
    visibility    text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    kind          text NOT NULL CHECK (kind IN ('account', 'card', 'fx', 'fx_markup', 'atm', 'payment', 'return_debit',
                                              'dunning', 'broker', 'price_rise', 'instalment', 'other')),
    source_kind   text NOT NULL CHECK (source_kind IN ('transaction', 'broker_event', 'dunning_letter', 'subscription')),
    source_id     uuid NOT NULL,
    -- The account the fee belongs to: account:<id> | broker:<id> | subscription:<id> | dunning.
    account_key   text NOT NULL CHECK (account_key ~ '^(account|broker|subscription):[0-9a-f-]{36}$|^dunning$'),
    account_label text NOT NULL DEFAULT '' CHECK (length(account_label) <= 200),
    -- Who was paid (the booking's name, the creditor, the subscription).
    counterparty  text NOT NULL DEFAULT '' CHECK (length(counterparty) <= 200),
    booked_on     date NOT NULL,
    -- The fee in EUR (positive).
    amount        numeric(14, 2) NOT NULL CHECK (amount > 0),
    -- estimated: a computed figure (price rise since the change, Ratenzuschlag at a typical rate);
    -- claimed: asked for by a dunning letter not (yet) paid.
    estimated     boolean NOT NULL DEFAULT false,
    claimed       boolean NOT NULL DEFAULT false,
    -- How it was found: keyword, category, embedded (inside a larger booking), ecb (FX markup), letter, …
    detail        text NOT NULL DEFAULT '' CHECK (detail ~ '^[a-z_]{0,40}$'),
    -- FX markup: the foreign amount, the bank's rate (if printed) and the ECB reference rate of the value day.
    fx_currency   char(3) CHECK (fx_currency ~ '^[A-Z]{3}$'),
    fx_amount     numeric(14, 2),
    fx_bank_rate  numeric(20, 10),
    fx_ecb_rate   numeric(20, 10),
    fx_ecb_day    date,
    -- A member marked it «not a fee»: the run keeps the mark and the totals leave it out.
    dismissed     boolean NOT NULL DEFAULT false,
    seen_at       timestamptz NOT NULL DEFAULT now(),
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, source_kind, source_id, kind),
    CHECK ((fx_currency IS NULL) = (fx_amount IS NULL)),
    CHECK (source_kind <> 'dunning_letter' OR visibility = 'private')
);
CREATE INDEX fee_items_owner_day_idx ON fee_items (owner_id, booked_on);
CREATE INDEX fee_items_household_day_idx ON fee_items (household_id, booked_on) WHERE visibility = 'household';
SELECT lh_enable_rls('fee_items');
-- Either member may mark a shared fee «not a fee» (the service changes only `dismissed`).
CREATE POLICY fee_items_update_shared ON fee_items FOR UPDATE
    USING (household_id = (SELECT lh_household_id()) AND visibility = 'household')
    WITH CHECK (household_id = (SELECT lh_household_id()) AND visibility = 'household');
CREATE TRIGGER fee_items_touch BEFORE UPDATE ON fee_items FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

-- «Что сделать»: one hint per code and account the run derived from the owner's items, with the
-- yearly saving and the to-do it opened (the top hints get one through the tasks port).
CREATE TABLE fee_hints (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id      uuid NOT NULL REFERENCES users (id),
    household_id  uuid NOT NULL REFERENCES households (id),
    visibility    text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    code          text NOT NULL CHECK (code IN ('free_account', 'card_fee', 'fx_card', 'paypal_fx', 'atm', 'payment',
                                              'return_debit', 'dunning', 'broker', 'price_rise', 'pay_yearly')),
    account_key   text NOT NULL CHECK (account_key ~ '^(account|broker|subscription):[0-9a-f-]{36}$|^dunning$'),
    account_label text NOT NULL DEFAULT '' CHECK (length(account_label) <= 200),
    -- What the fees of the window add up to / what acting on the hint would save a year (EUR).
    paid          numeric(14, 2) NOT NULL DEFAULT 0 CHECK (paid >= 0),
    saving        numeric(14, 2) NOT NULL DEFAULT 0 CHECK (saving >= 0),
    count         integer NOT NULL DEFAULT 0 CHECK (count >= 0),
    -- An alternative the household already has (the card abroad without markup): account:<id> and its label.
    alt_key       text NOT NULL DEFAULT '' CHECK (alt_key ~ '^(account:[0-9a-f-]{36})?$'),
    alt_label     text NOT NULL DEFAULT '' CHECK (length(alt_label) <= 200),
    dismissed     boolean NOT NULL DEFAULT false,
    -- The to-do the run opened for it ('' = none).
    task_key      text NOT NULL DEFAULT '' CHECK (length(task_key) <= 200),
    seen_at       timestamptz NOT NULL DEFAULT now(),
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, code, account_key),
    CHECK (code <> 'dunning' OR visibility = 'private')
);
SELECT lh_enable_rls('fee_hints');
CREATE POLICY fee_hints_update_shared ON fee_hints FOR UPDATE
    USING (household_id = (SELECT lh_household_id()) AND visibility = 'household')
    WITH CHECK (household_id = (SELECT lh_household_id()) AND visibility = 'household');
CREATE TRIGGER fee_hints_touch BEFORE UPDATE ON fee_hints FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

GRANT SELECT, INSERT, UPDATE, DELETE ON fee_items, fee_hints TO lifeholder_app;
GRANT SELECT ON fee_items, fee_hints TO lifeholder_backup;

-- +goose Down
DROP TABLE fee_hints;
DROP TABLE fee_items;
