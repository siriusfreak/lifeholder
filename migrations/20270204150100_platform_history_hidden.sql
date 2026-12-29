-- History of a booking hidden from some members (ADR 0008 §3, roadmap H6;
-- 20270204150000_finance_hidden_from.sql).
--
-- entity_changes rows are household-visible when the record was household-visible before and after the
-- change (20270105040000_entity_history.sql). A booking hidden from only some members stays household-
-- visible, so its history would stay readable to the very members it is hidden from: old and new values
-- of its category, name, merchant. Its history is private instead, as for a private booking, and hiding
-- it makes its earlier household history private, as unsharing does. The same holds for the marker of a
-- booking stored hidden from the start (a hiding rule at import).
--
-- Expand only (ADR 0011): two functions replaced with versions that write what they wrote before for
-- every row but a hidden booking's; the previous release writes through them unchanged.
-- +goose Up
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION lh_history_update() RETURNS trigger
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
    -- A booking hidden from some members (household-visible, hidden_by set): private history, and hiding
    -- it hides its earlier household history as un-sharing does. Only transactions have the column; the
    -- nested IF keeps the field out of the other tables' plans.
    IF TG_TABLE_NAME = 'transactions' AND vis = 'household' THEN
        IF OLD.hidden_by IS NOT NULL OR NEW.hidden_by IS NOT NULL THEN
            vis := 'private';
            IF OLD.hidden_by IS NULL AND NEW.owner_id = who THEN
                UPDATE entity_changes SET visibility = 'private'
                 WHERE table_name = TG_TABLE_NAME AND row_id = NEW.id AND visibility = 'household';
            END IF;
        END IF;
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

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION lh_history_marker() RETURNS trigger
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
    IF TG_OP = 'INSERT' AND TG_TABLE_NAME = 'transactions' THEN
        -- A booking stored hidden (a hiding rule at import) leaves a private marker only.
        INSERT INTO entity_changes (owner_id, household_id, visibility, table_name, row_id, op,
                                    actor_kind, actor_id, run_id, run_label)
        SELECT n.owner_id, n.household_id, CASE WHEN n.hidden_by IS NOT NULL THEN 'private' ELSE n.visibility END,
               TG_TABLE_NAME, n.id, 'insert', a.actor, who, a.run, a.label
          FROM new_rows n
         WHERE n.owner_id = who OR (n.visibility = 'household' AND n.hidden_by IS NULL);
    ELSIF TG_OP = 'INSERT' THEN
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

-- +goose Down
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION lh_history_marker() RETURNS trigger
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

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION lh_history_update() RETURNS trigger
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
