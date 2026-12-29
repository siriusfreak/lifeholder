-- Employer travel expense statements from mail (ARCHITECTURE.md §9.85): a reimbursement the owner's
-- mail reports (mail_workday_signals.reimbursed) is a trip cost of kind 'reimbursement' whose source is
-- the email itself (source_kind 'email', source_id the email id; owner-only like the mail).
-- +goose Up
ALTER TABLE tax_trip_costs DROP CONSTRAINT tax_trip_costs_source_kind_check;
ALTER TABLE tax_trip_costs ADD CONSTRAINT tax_trip_costs_source_kind_check
    CHECK (source_kind IN ('mail_extraction', 'document', 'transaction', 'manual', 'email'));

-- +goose Down
DELETE FROM tax_trip_costs WHERE source_kind = 'email';
ALTER TABLE tax_trip_costs DROP CONSTRAINT tax_trip_costs_source_kind_check;
ALTER TABLE tax_trip_costs ADD CONSTRAINT tax_trip_costs_source_kind_check
    CHECK (source_kind IN ('mail_extraction', 'document', 'transaction', 'manual'));
