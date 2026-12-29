-- To-dos and deadlines (ARCHITECTURE.md §3 tasks): created by hand, by the task.create action that rules,
-- chat and the agent propose, and by other modules through tasks/port (tax deadlines). Standard RLS; a task
-- shared with the household may be ticked off or edited by either member (co-owned exception, §9.1).
-- +goose Up
CREATE TABLE tasks (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    title        text NOT NULL CHECK (length(btrim(title)) BETWEEN 1 AND 300),
    notes        text NOT NULL DEFAULT '' CHECK (length(notes) <= 4000),
    due_on       date,
    status       text NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'done', 'dismissed')),
    completed_at timestamptz,
    -- What the task is about (a document, a shipment, a bank connection, ...): ids only, the UI resolves
    -- them under the viewer's RLS. No FK: subjects live in other modules.
    source_kind  text CHECK (source_kind ~ '^[a-z][a-z0-9_]*$'),
    source_id    uuid,
    -- user = created in the UI, action = executed proposal (rule, chat, agent), module = another module
    -- through tasks/port.
    origin       text NOT NULL CHECK (origin IN ('user', 'action', 'module')),
    -- Idempotency: one task per executed proposal; one task per (owner, dedupe_key) for module/rule
    -- created tasks such as "renew the DKB consent before 2027-05-01".
    proposal_id  uuid UNIQUE REFERENCES proposed_actions (id),
    dedupe_key   text CHECK (length(dedupe_key) BETWEEN 1 AND 200),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, dedupe_key),
    CHECK ((source_kind IS NULL) = (source_id IS NULL)),
    CHECK ((status = 'open') = (completed_at IS NULL))
);
CREATE INDEX tasks_household_open_idx ON tasks (household_id, status, due_on NULLS LAST, created_at DESC);

SELECT lh_enable_rls('tasks');
CREATE TRIGGER tasks_touch BEFORE UPDATE ON tasks FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

-- Co-owned exception: a shared to-do can be completed or edited by the other member too. The guard
-- trigger from lh_enable_rls still keeps owner_id fixed and visibility owner-only.
CREATE POLICY tasks_update_shared ON tasks FOR UPDATE
    USING (household_id = (SELECT lh_household_id()) AND visibility = 'household')
    WITH CHECK (household_id = (SELECT lh_household_id()) AND visibility = 'household');

GRANT SELECT ON tasks TO lifeholder_backup;

-- +goose Down
DROP TABLE tasks;
