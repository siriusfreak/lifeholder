-- tax_items for the purchase and insurance registers.
--
-- purchase_line_id / asset_id / insurance_id: the register row an item came from (an AfA asset
-- yields one item per year and takes them along when it is deleted).
-- kz: the Kennzahl of the person-A column or H line, read together with the item's form (from the
-- category): Kz numbers repeat across Anlagen, so (form, kz) is the key, never kz alone.
-- adjustment: a correction item (e.g. a Beitragsrückerstattung) that may be negative.
-- dedupe_key: "transaction:<uuid>", "extraction:<uuid>" or "document:<uuid>" of the payment behind
-- the item, with "#<line_no>" for line-level items. One payment counts once per category family
-- (wk, sa, vors, 35a); the index guards household rows only (a global one would let a spouse probe
-- private items), the service checks private and mixed cases in the caller's scope.
--
-- New Vorsorge categories: Basis PKV/PPV, self-paid voluntary GKV/PV, the KV refund, Zusatz KV/PV,
-- BU and pre-2005 capital/pension policies. vors.versicherung now means Kz 502.
-- tax_findings.form gains 'AV' (Anlage AV, info findings only).
-- +goose Up
ALTER TABLE tax_items
    ADD COLUMN purchase_line_id uuid REFERENCES tax_purchase_lines (id) ON DELETE SET NULL,
    ADD COLUMN asset_id uuid REFERENCES tax_assets (id) ON DELETE CASCADE,
    ADD COLUMN insurance_id uuid REFERENCES tax_insurances (id) ON DELETE SET NULL,
    ADD COLUMN kz text CONSTRAINT tax_items_kz_check CHECK (kz ~ '^[0-9]{3}$'),
    ADD COLUMN adjustment boolean NOT NULL DEFAULT false,
    ADD COLUMN dedupe_key text CONSTRAINT tax_items_dedupe_key_check CHECK (length(dedupe_key) <= 200),
    ADD COLUMN family text GENERATED ALWAYS AS (split_part(category, '.', 1)) STORED;

ALTER TABLE tax_items DROP CONSTRAINT tax_items_amount_check;
ALTER TABLE tax_items ADD CONSTRAINT tax_items_amount_check CHECK (amount >= 0 OR adjustment);

ALTER TABLE tax_items DROP CONSTRAINT tax_items_category_check;
ALTER TABLE tax_items ADD CONSTRAINT tax_items_category_check CHECK (category IN ('wk.arbeitsmittel', 'wk.fortbildung',
    'wk.gewerkschaft', 'wk.other', 'sa.spende', 'vors.ruerup', 'vors.versicherung', 'vors.pkv_basis', 'vors.ppv_basis',
    'vors.gkv_basis_self', 'vors.kv_refund', 'vors.kv_zusatz', 'vors.pflege_zusatz', 'vors.bu', 'vors.kapital_lv_alt',
    'vors.rente_alt', '35a.haushaltsnah', '35a.handwerker', '35a.minijob'));

CREATE INDEX tax_items_purchase_line_idx ON tax_items (purchase_line_id) WHERE purchase_line_id IS NOT NULL;
CREATE INDEX tax_items_asset_idx ON tax_items (asset_id) WHERE asset_id IS NOT NULL;
CREATE INDEX tax_items_insurance_idx ON tax_items (insurance_id) WHERE insurance_id IS NOT NULL;
CREATE UNIQUE INDEX tax_items_household_dedupe_idx ON tax_items (tax_year_id, family, dedupe_key)
    WHERE visibility = 'household' AND dedupe_key IS NOT NULL AND status <> 'rejected';

ALTER TABLE tax_findings DROP CONSTRAINT tax_findings_form_check;
ALTER TABLE tax_findings ADD CONSTRAINT tax_findings_form_check CHECK (form IN ('main', 'N', 'KAP', 'KAP-INV',
    'Vorsorgeaufwand', 'Sonderausgaben', 'Haushaltsnahe', 'AV'));

-- +goose Down
-- Rows written since (new categories, negative adjustments, AV findings) cannot be seen by the
-- migration role under FORCE RLS; the restored checks are NOT VALID so the rollback does not fail
-- on them, and new writes are held to the old rules again.
ALTER TABLE tax_findings DROP CONSTRAINT tax_findings_form_check;
ALTER TABLE tax_findings ADD CONSTRAINT tax_findings_form_check CHECK (form IN ('main', 'N', 'KAP', 'KAP-INV',
    'Vorsorgeaufwand', 'Sonderausgaben', 'Haushaltsnahe')) NOT VALID;

DROP INDEX tax_items_household_dedupe_idx;
DROP INDEX tax_items_insurance_idx;
DROP INDEX tax_items_asset_idx;
DROP INDEX tax_items_purchase_line_idx;

ALTER TABLE tax_items DROP CONSTRAINT tax_items_category_check;
ALTER TABLE tax_items ADD CONSTRAINT tax_items_category_check CHECK (category IN ('wk.arbeitsmittel', 'wk.fortbildung',
    'wk.gewerkschaft', 'wk.other', 'sa.spende', 'vors.ruerup', 'vors.versicherung', '35a.haushaltsnah', '35a.handwerker',
    '35a.minijob')) NOT VALID;
ALTER TABLE tax_items DROP CONSTRAINT tax_items_amount_check;
ALTER TABLE tax_items ADD CONSTRAINT tax_items_amount_check CHECK (amount >= 0) NOT VALID;

ALTER TABLE tax_items
    DROP COLUMN family,
    DROP COLUMN dedupe_key,
    DROP COLUMN adjustment,
    DROP COLUMN kz,
    DROP COLUMN insurance_id,
    DROP COLUMN asset_id,
    DROP COLUMN purchase_line_id;
