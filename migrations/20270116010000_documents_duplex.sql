-- Duplex-scan pairing «лицевые + оборотные» (ARCHITECTURE.md §9.69): a simplex sheet feeder scans
-- the stack's fronts into one PDF and, after the stack is flipped, the backs into a second one
-- (usually in reverse order, with blank backs). The detector proposes the pair; the owner merges it
-- into one interleaved document (or the agent proposes it); the merge can be undone.
--
-- documents.page_facts: per-page facts of a PDF for the detector — numbers and booleans only, never
-- text (CHECK: no string value anywhere, about 64 KB at most): page count, blank, ink, size, rotation
-- and, from the page model (document_pages.v2), printed page numbers, mid-sentence starts/ends and
-- upside-down pages. Written by the pages job on every run. Excluded from the change history (it is
-- derived from the file, like the extraction).
--
-- document_scan_profiles: one row per member (defaults apply without one): which sources and file
-- names are scanner output, the filename time layout, the pairing window, the back order prior,
-- auto-merge (off) and the accepted/flipped counters that teach the prior. Private (CHECK).
--
-- document_duplex_pairs: one proposed (or decided) pair per (fronts, backs) of an owner. Private
-- (CHECK) and owner-only by RLS: the spouse never sees a pair, even of shared scans. state:
-- proposed → merged | dismissed | stale; merged → undone. A dismissed or undone pair is never
-- proposed again (UNIQUE). A document is in at most one open or merged pair at a time: the partial
-- unique indexes keep it from being the fronts (or the backs) of two such pairs, and the code that
-- records a pair holds a per-owner advisory lock for its check that it is not the backs of one and
-- the fronts of another. signals holds enum codes and points only; prev what the merge changed on the
-- sources (pages state, carried links, dismissed to-dos), so the undo can put it back. Reverting it
-- is the module's own undo (§9.55 history reverts never touch it, so no history triggers here).
-- +goose Up
ALTER TABLE documents
    ADD COLUMN page_facts jsonb CHECK (page_facts IS NULL OR (jsonb_typeof(page_facts) = 'object'
        AND octet_length(page_facts::text) <= 65536
        AND NOT jsonb_path_exists(page_facts, 'strict $.** ? (@.type() == "string")')));

-- page_facts stays out of the history diff (recreate the update trigger with it excluded).
DROP TRIGGER documents_history_upd ON documents;
CREATE TRIGGER documents_history_upd AFTER UPDATE ON documents
    FOR EACH ROW EXECUTE FUNCTION lh_history_update('extracted', 'sha256', 'search_tsv', 'search_label', 'dup_key',
        'page_facts', 'updated_at');

CREATE TABLE document_scan_profiles (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id         uuid NOT NULL REFERENCES users (id) UNIQUE,
    household_id     uuid NOT NULL REFERENCES households (id),
    visibility       text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    enabled          boolean NOT NULL DEFAULT true,
    sources          text[] NOT NULL DEFAULT '{drive}'
        CHECK (cardinality(sources) BETWEEN 1 AND 4 AND sources <@ ARRAY['upload', 'gmail', 'drive', 'broker']),
    filename_pattern text NOT NULL DEFAULT '^(\d{14})_\d{3}\.pdf$' CHECK (length(filename_pattern) BETWEEN 1 AND 200),
    ts_layout        text NOT NULL DEFAULT '20060102150405' CHECK (length(ts_layout) BETWEEN 1 AND 40),
    window_s         integer NOT NULL DEFAULT 600 CHECK (window_s BETWEEN 10 AND 86400),
    created_window_s integer NOT NULL DEFAULT 900 CHECK (created_window_s BETWEEN 10 AND 86400),
    order_prior      text NOT NULL DEFAULT 'reversed' CHECK (order_prior IN ('reversed', 'same')),
    auto_merge       boolean NOT NULL DEFAULT false,
    accepted         integer NOT NULL DEFAULT 0 CHECK (accepted >= 0),
    flipped          integer NOT NULL DEFAULT 0 CHECK (flipped >= 0),
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now()
);
SELECT lh_enable_rls('document_scan_profiles');
CREATE TRIGGER document_scan_profiles_touch BEFORE UPDATE ON document_scan_profiles
    FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
