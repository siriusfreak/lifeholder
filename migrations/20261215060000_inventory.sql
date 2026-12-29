-- Home inventory and the Hausrat sum check (backlog item 12, ARCHITECTURE.md §9.33).
--
-- inventory_items: one thing in the flat (or a set of identical things, quantity). Created by hand or
-- taken over from the tax purchase register (a purchase line), a shipments order or a receipt
-- document; source_key ('tax_line:<id>', 'order:<id>', 'document:<id>') keeps one item per source in
-- the household (the import skips a source that is already in, whoever took it over). source_id
-- and order_id point at other modules' rows without an FK (§9.7). An item has the visibility of its
-- purchase: household when the purchase is (paid from a shared account, nothing private in it),
-- private otherwise; a manual item defaults to household. Household items are co-edited by both
-- spouses (extra UPDATE policy); visibility and delete stay the owner's (lh_guard_owner, default
-- DELETE policy). replacement_value is the Neuwert (what it costs to buy again, no depreciation;
-- NULL = the purchase price). warranty_until/garantie_until come from the shipments order
-- (warranty_source = 'order') or the person ('manual').
--
-- inventory_attachments: photos, receipts and manuals as documents (documents module) linked to an
-- item. Household only while both the item and the document are (the documents' Derived hook keeps
-- it in step).
--
-- inventory_hausrat: one row per household (CHECK household): the Versicherungssumme, the living
-- area (m²) for the 650 €/m² Unterversicherungsverzicht rule, whether the policy has the Verzicht,
-- the valuables cap (Wertsachen, % of the sum) and the policy it belongs to (subscription / tax
-- insurance id, no FK). Both spouses edit it. task_open/task_key: the household to-do episode.
--
-- inventory_private_totals: a member's opt-in to count their private items in the household check
-- as amounts only (count and sums, never an item); the row exists only while they opt in.
-- +goose Up
CREATE TABLE inventory_items (
    id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id          uuid NOT NULL REFERENCES users (id),
    household_id      uuid NOT NULL REFERENCES households (id),
    visibility        text NOT NULL DEFAULT 'household' CHECK (visibility IN ('private', 'household')),
    name              text NOT NULL CHECK (length(name) BETWEEN 1 AND 200),
    room              text NOT NULL DEFAULT '' CHECK (length(room) <= 60),
    category          text NOT NULL DEFAULT 'other' CHECK (category IN ('electronics', 'computer', 'phone', 'appliance',
                          'kitchen', 'furniture', 'textiles', 'clothing', 'jewellery', 'watch', 'art', 'bike', 'sports',
                          'tools', 'media', 'music', 'baby', 'other')),
    -- Wertsache (jewellery, watches, art, collections, cash): counts toward the valuables cap.
    valuable          boolean NOT NULL DEFAULT false,
    quantity          int NOT NULL DEFAULT 1 CHECK (quantity BETWEEN 1 AND 999),
    merchant          text NOT NULL DEFAULT '' CHECK (length(merchant) <= 200),
    brand             text NOT NULL DEFAULT '' CHECK (length(brand) <= 100),
    model             text NOT NULL DEFAULT '' CHECK (length(model) <= 100),
    serial_no         text NOT NULL DEFAULT '' CHECK (length(serial_no) <= 100),
    purchased_on      date,
    -- Per piece, EUR.
    purchase_price    numeric(14, 2) CHECK (purchase_price >= 0),
    replacement_value numeric(14, 2) CHECK (replacement_value >= 0),
    warranty_until    date,
    garantie_until    date,
    warranty_source   text CHECK (warranty_source IN ('order', 'manual')),
    notes             text NOT NULL DEFAULT '' CHECK (length(notes) <= 2000),
    source_kind       text NOT NULL DEFAULT 'manual' CHECK (source_kind IN ('manual', 'tax_line', 'order', 'document')),
    source_id         uuid,
    source_key        text CHECK (source_key ~ '^(tax_line|order|document):[0-9a-f-]{36}$'),
    order_id          uuid,
    -- The order's mail (a mail extraction id, as the register purchase's members carry it): the
    -- order's owner records it, so a register purchase built later around that order is not offered
    -- again to either spouse (the spouse's order list has no mail ids).
    order_mail_id     uuid,
    -- The order went back (in part) after the import: the daily check sets it from the order owner's
    -- returns, the person then marks the item gone or corrects its price.
    order_returned    boolean NOT NULL DEFAULT false,
    -- Sold, given away, broken: kept for the record, left out of the sums.
    disposed_on       date,
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now(),
    CHECK ((source_kind = 'manual') = (source_key IS NULL)),
    -- No dates without a source; 'manual' may be empty (the person cleared the order's dates).
    CHECK (warranty_source IS NOT NULL OR (warranty_until IS NULL AND garantie_until IS NULL))
);
CREATE UNIQUE INDEX inventory_items_source_idx ON inventory_items (household_id, source_key) WHERE source_key IS NOT NULL;
CREATE INDEX inventory_items_household_idx ON inventory_items (household_id, room);
SELECT lh_enable_rls('inventory_items');
CREATE TRIGGER inventory_items_touch BEFORE UPDATE ON inventory_items FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
CREATE POLICY inventory_items_update_household ON inventory_items FOR UPDATE
    USING (visibility = 'household' AND household_id = (SELECT lh_household_id()) AND (SELECT lh_user_id()) IS NOT NULL)
    WITH CHECK (visibility = 'household' AND household_id = (SELECT lh_household_id()));

CREATE TABLE inventory_attachments (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    item_id      uuid NOT NULL REFERENCES inventory_items (id) ON DELETE CASCADE,
    document_id  uuid NOT NULL REFERENCES documents (id) ON DELETE CASCADE,
    role         text NOT NULL CHECK (role IN ('photo', 'receipt', 'manual', 'other')),
    -- Linked by the import from the item's source (not by a person).
    auto         boolean NOT NULL DEFAULT false,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, item_id, document_id)
);
CREATE INDEX inventory_attachments_item_idx ON inventory_attachments (item_id);
CREATE INDEX inventory_attachments_document_idx ON inventory_attachments (document_id);
SELECT lh_enable_rls('inventory_attachments');
CREATE TRIGGER inventory_attachments_touch BEFORE UPDATE ON inventory_attachments FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

