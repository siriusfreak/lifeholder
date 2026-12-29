-- Comments, questions and review assignments on bookings, documents and contracts («Что это за
-- списание?», ARCHITECTURE.md §9.63, research3 backlog «For later» #3).
--
--   * comment_threads: at most one thread per record and audience. A thread on a shared record is
--     household-visible (both members discuss it); a thread on a private record is private (only
--     its owner can see the record, so only the owner writes there). The thread's visibility never
--     changes: a record shared later gets a new household thread, the private notes stay private.
--   * comments: one message (author = owner_id), mentions of household members.
--   * comment_requests: «спросить супруга» (question) and «проверить» (review): a person asked to
--     answer or review a shared record. Co-owned: either member closes or withdraws one.
--   * comment_reads: the member's own «read up to» per thread (unread badge). Private.
--   * comment_todos: the to-dos made for the person asked (ids only), so their sweep closes the to-do
--     of a request that is gone with its record. Private.
--
-- Privacy by construction: on top of the standard policies, a RESTRICTIVE policy on every table but
-- comment_reads lets a row through only while the caller can see the record it is about —
-- lh_comment_subject_vis() reads the record under the caller's own RLS (SECURITY INVOKER). When the
-- owner makes a booking, document or contract private again, the household thread, the spouse's own
-- comments in it and the requests vanish for the spouse at once, without a sync job; the owner keeps
-- seeing them. A comment row copies its thread's record and visibility (trigger), so it can never
-- be shared wider than its thread. The record tables are only read here, plus one ON DELETE CASCADE
-- foreign key per kind on comment_threads (a deleted record takes its threads along).
-- +goose Up
-- +goose StatementBegin
CREATE FUNCTION lh_comment_subject_vis(kind text, subject uuid) RETURNS text
LANGUAGE sql STABLE SECURITY INVOKER
AS $$
    SELECT CASE kind
        WHEN 'transaction' THEN (SELECT t.visibility FROM transactions t WHERE t.id = subject)
        WHEN 'document' THEN (SELECT d.visibility FROM documents d WHERE d.id = subject)
        WHEN 'subscription' THEN (SELECT s.visibility FROM subscriptions s WHERE s.id = subject)
    END
$$;
-- +goose StatementEnd

CREATE TABLE comment_threads (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL CHECK (visibility IN ('private', 'household')),
    subject_kind text NOT NULL CHECK (subject_kind IN ('transaction', 'document', 'subscription')),
    subject_id   uuid NOT NULL,
    -- The record, once more, as a foreign key per kind: deleting the record (an account with its
    -- bookings, a cash entry, a document, a contract) deletes its threads with every comment, request
    -- and read mark in the same statement. Nobody could open them any more (the restrictive policies
    -- see the record as gone), so no comment text outlives its record. The referential action runs
    -- as the table owner without RLS; the record tables are not otherwise touched.
    transaction_id  uuid GENERATED ALWAYS AS (CASE WHEN subject_kind = 'transaction' THEN subject_id END) STORED
        REFERENCES transactions (id) ON DELETE CASCADE,
    document_id     uuid GENERATED ALWAYS AS (CASE WHEN subject_kind = 'document' THEN subject_id END) STORED
        REFERENCES documents (id) ON DELETE CASCADE,
    subscription_id uuid GENERATED ALWAYS AS (CASE WHEN subject_kind = 'subscription' THEN subject_id END) STORED
        REFERENCES subscriptions (id) ON DELETE CASCADE,
    resolved_at  timestamptz,
    resolved_by  uuid REFERENCES users (id),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (household_id, subject_kind, subject_id, visibility),
    CHECK ((resolved_at IS NULL) = (resolved_by IS NULL))
);
CREATE INDEX comment_threads_transaction_idx ON comment_threads (transaction_id) WHERE transaction_id IS NOT NULL;
CREATE INDEX comment_threads_document_idx ON comment_threads (document_id) WHERE document_id IS NOT NULL;
CREATE INDEX comment_threads_subscription_idx ON comment_threads (subscription_id) WHERE subscription_id IS NOT NULL;
SELECT lh_enable_rls('comment_threads');
-- A household thread only on a shared record, a private one only on the caller's private record.
CREATE POLICY comment_threads_subject_read ON comment_threads AS RESTRICTIVE FOR SELECT
    USING (lh_comment_subject_vis(subject_kind, subject_id) IS NOT NULL);
CREATE POLICY comment_threads_subject_insert ON comment_threads AS RESTRICTIVE FOR INSERT
    WITH CHECK (lh_comment_subject_vis(subject_kind, subject_id) = visibility);
CREATE POLICY comment_threads_subject_update ON comment_threads AS RESTRICTIVE FOR UPDATE
    USING (lh_comment_subject_vis(subject_kind, subject_id) IS NOT NULL)
    WITH CHECK (lh_comment_subject_vis(subject_kind, subject_id) IS NOT NULL);
CREATE POLICY comment_threads_subject_delete ON comment_threads AS RESTRICTIVE FOR DELETE
    USING (lh_comment_subject_vis(subject_kind, subject_id) IS NOT NULL);
-- Co-owned: either member resolves or reopens a household thread.
CREATE POLICY comment_threads_update_shared ON comment_threads FOR UPDATE
    USING (household_id = (SELECT lh_household_id()) AND visibility = 'household')
    WITH CHECK (household_id = (SELECT lh_household_id()) AND visibility = 'household');
-- +goose StatementBegin
CREATE FUNCTION lh_comment_threads_guard() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF NEW.subject_kind IS DISTINCT FROM OLD.subject_kind OR NEW.subject_id IS DISTINCT FROM OLD.subject_id
       OR NEW.visibility IS DISTINCT FROM OLD.visibility THEN
        RAISE EXCEPTION 'a comment thread keeps its record and audience' USING ERRCODE = 'check_violation';
    END IF;
    NEW.updated_at := now();
    RETURN NEW;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER comment_threads_guard BEFORE UPDATE ON comment_threads FOR EACH ROW EXECUTE FUNCTION lh_comment_threads_guard();

CREATE TABLE comments (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL CHECK (visibility IN ('private', 'household')),
    thread_id    uuid NOT NULL REFERENCES comment_threads (id) ON DELETE CASCADE,
    -- Copied from the thread by the trigger (the restrictive policy reads them without a join).
    subject_kind text NOT NULL,
    subject_id   uuid NOT NULL,
    body         text NOT NULL CHECK (length(body) BETWEEN 1 AND 2000),
    mentions     uuid[] NOT NULL DEFAULT '{}' CHECK (cardinality(mentions) <= 10),
    edited_at    timestamptz,
    created_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX comments_thread_idx ON comments (thread_id, created_at);
SELECT lh_enable_rls('comments');
-- A new comment only while its thread's audience matches the record (a thread on a record made private
-- again is read-only).
CREATE POLICY comments_subject_read ON comments AS RESTRICTIVE FOR SELECT
    USING (lh_comment_subject_vis(subject_kind, subject_id) IS NOT NULL);
CREATE POLICY comments_subject_insert ON comments AS RESTRICTIVE FOR INSERT
    WITH CHECK (lh_comment_subject_vis(subject_kind, subject_id) = visibility);
CREATE POLICY comments_subject_update ON comments AS RESTRICTIVE FOR UPDATE
    USING (lh_comment_subject_vis(subject_kind, subject_id) IS NOT NULL)
    WITH CHECK (lh_comment_subject_vis(subject_kind, subject_id) IS NOT NULL);
CREATE POLICY comments_subject_delete ON comments AS RESTRICTIVE FOR DELETE
    USING (lh_comment_subject_vis(subject_kind, subject_id) IS NOT NULL);
-- +goose StatementBegin
CREATE FUNCTION lh_comments_follow_thread() RETURNS trigger
LANGUAGE plpgsql
AS $$
DECLARE
    th record;
BEGIN
    IF TG_OP = 'UPDATE' THEN
        IF NEW.thread_id IS DISTINCT FROM OLD.thread_id OR NEW.subject_kind IS DISTINCT FROM OLD.subject_kind
           OR NEW.subject_id IS DISTINCT FROM OLD.subject_id OR NEW.visibility IS DISTINCT FROM OLD.visibility THEN
            RAISE EXCEPTION 'a comment stays in its thread' USING ERRCODE = 'check_violation';
        END IF;
        RETURN NEW;
    END IF;
    -- Read under the caller's RLS: a thread the caller cannot see takes no comment.
    SELECT t.subject_kind, t.subject_id, t.visibility, t.household_id INTO th FROM comment_threads t WHERE t.id = NEW.thread_id;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'comment thread not found' USING ERRCODE = 'foreign_key_violation';
    END IF;
    NEW.subject_kind := th.subject_kind;
    NEW.subject_id := th.subject_id;
    NEW.visibility := th.visibility;
    NEW.household_id := th.household_id;
    RETURN NEW;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER comments_follow_thread BEFORE INSERT OR UPDATE ON comments FOR EACH ROW EXECUTE FUNCTION lh_comments_follow_thread();

CREATE TABLE comment_requests (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    -- Only shared records are asked about or assigned.
    visibility   text NOT NULL DEFAULT 'household' CHECK (visibility = 'household'),
    thread_id    uuid NOT NULL REFERENCES comment_threads (id) ON DELETE CASCADE,
    subject_kind text NOT NULL,
    subject_id   uuid NOT NULL,
    kind         text NOT NULL CHECK (kind IN ('question', 'review')),
    assignee_id  uuid NOT NULL REFERENCES users (id),
    -- The comment that asked (a question always has one; a review may come without a note).
    comment_id   uuid REFERENCES comments (id) ON DELETE SET NULL,
    status       text NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'done', 'withdrawn')),
    closed_at    timestamptz,
    closed_by    uuid REFERENCES users (id),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    CHECK ((status = 'open') = (closed_at IS NULL)),
    CHECK (kind = 'review' OR assignee_id <> owner_id)
);
CREATE UNIQUE INDEX comment_requests_open_idx ON comment_requests (thread_id, assignee_id, kind) WHERE status = 'open';
CREATE INDEX comment_requests_assignee_idx ON comment_requests (assignee_id) WHERE status = 'open';
SELECT lh_enable_rls('comment_requests');
CREATE POLICY comment_requests_subject_read ON comment_requests AS RESTRICTIVE FOR SELECT
    USING (lh_comment_subject_vis(subject_kind, subject_id) IS NOT NULL);
