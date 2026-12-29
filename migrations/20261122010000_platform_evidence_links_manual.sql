-- evidence_links.manual: a person made (or confirmed) the link, so automatic re-computation never
-- drops it (like finance_receipt_matches.manual). Finance mirrors every pair of bookings here
-- (transaction → transaction, roles settles / transfer_pair / duplicate_of) and stores its bank ↔
-- broker links (transaction → broker_event, role transfer_pair) only here: evidence_links is the one
-- place cross-entity links live. The from-side index serves «what is this booking linked to».
-- +goose Up
ALTER TABLE evidence_links ADD COLUMN manual boolean NOT NULL DEFAULT false;
CREATE INDEX evidence_links_from_idx ON evidence_links (from_kind, from_id);

-- +goose Down
DROP INDEX evidence_links_from_idx;
ALTER TABLE evidence_links DROP COLUMN manual;
