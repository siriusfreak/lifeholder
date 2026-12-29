-- Finance: a re-login at the same bank supersedes the earlier bank connection. Completing the new
-- link moves the accounts (matched by provider uid / IBAN) to the new connection; the old one,
-- left without accounts, becomes 'replaced' (its Enable Banking session is ended best effort) and
-- is no longer listed, synced or reminded about. The daily upkeep replaces such leftovers too.
-- +goose Up
ALTER TABLE bank_connections DROP CONSTRAINT bank_connections_status_check;
ALTER TABLE bank_connections ADD CONSTRAINT bank_connections_status_check
    CHECK (status IN ('active', 'expired', 'revoked', 'error', 'replaced'));
-- Upkeep looks for the caller's active connections of one bank.
CREATE INDEX bank_connections_owner_bank_idx ON bank_connections (owner_id, aspsp_name, aspsp_country, created_at)
    WHERE status = 'active';

-- +goose Down
DROP INDEX bank_connections_owner_bank_idx;
-- A replaced connection's session was ended: revoked is the closest earlier status. FORCE RLS hides
-- every row from the migrating owner, so it is lifted for the rewrite.
ALTER TABLE bank_connections NO FORCE ROW LEVEL SECURITY;
UPDATE bank_connections SET status = 'revoked' WHERE status = 'replaced';
ALTER TABLE bank_connections FORCE ROW LEVEL SECURITY;
ALTER TABLE bank_connections DROP CONSTRAINT bank_connections_status_check;
ALTER TABLE bank_connections ADD CONSTRAINT bank_connections_status_check
    CHECK (status IN ('active', 'expired', 'revoked', 'error'));
