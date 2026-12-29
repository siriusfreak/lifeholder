-- Deadlines as to-dos (roadmap #1): a task can be snoozed (hidden from the open list until a day),
-- escalated (priority high) and recur (the next occurrence is created when one is done). Deleting
-- a task that has a dedupe key leaves a tombstone, so a module, a rule or the documents → tasks
-- sync does not bring it back under the same key (a dismissed task keeps its key anyway).
-- +goose Up
ALTER TABLE tasks
    ADD COLUMN snoozed_until date,
    ADD COLUMN priority      text NOT NULL DEFAULT 'normal' CONSTRAINT tasks_priority_check CHECK (priority IN ('normal', 'high')),
    ADD COLUMN escalated_at  timestamptz,
    ADD COLUMN recurrence    text CONSTRAINT tasks_recurrence_check CHECK (recurrence IN ('monthly', 'quarterly', 'yearly')),
    -- The first occurrence of a recurring series (its own id for the first one).
    ADD COLUMN series_id     uuid,
    -- The nominal day a recurring series counts from (before any weekend/holiday shift), so the
    -- occurrences do not drift; NULL when not recurring.
    ADD COLUMN recur_anchor  date,
    -- When a person last changed the title, due day, visibility or priority: a module that made
    -- the task (the documents → tasks sync) then leaves those alone.
    ADD COLUMN edited_at     timestamptz,
    ADD CONSTRAINT tasks_escalated_check CHECK ((priority = 'high') = (escalated_at IS NOT NULL));
CREATE INDEX tasks_due_idx ON tasks (household_id, due_on) WHERE status = 'open' AND due_on IS NOT NULL;
CREATE INDEX tasks_source_idx ON tasks (owner_id, source_kind, source_id) WHERE source_kind IS NOT NULL;

-- A deleted task's dedupe key: CreateTask with that key creates nothing. Private: it only tells
-- the owner's own modules that the owner removed the to-do.
CREATE TABLE task_tombstones (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    dedupe_key   text NOT NULL CHECK (length(dedupe_key) BETWEEN 1 AND 200),
    deleted_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, dedupe_key)
);
SELECT lh_enable_rls('task_tombstones');
GRANT SELECT ON task_tombstones TO lifeholder_backup;

-- +goose Down
DROP TABLE task_tombstones;
DROP INDEX tasks_source_idx;
DROP INDEX tasks_due_idx;
ALTER TABLE tasks
    DROP CONSTRAINT tasks_escalated_check,
    DROP COLUMN edited_at,
    DROP COLUMN recur_anchor,
    DROP COLUMN series_id,
    DROP COLUMN recurrence,
    DROP COLUMN escalated_at,
    DROP COLUMN priority,
    DROP COLUMN snoozed_until;
