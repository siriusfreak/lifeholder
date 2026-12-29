-- Orders and parcels (ARCHITECTURE.md §9.9). A shipment is one tracking number at one carrier;
-- shipment_events is its carrier/mail history. Everything is user data under the standard RLS:
-- private to the person who added it (or whose mail it came from) until they share it.
-- +goose Up
CREATE TABLE orders (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id        uuid NOT NULL REFERENCES users (id),
    household_id    uuid NOT NULL REFERENCES households (id),
    visibility      text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    shop            text NOT NULL CHECK (shop ~ '^[a-z][a-z0-9_]{0,31}$'),
    order_ref       text NOT NULL CHECK (length(order_ref) BETWEEN 1 AND 64),
    items           jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(items) = 'array'),
    total           numeric(14, 2),
    currency        char(3) CHECK (currency ~ '^[A-Z]{3}$'),
    ordered_at      date,
    source          text NOT NULL CHECK (source IN ('manual', 'mail')),
    -- The mail module's email id; no FK because mail rows are strictly private (§9.11) and the
    -- order may be shared: resolving it goes through the mail module, which shows no content.
    source_email_id uuid,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, shop, order_ref)
);

CREATE TABLE shipments (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id        uuid NOT NULL REFERENCES users (id),
    household_id    uuid NOT NULL REFERENCES households (id),
    visibility      text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    carrier         text NOT NULL CHECK (carrier IN
                    ('dhl', 'deutsche_post', 'hermes', 'dpd', 'gls', 'ups', 'amazon_logistics', 'fedex', 'other')),
    tracking_number text NOT NULL CHECK (tracking_number ~ '^[A-Z0-9]{6,40}$'),
    label           text NOT NULL DEFAULT '' CHECK (length(label) <= 120),
    order_id        uuid REFERENCES orders (id) ON DELETE SET NULL,
    status          text NOT NULL DEFAULT 'pending' CHECK (status IN
                    ('pending', 'in_transit', 'out_for_delivery', 'ready_for_pickup', 'delivered', 'exception', 'returned')),
    -- The carrier's own wording of the latest status (its language), shown next to our status.
    status_text     text NOT NULL DEFAULT '' CHECK (length(status_text) <= 500),
    eta_from        timestamptz,
    eta_to          timestamptz,
    pickup_point    text CHECK (length(pickup_point) <= 300),
    last_event_at   timestamptz,
    last_checked_at timestamptz,
    -- When the poller should ask the carrier API next; NULL = not polled (mail-only carrier,
    -- delivered/returned, or older than the polling horizon).
    next_check_at   timestamptz,
    delivered_at    timestamptz,
    source          text NOT NULL CHECK (source IN ('manual', 'mail')),
    source_email_id uuid,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, carrier, tracking_number)
);
CREATE INDEX shipments_household_created_idx ON shipments (household_id, created_at DESC, id DESC);
CREATE INDEX shipments_owner_due_idx ON shipments (owner_id, next_check_at) WHERE next_check_at IS NOT NULL;
CREATE INDEX shipments_order_idx ON shipments (order_id) WHERE order_id IS NOT NULL;

-- Derived from shipments: same owner and visibility as the parcel (SetVisibility changes both in
-- one transaction, §9.1), deleted with it.
CREATE TABLE shipment_events (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    shipment_id  uuid NOT NULL REFERENCES shipments (id) ON DELETE CASCADE,
    occurred_at  timestamptz NOT NULL,
    status       text NOT NULL CHECK (status IN
                 ('pending', 'in_transit', 'out_for_delivery', 'ready_for_pickup', 'delivered', 'exception', 'returned')),
    description  text NOT NULL DEFAULT '' CHECK (length(description) <= 500),
    location     text CHECK (length(location) <= 300),
    source       text NOT NULL CHECK (source IN ('api', 'mail', 'manual')),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (shipment_id, occurred_at, status, description)
);
CREATE INDEX shipment_events_shipment_idx ON shipment_events (shipment_id, occurred_at DESC);

SELECT lh_enable_rls('orders');
SELECT lh_enable_rls('shipments');
SELECT lh_enable_rls('shipment_events');
CREATE TRIGGER orders_touch BEFORE UPDATE ON orders FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
CREATE TRIGGER shipments_touch BEFORE UPDATE ON shipments FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
CREATE TRIGGER shipment_events_touch BEFORE UPDATE ON shipment_events FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

GRANT SELECT ON orders, shipments, shipment_events TO lifeholder_backup;

-- +goose Down
DROP TABLE shipment_events;
DROP TABLE shipments;
DROP TABLE orders;
