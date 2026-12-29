-- Household setting "load data since" (Settings → Household): mail and bank imports read nothing
-- booked or received before this date. Existing households get the default 2025-01-01 from the
-- column default. The households UPDATE policy (platform_households_users) already limits a member
-- to their own household, so either member may change it and nobody can touch another household.
-- +goose Up
ALTER TABLE households
    ADD COLUMN history_start date NOT NULL DEFAULT DATE '2025-01-01'
        CONSTRAINT households_history_start_check CHECK (history_start >= DATE '2000-01-01');

-- +goose Down
ALTER TABLE households DROP COLUMN history_start;
