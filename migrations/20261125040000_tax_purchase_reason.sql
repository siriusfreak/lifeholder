-- The classifier's reason code on a purchase line (spec §3.2: an enum such as it_equipment or
-- groceries the UI renders in the user's locale, never free text). It goes with the class: a
-- user's reclassification clears it.
-- +goose Up
ALTER TABLE tax_purchase_lines ADD COLUMN reason text CHECK (reason ~ '^[a-z_]{1,40}$');

-- +goose Down
ALTER TABLE tax_purchase_lines DROP COLUMN reason;
