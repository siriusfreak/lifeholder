-- +goose Up
-- True when Gmail's own Authentication-Results header reports DMARC pass for the From domain.
-- Rules trust a known sender's domain (bank, payroll portal) only then: From is forgeable.
ALTER TABLE emails ADD COLUMN sender_verified boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE emails DROP COLUMN sender_verified;
