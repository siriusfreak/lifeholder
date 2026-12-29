-- Rules engine (ARCHITECTURE.md §5.7, §9.2, §9.3): rules = trigger event kind + expr condition + ordered
-- action steps; pipeline_runs is the journal of rule runs that matched (or failed / were loop-cut).
-- A private rule sees only its owner's events, a household rule only household-visible events; both run
-- in the rule owner's scope and only ever create proposed_actions.
-- +goose Up
CREATE TABLE pipeline_rules (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    name         text NOT NULL CHECK (length(btrim(name)) BETWEEN 1 AND 200),
    trigger_kind text NOT NULL CHECK (trigger_kind ~ '^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$'),
    condition    text NOT NULL DEFAULT '' CHECK (length(condition) <= 4000),
    -- [{"action": "task.create", "params": {...}, "auto": false}], validated by the module.
    steps        jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(steps) = 'array'),
    enabled      boolean NOT NULL DEFAULT false,
    -- Proposed by the agent and not reviewed yet: shown as "пробный прогон" until the owner enables it.
    trial        boolean NOT NULL DEFAULT false,
    origin       text NOT NULL CHECK (origin IN ('system', 'user', 'agent')),
    -- Built-in rules are seeded per user under a stable key; NULL for user and agent rules.
    system_key   text CHECK (system_key ~ '^[a-z][a-z0-9_.]*$'),
    run_count    integer NOT NULL DEFAULT 0 CHECK (run_count >= 0),
    last_run_at  timestamptz,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, system_key),
    CHECK ((origin = 'system') = (system_key IS NOT NULL)),
    CHECK (NOT (trial AND enabled))
);
CREATE INDEX pipeline_rules_trigger_idx ON pipeline_rules (household_id, trigger_kind) WHERE enabled;

CREATE TABLE pipeline_runs (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    rule_id      uuid NOT NULL REFERENCES pipeline_rules (id) ON DELETE CASCADE,
    event_id     uuid NOT NULL REFERENCES events (id),
    event_kind   text NOT NULL,
    subject_kind text NOT NULL,
    subject_id   uuid NOT NULL,
    -- matched: condition true, proposals created; failed: condition or params failed at runtime;
    -- loop_cut: the event was too deep in a rule → action → event chain.
    status       text NOT NULL CHECK (status IN ('matched', 'failed', 'loop_cut')),
    error        text CHECK (length(error) <= 1000),
    -- [{"action": "task.create", "proposal_id": "...", "auto": true}]
    steps        jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(steps) = 'array'),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    -- One run per rule and event: a retried dispatch or worker is a no-op.
    UNIQUE (rule_id, event_id)
);
CREATE INDEX pipeline_runs_household_idx ON pipeline_runs (household_id, created_at DESC, id DESC);
CREATE INDEX pipeline_runs_rule_idx ON pipeline_runs (rule_id, created_at DESC);

SELECT lh_enable_rls('pipeline_rules');
SELECT lh_enable_rls('pipeline_runs');
CREATE TRIGGER pipeline_rules_touch BEFORE UPDATE ON pipeline_rules FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

-- The run journal is append-only for the app.
REVOKE UPDATE, DELETE ON pipeline_runs FROM lifeholder_app;
GRANT SELECT ON pipeline_rules, pipeline_runs TO lifeholder_backup;

-- +goose Down
DROP TABLE pipeline_runs;
DROP TABLE pipeline_rules;