GRANT SELECT, INSERT, UPDATE, DELETE ON document_scan_profiles TO lifeholder_app;
GRANT SELECT ON document_scan_profiles TO lifeholder_backup;

CREATE TABLE document_duplex_pairs (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id      uuid NOT NULL REFERENCES users (id),
    household_id  uuid NOT NULL REFERENCES households (id),
    visibility    text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    fronts_id     uuid NOT NULL REFERENCES documents (id) ON DELETE CASCADE,
    backs_id      uuid NOT NULL REFERENCES documents (id) ON DELETE CASCADE,
    fronts_sha    text NOT NULL CHECK (fronts_sha ~ '^[0-9a-f]{64}$'),
    backs_sha     text NOT NULL CHECK (backs_sha ~ '^[0-9a-f]{64}$'),
    state         text NOT NULL DEFAULT 'proposed' CHECK (state IN ('proposed', 'merged', 'dismissed', 'undone', 'stale')),
    origin        text NOT NULL CHECK (origin IN ('auto', 'manual', 'agent')),
    back_order    text NOT NULL CHECK (back_order IN ('reversed', 'same')),
    drop_backs    integer[] NOT NULL DEFAULT '{}' CHECK (cardinality(drop_backs) <= 500),
    rotate_backs  integer[] NOT NULL DEFAULT '{}' CHECK (cardinality(rotate_backs) <= 500),
    pages         integer NOT NULL CHECK (pages BETWEEN 1 AND 500),
    pair_score    integer NOT NULL DEFAULT 0,
    order_score   integer NOT NULL DEFAULT 0,
    confidence    text NOT NULL DEFAULT 'low' CHECK (confidence IN ('high', 'medium', 'low')),
    signals       jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(signals) = 'array' AND octet_length(signals::text) <= 8192),
    merged_id     uuid REFERENCES documents (id) ON DELETE SET NULL,
    prev          jsonb CHECK (prev IS NULL OR (jsonb_typeof(prev) = 'object' AND octet_length(prev::text) <= 262144)),
    proposal_id   uuid,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    decided_at    timestamptz,
    decided_by    uuid REFERENCES users (id),
    CHECK (fronts_id <> backs_id),
    UNIQUE (owner_id, fronts_id, backs_id)
);
CREATE UNIQUE INDEX document_duplex_pairs_fronts_open_idx ON document_duplex_pairs (fronts_id) WHERE state IN ('proposed', 'merged');
CREATE UNIQUE INDEX document_duplex_pairs_backs_open_idx ON document_duplex_pairs (backs_id) WHERE state IN ('proposed', 'merged');
CREATE INDEX document_duplex_pairs_backs_idx ON document_duplex_pairs (backs_id);
CREATE INDEX document_duplex_pairs_merged_idx ON document_duplex_pairs (merged_id) WHERE merged_id IS NOT NULL;
CREATE UNIQUE INDEX document_duplex_pairs_proposal_idx ON document_duplex_pairs (proposal_id) WHERE proposal_id IS NOT NULL;
CREATE INDEX document_duplex_pairs_owner_idx ON document_duplex_pairs (owner_id, state, created_at);
-- Private by CHECK, so the standard policies make it owner-only for reading as well.
SELECT lh_enable_rls('document_duplex_pairs');
CREATE TRIGGER document_duplex_pairs_touch BEFORE UPDATE ON document_duplex_pairs
    FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
GRANT SELECT, INSERT, UPDATE, DELETE ON document_duplex_pairs TO lifeholder_app;
GRANT SELECT ON document_duplex_pairs TO lifeholder_backup;

-- +goose Down
DROP TABLE document_duplex_pairs;
DROP TABLE document_scan_profiles;
DROP TRIGGER documents_history_upd ON documents;
CREATE TRIGGER documents_history_upd AFTER UPDATE ON documents
    FOR EACH ROW EXECUTE FUNCTION lh_history_update('extracted', 'sha256', 'search_tsv', 'search_label', 'dup_key', 'updated_at');
ALTER TABLE documents DROP COLUMN page_facts;
