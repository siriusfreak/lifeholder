-- Stale parcels and real-age polling (ARCHITECTURE.md §9.9). A parcel nobody heard of for long
-- enough is closed as `expired` (terminal: no polling, not in the «on the way» lists, never counted
-- as delivered); closed_reason says why (stale: no news; unknown_number: the carrier never knew
-- it; pickup_expired: it waited at a pickup point past the shop's hold period, set on the
-- `exception` the pickup turns into first). mail_at is the date of the newest mail about the
-- parcel, so the polling horizon and the expire rules count from real news, not from when the
-- mail backfill created the row. unknown_since marks the first «number unknown» answer of a carrier
-- API in a row: after three days polling stops. Closing writes a history entry with source
-- `system`. The new columns are covered by the table-level grants of the app role.
-- +goose Up
ALTER TABLE shipments DROP CONSTRAINT shipments_status_check;
ALTER TABLE shipments ADD CONSTRAINT shipments_status_check CHECK (status IN
    ('pending', 'in_transit', 'out_for_delivery', 'ready_for_pickup', 'delivered', 'exception', 'returned', 'expired'));
ALTER TABLE shipments
    ADD COLUMN mail_at       timestamptz,
    ADD COLUMN unknown_since timestamptz,
    ADD COLUMN closed_reason text CHECK (closed_reason IN ('stale', 'unknown_number', 'pickup_expired'));

ALTER TABLE shipment_events DROP CONSTRAINT shipment_events_status_check;
ALTER TABLE shipment_events ADD CONSTRAINT shipment_events_status_check CHECK (status IN
    ('pending', 'in_transit', 'out_for_delivery', 'ready_for_pickup', 'delivered', 'exception', 'returned', 'expired'));
ALTER TABLE shipment_events DROP CONSTRAINT shipment_events_source_check;
ALTER TABLE shipment_events ADD CONSTRAINT shipment_events_source_check CHECK (source IN ('api', 'mail', 'manual', 'system'));

-- Backfill mail_at from the mail that created the parcel (emails.internal_at; ids only, no content
-- is read). FORCE RLS is lifted for the statement, as in 20261229050000_dunning_stale.sql.
ALTER TABLE shipments NO FORCE ROW LEVEL SECURITY;
ALTER TABLE emails NO FORCE ROW LEVEL SECURITY;
UPDATE shipments s SET mail_at = e.internal_at FROM emails e WHERE e.id = s.source_email_id AND s.mail_at IS NULL;
ALTER TABLE emails FORCE ROW LEVEL SECURITY;
ALTER TABLE shipments FORCE ROW LEVEL SECURITY;

-- +goose Down
ALTER TABLE shipments NO FORCE ROW LEVEL SECURITY;
ALTER TABLE shipment_events NO FORCE ROW LEVEL SECURITY;
DELETE FROM shipment_events WHERE status = 'expired' OR source = 'system';
UPDATE shipments SET status = 'pending' WHERE status = 'expired';
ALTER TABLE shipment_events FORCE ROW LEVEL SECURITY;
ALTER TABLE shipments FORCE ROW LEVEL SECURITY;
ALTER TABLE shipment_events DROP CONSTRAINT shipment_events_source_check;
ALTER TABLE shipment_events ADD CONSTRAINT shipment_events_source_check CHECK (source IN ('api', 'mail', 'manual'));
ALTER TABLE shipment_events DROP CONSTRAINT shipment_events_status_check;
ALTER TABLE shipment_events ADD CONSTRAINT shipment_events_status_check CHECK (status IN
    ('pending', 'in_transit', 'out_for_delivery', 'ready_for_pickup', 'delivered', 'exception', 'returned'));
ALTER TABLE shipments DROP COLUMN closed_reason, DROP COLUMN unknown_since, DROP COLUMN mail_at;
ALTER TABLE shipments DROP CONSTRAINT shipments_status_check;
ALTER TABLE shipments ADD CONSTRAINT shipments_status_check CHECK (status IN
    ('pending', 'in_transit', 'out_for_delivery', 'ready_for_pickup', 'delivered', 'exception', 'returned'));
