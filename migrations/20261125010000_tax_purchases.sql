-- Tax purchase register (ARCHITECTURE.md §5 flow 5): mail receipts/orders/invoices, documents and
-- bank/Klarna outflows grouped into purchases, their line items with a tax classification and the
-- user's decision, merchant preferences and the AfA asset register.
--
-- tax_purchases: one economic purchase. year is the year of paid_on (§11 EStG); acquired_on is the
-- delivery/order date that dates GWG, the 1-year rule and AfA. amount_eur NULL means needs_fx.
-- tax_purchase_members: the source records of a purchase. subject_id has no FK (mail, documents and
-- finance tables are other modules', §9.7).
-- tax_purchase_lines: one line item (line_no 0 = the whole purchase when no items are known).
--
-- Derived rows (purchases, members, lines) are 'household' only when every member and every link is
-- visible to the household; a private mail extraction keeps them private (§9.11). The refresh job and
-- the derived hooks of mail/documents keep the visibility in step.
--
-- Household purchase lines and assets are co-decided by both spouses (extra UPDATE policies, like
-- tax_items); the detector's columns of a line stay owner-only (guard trigger below).
-- tax_purchase_prefs is private only: a merchant preference reveals where the owner shops.
-- +goose Up
CREATE TABLE tax_purchases (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id        uuid NOT NULL REFERENCES users (id),
    household_id    uuid NOT NULL REFERENCES households (id),
    visibility      text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    year            int  NOT NULL CHECK (year BETWEEN 2020 AND 2100),
    merchant        text NOT NULL CHECK (length(merchant) BETWEEN 1 AND 200),
    merchant_norm   text NOT NULL CHECK (merchant_norm ~ '^[a-z0-9._-]{1,80}$'),
    purchased_on    date,
    acquired_on     date,
    paid_on         date NOT NULL,
    amount_orig     numeric(14, 2) NOT NULL,
    currency        char(3) NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    amount_eur      numeric(14, 2),
    fx_source       text CHECK (fx_source IN ('booking', 'ecb', 'user')),
    refunded_eur    numeric(14, 2) NOT NULL DEFAULT 0 CHECK (refunded_eur >= 0),
    payment_channel text NOT NULL DEFAULT 'unknown' CHECK (payment_channel IN
                        ('bank', 'card', 'klarna', 'paypal', 'amazon_pay', 'apple_pay', 'cash', 'unknown')),
    status          text NOT NULL DEFAULT 'paid' CHECK (status IN ('paid', 'unpaid', 'cancelled', 'refunded', 'orphaned',
                        'possible_duplicate')),
    -- no_payment_proof, payment_mismatch, year_boundary, needs_fx
    flags           text[] NOT NULL DEFAULT '{}',
    line_source     text NOT NULL CHECK (line_source IN ('document', 'order', 'receipt', 'invoice', 'transaction', 'whole')),
    -- Hash of the member set and amounts: an unchanged purchase is skipped by the refresh.
    fingerprint     text NOT NULL CHECK (length(fingerprint) <= 128),
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX tax_purchases_year_idx ON tax_purchases (owner_id, year);

CREATE TABLE tax_purchase_members (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    purchase_id  uuid NOT NULL REFERENCES tax_purchases (id) ON DELETE CASCADE,
    subject_kind text NOT NULL CHECK (subject_kind IN ('mail_extraction', 'document', 'transaction')),
    subject_id   uuid NOT NULL,
    role         text NOT NULL CHECK (role IN ('receipt', 'order', 'invoice', 'document', 'payment', 'refund')),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, subject_kind, subject_id, role)
);
CREATE INDEX tax_purchase_members_purchase_idx ON tax_purchase_members (purchase_id);

CREATE TABLE tax_purchase_lines (
    id                 uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id           uuid NOT NULL REFERENCES users (id),
    household_id       uuid NOT NULL REFERENCES households (id),
    visibility         text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    purchase_id        uuid NOT NULL REFERENCES tax_purchases (id) ON DELETE CASCADE,
    line_no            int  NOT NULL CHECK (line_no BETWEEN 0 AND 999),
    description        text NOT NULL CHECK (length(description) BETWEEN 1 AND 300),
    qty                numeric(10, 3) CHECK (qty > 0),
    amount_orig        numeric(14, 2),
    amount_eur         numeric(14, 2),
    amount_estimated   boolean NOT NULL DEFAULT false,
    -- From the document (foreign EU rates too); NULL = assumed from the subcategory.
    vat_rate           numeric(4, 3) CHECK (vat_rate BETWEEN 0 AND 0.27),
    refunded_eur       numeric(14, 2) NOT NULL DEFAULT 0 CHECK (refunded_eur >= 0),
    -- Classification.
    category           text NOT NULL DEFAULT 'unclassified' CHECK (category IN ('unclassified', 'none',
                           'wk.arbeitsmittel', 'wk.fortbildung', 'wk.gewerkschaft', 'wk.other', 'sa.spende',
                           '35a.haushaltsnah', '35a.handwerker', 'agb.krankheit', 'insurance')),
    subcategory        text CHECK (subcategory ~ '^[a-z_]{1,40}$'),
    confidence         numeric(4, 3) CHECK (confidence BETWEEN 0 AND 1),
    classifier         text CHECK (classifier ~ '^(rule:[a-z0-9_]{1,40}|pref|llm:[a-z0-9.-]{1,60}|user)$'),
    class_version      int NOT NULL DEFAULT 0,
    -- sha256(merchant_norm|desc_norm): classification reuse across purchases.
    text_hash          text NOT NULL CHECK (length(text_hash) = 64),
    labour_eur         numeric(14, 2),
    -- Decision (the owner, or either spouse on a household row). reimbursed: the employer paid it
    -- back tax-free (§3c EStG).
    decision           text NOT NULL DEFAULT 'pending' CHECK (decision IN ('pending', 'accepted', 'rejected', 'private',
                           'reimbursed')),
    person_user_id     uuid REFERENCES users (id),
    work_share         numeric(5, 4) CHECK (work_share BETWEEN 0 AND 1),
    depreciation       text CHECK (depreciation IN ('immediate', 'gwg', 'one_year', 'linear')),
    useful_life_months int CHECK (useful_life_months BETWEEN 12 AND 600),
    decided_by         uuid REFERENCES users (id),
    decided_at         timestamptz,
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_at         timestamptz NOT NULL DEFAULT now(),
    UNIQUE (purchase_id, line_no)
);
CREATE INDEX tax_purchase_lines_class_idx ON tax_purchase_lines (owner_id, category) WHERE category = 'unclassified';
CREATE INDEX tax_purchase_lines_hash_idx ON tax_purchase_lines (owner_id, text_hash);

-- Bulk decisions remembered per merchant ("Hetzner → wk.other 100 %", "REWE → never").
CREATE TABLE tax_purchase_prefs (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id      uuid NOT NULL REFERENCES users (id),
    household_id  uuid NOT NULL REFERENCES households (id),
    visibility    text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    merchant_norm text NOT NULL CHECK (merchant_norm ~ '^[a-z0-9._-]{1,80}$'),
    action        text NOT NULL CHECK (action IN ('classify', 'ignore')),
    category      text CHECK (length(category) <= 40),
    subcategory   text CHECK (subcategory ~ '^[a-z_]{1,40}$'),
    work_share    numeric(5, 4) CHECK (work_share BETWEEN 0 AND 1),
    -- The user opted into accepting future lines of this merchant (never promotes a private line).
    auto_accept   boolean NOT NULL DEFAULT false,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, merchant_norm)
);

