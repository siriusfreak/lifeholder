-- +goose Up
-- Small tax checks (ARCHITECTURE.md §9.64): the bAV employer-subsidy check (§1a Abs. 1a BetrAVG) needs
-- the employer's own bAV contribution a payslip prints as a wage line («AG-Zuschuss bAV»), kept apart
-- from the employee's Entgeltumwandlung (payroll ParserVersion 5; payroll.reparse re-reads older rows
-- with the deterministic parsers only). The column inherits payslips' RLS (owner/household/visibility
-- policies unchanged); no new table, so no new policies. The other checks (§39a, Freistellungsauftrag,
-- Kirchensteuer, ELSTER notice mail) store nothing of their own: findings, to-dos through tasks/port.
ALTER TABLE payslips ADD COLUMN bav_employer numeric(14,2) CHECK (bav_employer IS NULL OR bav_employer >= 0);

-- +goose Down
ALTER TABLE payslips DROP COLUMN IF EXISTS bav_employer;
