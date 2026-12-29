-- The purchase class telekommunikation_20 (phone and internet at the flat 20 %, R 9.1 Abs. 5 LStR)
-- is a subcategory with digits: purchase lines and merchant preferences accept [a-z0-9_].
-- +goose Up
ALTER TABLE tax_purchase_lines DROP CONSTRAINT tax_purchase_lines_subcategory_check;
ALTER TABLE tax_purchase_lines ADD CONSTRAINT tax_purchase_lines_subcategory_check
    CHECK (subcategory ~ '^[a-z0-9_]{1,40}$');
ALTER TABLE tax_purchase_prefs DROP CONSTRAINT tax_purchase_prefs_subcategory_check;
ALTER TABLE tax_purchase_prefs ADD CONSTRAINT tax_purchase_prefs_subcategory_check
    CHECK (subcategory ~ '^[a-z0-9_]{1,40}$');

-- +goose Down
UPDATE tax_purchase_lines SET subcategory = 'other' WHERE subcategory !~ '^[a-z_]{1,40}$';
UPDATE tax_purchase_prefs SET subcategory = 'other' WHERE subcategory !~ '^[a-z_]{1,40}$';
ALTER TABLE tax_purchase_lines DROP CONSTRAINT tax_purchase_lines_subcategory_check;
ALTER TABLE tax_purchase_lines ADD CONSTRAINT tax_purchase_lines_subcategory_check
    CHECK (subcategory ~ '^[a-z_]{1,40}$');
ALTER TABLE tax_purchase_prefs DROP CONSTRAINT tax_purchase_prefs_subcategory_check;
ALTER TABLE tax_purchase_prefs ADD CONSTRAINT tax_purchase_prefs_subcategory_check
    CHECK (subcategory ~ '^[a-z_]{1,40}$');
