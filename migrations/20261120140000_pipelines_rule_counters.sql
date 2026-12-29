-- §9.11: a rule's run count and last-run time must never be stored on the rule row. A private rule on a
-- mail.* trigger counts the owner's private mail; once the owner shares the rule, the spouse could read
-- those counters through pipeline_rules RLS. The counters are now derived per reader from the
-- pipeline_runs rows RLS lets that reader see (internal/pipelines/store.go ruleColumns), so a shared
-- rule shows the spouse only runs that are themselves visible to them.
-- +goose Up
ALTER TABLE pipeline_rules DROP COLUMN run_count, DROP COLUMN last_run_at;
CREATE INDEX pipeline_runs_rule_matched_idx ON pipeline_runs (rule_id, created_at DESC) WHERE status = 'matched';

-- +goose Down
DROP INDEX pipeline_runs_rule_matched_idx;
ALTER TABLE pipeline_rules
    ADD COLUMN run_count integer NOT NULL DEFAULT 0 CHECK (run_count >= 0),
    ADD COLUMN last_run_at timestamptz;
