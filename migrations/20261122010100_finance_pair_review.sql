-- Pairs confirmed by hand, duplicate bookings and the review queue's rejections.
--
-- finance_tx_pairs.manual: the owner confirmed the pair («possible transfer» in the review queue);
-- the pairing run keeps it and pairs nothing else with its bookings. Kind duplicate: the owner
-- confirmed that a_tx_id is the same booking as b_tx_id imported twice (a statement file and the
-- bank sync, or a pending row and its booked one); a is hidden from every total (transfers.duplicate),
-- b stays. Several redundant copies may point to one kept booking.
--
-- finance_link_rejections: «not a pair» / «not a duplicate» / «not this broker transfer». Private to
-- the person who decided, unless both ends are shared and the person owns one of them: then it is
-- household-visible and binds every member's run (the spouse's run must not pair the two again, and
-- the spouse may not confirm them over the owner's «no»). The pairing run of whoever sees it never
-- pairs the two again and the review queue no longer suggests them. a_id is a booking;
-- b_id a booking or (kind broker) an invest broker_event, which has no FK (another module's table,
-- §9.7).
-- +goose Up
ALTER TABLE finance_tx_pairs ADD COLUMN manual boolean NOT NULL DEFAULT false;
ALTER TABLE finance_tx_pairs DROP CONSTRAINT finance_tx_pairs_kind_check;
ALTER TABLE finance_tx_pairs ADD CONSTRAINT finance_tx_pairs_kind_check
    CHECK (kind IN ('transfer', 'card_settlement', 'wallet_funding', 'wallet_purchase', 'duplicate'));
DROP INDEX finance_tx_pairs_b_idx;
CREATE UNIQUE INDEX finance_tx_pairs_b_idx ON finance_tx_pairs (b_tx_id) WHERE kind NOT IN ('wallet_purchase', 'duplicate');

CREATE TABLE finance_link_rejections (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    kind         text NOT NULL CHECK (kind IN ('pair', 'duplicate', 'broker')),
    a_id         uuid NOT NULL REFERENCES transactions (id) ON DELETE CASCADE,
    b_id         uuid NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    CHECK (a_id <> b_id),
    UNIQUE (owner_id, kind, a_id, b_id)
);
CREATE INDEX finance_link_rejections_household_idx ON finance_link_rejections (household_id);

SELECT lh_enable_rls('finance_link_rejections');
CREATE TRIGGER finance_link_rejections_touch BEFORE UPDATE ON finance_link_rejections
    FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

GRANT SELECT, INSERT, UPDATE, DELETE ON finance_link_rejections TO lifeholder_app;
GRANT SELECT ON finance_link_rejections TO lifeholder_backup;

-- +goose Down
DROP TABLE finance_link_rejections;
-- Rows of the new kind are invisible to the migration role (FORCE ROW LEVEL SECURITY), so the old
-- check comes back NOT VALID, and the b-side index keeps excluding duplicates (rebuilding the
-- narrower one could fail on them; the old code never writes that kind).
ALTER TABLE finance_tx_pairs DROP CONSTRAINT finance_tx_pairs_kind_check;
ALTER TABLE finance_tx_pairs ADD CONSTRAINT finance_tx_pairs_kind_check
    CHECK (kind IN ('transfer', 'card_settlement', 'wallet_funding', 'wallet_purchase')) NOT VALID;
ALTER TABLE finance_tx_pairs DROP COLUMN manual;
