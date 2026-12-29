-- Split a booking by line items (ARCHITECTURE.md §9.47): one bank payment, several parts with their own
-- category, tax tag and optionally the member whose spending a part is. The booking stays one payment;
-- the parts replace its category wherever spending is counted (Money totals, budgets, review/Sankey,
-- forecast, tax purchase register), so nothing counts twice.
--
-- finance_tx_splits is the head (one per booking): who wrote it and what the booking's category was
-- before (undo restores it). finance_tx_split_parts are the parts; both carry the booking's owner and
-- visibility (a shared booking's split is shared: both members' totals must agree) and are co-owned
-- like the category of a shared booking: either member writes or removes them. finance_tx_split_labels
-- hold what a part is («Druckerpapier», «Hafermilch») and which receipt it came from: owned by whoever
-- wrote them, private by default — line items of the owner's private mail never reach the spouse
-- (§9.11) — and household only when that person shares the item names. A part's label goes with the
-- part (FK cascade): replacing the split drops the old labels.
--
-- transactions.category_source gets split: the booking's category is its largest part's, set by a
-- person; rules, the review queue and the stories run leave it alone.
-- +goose Up
CREATE TABLE finance_tx_splits (
    id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id          uuid NOT NULL REFERENCES users (id),
    household_id      uuid NOT NULL REFERENCES households (id),
    visibility        text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    tx_id             uuid NOT NULL UNIQUE REFERENCES transactions (id) ON DELETE CASCADE,
    created_by        uuid NOT NULL REFERENCES users (id),
    -- The booking's categorisation before the split (undo puts it back).
    prev_category     text CHECK (prev_category ~ '^[a-z_]+(\.[a-z_]+)?$'),
    prev_source       text CHECK (length(prev_source) <= 20),
    prev_confidence   numeric(4, 3),
    prev_tax_tag      text CHECK (length(prev_tax_tag) <= 40),
    prev_tax_manual   boolean NOT NULL DEFAULT false,
    prev_review       boolean NOT NULL DEFAULT false,
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE finance_tx_split_parts (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    split_id     uuid NOT NULL REFERENCES finance_tx_splits (id) ON DELETE CASCADE,
    tx_id        uuid NOT NULL REFERENCES transactions (id) ON DELETE CASCADE,
    position     smallint NOT NULL CHECK (position BETWEEN 0 AND 99),
    category_key text NOT NULL CHECK (category_key ~ '^[a-z_]+(\.[a-z_]+)?$'),
    -- Signed like the booking (payments negative); the parts sum to the booking's amount.
    amount       numeric(14, 2) NOT NULL CHECK (amount <> 0),
    tax_tag      text CHECK (tax_tag IN ('werbungskosten', 'vorsorge', 'spende', 'kirchensteuer', 'kinderbetreuung',
                                         'haushaltsnah_35a', 'handwerker_35a', 'krankheitskosten', 'kapital')),
    -- Whose spending the part is (NULL: the household's / the booking owner's).
    person_id    uuid REFERENCES users (id),
    -- The part is what the receipt's lines do not explain (discounts, deposit, shipping, rounding).
    remainder    boolean NOT NULL DEFAULT false,
    -- The part has an item name (finance_tx_split_labels): the other member then knows a name exists
    -- that they may not see, never the name itself.
    labelled     boolean NOT NULL DEFAULT false,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tx_id, position)
);
CREATE INDEX finance_tx_split_parts_split_idx ON finance_tx_split_parts (split_id);

CREATE TABLE finance_tx_split_labels (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    part_id      uuid NOT NULL UNIQUE REFERENCES finance_tx_split_parts (id) ON DELETE CASCADE,
    tx_id        uuid NOT NULL REFERENCES transactions (id) ON DELETE CASCADE,
    label        text NOT NULL CHECK (length(label) BETWEEN 1 AND 200),
    -- The receipt the part was taken from: a mail extraction or a document (no FK, §9.7), and its line.
    source       text NOT NULL DEFAULT 'manual' CHECK (source IN ('manual', 'mail', 'document')),
    source_id    uuid,
    item_index   smallint CHECK (item_index BETWEEN 0 AND 999),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    CHECK ((source = 'manual') = (source_id IS NULL))
);
CREATE INDEX finance_tx_split_labels_tx_idx ON finance_tx_split_labels (tx_id);

SELECT lh_enable_rls('finance_tx_splits');
SELECT lh_enable_rls('finance_tx_split_parts');
SELECT lh_enable_rls('finance_tx_split_labels');

