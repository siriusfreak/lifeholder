-- Several IBKR accounts per person (ARCHITECTURE.md §5.4).
--
-- 1. Several Flex connections per person: one IBKR login per connection (separate logins, each with
--    its own token and query id). UNIQUE(owner_id) goes; a user label names the connection, and
--    account_refs remembers which IBKR accounts its query returned (a query that suddenly returns
--    another account triggers a backfill from history_start, since the connection's covered range
--    says nothing about the new account). One login with linked accounts stays one connection whose
--    query returns several accountIds; both setups land in the same broker_accounts rows (unique per
--    owner, broker and account number), so an account seen through two connections is stored once.
--    The table stays a credential: private only, the spouse never sees a row.
-- 2. broker_imports.connection_id: the connection a run belongs to (its last run and a retry's
--    resume are per connection).
-- 3. broker_events.linked_event_id: an internal transfer between two IBKR accounts of the same owner
--    (transfer_out on one, transfer_in of the same ISIN and quantity on the other within 5 days). Both
--    events point at each other; deleting one unlinks the other.
-- 4. broker_transfer_lots.inherited_from: lots of an internal transfer_in are not the owner's input
--    but the sending account's FIFO lots as they left it (original acquisition date, cost, Vorab-
--    pauschalen already taxed per unit). They are derived rows: recomputed whenever the sending
--    account changes, removed with the sending transfer_out, never edited by hand. origin_* keep
--    where a lot came from (its first buy or transfer_in, possibly in another account, and how its
--    cost is known) for the UI. Visibility mirrors the receiving account like every lot.
--
-- Data steps run with RLS not forced for the duration of this migration's transaction (the table
-- owner otherwise sees no rows): the backfill of account_refs/connection_id and the Down guard.
-- +goose Up
ALTER TABLE ibkr_connections DROP CONSTRAINT ibkr_connections_owner_id_key;
ALTER TABLE ibkr_connections
    ADD COLUMN label        text NOT NULL DEFAULT '' CHECK (length(label) <= 80),
    ADD COLUMN account_refs text[] NOT NULL DEFAULT '{}' CHECK (cardinality(account_refs) <= 50);
CREATE INDEX ibkr_connections_owner_idx ON ibkr_connections (owner_id, created_at, id);

ALTER TABLE broker_imports ADD COLUMN connection_id uuid REFERENCES ibkr_connections (id) ON DELETE SET NULL;
CREATE INDEX broker_imports_connection_idx ON broker_imports (connection_id, created_at DESC) WHERE connection_id IS NOT NULL;

ALTER TABLE broker_events ADD COLUMN linked_event_id uuid REFERENCES broker_events (id) ON DELETE SET NULL;
CREATE UNIQUE INDEX broker_events_linked_idx ON broker_events (linked_event_id) WHERE linked_event_id IS NOT NULL;

ALTER TABLE broker_transfer_lots
    ADD COLUMN inherited_from  uuid REFERENCES broker_events (id) ON DELETE CASCADE,
    ADD COLUMN origin_event_id uuid,
    ADD COLUMN origin_kind     text CHECK (origin_kind IN ('buy', 'transfer_in')),
    ADD COLUMN origin_source   text CHECK (origin_source IN ('trade', 'user', 'broker', 'unknown')),
    ADD COLUMN vp_per_unit     numeric(24, 12) NOT NULL DEFAULT 0 CHECK (vp_per_unit >= 0),
    ADD CONSTRAINT broker_transfer_lots_inherited_check CHECK (
        (inherited_from IS NULL) = (origin_kind IS NULL) AND (inherited_from IS NULL) = (origin_source IS NULL)
        AND (inherited_from IS NOT NULL OR (origin_event_id IS NULL AND vp_per_unit = 0)));
CREATE INDEX broker_transfer_lots_inherited_idx ON broker_transfer_lots (inherited_from) WHERE inherited_from IS NOT NULL;

ALTER TABLE ibkr_connections NO FORCE ROW LEVEL SECURITY;
ALTER TABLE broker_accounts NO FORCE ROW LEVEL SECURITY;
ALTER TABLE broker_imports NO FORCE ROW LEVEL SECURITY;
-- Until now a person had one connection: every IBKR account of theirs came through it.
UPDATE ibkr_connections c SET account_refs = COALESCE((SELECT array_agg(a.account_ref ORDER BY a.account_ref)
    FROM broker_accounts a WHERE a.owner_id = c.owner_id AND a.broker = 'ibkr'), '{}');
UPDATE broker_imports i SET connection_id = c.id FROM ibkr_connections c
    WHERE i.source = 'ibkr_flex' AND i.owner_id = c.owner_id;
ALTER TABLE broker_imports FORCE ROW LEVEL SECURITY;
ALTER TABLE broker_accounts FORCE ROW LEVEL SECURITY;
ALTER TABLE ibkr_connections FORCE ROW LEVEL SECURITY;

-- +goose Down
ALTER TABLE ibkr_connections NO FORCE ROW LEVEL SECURITY;
ALTER TABLE broker_transfer_lots NO FORCE ROW LEVEL SECURITY;
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM ibkr_connections GROUP BY owner_id HAVING count(*) > 1) THEN
        RAISE EXCEPTION 'ibkr_connections: a person has several IBKR connections; remove all but one before migrating down';
    END IF;
END
$$;
-- +goose StatementEnd
-- Inherited lots are derived; without the link they would turn into lots the owner entered.
DELETE FROM broker_transfer_lots WHERE inherited_from IS NOT NULL;
ALTER TABLE broker_transfer_lots FORCE ROW LEVEL SECURITY;
ALTER TABLE ibkr_connections FORCE ROW LEVEL SECURITY;

DROP INDEX broker_transfer_lots_inherited_idx;
ALTER TABLE broker_transfer_lots DROP CONSTRAINT broker_transfer_lots_inherited_check,
    DROP COLUMN vp_per_unit,
    DROP COLUMN origin_source,
    DROP COLUMN origin_kind,
    DROP COLUMN origin_event_id,
    DROP COLUMN inherited_from;
DROP INDEX broker_events_linked_idx;
ALTER TABLE broker_events DROP COLUMN linked_event_id;
DROP INDEX broker_imports_connection_idx;
ALTER TABLE broker_imports DROP COLUMN connection_id;
DROP INDEX ibkr_connections_owner_idx;
ALTER TABLE ibkr_connections DROP COLUMN account_refs, DROP COLUMN label;
ALTER TABLE ibkr_connections ADD CONSTRAINT ibkr_connections_owner_id_key UNIQUE (owner_id);
