-- English is the default UI and backend language (ARCHITECTURE.md §9.8): a member seeded from now
-- on (HOUSEHOLD_MEMBERS, first start of a new installation) starts in English and switches in the
-- profile menu. Only the column default changes: users.locale is NOT NULL, so every existing member
-- already has a stored value and keeps it (an installation that ran in Russian stays Russian).
-- +goose Up
ALTER TABLE users ALTER COLUMN locale SET DEFAULT 'en';

-- +goose Down
ALTER TABLE users ALTER COLUMN locale SET DEFAULT 'ru';