-- Writes (§9.1, co-owned exceptions): a split row always carries its booking's owner and visibility,
-- and may be written only for a booking the writer sees (their own, or a shared one): the generated
-- INSERT policy is replaced by one that checks the booking under the writer's RLS. Either member
-- changes or removes the split of a shared booking. A part never moves to another booking (trigger).
-- An item name belongs to its writer and names a part the writer sees; it is household only on a
-- shared part.
DROP POLICY finance_tx_splits_insert ON finance_tx_splits;
DROP POLICY finance_tx_split_parts_insert ON finance_tx_split_parts;
DROP POLICY finance_tx_split_labels_insert ON finance_tx_split_labels;
-- +goose StatementBegin
DO $$
DECLARE
    t text;
BEGIN
    FOREACH t IN ARRAY ARRAY['finance_tx_splits', 'finance_tx_split_parts'] LOOP
        EXECUTE format($p$CREATE POLICY %I ON %I FOR INSERT
            WITH CHECK (household_id = (SELECT lh_household_id())
                AND EXISTS (SELECT 1 FROM transactions x WHERE x.id = tx_id AND x.owner_id = %I.owner_id
                    AND x.household_id = %I.household_id AND x.visibility = %I.visibility))$p$,
            t || '_insert_booking', t, t, t, t);
        EXECUTE format($p$CREATE POLICY %I ON %I FOR UPDATE
            USING (household_id = (SELECT lh_household_id()) AND visibility = 'household')
            WITH CHECK (household_id = (SELECT lh_household_id()) AND visibility = 'household')$p$, t || '_update_shared', t);
        EXECUTE format($p$CREATE POLICY %I ON %I FOR DELETE
            USING (household_id = (SELECT lh_household_id()) AND visibility = 'household')$p$, t || '_delete_shared', t);
    END LOOP;
END
$$;
-- +goose StatementEnd
CREATE POLICY finance_tx_split_labels_insert_part ON finance_tx_split_labels FOR INSERT
    WITH CHECK (owner_id = (SELECT lh_user_id()) AND household_id = (SELECT lh_household_id())
        AND EXISTS (SELECT 1 FROM finance_tx_split_parts p WHERE p.id = part_id AND p.tx_id = finance_tx_split_labels.tx_id
            AND (finance_tx_split_labels.visibility = 'private' OR p.visibility = 'household')));

-- +goose StatementBegin
CREATE FUNCTION finance_tx_split_pin() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF NEW.tx_id IS DISTINCT FROM OLD.tx_id
        OR to_jsonb(NEW) -> 'split_id' IS DISTINCT FROM to_jsonb(OLD) -> 'split_id' THEN
        RAISE EXCEPTION 'a split row stays with its booking' USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER finance_tx_splits_pin BEFORE UPDATE ON finance_tx_splits
    FOR EACH ROW EXECUTE FUNCTION finance_tx_split_pin();
CREATE TRIGGER finance_tx_split_parts_pin BEFORE UPDATE ON finance_tx_split_parts
    FOR EACH ROW EXECUTE FUNCTION finance_tx_split_pin();

CREATE TRIGGER finance_tx_splits_touch BEFORE UPDATE ON finance_tx_splits
    FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
CREATE TRIGGER finance_tx_split_parts_touch BEFORE UPDATE ON finance_tx_split_parts
    FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
CREATE TRIGGER finance_tx_split_labels_touch BEFORE UPDATE ON finance_tx_split_labels
    FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
GRANT SELECT, INSERT, UPDATE, DELETE ON finance_tx_splits, finance_tx_split_parts, finance_tx_split_labels TO lifeholder_app;
GRANT SELECT ON finance_tx_splits, finance_tx_split_parts, finance_tx_split_labels TO lifeholder_backup;

ALTER TABLE transactions DROP CONSTRAINT transactions_category_source_check;
ALTER TABLE transactions ADD CONSTRAINT transactions_category_source_check
    CHECK (category_source IN ('rule', 'merchant', 'user_rule', 'knn', 'llm', 'user', 'pair', 'story', 'split'));

-- +goose Down
-- Split bookings are invisible to the migration role (FORCE ROW LEVEL SECURITY): lift it for the
-- moment to give them back a category the old code knows (the largest part's, set by hand), then
-- restore the old check.
ALTER TABLE transactions NO FORCE ROW LEVEL SECURITY;
UPDATE transactions SET category_source = 'user' WHERE category_source = 'split';
ALTER TABLE transactions FORCE ROW LEVEL SECURITY;
ALTER TABLE transactions DROP CONSTRAINT transactions_category_source_check;
ALTER TABLE transactions ADD CONSTRAINT transactions_category_source_check
    CHECK (category_source IN ('rule', 'merchant', 'user_rule', 'knn', 'llm', 'user', 'pair', 'story'));
DROP TABLE finance_tx_split_labels;
DROP TABLE finance_tx_split_parts;
DROP TABLE finance_tx_splits;
DROP FUNCTION finance_tx_split_pin();
