-- HiBob time off through a pasted browser request (ARCHITECTURE.md §9.73): the person pastes a «Copy as
-- cURL» of app.hibob.com and the calendar reads the time-off log once with that session. Nothing of the
-- session (cookies, JWT) is stored; the days land in workday_evidence under origin 'file' with the export's
-- refs, so the export and the sync never count a day twice.
--  * workday_evidence.kind gains 'off': a leave policy that is neither vacation-like nor sick (parental,
--    unpaid, special leave) is a day off for another reason.
--  * workday_sources.hibob_api_at: when the last such sync stored its result.
-- +goose Up
ALTER TABLE workday_evidence DROP CONSTRAINT workday_evidence_kind_check;
ALTER TABLE workday_evidence ADD CONSTRAINT workday_evidence_kind_check
    CHECK (kind IN ('office', 'home_office', 'business_trip', 'vacation', 'sick', 'off'));
ALTER TABLE workday_sources ADD COLUMN hibob_api_at timestamptz;

-- +goose Down
ALTER TABLE workday_sources DROP COLUMN hibob_api_at;
ALTER TABLE workday_evidence NO FORCE ROW LEVEL SECURITY;
DELETE FROM workday_evidence WHERE kind = 'off';
ALTER TABLE workday_evidence FORCE ROW LEVEL SECURITY;
ALTER TABLE workday_evidence DROP CONSTRAINT workday_evidence_kind_check;
ALTER TABLE workday_evidence ADD CONSTRAINT workday_evidence_kind_check
    CHECK (kind IN ('office', 'home_office', 'business_trip', 'vacation', 'sick'));
