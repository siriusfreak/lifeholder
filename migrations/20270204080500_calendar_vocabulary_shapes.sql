-- Where a workday's evidence came from becomes a shape (ADR 0002 §3, roadmap F5):
-- workday_evidence.source and .origin, workday_log.source. Which values exist is the vocabulary
-- registry's (internal/platform/vocab): calendar registers exactly the lists these CHECKs had, a
-- time-off plugin (HiBob, X8) adds its own; the write paths check against it.
-- workday_evidence_check1 ((source = 'mail') = (origin = 'mail')) stays as it is.
-- Expand only: every value the previous release writes still passes, nothing is rewritten.
-- +goose Up
ALTER TABLE workday_evidence
    DROP CONSTRAINT workday_evidence_source_check,
    ADD CONSTRAINT workday_evidence_source_check CHECK (source ~ '^[a-z][a-z0-9_]{0,39}$'),
    DROP CONSTRAINT workday_evidence_origin_check,
    ADD CONSTRAINT workday_evidence_origin_check CHECK (origin ~ '^[a-z][a-z0-9_]{0,39}$');
ALTER TABLE workday_log
    DROP CONSTRAINT workday_log_source_check,
    ADD CONSTRAINT workday_log_source_check CHECK (source ~ '^[a-z][a-z0-9_]{0,39}$');

-- +goose Down
-- Restores the closed lists; fails while a plugin's value is stored, which is the point.
ALTER TABLE workday_log
    DROP CONSTRAINT workday_log_source_check,
    ADD CONSTRAINT workday_log_source_check CHECK (source IN ('user', 'calendar', 'rule', 'default', 'mail', 'hibob'));
ALTER TABLE workday_evidence
    DROP CONSTRAINT workday_evidence_origin_check,
    ADD CONSTRAINT workday_evidence_origin_check CHECK (origin IN ('mail', 'ics', 'file')),
    DROP CONSTRAINT workday_evidence_source_check,
    ADD CONSTRAINT workday_evidence_source_check CHECK (source IN ('mail', 'hibob'));
