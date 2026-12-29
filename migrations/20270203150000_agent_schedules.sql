-- Scheduled agent runs and standing instructions (AGENT-FIRST §4, §5д; «Система → Агенты →
-- Расписания», «Постоянные инструкции»).
--
-- agent_schedules: a member's scenario for the in-app assistant without a person: its prompt, when
-- (a small RRULE: FREQ=DAILY|WEEKLY|MONTHLY with BYDAY, BYMONTHDAY, BYHOUR, BYMINUTE, in tz), paused,
-- the budget of one run (model tokens, steps, plans) and whether it may read the owner's mail. The
-- periodic job agent.schedule_tick enumerates due rows (the system role sees only ids, paused and
-- next_run_at) and queues agent.scheduled_run in the owner's scope. A run only reads and plans (the
-- policy ceiling of surface schedule is «in the app»). Private to the owner.
--
-- agent_schedule_runs: the history of runs: status (running, done, waiting: plans wait for the
-- person, budget: stopped over budget, failed, superseded: its open plans were replaced by a later
-- run), counts, tokens and steps used, the conversation that holds the transcript and the plans it
-- made (proposed_actions ids). Private to the owner.
--
-- agent_instructions: rules a person writes for their agents («№3 v2»): only a person writes them
-- (the server refuses agent callers), private or shared with the household; either member edits or
-- switches off a shared one, only its owner deletes it. no is the household's running number.
-- agent_instruction_versions: every saved text, by whom (owner_id = the editor), visible like its
-- instruction. agent_instruction_uses: where an answer or a run quoted «№N», private to whoever ran
-- the agent.
-- +goose Up
CREATE TABLE agent_schedules (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id      uuid NOT NULL REFERENCES users (id),
    household_id  uuid NOT NULL REFERENCES households (id),
    visibility    text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    name          text NOT NULL CHECK (length(name) BETWEEN 1 AND 80),
    prompt        text NOT NULL CHECK (length(prompt) BETWEEN 1 AND 2000),
    rrule         text NOT NULL CHECK (length(rrule) <= 200),
    tz            text NOT NULL DEFAULT 'Europe/Berlin' CHECK (length(tz) <= 64),
    paused        boolean NOT NULL DEFAULT false,
    allow_mail    boolean NOT NULL DEFAULT false,
    token_budget  integer NOT NULL DEFAULT 40000 CHECK (token_budget BETWEEN 1000 AND 500000),
    max_steps     integer NOT NULL DEFAULT 25 CHECK (max_steps BETWEEN 2 AND 30),
    max_plans     integer NOT NULL DEFAULT 20 CHECK (max_plans BETWEEN 1 AND 50),
    next_run_at   timestamptz,
    last_run_at   timestamptz,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX agent_schedules_due_idx ON agent_schedules (next_run_at) WHERE NOT paused;
CREATE INDEX agent_schedules_owner_idx ON agent_schedules (owner_id, created_at);
SELECT lh_enable_rls('agent_schedules');
GRANT SELECT (paused, next_run_at) ON agent_schedules TO lifeholder_system;
CREATE TRIGGER agent_schedules_touch BEFORE UPDATE ON agent_schedules FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
GRANT SELECT ON agent_schedules TO lifeholder_backup;

CREATE TABLE agent_schedule_runs (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id        uuid NOT NULL REFERENCES users (id),
    household_id    uuid NOT NULL REFERENCES households (id),
    visibility      text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    schedule_id     uuid NOT NULL REFERENCES agent_schedules (id) ON DELETE CASCADE,
    status          text NOT NULL DEFAULT 'running'
                    CHECK (status IN ('running', 'done', 'waiting', 'budget', 'failed', 'superseded')),
    error_code      text NOT NULL DEFAULT '' CHECK (error_code ~ '^[a-z_]{0,40}$'),
    conversation_id uuid REFERENCES chat_sessions (id) ON DELETE SET NULL,
    plan_ids        uuid[] NOT NULL DEFAULT '{}' CHECK (cardinality(plan_ids) <= 50),
    plans           integer NOT NULL DEFAULT 0,
    calls           integer NOT NULL DEFAULT 0,
    steps           integer NOT NULL DEFAULT 0,
    tokens          integer NOT NULL DEFAULT 0,
    started_at      timestamptz NOT NULL DEFAULT now(),
    finished_at     timestamptz
);
CREATE INDEX agent_schedule_runs_schedule_idx ON agent_schedule_runs (schedule_id, started_at DESC);
SELECT lh_enable_rls('agent_schedule_runs');
GRANT SELECT ON agent_schedule_runs TO lifeholder_backup;

CREATE TABLE agent_instructions (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    no           integer NOT NULL CHECK (no > 0),
    text         text NOT NULL CHECK (length(text) BETWEEN 1 AND 500),
    active       boolean NOT NULL DEFAULT true,
    version      integer NOT NULL DEFAULT 1 CHECK (version > 0),
    edited_by    uuid NOT NULL REFERENCES users (id),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (household_id, no)
);
SELECT lh_enable_rls('agent_instructions');
-- Either member edits a shared instruction (text, active, version); the guard trigger keeps its
-- owner and visibility.
CREATE POLICY agent_instructions_update_shared ON agent_instructions FOR UPDATE
    USING (household_id = (SELECT lh_household_id()) AND visibility = 'household')
    WITH CHECK (household_id = (SELECT lh_household_id()) AND visibility = 'household');
CREATE TRIGGER agent_instructions_touch BEFORE UPDATE ON agent_instructions FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
GRANT SELECT ON agent_instructions TO lifeholder_backup;

CREATE TABLE agent_instruction_versions (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id       uuid NOT NULL REFERENCES users (id),
    household_id   uuid NOT NULL REFERENCES households (id),
    visibility     text NOT NULL CHECK (visibility IN ('private', 'household')),
    instruction_id uuid NOT NULL REFERENCES agent_instructions (id) ON DELETE CASCADE,
    version        integer NOT NULL CHECK (version > 0),
    text           text NOT NULL CHECK (length(text) BETWEEN 1 AND 500),
    active         boolean NOT NULL,
    created_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (instruction_id, version)
);
SELECT lh_enable_rls('agent_instruction_versions');
GRANT SELECT, INSERT, DELETE ON agent_instruction_versions TO lifeholder_app;
REVOKE UPDATE ON agent_instruction_versions FROM lifeholder_app;
-- The owner of a shared instruction deletes it with every member's versions (ON DELETE CASCADE
-- runs as the table owner, so RLS does not stop it).
GRANT SELECT ON agent_instruction_versions TO lifeholder_backup;

CREATE TABLE agent_instruction_uses (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id        uuid NOT NULL REFERENCES users (id),
    household_id    uuid NOT NULL REFERENCES households (id),
    visibility      text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    instruction_id  uuid NOT NULL REFERENCES agent_instructions (id) ON DELETE CASCADE,
    version         integer NOT NULL,
    conversation_id uuid REFERENCES chat_sessions (id) ON DELETE SET NULL,
    run_id          uuid REFERENCES agent_schedule_runs (id) ON DELETE SET NULL,
    created_at      timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX agent_instruction_uses_idx ON agent_instruction_uses (instruction_id, created_at DESC);
SELECT lh_enable_rls('agent_instruction_uses');
GRANT SELECT, INSERT, DELETE ON agent_instruction_uses TO lifeholder_app;
REVOKE UPDATE ON agent_instruction_uses FROM lifeholder_app;

-- +goose Down
DROP TABLE agent_instruction_uses;
DROP TABLE agent_instruction_versions;
DROP TABLE agent_instructions;
DROP TABLE agent_schedule_runs;
DROP TABLE agent_schedules;
