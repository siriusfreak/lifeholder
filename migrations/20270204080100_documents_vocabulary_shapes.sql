-- Where a document came from becomes a shape (ADR 0002 §3, roadmap F5): documents.source and the
-- sources a member's scan profile watches (document_scan_profiles.sources). Which sources exist is
-- the vocabulary registry's (internal/platform/vocab): documents registers today's upload, gmail,
-- drive and broker, a plugin that imports files adds its own; the write paths check against it.
-- The profile keeps one to twenty sources (four before: one per source there was), each of the
-- name shape; as text a text[] of such names is exactly '{a,b}', which the pattern checks.
-- Expand only: every value the previous release writes still passes, nothing is rewritten.
-- +goose Up
ALTER TABLE documents
    DROP CONSTRAINT documents_source_check,
    ADD CONSTRAINT documents_source_check CHECK (source ~ '^[a-z][a-z0-9_]{0,39}$');
ALTER TABLE document_scan_profiles
    DROP CONSTRAINT document_scan_profiles_sources_check,
    ADD CONSTRAINT document_scan_profiles_sources_check CHECK (cardinality(sources) BETWEEN 1 AND 20
        AND sources::text ~ '^\{[a-z][a-z0-9_]{0,39}(,[a-z][a-z0-9_]{0,39})*\}$');

-- +goose Down
-- Restores the closed lists; fails while a plugin's source is stored, which is the point.
ALTER TABLE document_scan_profiles
    DROP CONSTRAINT document_scan_profiles_sources_check,
    ADD CONSTRAINT document_scan_profiles_sources_check CHECK (cardinality(sources) BETWEEN 1 AND 4
        AND sources <@ ARRAY['upload', 'gmail', 'drive', 'broker']);
ALTER TABLE documents
    DROP CONSTRAINT documents_source_check,
    ADD CONSTRAINT documents_source_check CHECK (source IN ('upload', 'gmail', 'drive', 'broker'));
