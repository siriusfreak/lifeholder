-- The rent register's German law moves behind rent.Law (ADR 0004 §5, roadmap K9): its rent kinds,
-- step kinds and request kinds become shapes (ADR 0002 §3). The stored values ('standard',
-- 'index', 'staffel'; '558', '557a', '557b', '559', '560', ...) stay as the German law's legacy
-- keys and are never rewritten; another country's law writes namespaced keys ("nl:punten"), which
-- the register checks in Go against the household's law.
-- rent_leases.attrs holds the law's attributes of a tenancy (rentlaw.Law.LeaseSchema; the German
-- law: where the Berlin Verordnungen apply). city stays and is still written, so the previous
-- release reads every tenancy as before; its CHECK goes in a later contract step.
-- Expand only: every value the previous release writes still passes, nothing is rewritten.
-- +goose Up
ALTER TABLE rent_leases
    ADD COLUMN attrs jsonb NOT NULL DEFAULT '{}'
        CHECK (jsonb_typeof(attrs) = 'object' AND octet_length(attrs::text) <= 4096),
    DROP CONSTRAINT rent_leases_rent_kind_check,
    ADD CONSTRAINT rent_leases_rent_kind_check CHECK (rent_kind ~ '^([a-z]{2}:)?[a-z0-9][a-z0-9_]{0,39}$');
ALTER TABLE rent_steps
    DROP CONSTRAINT rent_steps_kind_check,
    ADD CONSTRAINT rent_steps_kind_check CHECK (kind ~ '^([a-z]{2}:)?[a-z0-9][a-z0-9_]{0,39}$');
ALTER TABLE rent_requests
    DROP CONSTRAINT rent_requests_kind_check,
    ADD CONSTRAINT rent_requests_kind_check CHECK (kind ~ '^([a-z]{2}:)?[a-z0-9][a-z0-9_]{0,39}$');

-- +goose Down
-- Restores the closed lists; fails while another law's value is stored, which is the point.
ALTER TABLE rent_requests
    DROP CONSTRAINT rent_requests_kind_check,
    ADD CONSTRAINT rent_requests_kind_check CHECK (kind IN ('558', '557b'));
ALTER TABLE rent_steps
    DROP CONSTRAINT rent_steps_kind_check,
    ADD CONSTRAINT rent_steps_kind_check
        CHECK (kind IN ('start', '558', '557a', '557b', '559', '560', 'agreement', 'other', 'unknown'));
ALTER TABLE rent_leases
    DROP CONSTRAINT rent_leases_rent_kind_check,
    ADD CONSTRAINT rent_leases_rent_kind_check CHECK (rent_kind IN ('standard', 'index', 'staffel')),
    DROP COLUMN attrs;