-- AfA register: an accepted line depreciated over more than one year (or a manual asset).
CREATE TABLE tax_assets (
    id                 uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id           uuid NOT NULL REFERENCES users (id),
    household_id       uuid NOT NULL REFERENCES households (id),
    visibility         text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    line_id            uuid UNIQUE REFERENCES tax_purchase_lines (id) ON DELETE SET NULL,
    person_user_id     uuid NOT NULL REFERENCES users (id),
    description        text NOT NULL CHECK (length(description) BETWEEN 1 AND 300),
    -- The month of acquisition starts AfA (§7 Abs.1 S.4 EStG).
    acquired_on        date NOT NULL,
    -- Gross, after refunds.
    cost_eur           numeric(14, 2) NOT NULL CHECK (cost_eur > 0),
    work_share         numeric(5, 4) NOT NULL CHECK (work_share BETWEEN 0 AND 1),
    useful_life_months int NOT NULL CHECK (useful_life_months BETWEEN 12 AND 600),
    -- Sale or loss: the rest value counts in that year.
    disposed_on        date,
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_at         timestamptz NOT NULL DEFAULT now()
);

SELECT lh_enable_rls('tax_purchases');
SELECT lh_enable_rls('tax_purchase_members');
SELECT lh_enable_rls('tax_purchase_lines');
SELECT lh_enable_rls('tax_purchase_prefs');
SELECT lh_enable_rls('tax_assets');

