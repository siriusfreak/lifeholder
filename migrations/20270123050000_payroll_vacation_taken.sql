-- +goose Up
-- Calendar completeness (tax rule R134): a payslip's vacation counter, the days of leave taken so far
-- in the year as printed («Url.Tg.gen.», «Urlaub genommen»; payroll ParserVersion 6, the LLM fallback
-- reads it too). The tax module compares it with the vacation days marked in the calendar. The column
-- inherits payslips' RLS (owner/household/visibility policies unchanged); no new table, no new policies.
ALTER TABLE payslips ADD COLUMN vacation_taken numeric(4,1)
    CHECK (vacation_taken IS NULL OR (vacation_taken >= 0 AND vacation_taken <= 366));

-- +goose Down
ALTER TABLE payslips DROP COLUMN IF EXISTS vacation_taken;