CREATE POLICY comment_requests_subject_insert ON comment_requests AS RESTRICTIVE FOR INSERT
    WITH CHECK (lh_comment_subject_vis(subject_kind, subject_id) = 'household');
CREATE POLICY comment_requests_subject_update ON comment_requests AS RESTRICTIVE FOR UPDATE
    USING (lh_comment_subject_vis(subject_kind, subject_id) IS NOT NULL)
    WITH CHECK (lh_comment_subject_vis(subject_kind, subject_id) IS NOT NULL);
CREATE POLICY comment_requests_subject_delete ON comment_requests AS RESTRICTIVE FOR DELETE
    USING (lh_comment_subject_vis(subject_kind, subject_id) IS NOT NULL);
-- Co-owned: the person asked closes it, the asker withdraws it, either resolves the thread.
CREATE POLICY comment_requests_update_shared ON comment_requests FOR UPDATE
    USING (household_id = (SELECT lh_household_id()))
    WITH CHECK (household_id = (SELECT lh_household_id()));
-- +goose StatementBegin
CREATE FUNCTION lh_comment_requests_guard() RETURNS trigger
LANGUAGE plpgsql
AS $$
DECLARE
    th record;
BEGIN
    IF TG_OP = 'UPDATE' THEN
        IF NEW.thread_id IS DISTINCT FROM OLD.thread_id OR NEW.kind IS DISTINCT FROM OLD.kind
           OR NEW.assignee_id IS DISTINCT FROM OLD.assignee_id OR NEW.comment_id IS DISTINCT FROM OLD.comment_id
              AND NEW.comment_id IS NOT NULL
           OR NEW.subject_kind IS DISTINCT FROM OLD.subject_kind OR NEW.subject_id IS DISTINCT FROM OLD.subject_id THEN
            RAISE EXCEPTION 'only the status of a request changes' USING ERRCODE = 'check_violation';
        END IF;
        IF OLD.status <> 'open' AND NEW.status IS DISTINCT FROM OLD.status THEN
            RAISE EXCEPTION 'a closed request stays closed' USING ERRCODE = 'check_violation';
        END IF;
        NEW.updated_at := now();
        RETURN NEW;
    END IF;
    SELECT t.subject_kind, t.subject_id, t.visibility, t.household_id INTO th FROM comment_threads t WHERE t.id = NEW.thread_id;
    IF NOT FOUND OR th.visibility <> 'household' THEN
        RAISE EXCEPTION 'requests need a household thread' USING ERRCODE = 'check_violation';
    END IF;
    IF NOT EXISTS (SELECT 1 FROM users u WHERE u.id = NEW.assignee_id AND u.household_id = th.household_id) THEN
        RAISE EXCEPTION 'the assignee is no household member' USING ERRCODE = 'check_violation';
    END IF;
    NEW.subject_kind := th.subject_kind;
    NEW.subject_id := th.subject_id;
    NEW.household_id := th.household_id;
    RETURN NEW;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER comment_requests_guard BEFORE INSERT OR UPDATE ON comment_requests FOR EACH ROW EXECUTE FUNCTION lh_comment_requests_guard();

