-- +goose Up
-- A person's edit of a proposed tenancy (rent UpdateLease): the check's repair of older proposals
-- (rent/check.go repairLeases) leaves edited ones alone, since it cannot tell the person's landlord
-- IBAN from one an older check filled in.
ALTER TABLE rent_leases ADD COLUMN edited boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE rent_leases DROP COLUMN edited;
