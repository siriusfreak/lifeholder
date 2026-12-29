-- What a comment thread is about becomes a record kind's shape (ADR 0002 §3, list 25; roadmap F5):
-- comment_threads.subject_kind ~ '^[a-z][a-z0-9_]*$', as evidence_links and chunks check it. The
-- comments' writer checks the kind against the composition's record kinds and refuses a
-- household thread on a private-only kind (ADR 0002 §5a). comments.subject_kind is the thread's,
-- copied by a trigger, and had no CHECK of its own.
-- A thread still needs its record's visibility from lh_comment_subject_vis(), which knows
-- transactions, documents and subscriptions: the restrictive policies refuse a thread on any other
-- kind until that function learns it (a later change), so this opens the column, not the feature.
-- Expand only: every value the previous release writes still passes, nothing is rewritten.
-- +goose Up
ALTER TABLE comment_threads
    DROP CONSTRAINT comment_threads_subject_kind_check,
    ADD CONSTRAINT comment_threads_subject_kind_check CHECK (subject_kind ~ '^[a-z][a-z0-9_]*$');

-- +goose Down
-- Restores the closed list; fails while a thread on another kind is stored, which is the point.
ALTER TABLE comment_threads
    DROP CONSTRAINT comment_threads_subject_kind_check,
    ADD CONSTRAINT comment_threads_subject_kind_check CHECK (subject_kind IN ('transaction', 'document', 'subscription'));
