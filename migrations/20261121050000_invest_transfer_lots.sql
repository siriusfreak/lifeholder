-- Acquisition lots of an incoming depot transfer (Depotübertrag from another broker).
--
-- A transfer_in event (booked by IBKR reconciliation, or entered by hand) says when the units
-- arrived in this depot. Its lots say when and at what cost they were originally bought: the
-- ledger then treats each lot as acquired on acquired_on at cost_eur (FIFO by original acquisition
-- date, §20 (4) S. 7 EStG; holding period; cost basis of later sales). cost_known = false is an
-- explicit "unknown cost" remainder: a later sale of those units gets no invented gain, only the
-- warning missing_cost:<ISIN>.
--
-- Lots are user data: a sync never writes them, and a transfer with lots is no longer one of the
-- reconciler's own corrections (it counts as explaining the position but is never dropped). The
-- foreign key is NO ACTION on purpose: deleting an event that still has lots fails, so nothing but
-- the owner's explicit "delete lots" removes them (deleting the whole account removes both).
--
-- Visibility mirrors the transfer event (the account's); the account's SetVisibility changes it in
-- the same transaction (§9.1). Standard RLS: the spouse sees lots only of a shared account.
-- +goose Up
CREATE TABLE broker_transfer_lots (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id       uuid NOT NULL REFERENCES users (id),
    household_id   uuid NOT NULL REFERENCES households (id),
    visibility     text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    account_id     uuid NOT NULL REFERENCES broker_accounts (id) ON DELETE CASCADE,
    event_id       uuid NOT NULL REFERENCES broker_events (id),
    -- Order in the user's list (also the tie-break of lots bought on the same day).
    position       integer NOT NULL CHECK (position BETWEEN 0 AND 999),
    acquired_on    date NOT NULL,
    quantity       numeric(20, 8) NOT NULL CHECK (quantity > 0),
    cost_known     boolean NOT NULL DEFAULT true,
    -- As entered: the price per unit or the total (excl. fees) in currency, the fees in currency,
    -- and the rate to EUR (EUR per unit of currency, like broker_events.fx_rate).
    currency       char(3) NOT NULL DEFAULT 'EUR' CHECK (currency ~ '^[A-Z]{3}$'),
    price          numeric(20, 8) CHECK (price > 0),
    total          numeric(16, 2) CHECK (total > 0),
    fees           numeric(14, 2) NOT NULL DEFAULT 0 CHECK (fees >= 0),
    fx_rate        numeric(20, 10) NOT NULL DEFAULT 1 CHECK (fx_rate > 0),
    -- Anschaffungskosten in EUR incl. fees; NULL when unknown.
    cost_eur       numeric(16, 2) CHECK (cost_eur >= 0),
    note           text NOT NULL DEFAULT '' CHECK (length(note) <= 200),
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (event_id, position),
    CHECK (cost_known = (cost_eur IS NOT NULL)),
    CHECK (cost_known OR (price IS NULL AND total IS NULL AND fees = 0))
);
CREATE INDEX broker_transfer_lots_account_idx ON broker_transfer_lots (account_id, event_id, position);

SELECT lh_enable_rls('broker_transfer_lots');
CREATE TRIGGER broker_transfer_lots_touch BEFORE UPDATE ON broker_transfer_lots FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
GRANT SELECT ON broker_transfer_lots TO lifeholder_backup;

-- Units of a position whose cost the owner marked unknown: cost_eur covers only the others, so the
-- UI shows no gain for such a position and a value at cost is flagged as understated.
ALTER TABLE positions ADD COLUMN unknown_cost_qty numeric(20, 8) NOT NULL DEFAULT 0 CHECK (unknown_cost_qty >= 0);

-- +goose Down
ALTER TABLE positions DROP COLUMN unknown_cost_qty;
DROP TABLE broker_transfer_lots;
