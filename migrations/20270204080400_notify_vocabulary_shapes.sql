-- A notification channel's kind becomes a shape (ADR 0002 §3, roadmap F5). Which kinds exist is the
-- vocabulary registry's (internal/platform/vocab): notify registers ntfy and webhook, a channel
-- plugin adds its own; the write path checks against it.
-- Expand only: every value the previous release writes still passes, nothing is rewritten.
-- +goose Up
ALTER TABLE notify_channels
    DROP CONSTRAINT notify_channels_kind_check,
    ADD CONSTRAINT notify_channels_kind_check CHECK (kind ~ '^[a-z][a-z0-9_]{0,39}$');

-- +goose Down
-- Restores the closed list; fails while a plugin's channel is stored, which is the point.
ALTER TABLE notify_channels
    DROP CONSTRAINT notify_channels_kind_check,
    ADD CONSTRAINT notify_channels_kind_check CHECK (kind IN ('ntfy', 'webhook'));
