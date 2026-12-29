-- A shipment's carrier becomes a shape (ADR 0002 §3, roadmap F5). Which carriers exist is the
-- vocabulary registry's (internal/platform/vocab): shipments registers the nine it knew, a carrier
-- plugin (PostNL, X2) adds its own; the write paths check against it.
-- Expand only: every value the previous release writes still passes, nothing is rewritten.
-- +goose Up
ALTER TABLE shipments
    DROP CONSTRAINT shipments_carrier_check,
    ADD CONSTRAINT shipments_carrier_check CHECK (carrier ~ '^[a-z][a-z0-9_]{0,39}$');

-- +goose Down
-- Restores the closed list; fails while a plugin's carrier is stored, which is the point.
ALTER TABLE shipments
    DROP CONSTRAINT shipments_carrier_check,
    ADD CONSTRAINT shipments_carrier_check CHECK (carrier IN ('dhl', 'deutsche_post', 'hermes', 'dpd', 'gls', 'ups',
        'amazon_logistics', 'fedex', 'other'));
