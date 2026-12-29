-- Document versions, where the paper original is kept, and cases («Vorgänge») (ARCHITECTURE.md §9.44).
--
-- documents.supersedes_id: this document is a newer version of that one (a renewed Versicherungsschein,
-- a Mietvertrag Nachtrag, a geänderter Bescheid). A chain stays within one owner (trigger) and has no
-- branches (one successor per document: unique index). version_source says who linked it: the
-- detection ('auto': same issuer, type and contract/policy/tax reference, newer date) or a person
-- ('manual'). versions_locked: the person decided about this document's predecessor (linked or
-- unlinked it by hand), so the detection leaves it alone. original_location: where the paper original
-- is kept («Ordner Versicherungen, Fach 3»); owner-only like every other documents column.
--
-- cases: a «Vorgang» (Kfz-Unfall 2026, Steuer 2025, Einbürgerung) with a status and a timeline; private
-- or household. A household case is co-edited by both members (extra UPDATE policy); visibility and
-- delete stay the owner's.
--
-- case_items: what a case holds — a document, a transaction, a task, a mail extraction or an email,
-- or a note — by kind and id without an FK (§9.7). An item is added by a member (owner_id) and is
-- household only when the case is household AND the record itself is visible to the household; an
-- email or a mail extraction the owner did not share is always private (§9.11: CHECK for emails).
-- occurred_on orders the timeline. On a household case either member may remove any household item.
--
-- case_dismissals: suggestions («these documents share Aktenzeichen X») a member dismissed; private.
-- +goose Up
ALTER TABLE documents
    ADD COLUMN supersedes_id     uuid REFERENCES documents (id) ON DELETE SET NULL,
    ADD COLUMN version_source    text CHECK (version_source IN ('auto', 'manual')),
    ADD COLUMN versions_locked   boolean NOT NULL DEFAULT false,
    ADD COLUMN original_location text CHECK (length(original_location) BETWEEN 1 AND 200),
    ADD CONSTRAINT documents_supersedes_self CHECK (supersedes_id <> id);
CREATE UNIQUE INDEX documents_supersedes_idx ON documents (supersedes_id) WHERE supersedes_id IS NOT NULL;

-- A version chain never crosses owners: the predecessor must be one of the row owner's documents.
-- +goose StatementBegin
CREATE FUNCTION documents_supersedes_guard() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.supersedes_id IS NOT NULL AND NOT EXISTS (
        SELECT 1 FROM documents WHERE id = NEW.supersedes_id AND owner_id = NEW.owner_id) THEN
        RAISE EXCEPTION 'documents: a version chain stays within one owner' USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END $$;
-- +goose StatementEnd
CREATE TRIGGER documents_supersedes_guard BEFORE INSERT OR UPDATE OF supersedes_id ON documents
    FOR EACH ROW EXECUTE FUNCTION documents_supersedes_guard();

CREATE TABLE cases (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    title        text NOT NULL CHECK (length(btrim(title)) BETWEEN 1 AND 200),
    kind         text NOT NULL DEFAULT 'general' CHECK (kind IN ('general', 'accident', 'insurance_claim', 'tax',
                     'residence', 'naturalisation', 'pension', 'dispute', 'move', 'health')),
    status       text NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'waiting', 'closed')),
    -- The case's own reference (Aktenzeichen, Schadennummer, Steuernummer): suggestions match it.
    reference    text CHECK (length(reference) BETWEEN 1 AND 100),
    notes        text NOT NULL DEFAULT '' CHECK (length(notes) <= 4000),
    opened_on    date NOT NULL DEFAULT current_date,
    closed_on    date,
    -- The suggestion it was made from (dismissal key), so it is not offered again.
    suggestion   text CHECK (length(suggestion) <= 200),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    CHECK ((status = 'closed') = (closed_on IS NOT NULL))
);
CREATE INDEX cases_household_idx ON cases (household_id, status, updated_at DESC);
SELECT lh_enable_rls('cases');
CREATE TRIGGER cases_touch BEFORE UPDATE ON cases FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
CREATE POLICY cases_update_household ON cases FOR UPDATE
    USING (visibility = 'household' AND household_id = (SELECT lh_household_id()) AND (SELECT lh_user_id()) IS NOT NULL)
    WITH CHECK (visibility = 'household' AND household_id = (SELECT lh_household_id()));

CREATE TABLE case_items (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    case_id      uuid NOT NULL REFERENCES cases (id) ON DELETE CASCADE,
    subject_kind text NOT NULL CHECK (subject_kind IN ('document', 'transaction', 'task', 'mail_extraction', 'email', 'note',
                                                   'dunning_letter')),
    subject_id   uuid,
    note         text NOT NULL DEFAULT '' CHECK (length(note) <= 2000),
    occurred_on  date,
    origin       text NOT NULL DEFAULT 'manual' CHECK (origin IN ('manual', 'suggestion', 'created')),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    CHECK ((subject_kind = 'note') = (subject_id IS NULL)),
    CHECK (subject_kind <> 'note' OR length(btrim(note)) > 0),
    -- §9.11: an email is the mailbox owner's only, always.
    CHECK (subject_kind <> 'email' OR visibility = 'private'),
    -- §9.42: a dunning letter is its owner's only (mail-derived, a debt is nobody else's).
    CHECK (subject_kind <> 'dunning_letter' OR visibility = 'private')
);
CREATE UNIQUE INDEX case_items_subject_idx ON case_items (case_id, owner_id, subject_kind, subject_id) WHERE subject_id IS NOT NULL;
CREATE INDEX case_items_case_idx ON case_items (case_id, occurred_on);
CREATE INDEX case_items_subject_lookup_idx ON case_items (subject_kind, subject_id) WHERE subject_id IS NOT NULL;
SELECT lh_enable_rls('case_items');
CREATE TRIGGER case_items_touch BEFORE UPDATE ON case_items FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
CREATE POLICY case_items_delete_household ON case_items FOR DELETE
    USING (visibility = 'household' AND household_id = (SELECT lh_household_id()) AND (SELECT lh_user_id()) IS NOT NULL);

CREATE TABLE case_dismissals (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    key          text NOT NULL CHECK (length(key) BETWEEN 1 AND 200),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, key)
);
SELECT lh_enable_rls('case_dismissals');
CREATE TRIGGER case_dismissals_touch BEFORE UPDATE ON case_dismissals FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

GRANT SELECT, INSERT, UPDATE, DELETE ON cases, case_items, case_dismissals TO lifeholder_app;
GRANT SELECT ON cases, case_items, case_dismissals TO lifeholder_backup;

-- +goose Down
DROP TABLE case_dismissals;
DROP TABLE case_items;
DROP TABLE cases;
DROP TRIGGER documents_supersedes_guard ON documents;
DROP FUNCTION documents_supersedes_guard();
DROP INDEX documents_supersedes_idx;
ALTER TABLE documents
    DROP CONSTRAINT documents_supersedes_self,
    DROP COLUMN original_location,
    DROP COLUMN versions_locked,
    DROP COLUMN version_source,
    DROP COLUMN supersedes_id;
