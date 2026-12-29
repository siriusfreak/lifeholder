-- Source health «Состояние» (ARCHITECTURE.md §9.58, backlog item 10): per member, what the scan of
-- River's job table remembers beyond River's 24 h retention of finished jobs — the last success and
-- the run of failures per job kind (only kinds of the member's own jobs and of unscoped system jobs;
-- never args, only the redacted error class), and the open «source failing» alert per source.
-- Everything is the member's own and private (CHECK visibility = 'private'): the spouse never sees
-- the owner's mail, bank or broker sources.
-- +goose Up
CREATE TABLE syshealth_kinds (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id        uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    household_id    uuid NOT NULL REFERENCES households (id) ON DELETE CASCADE,
    visibility      text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    kind            text NOT NULL CHECK (length(kind) BETWEEN 1 AND 100),
    source          text NOT NULL CHECK (length(source) BETWEEN 1 AND 40),
    system          boolean NOT NULL DEFAULT false,
    last_success_at timestamptz,
    last_failure_at timestamptz,
    failures        integer NOT NULL DEFAULT 0 CHECK (failures >= 0),
    last_error      text NOT NULL DEFAULT '' CHECK (length(last_error) <= 200),
    -- per subject (a hash of the job args' account_id / connection_id, never the id itself): the same
    -- record, so one failing account is not hidden by another's success; at most 50 per kind.
    subjects        jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(subjects) = 'object'),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, kind)
);

CREATE TABLE syshealth_alerts (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    household_id uuid NOT NULL REFERENCES households (id) ON DELETE CASCADE,
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    source       text NOT NULL CHECK (length(source) BETWEEN 1 AND 40),
    task_key     text NOT NULL,
    alerted_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, source)
);

SELECT lh_enable_rls('syshealth_kinds');
SELECT lh_enable_rls('syshealth_alerts');
CREATE TRIGGER syshealth_kinds_touch BEFORE UPDATE ON syshealth_kinds FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

GRANT SELECT, INSERT, UPDATE, DELETE ON syshealth_kinds, syshealth_alerts TO lifeholder_app;
GRANT SELECT ON syshealth_kinds, syshealth_alerts TO lifeholder_backup;

-- +goose Down
DROP TABLE syshealth_alerts;
DROP TABLE syshealth_kinds;
