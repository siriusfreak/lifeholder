-- Order → delivery → return/refund → warranty (roadmap #14, G5 + F6; ARCHITECTURE.md §9.21).
--
-- orders gains what the «Гарантии» list needs: the mail order extraction it came from (several mails
-- of one order collapse into one row by order number), the shop's name as the mail spells it, the
-- invoice PDF, a delivery day the owner sets by hand, a manufacturer's Garantie (stated in the mail
-- or entered) and «not a warranty item». Orders from mail stay private (§9.11) unless the owner
-- shares a parcel of theirs.
--
-- purchase_returns is one return per order (or per return mail when no order is known): started
-- (return label, drop-off, carrier status returned), refund announced by the shop's mail, refunded
-- (the bank or PayPal credit found, or the owner said so) or dismissed. Everything in it is
-- inferred from the owner's mail and bookings, so it is always private (CHECK), like the
-- evidence_links order → transaction (role refund) the run writes. refund_tx_id has no FK
-- (transactions is the finance module's table, §9.7).
-- +goose Up
ALTER TABLE orders
    ADD COLUMN extraction_id      uuid,
    ADD COLUMN merchant           text NOT NULL DEFAULT '' CHECK (length(merchant) <= 200),
    ADD COLUMN document_id        uuid REFERENCES documents (id) ON DELETE SET NULL,
    ADD COLUMN delivered_on_manual date,
    ADD COLUMN garantie_months    smallint CHECK (garantie_months BETWEEN 1 AND 240),
    ADD COLUMN garantie_source    text CHECK (garantie_source IN ('mail', 'manual')),
    ADD COLUMN warranty_hidden    boolean NOT NULL DEFAULT false,
    ADD CONSTRAINT orders_garantie_source_chk CHECK ((garantie_months IS NULL) = (garantie_source IS NULL));
CREATE UNIQUE INDEX orders_extraction_idx ON orders (owner_id, extraction_id) WHERE extraction_id IS NOT NULL;
CREATE INDEX orders_owner_ref_idx ON orders (owner_id, order_ref);

CREATE TABLE purchase_returns (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id        uuid NOT NULL REFERENCES users (id),
    household_id    uuid NOT NULL REFERENCES households (id),
    visibility      text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    -- 'order:<id>', 'email:<id>' (a return mail no order matched), 'shipment:<id>', 'manual:<id>'.
    key             text NOT NULL CHECK (length(key) BETWEEN 1 AND 100),
    order_id        uuid REFERENCES orders (id) ON DELETE CASCADE,
    shipment_id     uuid REFERENCES shipments (id) ON DELETE SET NULL,
    merchant        text NOT NULL DEFAULT '' CHECK (length(merchant) <= 200),
    order_ref       text NOT NULL DEFAULT '' CHECK (length(order_ref) <= 64),
    item            text NOT NULL DEFAULT '' CHECK (length(item) <= 300),
    expected_amount numeric(14, 2) CHECK (expected_amount > 0),
    currency        char(3) NOT NULL DEFAULT 'EUR' CHECK (currency ~ '^[A-Z]{3}$'),
    started_on      date NOT NULL,
    source          text NOT NULL CHECK (source IN ('mail', 'shipment', 'manual')),
    start_email_id  uuid,
    refund_email_id uuid,
    refund_announced_on date,
    refund_tx_id    uuid,
    refund_amount   numeric(14, 2),
    refunded_on     date,
    status          text NOT NULL DEFAULT 'awaiting' CHECK (status IN ('awaiting', 'announced', 'refunded', 'dismissed')),
    -- The owner decided (linked a credit, said it was refunded or dismissed it): runs keep the row.
    manual          boolean NOT NULL DEFAULT false,
    -- The «возврат денег не пришёл» episode (part of the to-do's dedupe key) and whether it is open.
    task_seq        integer NOT NULL DEFAULT 0 CHECK (task_seq >= 0),
    task_open       boolean NOT NULL DEFAULT false,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, key),
    CHECK (status <> 'refunded' OR refunded_on IS NOT NULL)
);
CREATE INDEX purchase_returns_order_idx ON purchase_returns (order_id) WHERE order_id IS NOT NULL;

SELECT lh_enable_rls('purchase_returns');
CREATE TRIGGER purchase_returns_touch BEFORE UPDATE ON purchase_returns FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
GRANT SELECT ON purchase_returns TO lifeholder_backup;

-- +goose Down
DROP TABLE purchase_returns;
DROP INDEX orders_owner_ref_idx;
DROP INDEX orders_extraction_idx;
ALTER TABLE orders
    DROP CONSTRAINT orders_garantie_source_chk,
    DROP COLUMN warranty_hidden,
    DROP COLUMN garantie_source,
    DROP COLUMN garantie_months,
    DROP COLUMN delivered_on_manual,
    DROP COLUMN document_id,
    DROP COLUMN merchant,
    DROP COLUMN extraction_id;