CREATE TABLE comment_reads (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    thread_id    uuid NOT NULL REFERENCES comment_threads (id) ON DELETE CASCADE,
    read_at      timestamptz NOT NULL,
    UNIQUE (owner_id, thread_id)
);
SELECT lh_enable_rls('comment_reads');

-- comment_todos: the to-dos made for the person asked (owner = that person, private, ids only). A
-- request deleted with its record (or out of the person's sight) leaves its row here, so the
-- person's own sweep finds the to-do and closes it. No FK: the row must outlive the request.
CREATE TABLE comment_todos (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    request_id   uuid NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, request_id)
);
SELECT lh_enable_rls('comment_todos');

GRANT SELECT, INSERT, UPDATE, DELETE ON comment_threads, comments, comment_requests, comment_reads, comment_todos TO lifeholder_app;
GRANT SELECT ON comment_threads, comments, comment_requests, comment_reads, comment_todos TO lifeholder_backup;

-- +goose Down
DROP TABLE comment_todos;
DROP TABLE comment_reads;
DROP TABLE comment_requests;
DROP TABLE comments;
DROP TABLE comment_threads;
DROP FUNCTION lh_comment_requests_guard();
DROP FUNCTION lh_comments_follow_thread();
DROP FUNCTION lh_comment_threads_guard();
DROP FUNCTION lh_comment_subject_vis(text, uuid);
