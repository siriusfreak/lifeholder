-- Category correction scope (§9.66): «never guess automatically» per merchant.
-- finance_merchant_noauto: a person's merchants (by merchant key, else by the counterparty as the
-- bank writes it) the categoriser must not guess for: only their own rules and own-IBAN transfers
-- categorise those bookings; merchant knowledge, built-in keywords, kNN and the LLM are skipped and
-- the booking goes to the review queue. Always private: a preference of the person, applied by
-- their own categoriser run to their own bookings only.
-- finance_imports.skipped_rows: the rows of the file the person left out after the import preview
-- (indices as the preview numbers them). Uploading the same file again keeps them out unless the
-- person ticks them again in a new preview.
-- +goose Up
CREATE TABLE finance_merchant_noauto (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    field        text NOT NULL CHECK (field IN ('merchant', 'counterparty')),
    value        text NOT NULL CHECK (length(value) BETWEEN 1 AND 200),
    label        text NOT NULL DEFAULT '' CHECK (length(label) <= 200),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX finance_merchant_noauto_key_idx ON finance_merchant_noauto (owner_id, field, lower(value));
SELECT lh_enable_rls('finance_merchant_noauto');
CREATE TRIGGER finance_merchant_noauto_touch BEFORE UPDATE ON finance_merchant_noauto
    FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
GRANT SELECT, INSERT, UPDATE, DELETE ON finance_merchant_noauto TO lifeholder_app;
GRANT SELECT ON finance_merchant_noauto TO lifeholder_backup;
ALTER TABLE finance_imports ADD COLUMN skipped_rows integer[] NOT NULL DEFAULT '{}',
    ADD CONSTRAINT finance_imports_skipped_rows_check CHECK (cardinality(skipped_rows) <= 20000);

-- +goose Down
ALTER TABLE finance_imports DROP CONSTRAINT finance_imports_skipped_rows_check, DROP COLUMN skipped_rows;
DROP TABLE finance_merchant_noauto;
