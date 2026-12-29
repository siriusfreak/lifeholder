-- Mail (ARCHITECTURE.md §5.1, §9.6, §9.11): the linked Google account, synced Gmail messages, their
-- PDF attachments and the entities extracted from them.
--
-- google_accounts, emails and email_attachments are strictly private to the mailbox owner:
-- CHECK (visibility = 'private'), no SetVisibility use case. Only mail_extractions (receipts, orders,
-- offers, invoices) may be shared with the household, by the owner, and sharing one never exposes the
-- source email: its email_id points at a row the spouse cannot read.
-- +goose Up
CREATE TABLE google_accounts (
    id                   uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id             uuid NOT NULL REFERENCES users (id),
    household_id         uuid NOT NULL REFERENCES households (id),
    visibility           text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    -- Google's stable account id (id_token "sub"). Unique across the whole table, not per user:
    -- one Google account can be linked to one household member only (§9.6). The spouse cannot
    -- read the other row, so the unique violation is how a second link is detected.
    google_sub           text NOT NULL UNIQUE CHECK (length(google_sub) BETWEEN 1 AND 255),
    email                text NOT NULL CHECK (length(email) BETWEEN 3 AND 320),
    -- Granted OAuth scopes (incremental: gmail, then drive, then calendar).
    scopes               text[] NOT NULL DEFAULT '{}',
    -- crypto.Sealer v1 value, associated data google_accounts|<id>|<owner>|refresh_token.
    refresh_token_sealed text NOT NULL,
    status               text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'needs_reauth')),
    -- Gmail sync state. history_id is Gmail's uint64 cursor, recorded before the backfill starts.
    history_id           numeric(20, 0),
    last_seen_at         timestamptz,                        -- newest internalDate stored
    backfill_status      text NOT NULL DEFAULT 'pending' CHECK (backfill_status IN ('pending', 'running', 'done')),
    backfill_cursor      text,                               -- Gmail page token of the next backfill page
    backfill_after       timestamptz,                        -- backfill horizon
    backfill_count       integer NOT NULL DEFAULT 0,
    last_sync_at         timestamptz,
    last_error           text CHECK (length(last_error) <= 200), -- redacted, content-free
    created_at           timestamptz NOT NULL DEFAULT now(),
    updated_at           timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id)
);

CREATE TABLE emails (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id         uuid NOT NULL REFERENCES users (id),
    household_id     uuid NOT NULL REFERENCES households (id),
    visibility       text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    account_id       uuid NOT NULL REFERENCES google_accounts (id) ON DELETE CASCADE,
    gmail_id         text NOT NULL CHECK (gmail_id ~ '^[0-9a-f]{1,32}$'),
    thread_id        text NOT NULL CHECK (thread_id ~ '^[0-9a-f]{1,32}$'),
    internal_at      timestamptz NOT NULL,
    from_addr        text NOT NULL DEFAULT '' CHECK (length(from_addr) <= 320),
    from_name        text NOT NULL DEFAULT '' CHECK (length(from_name) <= 300),
    to_addrs         text NOT NULL DEFAULT '' CHECK (length(to_addrs) <= 2000),
    subject          text NOT NULL DEFAULT '' CHECK (length(subject) <= 1000),
    snippet          text NOT NULL DEFAULT '' CHECK (length(snippet) <= 500),
    body_text        text NOT NULL DEFAULT '',
    labels           text[] NOT NULL DEFAULT '{}',
    list_unsubscribe boolean NOT NULL DEFAULT false,
    raw_blob_key     uuid,                                  -- the .eml in the blob store
    size_bytes       integer NOT NULL DEFAULT 0,
    kind             text CHECK (kind IN ('receipt', 'order', 'shipping', 'offer', 'discount', 'invoice',
                                          'newsletter', 'personal', 'bank', 'payslip_notice', 'other')),
    classified_by    text CHECK (classified_by IN ('rule', 'llm')),
    classified_at    timestamptz,
    llm_provider     text,
    llm_model        text,
    extracted        jsonb,                                 -- validated mail_classification.v1 answer
    done_at          timestamptz,                           -- "Готово" in the inbox
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    UNIQUE (account_id, gmail_id)
);
CREATE INDEX emails_owner_internal_idx ON emails (owner_id, internal_at DESC, id DESC);
CREATE INDEX emails_owner_kind_idx ON emails (owner_id, kind, internal_at DESC);

CREATE TABLE email_attachments (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    email_id     uuid NOT NULL REFERENCES emails (id) ON DELETE CASCADE,
    part_index   integer NOT NULL CHECK (part_index >= 0),
    filename     text NOT NULL DEFAULT '' CHECK (length(filename) <= 255),
    mime_type    text NOT NULL CHECK (length(mime_type) <= 100),
    size_bytes   integer NOT NULL DEFAULT 0,
    -- The document created from a PDF attachment (private, owned by the mailbox owner).
    document_id  uuid REFERENCES documents (id) ON DELETE SET NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (email_id, part_index)
);

-- Entities extracted from mail. Shareable by the owner; the source email stays private.
CREATE TABLE mail_extractions (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id       uuid NOT NULL REFERENCES users (id),
    household_id   uuid NOT NULL REFERENCES households (id),
    visibility     text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    email_id       uuid REFERENCES emails (id) ON DELETE SET NULL,
    kind           text NOT NULL CHECK (kind IN ('receipt', 'order', 'offer', 'invoice')),
    merchant       text NOT NULL DEFAULT '' CHECK (length(merchant) <= 200),
    total          numeric(14, 2),
    currency       char(3) CHECK (currency ~ '^[A-Z]{3}$'),
    occurred_on    date,
    order_ref      text NOT NULL DEFAULT '' CHECK (length(order_ref) <= 64),
    items          jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(items) = 'array'),
    discount_code  text NOT NULL DEFAULT '' CHECK (length(discount_code) <= 64),
    discount_text  text NOT NULL DEFAULT '' CHECK (length(discount_text) <= 300),
    valid_until    date,
    llm_provider   text,
    llm_model      text,
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (email_id, kind)
);
CREATE INDEX mail_extractions_household_idx ON mail_extractions (household_id, kind, created_at DESC, id DESC);

SELECT lh_enable_rls('google_accounts');
SELECT lh_enable_rls('emails');
SELECT lh_enable_rls('email_attachments');
SELECT lh_enable_rls('mail_extractions');
CREATE TRIGGER google_accounts_touch BEFORE UPDATE ON google_accounts FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
CREATE TRIGGER emails_touch BEFORE UPDATE ON emails FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
CREATE TRIGGER email_attachments_touch BEFORE UPDATE ON email_attachments FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
CREATE TRIGGER mail_extractions_touch BEFORE UPDATE ON mail_extractions FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

-- The periodic Gmail sync fans out over linked accounts that are active and hold the Gmail scope;
-- status and scopes are not content (no addresses, no tokens).
GRANT SELECT (status, scopes) ON google_accounts TO lifeholder_system;

GRANT SELECT ON google_accounts, emails, email_attachments, mail_extractions TO lifeholder_backup;

-- +goose Down
DROP TABLE mail_extractions;
DROP TABLE email_attachments;
DROP TABLE emails;
DROP TABLE google_accounts;
