-- +goose Up
-- The owner's unvested RSU schedule as the share plan lists it (EquatePlus «Upcoming asset
-- availability» CSV, §9.75): one row per vest date. A snapshot: every import replaces the owner's
-- whole schedule. Unvested shares are no holding — the invest page shows them apart, never in its
-- value. Always private (the owner's plan, like the payslips it pays out with); standard RLS.
CREATE TABLE invest_upcoming_vests (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id        uuid NOT NULL REFERENCES users (id),
    household_id    uuid NOT NULL REFERENCES households (id),
    visibility      text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    plan            text NOT NULL DEFAULT '' CHECK (length(plan) <= 100),
    instrument_type text NOT NULL DEFAULT '' CHECK (length(instrument_type) <= 100),
    available_on    date NOT NULL,
    quantity        numeric(20, 8) NOT NULL CHECK (quantity > 0),
    -- The plan's value of the shares when the file was made, in value_currency (NULL: none printed).
    value           numeric(16, 2) CHECK (value >= 0),
    value_currency  char(3) CHECK (value_currency ~ '^[A-Z]{3}$'),
    filename        text NOT NULL DEFAULT '' CHECK (length(filename) <= 255),
    imported_at     timestamptz NOT NULL DEFAULT now(),
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX invest_upcoming_vests_owner_idx ON invest_upcoming_vests (owner_id, available_on);

SELECT lh_enable_rls('invest_upcoming_vests');
CREATE TRIGGER invest_upcoming_vests_touch BEFORE UPDATE ON invest_upcoming_vests FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
GRANT SELECT ON invest_upcoming_vests TO lifeholder_backup;

-- +goose Down
DROP TABLE invest_upcoming_vests;
