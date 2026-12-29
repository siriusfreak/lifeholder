-- Recurring tasks, chore rotation and yearly admin checks (backlog item 3, §9.23).
--   * Any interval: every N days, weeks, months or years (recurrence 'custom' + recur_every/recur_unit;
--     the presets monthly/quarterly/yearly stay as they are), counted from the due day (default,
--     anchored as before) or from the day an occurrence was done (recur_from = 'completion').
--   * Household chores have an assignee (a member of the household) and may alternate between the
--     two members (rotation = 'alternate'): the next occurrence goes to the other one; a swap hands
--     one occurrence over, a skip moves on without using up a turn. Private tasks have no assignee.
--   * completed_by records who ticked a task off, for the month's «who did what» (household tasks).
--   * task_templates: the opt-in template pack (smoke alarms, descaling, bike service, ELSTER
--     certificate, Schufa self-disclosure, Rundfunkbeitrag check, dental Bonusheft). A household
--     template exists once per household; a private one once per member.
-- +goose Up
ALTER TABLE tasks DROP CONSTRAINT tasks_recurrence_check;
ALTER TABLE tasks
    ADD CONSTRAINT tasks_recurrence_check CHECK (recurrence IN ('monthly', 'quarterly', 'yearly', 'custom')),
    ADD COLUMN recur_every  smallint CONSTRAINT tasks_recur_every_check CHECK (recur_every BETWEEN 1 AND 999),
    ADD COLUMN recur_unit   text CONSTRAINT tasks_recur_unit_check CHECK (recur_unit IN ('day', 'week', 'month', 'year')),
    ADD COLUMN recur_from   text NOT NULL DEFAULT 'due' CONSTRAINT tasks_recur_from_check CHECK (recur_from IN ('due', 'completion')),
    ADD COLUMN assignee_id  uuid REFERENCES users (id),
    ADD COLUMN rotation     text NOT NULL DEFAULT 'none' CONSTRAINT tasks_rotation_check CHECK (rotation IN ('none', 'alternate')),
    ADD COLUMN completed_by uuid REFERENCES users (id),
    ADD CONSTRAINT tasks_custom_recur_check
        CHECK ((recurrence IS NOT DISTINCT FROM 'custom') = (recur_every IS NOT NULL AND recur_unit IS NOT NULL)),
    -- Only a shared task is assigned; alternating needs someone to start with.
    ADD CONSTRAINT tasks_assignee_check
        CHECK ((visibility = 'household' OR assignee_id IS NULL) AND (rotation = 'none' OR assignee_id IS NOT NULL));
CREATE INDEX tasks_done_month_idx ON tasks (household_id, completed_at) WHERE status = 'done' AND visibility = 'household';

CREATE TABLE task_templates (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id        uuid NOT NULL REFERENCES users (id),
    household_id    uuid NOT NULL REFERENCES households (id),
    visibility      text NOT NULL CHECK (visibility IN ('private', 'household')),
    template_key    text NOT NULL CHECK (template_key ~ '^[a-z][a-z0-9_]{0,40}$'),
    enabled         boolean NOT NULL DEFAULT true,
    -- ELSTER certificate only: when it expires (the renewal to-do is due 80 days before).
    cert_expires_on date,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, template_key)
);
CREATE UNIQUE INDEX task_templates_household_key ON task_templates (household_id, template_key) WHERE visibility = 'household';
SELECT lh_enable_rls('task_templates');
CREATE TRIGGER task_templates_touch BEFORE UPDATE ON task_templates FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
-- Co-owned exception: either member may switch a household template off or on (as tasks_update_shared).
CREATE POLICY task_templates_update_shared ON task_templates FOR UPDATE
    USING (household_id = (SELECT lh_household_id()) AND visibility = 'household')
    WITH CHECK (household_id = (SELECT lh_household_id()) AND visibility = 'household');
-- The daily Rundfunkbeitrag check fans out over the enabled household templates.
GRANT SELECT (template_key, enabled, visibility) ON task_templates TO lifeholder_system;
GRANT SELECT ON task_templates TO lifeholder_backup;

-- +goose Down
DROP TABLE task_templates;
DROP INDEX tasks_done_month_idx;
ALTER TABLE tasks
    DROP CONSTRAINT tasks_assignee_check,
    DROP CONSTRAINT tasks_custom_recur_check,
    DROP CONSTRAINT tasks_recurrence_check;
-- An interval the old schema cannot express stops recurring (the task itself stays). The rewrite
-- must see every member's rows: lifeholder_owner does not bypass the forced RLS.
ALTER TABLE tasks NO FORCE ROW LEVEL SECURITY;
UPDATE tasks SET recurrence = NULL, series_id = NULL, recur_anchor = NULL WHERE recurrence = 'custom';
ALTER TABLE tasks FORCE ROW LEVEL SECURITY;
ALTER TABLE tasks
    DROP COLUMN completed_by,
    DROP COLUMN rotation,
    DROP COLUMN assignee_id,
    DROP COLUMN recur_from,
    DROP COLUMN recur_unit,
    DROP COLUMN recur_every,
    ADD CONSTRAINT tasks_recurrence_check CHECK (recurrence IN ('monthly', 'quarterly', 'yearly'));
