-- +goose Up
-- A deadline announced because of a private finding (R021: unused stock losses at a domestic
-- broker) must not enter the household's tax_years.announced_deadlines: that alone would tell the
-- spouse about the owner's losses. The private announcement is remembered on the finding instead.
ALTER TABLE tax_findings ADD COLUMN deadline_announced boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE tax_findings DROP COLUMN deadline_announced;
