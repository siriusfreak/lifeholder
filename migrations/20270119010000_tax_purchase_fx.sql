-- A foreign-currency purchase without an EUR booking counts at the ECB reference rate of its day
-- (ARCHITECTURE.md §9.72): the register keeps the fixing it used. fx_rate is the ECB quote (units
-- of the currency per euro), fx_rate_day the fixing's day (the purchase day, or the last earlier
-- business day: weekends and TARGET holidays have no fixing). Both are set only for fx_source
-- 'ecb'; an EUR booking linked later replaces them on the next refresh (fx_source 'booking').
-- +goose Up
ALTER TABLE tax_purchases ADD COLUMN fx_rate numeric(18, 8) CHECK (fx_rate > 0);
ALTER TABLE tax_purchases ADD COLUMN fx_rate_day date;
ALTER TABLE tax_purchases ADD CONSTRAINT tax_purchases_fx_stamp_check CHECK (
    (fx_rate IS NULL AND fx_rate_day IS NULL)
    OR (coalesce(fx_source, '') = 'ecb' AND fx_rate IS NOT NULL AND fx_rate_day IS NOT NULL AND fx_rate_day <= paid_on));

-- +goose Down
ALTER TABLE tax_purchases DROP CONSTRAINT tax_purchases_fx_stamp_check;
ALTER TABLE tax_purchases DROP COLUMN fx_rate_day;
ALTER TABLE tax_purchases DROP COLUMN fx_rate;
