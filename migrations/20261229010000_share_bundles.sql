-- Share bundles with expiry («Поделиться», ARCHITECTURE.md §9.45). A member hands documents they see (and,
-- optionally, a generated summary) to one external party through a read-only link /share/<token> outside
-- /api. Everything here is private to the bundle's creator (CHECK): the spouse never sees a bundle, its
-- recipient or its log. The link request has no session, so it finds the bundle on the system path, which
-- may read only (id, owner_id, household_id) plus the token hash it filters on and the two columns of the
-- expiry fan-out (plus its to-do catch-up flag); everything else is read in the creator's scope.
-- +goose Up
CREATE TABLE share_bundles (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id       uuid NOT NULL REFERENCES users (id),
    household_id   uuid NOT NULL REFERENCES households (id),
    visibility     text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    title          text NOT NULL CHECK (length(title) BETWEEN 1 AND 120),
    recipient      text NOT NULL CHECK (length(recipient) BETWEEN 1 AND 120),
    purpose        text NOT NULL CHECK (purpose IN ('flat_application', 'tax_advisor', 'insurance', 'authority', 'other')),
    note           text NOT NULL DEFAULT '' CHECK (length(note) <= 1000),
    lang           text NOT NULL DEFAULT 'de' CHECK (lang IN ('de', 'en', 'ru')),
    -- SHA-256 of the 256-bit random token; the token itself is shown once and never stored.
    token_hash     bytea NOT NULL UNIQUE CHECK (length(token_hash) = 32),
    token_hint     text NOT NULL CHECK (length(token_hint) <= 8),
    -- Optional PIN: PBKDF2-SHA256 with a per-bundle salt. Ten wrong PINs lock the link for good.
    pin_salt       bytea,
    pin_hash       bytea,
    pin_failures   integer NOT NULL DEFAULT 0 CHECK (pin_failures >= 0),
    watermark      boolean NOT NULL DEFAULT true,
    expires_at     timestamptz NOT NULL,
    revoked_at     timestamptz,
    revoke_reason  text CHECK (revoke_reason IN ('manual', 'expired', 'pin_locked')),
    -- The link ended by itself (expired, PIN-locked) and the creator's to-do is not written yet: set in the
    -- revoking transaction, cleared once the to-do exists, so a failed to-do is caught up by the next run.
    todo_pending   boolean NOT NULL DEFAULT false,
    views          integer NOT NULL DEFAULT 0 CHECK (views >= 0),
    downloads      integer NOT NULL DEFAULT 0 CHECK (downloads >= 0),
    last_access_at timestamptz,
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    CHECK ((pin_salt IS NULL) = (pin_hash IS NULL)),
    CHECK ((revoked_at IS NULL) = (revoke_reason IS NULL))
);
CREATE INDEX share_bundles_owner_idx ON share_bundles (owner_id, created_at DESC);
CREATE INDEX share_bundles_due_idx ON share_bundles (expires_at) WHERE revoked_at IS NULL;
SELECT lh_enable_rls('share_bundles');
CREATE TRIGGER share_bundles_touch BEFORE UPDATE ON share_bundles FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
GRANT SELECT (token_hash, revoked_at, expires_at, todo_pending) ON share_bundles TO lifeholder_system;
GRANT SELECT ON share_bundles TO lifeholder_backup;

-- What a bundle hands out: a document (read at download time in the creator's scope, so a document the
-- creator no longer sees — deleted, or made private again by the spouse — is no longer delivered) or a
-- generated summary (an HTML snapshot taken at creation, dropped when the bundle ends). A mail-derived
-- document is only ever the mailbox owner's own and carries the time they confirmed handing it out (§9.11).
CREATE TABLE share_items (
    id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id          uuid NOT NULL REFERENCES users (id),
    household_id      uuid NOT NULL REFERENCES households (id),
    visibility        text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    bundle_id         uuid NOT NULL REFERENCES share_bundles (id) ON DELETE CASCADE,
    position          integer NOT NULL CHECK (position >= 0),
    kind              text NOT NULL CHECK (kind IN ('document', 'summary')),
    document_id       uuid REFERENCES documents (id) ON DELETE SET NULL,
    summary_kind      text CHECK (summary_kind IN ('emergency_binder', 'tax_sheet')),
    summary_key       text CHECK (length(summary_key) <= 40),
    title             text NOT NULL CHECK (length(title) BETWEEN 1 AND 200),
    filename          text NOT NULL CHECK (length(filename) BETWEEN 1 AND 200),
    mime              text NOT NULL CHECK (length(mime) BETWEEN 1 AND 120),
    size_bytes        bigint NOT NULL DEFAULT 0 CHECK (size_bytes >= 0),
    from_mail         boolean NOT NULL DEFAULT false,
    mail_confirmed_at timestamptz,
    snapshot          bytea CHECK (snapshot IS NULL OR length(snapshot) <= 4194304),
    downloads         integer NOT NULL DEFAULT 0 CHECK (downloads >= 0),
    created_at        timestamptz NOT NULL DEFAULT now(),
    CHECK (kind = 'summary' OR (summary_kind IS NULL AND summary_key IS NULL AND snapshot IS NULL)),
    CHECK (kind = 'document' OR (document_id IS NULL AND summary_kind IS NOT NULL AND summary_key IS NOT NULL)),
    CHECK (NOT from_mail OR (kind = 'document' AND mail_confirmed_at IS NOT NULL)),
    UNIQUE (bundle_id, position)
);
CREATE INDEX share_items_document_idx ON share_items (document_id) WHERE document_id IS NOT NULL;
SELECT lh_enable_rls('share_items');
GRANT SELECT ON share_items TO lifeholder_backup;

-- Who opened the link and what was taken: time, action, the item, and the client address cut to /24 (IPv4)
-- or /48 (IPv6) — never the full address, never a user agent or cookie.
CREATE TABLE share_access_log (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    bundle_id    uuid NOT NULL REFERENCES share_bundles (id) ON DELETE CASCADE,
    item_id      uuid REFERENCES share_items (id) ON DELETE SET NULL,
    at           timestamptz NOT NULL DEFAULT now(),
    action       text NOT NULL CHECK (action IN ('view', 'download', 'download_all', 'pin_failed', 'locked', 'refused')),
    ip_prefix    text NOT NULL DEFAULT '' CHECK (ip_prefix = '' OR ip_prefix ~ '^[0-9a-f.:]+/(24|48)$'),
    watermarked  boolean
);
CREATE INDEX share_access_log_bundle_idx ON share_access_log (bundle_id, at DESC);
SELECT lh_enable_rls('share_access_log');
GRANT SELECT ON share_access_log TO lifeholder_backup;

-- +goose Down
DROP TABLE share_access_log;
DROP TABLE share_items;
DROP TABLE share_bundles;
