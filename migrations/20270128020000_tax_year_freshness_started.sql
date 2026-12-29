-- The start of a member's latest evaluation of a year (ARCHITECTURE.md §9.88), stamped before it reads. An
-- evaluation about to write findings skips when a later one has started since: that one read data at least as new,
-- so an older run that commits last can no longer overwrite its findings (a follow-up rerun runs while the run it
-- follows is still working). evaluated_at stays the start of the last evaluation that wrote.
-- +goose Up
ALTER TABLE tax_year_freshness ADD COLUMN started_at timestamptz;

-- +goose Down
ALTER TABLE tax_year_freshness DROP COLUMN started_at;
