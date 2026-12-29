-- Identity documents and residence permits («Документы и ВНЖ», ARCHITECTURE.md §9.40). Every row is the
-- recording member's own. Holders (the people whose documents the member keeps) and trips abroad are
-- always private (CHECK); a document is private until its owner shares that one item (visibility
-- 'household': the spouse then sees it read-only). Expiry and readiness to-dos go through tasks/port and
-- are always the owner's private to-dos. document_id points at the documents foundation table (§9.7).
-- +goose Up
CREATE TABLE permit_holders (
    id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id          uuid NOT NULL REFERENCES users (id),
    household_id      uuid NOT NULL REFERENCES households (id),
    visibility        text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    name              text NOT NULL DEFAULT '' CHECK (length(name) <= 120),
    -- The member themself: payslips (pension contribution months) and calendar trips are theirs.
    is_self           boolean NOT NULL DEFAULT false,
    -- Names read from documents that were assigned to this person (matched on the next scan).
    aliases           text[] NOT NULL DEFAULT '{}',
    -- Start of the lawful habitual residence in Germany (§10 Abs. 1 StAG); NULL: the earliest
    -- residence title's issue day is used.
    resident_since    date,
    -- First day as a Blue Card holder (§18c Abs. 2 AufenthG); NULL: the earliest Blue Card's issue day.
    blue_card_since   date,
    german_level      text NOT NULL DEFAULT '' CHECK (german_level IN ('', 'a1', 'a2', 'b1', 'b2', 'c1', 'c2')),
    -- «Leben in Deutschland» / Einbürgerungstest passed (§10 Abs. 5 StAG, §9 Abs. 2 Nr. 8 AufenthG).
    test_passed_on    date,
    -- The person's own statement: livelihood secured without SGB II/XII (§10 Abs. 1 Nr. 3 StAG).
    livelihood_ok     boolean NOT NULL DEFAULT false,
    -- Pension contribution months not covered by payslips (Versicherungsverlauf of the DRV), up to and
    -- including the month of rv_manual_through; payslip months after it are added.
    rv_months_manual  smallint NOT NULL DEFAULT 0 CHECK (rv_months_manual BETWEEN 0 AND 600),
    rv_manual_through date,
    -- Dedupe keys of the to-dos last made for this person (closed when no longer due).
    ne_task_key       text NOT NULL DEFAULT '',
    review_task_key   text NOT NULL DEFAULT '',
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX permit_holders_self_idx ON permit_holders (owner_id) WHERE is_self;
SELECT lh_enable_rls('permit_holders');
CREATE TRIGGER permit_holders_touch BEFORE UPDATE ON permit_holders FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

CREATE TABLE permit_documents (
    id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id          uuid NOT NULL REFERENCES users (id),
    household_id      uuid NOT NULL REFERENCES households (id),
    visibility        text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    -- NULL only while a proposal waits for its person (or was dismissed before it got one).
    holder_id         uuid REFERENCES permit_holders (id) ON DELETE CASCADE,
    -- The holder's name copied here, so the spouse sees whose a shared item is without the holder row.
    holder_name       text NOT NULL DEFAULT '' CHECK (length(holder_name) <= 120),
    -- The name read from the source document (proposals).
    holder_hint       text NOT NULL DEFAULT '' CHECK (length(holder_hint) <= 120),
    kind              text NOT NULL CHECK (kind IN ('passport', 'id_card', 'residence_permit', 'blue_card',
                          'settlement_permit', 'eu_permanent', 'fiktion', 'driving_licence', 'eat_pin_letter',
                          'health_card', 'other')),
    title             text NOT NULL DEFAULT '' CHECK (length(title) <= 200),
    -- Issuing state (ISO 3166-1 alpha-3, e.g. RUS, DEU) or ''.
    country           text NOT NULL DEFAULT '' CHECK (country ~ '^([A-Z]{3})?$'),
    -- Only the last characters of the document number (never the full number).
    number_tail       text NOT NULL DEFAULT '' CHECK (length(number_tail) <= 4),
    issued_on         date,
    -- The document's (card's) own expiry.
    expires_on        date,
    -- Residence titles: the title's validity («Titel gültig bis») when it differs from the card's;
    -- unlimited for a Niederlassungserlaubnis / Daueraufenthalt-EU.
    title_valid_until date,
    unlimited         boolean NOT NULL DEFAULT false,
    legal_basis       text NOT NULL DEFAULT '' CHECK (length(legal_basis) <= 80),
    document_id       uuid REFERENCES documents (id) ON DELETE SET NULL,
    source            text NOT NULL CHECK (source IN ('manual', 'document')),
    -- Proposals from documents: sha256 hex of kind, holder hint and dates (copies of one card come once).
    doc_key           text CHECK (doc_key ~ '^[0-9a-f]{64}$'),
    status            text NOT NULL DEFAULT 'confirmed' CHECK (status IN ('proposed', 'confirmed', 'dismissed')),
    notes             text NOT NULL DEFAULT '' CHECK (length(notes) <= 1000),
    -- The renewal to-do last created for this item (closed when it is no longer due).
    task_key          text NOT NULL DEFAULT '',
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now(),
    CHECK ((source = 'document') = (doc_key IS NOT NULL)),
    CHECK (status <> 'confirmed' OR holder_id IS NOT NULL),
    CHECK (NOT (unlimited AND title_valid_until IS NOT NULL))
);
CREATE UNIQUE INDEX permit_documents_key_idx ON permit_documents (owner_id, doc_key) WHERE doc_key IS NOT NULL;
CREATE INDEX permit_documents_holder_idx ON permit_documents (holder_id);
CREATE INDEX permit_documents_document_idx ON permit_documents (document_id) WHERE document_id IS NOT NULL;
SELECT lh_enable_rls('permit_documents');
CREATE TRIGGER permit_documents_touch BEFORE UPDATE ON permit_documents FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

