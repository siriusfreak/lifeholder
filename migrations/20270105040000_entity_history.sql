-- Per-record change history and "revert this run" (ARCHITECTURE.md §9.55, «История»).
--
-- entity_changes is written by generic triggers (lh_history_update per updated row, lh_history_marker
-- per inserting/deleting statement), attached by lh_history_attach to the records whose silent change
-- moves money or tax figures: transactions, the split of a booking
-- (finance_tx_splits, finance_tx_split_parts), documents, tax_items and subscriptions (contracts are
-- subscriptions, §9.20). Module code is not touched: who changed a row comes from transaction-local
-- settings that platform/db sets next to the RLS scope (db.SetScope), filled from the request or the
-- job (internal/platform/history):
--   lh.actor      user | mcp | import | pipeline | categorizer | system, or 'action' for an approved
--                 proposal (resolved here to agent or, for a rule's proposal, pipeline)
--   lh.run_id     one id per request / job / proposal: what "revert this run" reverts
--   lh.run_label  the route pattern or job kind (no content)
-- The actor id is the scope's user (app.user_id).
--
-- What is kept:
--   update  only the columns that changed, as {"col": [old, new]}; trigger arguments name columns that
--           are noise or bulk (updated_at always; embeddings, raw bank payloads, extraction JSON,
--           search vectors) and are never copied
--   insert  a marker only (which run created the row), no values: bulk imports stay cheap
--   delete  a marker only: a deleted record's content is not kept behind
-- A history row copies owner and household from the record, so RLS works as everywhere else. Its
-- visibility is household only when the record was household both before and after the change: a
-- private value never becomes visible to the spouse through history, even after the record is shared.
-- When the owner un-shares or deletes a shared record, its earlier household rows become private too:
-- the spouse keeps no old values of a record they no longer see. Rows are otherwise append-only for
-- the app (the only UPDATE turns the owner's rows private); each owner's prune job removes their rows after two
-- years. Writes without a scope (pg_restore, owner migrations) record nothing. Measured on the real
-- statement import (cmd/lifeholder TestHistoryImportOverhead): about 5 % slower.
-- +goose Up
CREATE TABLE entity_changes (
    id           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    -- No foreign keys: history is written on every change of six hot tables, and three RI checks per
    -- row were most of its cost. Members are never deleted (users has no DELETE for the app).
    owner_id     uuid NOT NULL,
    household_id uuid NOT NULL,
    visibility   text NOT NULL CHECK (visibility IN ('private', 'household')),
    table_name   text NOT NULL CHECK (table_name ~ '^[a-z_]+$'),
    row_id       uuid NOT NULL,
    op           text NOT NULL CHECK (op IN ('insert', 'update', 'delete')),
    changes      jsonb CHECK (changes IS NULL OR jsonb_typeof(changes) = 'object'),
    actor_kind   text NOT NULL CHECK (actor_kind IN ('user', 'agent', 'mcp', 'pipeline', 'categorizer', 'import', 'system')),
    actor_id     uuid,
    run_id       uuid,
    run_label    text CHECK (length(run_label) <= 120),
    at           timestamptz NOT NULL DEFAULT now()
);
-- Three indexes only (write cost): a record's history, a run, and time (recent runs, prune).
CREATE INDEX entity_changes_row_idx ON entity_changes (table_name, row_id);
CREATE INDEX entity_changes_run_idx ON entity_changes (run_id) WHERE run_id IS NOT NULL;
CREATE INDEX entity_changes_at_idx ON entity_changes (at);

ALTER TABLE entity_changes ENABLE ROW LEVEL SECURITY;
ALTER TABLE entity_changes FORCE ROW LEVEL SECURITY;
CREATE POLICY entity_changes_select ON entity_changes FOR SELECT
    USING (household_id = (SELECT lh_household_id())
           AND (visibility = 'household' OR owner_id = (SELECT lh_user_id())));
-- Written by the trigger in the writer's transaction. A member may change the spouse's shared record
-- (co-owned rows: categories of shared bookings, shared tax items and subscriptions, split parts), so
-- the history row is the record owner's, household-visible; a private history row is always the
-- writer's own. The actor is always the writer: nobody records a change in the spouse's name.
CREATE POLICY entity_changes_insert ON entity_changes FOR INSERT
    WITH CHECK (household_id = (SELECT lh_household_id())
                AND (owner_id = (SELECT lh_user_id()) OR visibility = 'household')
                AND actor_id IS NOT DISTINCT FROM (SELECT lh_user_id()));
-- Only the record owner prunes their history.
CREATE POLICY entity_changes_delete ON entity_changes FOR DELETE
    USING (owner_id = (SELECT lh_user_id()) AND household_id = (SELECT lh_household_id()));
-- The one update: when the owner un-shares or deletes a shared record, the triggers make its earlier
-- household rows private (old values of a record the spouse no longer sees stay the owner's). Only
-- the visibility column, only the owner's rows, only towards private.
CREATE POLICY entity_changes_hide ON entity_changes FOR UPDATE
    USING (owner_id = (SELECT lh_user_id()) AND household_id = (SELECT lh_household_id()))
    WITH CHECK (owner_id = (SELECT lh_user_id()) AND household_id = (SELECT lh_household_id())
                AND visibility = 'private');

REVOKE ALL ON entity_changes FROM lifeholder_app;
GRANT SELECT, INSERT, DELETE ON entity_changes TO lifeholder_app;
GRANT UPDATE (visibility) ON entity_changes TO lifeholder_app;
REVOKE ALL ON entity_changes FROM lifeholder_system;
GRANT SELECT (id, owner_id, household_id) ON entity_changes TO lifeholder_system;
GRANT SELECT ON entity_changes TO lifeholder_backup;

-- lh_history_actor() reads the writer and run of the current transaction. A malformed setting never
-- fails the user's write: it degrades to "system, no run".
-- +goose StatementBegin
CREATE FUNCTION lh_history_actor(OUT actor text, OUT run uuid, OUT label text)
LANGUAGE plpgsql STABLE
AS $$
DECLARE
    run_s text := current_setting('lh.run_id', true);
BEGIN
    actor := COALESCE(NULLIF(current_setting('lh.actor', true), ''), 'system');
    label := left(NULLIF(current_setting('lh.run_label', true), ''), 120);
    IF run_s ~ '^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$' THEN
        run := run_s::uuid;
    END IF;
    IF actor = 'action' THEN
        -- An approved proposal: the run is the proposal; a rule's proposal is a pipeline, every other
        -- origin (chat, agent) is the agent.
        actor := NULL;
        SELECT CASE WHEN p.origin = 'rule' THEN 'pipeline' ELSE 'agent' END INTO actor
          FROM proposed_actions p WHERE p.id = run;
        actor := COALESCE(actor, 'agent');
    ELSIF actor NOT IN ('user', 'agent', 'mcp', 'pipeline', 'categorizer', 'import', 'system') THEN
        actor := 'system';
    END IF;
END
$$;
-- +goose StatementEnd

-- Updates: a row-level trigger (the app updates one record per statement; a transition table per
-- statement cost more than the diff). Only changed columns outside the trigger arguments are kept.
-- Without a scope nothing is recorded: the app and MCP always write in one (RLS needs it), so an
-- unscoped write is a restore (pg_restore loads rows through these triggers) or an owner migration.
-- +goose StatementBegin
CREATE FUNCTION lh_history_update() RETURNS trigger
LANGUAGE plpgsql
AS $$
DECLARE
    who uuid := lh_user_id();
    o   jsonb;
    d   jsonb;
    a   record;
    vis text := CASE WHEN OLD.visibility = 'household' AND NEW.visibility = 'household' THEN 'household' ELSE 'private' END;
BEGIN
    IF who IS NULL THEN
        RETURN NULL;
    END IF;
    -- Un-sharing: the record's earlier household history becomes private with it, so the spouse keeps
    -- no old values of a record they no longer see (and un-sharing still looks like a delete).
    IF OLD.visibility = 'household' AND NEW.visibility <> 'household' AND NEW.owner_id = who THEN
        UPDATE entity_changes SET visibility = 'private'
         WHERE table_name = TG_TABLE_NAME AND row_id = NEW.id AND visibility = 'household';
    END IF;
    -- A private change of the spouse's record (a foreign-key action of the writer's statement: deleting
    -- a household rule sets category_rule_id null on the spouse's private bookings) is not recorded:
    -- the row would be private to the spouse but written by the writer, which the insert policy
    -- refuses, and history never fails the module's write.
    IF vis = 'private' AND NEW.owner_id IS DISTINCT FROM who THEN
        RETURN NULL;
    END IF;
    o := to_jsonb(OLD);
    SELECT jsonb_object_agg(e.key, jsonb_build_array(o -> e.key, e.value)) INTO d
      FROM jsonb_each(to_jsonb(NEW) - TG_ARGV) e
     WHERE e.value IS DISTINCT FROM o -> e.key;
    IF d IS NULL THEN
        RETURN NULL;
    END IF;
    a := lh_history_actor();
    INSERT INTO entity_changes (owner_id, household_id, visibility, table_name, row_id, op, changes,
                                actor_kind, actor_id, run_id, run_label)
    VALUES (NEW.owner_id, NEW.household_id, vis, TG_TABLE_NAME, NEW.id, 'update', d, a.actor, who, a.run, a.label);
    RETURN NULL;
END
$$;
-- +goose StatementEnd

-- Inserts and deletes: statement-level with a transition table, one set-based insert of markers per
-- statement (bulk imports insert many rows at once). As for updates, a private marker of the spouse's
-- record (a cascade of the writer's delete) is not written. The owner's own delete of a record is a
-- private marker even when the record was shared: un-sharing hides the record from the spouse without
-- a visible trace, and a visible delete marker would tell the two apart.
-- +goose StatementBegin
CREATE FUNCTION lh_history_marker() RETURNS trigger
LANGUAGE plpgsql
AS $$
DECLARE
    who uuid := lh_user_id();
    a   record;
BEGIN
    IF who IS NULL THEN
        RETURN NULL;
    END IF;
    a := lh_history_actor();
    IF TG_OP = 'INSERT' THEN
        INSERT INTO entity_changes (owner_id, household_id, visibility, table_name, row_id, op,
                                    actor_kind, actor_id, run_id, run_label)
        SELECT n.owner_id, n.household_id, n.visibility, TG_TABLE_NAME, n.id, 'insert', a.actor, who, a.run, a.label
          FROM new_rows n
         WHERE n.owner_id = who OR n.visibility = 'household';
    ELSE
        -- The owner's delete of a shared record hides its earlier household history, as un-sharing does.
        UPDATE entity_changes e SET visibility = 'private'
          FROM old_rows o
         WHERE o.owner_id = who AND o.visibility = 'household'
           AND e.table_name = TG_TABLE_NAME AND e.row_id = o.id AND e.visibility = 'household';
        INSERT INTO entity_changes (owner_id, household_id, visibility, table_name, row_id, op,
                                    actor_kind, actor_id, run_id, run_label)
        SELECT o.owner_id, o.household_id, CASE WHEN o.owner_id = who THEN 'private' ELSE o.visibility END,
               TG_TABLE_NAME, o.id, 'delete', a.actor, who, a.run, a.label
          FROM old_rows o
         WHERE o.owner_id = who OR o.visibility = 'household';
    END IF;
    RETURN NULL;
END
$$;
-- +goose StatementEnd

-- lh_history_attach(table, excluded columns...) adds the three triggers (updated_at is always excluded). Generated
-- columns derived from excluded ones (search vectors) are excluded by the caller as well.
-- +goose StatementBegin
CREATE FUNCTION lh_history_attach(tbl regclass, VARIADIC excl text[] DEFAULT '{}') RETURNS void
LANGUAGE plpgsql
AS $$
DECLARE
    n    text := replace(tbl::text, '.', '_');
    args text := (SELECT string_agg(quote_literal(e), ', ') FROM unnest(array_append(excl, 'updated_at')) e);
BEGIN
    EXECUTE format('CREATE TRIGGER %I AFTER INSERT ON %s REFERENCING NEW TABLE AS new_rows
                    FOR EACH STATEMENT EXECUTE FUNCTION lh_history_marker()', n || '_history_ins', tbl);
    EXECUTE format('CREATE TRIGGER %I AFTER UPDATE ON %s
                    FOR EACH ROW EXECUTE FUNCTION lh_history_update(%s)', n || '_history_upd', tbl, args);
    EXECUTE format('CREATE TRIGGER %I AFTER DELETE ON %s REFERENCING OLD TABLE AS old_rows
                    FOR EACH STATEMENT EXECUTE FUNCTION lh_history_marker()', n || '_history_del', tbl);
END
$$;
-- +goose StatementEnd

SELECT lh_history_attach('transactions', 'embedding', 'raw', 'categorized_at', 'dedupe_hash');
SELECT lh_history_attach('finance_tx_splits');
SELECT lh_history_attach('finance_tx_split_parts');
SELECT lh_history_attach('documents', 'extracted', 'sha256', 'search_tsv', 'search_label', 'dup_key');
SELECT lh_history_attach('tax_items');
SELECT lh_history_attach('subscriptions', 'reminded_for', 'cancel_chased_for', 'calendar_proposed_for');

-- +goose Down
DROP TRIGGER IF EXISTS subscriptions_history_ins ON subscriptions;
DROP TRIGGER IF EXISTS subscriptions_history_upd ON subscriptions;
DROP TRIGGER IF EXISTS subscriptions_history_del ON subscriptions;
DROP TRIGGER IF EXISTS tax_items_history_ins ON tax_items;
DROP TRIGGER IF EXISTS tax_items_history_upd ON tax_items;
DROP TRIGGER IF EXISTS tax_items_history_del ON tax_items;
DROP TRIGGER IF EXISTS documents_history_ins ON documents;
DROP TRIGGER IF EXISTS documents_history_upd ON documents;
DROP TRIGGER IF EXISTS documents_history_del ON documents;
DROP TRIGGER IF EXISTS finance_tx_split_parts_history_ins ON finance_tx_split_parts;
DROP TRIGGER IF EXISTS finance_tx_split_parts_history_upd ON finance_tx_split_parts;
DROP TRIGGER IF EXISTS finance_tx_split_parts_history_del ON finance_tx_split_parts;
DROP TRIGGER IF EXISTS finance_tx_splits_history_ins ON finance_tx_splits;
DROP TRIGGER IF EXISTS finance_tx_splits_history_upd ON finance_tx_splits;
DROP TRIGGER IF EXISTS finance_tx_splits_history_del ON finance_tx_splits;
DROP TRIGGER IF EXISTS transactions_history_ins ON transactions;
DROP TRIGGER IF EXISTS transactions_history_upd ON transactions;
DROP TRIGGER IF EXISTS transactions_history_del ON transactions;
DROP FUNCTION lh_history_attach(regclass, text[]);
DROP FUNCTION lh_history_marker();
DROP FUNCTION lh_history_update();
DROP FUNCTION lh_history_actor();
DROP TABLE entity_changes;
