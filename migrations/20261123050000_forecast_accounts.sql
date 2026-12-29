-- Cashflow forecast (roadmap #15, ARCHITECTURE.md §9.22): each member's own settings per bank account
-- and the state of the «мало денег на счёте» to-do. The forecast itself is computed on request from
-- other modules' ports and is not stored. Rows are always private to the member (a threshold says
-- something about how the member thinks about money; the spouse keeps their own). account_id has no
-- FK (accounts is the finance module's table, §9.7); a row of a gone account is ignored.
-- +goose Up
CREATE TABLE forecast_accounts (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    account_id   uuid NOT NULL,
    -- Warn when the projected balance falls below this; NULL = the default (0 € for checking and
    -- savings accounts, no warning for cards, wallets and BNPL).
    low_balance  numeric(14, 2) CHECK (low_balance BETWEEN -1000000 AND 10000000),
    -- The to-do episode: its number (part of the dedupe key, so a new shortfall after a resolved one
    -- gets a new to-do), whether it is open and the day the balance was projected to fall short.
    alert_seq    integer NOT NULL DEFAULT 0 CHECK (alert_seq >= 0),
    alert_open   boolean NOT NULL DEFAULT false,
    alert_on     date,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, account_id)
);
CREATE INDEX forecast_accounts_household_idx ON forecast_accounts (household_id);

SELECT lh_enable_rls('forecast_accounts');
CREATE TRIGGER forecast_accounts_touch BEFORE UPDATE ON forecast_accounts
    FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

GRANT SELECT, INSERT, UPDATE, DELETE ON forecast_accounts TO lifeholder_app;
GRANT SELECT ON forecast_accounts TO lifeholder_backup;

-- +goose Down
DROP TABLE forecast_accounts;