CREATE TABLE inventory_hausrat (
    id                 uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id           uuid NOT NULL REFERENCES users (id),
    household_id       uuid NOT NULL REFERENCES households (id),
    visibility         text NOT NULL DEFAULT 'household' CHECK (visibility = 'household'),
    insured_sum        numeric(14, 2) CHECK (insured_sum > 0),
    sum_document_id    uuid REFERENCES documents (id) ON DELETE SET NULL,
    living_area_m2     numeric(6, 1) CHECK (living_area_m2 BETWEEN 5 AND 2000),
    area_document_id   uuid REFERENCES documents (id) ON DELETE SET NULL,
    per_m2             numeric(8, 2) NOT NULL DEFAULT 650 CHECK (per_m2 BETWEEN 100 AND 5000),
    verzicht           boolean NOT NULL DEFAULT false,
    valuables_cap_pct  numeric(5, 2) NOT NULL DEFAULT 20 CHECK (valuables_cap_pct BETWEEN 1 AND 100),
    contract_id        uuid,
    insurance_id       uuid,
    -- The open household to-do («Hausrat: Versicherungssumme prüfen»): its dedupe key, owned by owner_id.
    task_key           text CHECK (length(task_key) <= 200),
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_at         timestamptz NOT NULL DEFAULT now(),
    UNIQUE (household_id)
);
SELECT lh_enable_rls('inventory_hausrat');
CREATE TRIGGER inventory_hausrat_touch BEFORE UPDATE ON inventory_hausrat FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
CREATE POLICY inventory_hausrat_update_household ON inventory_hausrat FOR UPDATE
    USING (visibility = 'household' AND household_id = (SELECT lh_household_id()) AND (SELECT lh_user_id()) IS NOT NULL)
    WITH CHECK (visibility = 'household' AND household_id = (SELECT lh_household_id()));

CREATE TABLE inventory_private_totals (
    id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id          uuid NOT NULL REFERENCES users (id),
    household_id      uuid NOT NULL REFERENCES households (id),
    visibility        text NOT NULL DEFAULT 'household' CHECK (visibility = 'household'),
    items             int NOT NULL DEFAULT 0 CHECK (items >= 0),
    replacement_total numeric(14, 2) NOT NULL DEFAULT 0 CHECK (replacement_total >= 0),
    valuables_total   numeric(14, 2) NOT NULL DEFAULT 0 CHECK (valuables_total >= 0),
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id)
);
SELECT lh_enable_rls('inventory_private_totals');
CREATE TRIGGER inventory_private_totals_touch BEFORE UPDATE ON inventory_private_totals FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

GRANT SELECT, INSERT, UPDATE, DELETE ON inventory_items, inventory_attachments, inventory_hausrat, inventory_private_totals
    TO lifeholder_app;
GRANT SELECT ON inventory_items, inventory_attachments, inventory_hausrat, inventory_private_totals TO lifeholder_backup;

-- +goose Down
DROP TABLE inventory_private_totals;
DROP TABLE inventory_hausrat;
DROP TABLE inventory_attachments;
DROP TABLE inventory_items;
