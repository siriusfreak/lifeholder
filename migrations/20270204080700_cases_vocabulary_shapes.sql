-- A case's kind and what a case item points at become shapes (ADR 0002 §3, list 25; roadmap F5).
--   cases.kind               ^([a-z]{2}:)?[a-z][a-z0-9_]{0,39}$: a pack's case kinds are namespaced,
--                            an unprefixed kind is a core one; cases registers today's ten in the
--                            vocabulary registry (internal/platform/vocab)
--   case_items.subject_kind  a record kind (^[a-z][a-z0-9_]*$, as evidence_links and chunks check):
--                            the composition's record kinds (refs.KindSet) and "note" are valid, the
--                            write path checks; a pack's or plugin's record kind can be added
-- The private-only rules for email and dunning_letter items stay here as the backstop for those core
-- kinds; a unit's private-only kind (refs.KindSpec.PrivateOnly) is refused household visibility by
-- the case items' writer (ADR 0002 §5a).
-- Expand only: every value the previous release writes still passes, nothing is rewritten.
-- +goose Up
ALTER TABLE cases
    DROP CONSTRAINT cases_kind_check,
    ADD CONSTRAINT cases_kind_check CHECK (kind ~ '^([a-z]{2}:)?[a-z][a-z0-9_]{0,39}$');
ALTER TABLE case_items
    DROP CONSTRAINT case_items_subject_kind_check,
    ADD CONSTRAINT case_items_subject_kind_check CHECK (subject_kind ~ '^[a-z][a-z0-9_]*$');

-- +goose Down
-- Restores the closed lists; fails while a pack's or plugin's value is stored, which is the point.
ALTER TABLE case_items
    DROP CONSTRAINT case_items_subject_kind_check,
    ADD CONSTRAINT case_items_subject_kind_check CHECK (subject_kind IN ('document', 'transaction', 'task',
        'mail_extraction', 'email', 'note', 'dunning_letter'));
ALTER TABLE cases
    DROP CONSTRAINT cases_kind_check,
    ADD CONSTRAINT cases_kind_check CHECK (kind IN ('general', 'accident', 'insurance_claim', 'tax', 'residence',
        'naturalisation', 'pension', 'dispute', 'move', 'health'));
