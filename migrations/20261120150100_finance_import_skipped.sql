-- Statement imports report how many rows were skipped because they were booked before the
-- household's "load data since" date (households.history_start).
-- +goose Up
ALTER TABLE finance_imports
    ADD COLUMN skipped_old int NOT NULL DEFAULT 0 CONSTRAINT finance_imports_skipped_old_check CHECK (skipped_old >= 0);

-- +goose Down
ALTER TABLE finance_imports DROP COLUMN skipped_old;
