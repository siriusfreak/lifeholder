-- +goose Up
-- The «Sell to Cover» credit of an RSU vest month (DATEV wage type 9020): what the shares sold at
-- vest to pay the tax brought. The vest value minus it is what reached the broker (invest's
-- transfer lot suggestion). Filled by the parser (ParserVersion 4; payroll.reparse backfills).
ALTER TABLE payslips ADD COLUMN equity_sold numeric(14, 2) CHECK (equity_sold > 0);

-- +goose Down
ALTER TABLE payslips DROP COLUMN equity_sold;
