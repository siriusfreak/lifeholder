-- Kind of a payslip's equity compensation (payslips.equity): 'rsu' (vested units, taxed on the
-- shares' full value), 'purchase' (ESPP / Mitarbeiteraktien, taxed on the discount only) or ''
-- (unknown). Invest reads it (port.EquityVest.Kind) to suggest a lot's cost basis. Rows written
-- before are read again by payroll.reparse (ParserVersion 3), which fills the kind from the
-- wage-type labels.
-- +goose Up
ALTER TABLE payslips ADD COLUMN equity_kind text NOT NULL DEFAULT ''
    CHECK (equity_kind IN ('', 'rsu', 'purchase'));

-- +goose Down
ALTER TABLE payslips DROP COLUMN equity_kind;
