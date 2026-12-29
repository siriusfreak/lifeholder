-- A EUR amount the owner entered on a purchase line (a foreign-currency purchase without a EUR
-- booking, or an estimated split): the register refresh keeps it instead of overwriting it with the
-- derived value. Only the owner sets it; the co-owner guard keeps it off limits for the spouse.
-- +goose Up
ALTER TABLE tax_purchase_lines ADD COLUMN amount_user boolean NOT NULL DEFAULT false;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION tax_purchase_lines_coowner_guard() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF OLD.owner_id IS DISTINCT FROM lh_user_id() AND (
        NEW.purchase_id, NEW.line_no, NEW.qty, NEW.amount_orig, NEW.amount_eur, NEW.amount_estimated, NEW.vat_rate,
        NEW.refunded_eur, NEW.text_hash, NEW.class_version, NEW.amount_user
    ) IS DISTINCT FROM (
        OLD.purchase_id, OLD.line_no, OLD.qty, OLD.amount_orig, OLD.amount_eur, OLD.amount_estimated, OLD.vat_rate,
        OLD.refunded_eur, OLD.text_hash, OLD.class_version, OLD.amount_user
    ) THEN
        RAISE EXCEPTION 'only the owner may change what the refresh derived'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION tax_purchase_lines_coowner_guard() RETURNS trigger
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
ALTER TABLE tax_purchase_lines DROP COLUMN amount_user;