-- Co-decided household rows (either spouse), like tax_items.
CREATE POLICY tax_purchase_lines_update_household ON tax_purchase_lines FOR UPDATE
    USING (visibility = 'household' AND household_id = (SELECT lh_household_id()) AND (SELECT lh_user_id()) IS NOT NULL)
    WITH CHECK (visibility = 'household' AND household_id = (SELECT lh_household_id()));
CREATE POLICY tax_assets_update_household ON tax_assets FOR UPDATE
    USING (visibility = 'household' AND household_id = (SELECT lh_household_id()) AND (SELECT lh_user_id()) IS NOT NULL)
    WITH CHECK (visibility = 'household' AND household_id = (SELECT lh_household_id()));

-- The spouse decides on a shared line (decision, category, share, depreciation) but never changes
-- what the refresh derived from the sources.
-- +goose StatementBegin
CREATE FUNCTION tax_purchase_lines_coowner_guard() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF OLD.owner_id IS DISTINCT FROM lh_user_id() AND (
        NEW.purchase_id, NEW.line_no, NEW.qty, NEW.amount_orig, NEW.amount_eur, NEW.amount_estimated, NEW.vat_rate,
        NEW.refunded_eur, NEW.text_hash, NEW.class_version
    ) IS DISTINCT FROM (
        OLD.purchase_id, OLD.line_no, OLD.qty, OLD.amount_orig, OLD.amount_eur, OLD.amount_estimated, OLD.vat_rate,
        OLD.refunded_eur, OLD.text_hash, OLD.class_version
    ) THEN
        RAISE EXCEPTION 'only the owner may change what the refresh derived'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER tax_purchase_lines_coowner_guard BEFORE UPDATE ON tax_purchase_lines
    FOR EACH ROW EXECUTE FUNCTION tax_purchase_lines_coowner_guard();

CREATE TRIGGER tax_purchases_touch BEFORE UPDATE ON tax_purchases FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
CREATE TRIGGER tax_purchase_members_touch BEFORE UPDATE ON tax_purchase_members FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
CREATE TRIGGER tax_purchase_lines_touch BEFORE UPDATE ON tax_purchase_lines FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
CREATE TRIGGER tax_purchase_prefs_touch BEFORE UPDATE ON tax_purchase_prefs FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
CREATE TRIGGER tax_assets_touch BEFORE UPDATE ON tax_assets FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

GRANT SELECT ON tax_purchases, tax_purchase_members, tax_purchase_lines, tax_purchase_prefs, tax_assets TO lifeholder_backup;

-- +goose Down
DROP TABLE tax_assets;
DROP TABLE tax_purchase_prefs;
DROP TABLE tax_purchase_lines;
DROP FUNCTION tax_purchase_lines_coowner_guard();
DROP TABLE tax_purchase_members;
DROP TABLE tax_purchases;