-- Stays abroad: typed by hand or proposed from the member's calendar (flights / trains out of and back
-- to Germany, hotel stays abroad). Only confirmed and manual trips count.
CREATE TABLE permit_trips (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    holder_id    uuid NOT NULL REFERENCES permit_holders (id) ON DELETE CASCADE,
    left_on      date NOT NULL,
    -- NULL: still abroad, or the return is not known yet.
    returned_on  date,
    destination  text NOT NULL DEFAULT '' CHECK (length(destination) <= 120),
    source       text NOT NULL CHECK (source IN ('manual', 'calendar')),
    -- sha256 hex of the calendar event that starts the trip; NULL for manual trips.
    calendar_ref text CHECK (calendar_ref ~ '^[0-9a-f]{64}$'),
    status       text NOT NULL DEFAULT 'confirmed' CHECK (status IN ('proposed', 'confirmed', 'dismissed')),
    task_key     text NOT NULL DEFAULT '',
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    CHECK (returned_on IS NULL OR returned_on >= left_on),
    CHECK ((source = 'calendar') = (calendar_ref IS NOT NULL))
);
CREATE UNIQUE INDEX permit_trips_ref_idx ON permit_trips (owner_id, calendar_ref) WHERE calendar_ref IS NOT NULL;
CREATE INDEX permit_trips_holder_idx ON permit_trips (holder_id, left_on);
SELECT lh_enable_rls('permit_trips');
CREATE TRIGGER permit_trips_touch BEFORE UPDATE ON permit_trips FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

GRANT SELECT, INSERT, UPDATE, DELETE ON permit_holders, permit_documents, permit_trips TO lifeholder_app;
GRANT SELECT ON permit_holders, permit_documents, permit_trips TO lifeholder_backup;

-- +goose Down
DROP TABLE permit_trips;
DROP TABLE permit_documents;
DROP TABLE permit_holders;
