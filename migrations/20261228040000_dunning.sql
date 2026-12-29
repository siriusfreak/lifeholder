-- Mahnung / Inkasso (ARCHITECTURE.md §9.42): payment reminders, Mahnungen, debt-collection and
-- lawyers' letters and court orders (Mahnbescheid, Vollstreckungsbescheid) the owner received, read
-- from the owner's own documents and mailbox (or entered by hand), with what they claim. Always
-- private to the owner: a letter read from mail is a mail-derived classification row (§9.11) and a
-- debt is nobody else's business, so there is no household variant and no SetVisibility. The
-- original invoice (document or mail extraction), the contract (subscription) and the payment
-- (transaction) are linked in evidence_links (dunning_letter → …, roles invoice / contract / payment),
-- also private; ids of other modules' rows carry no FK (§9.7). A dismissed letter stays as a tombstone
-- ('dismissed') so its source_key is never read again. Nothing is ever sent: replies are texts the
-- owner prints.
-- +goose Up
CREATE TABLE dunning_letters (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id         uuid NOT NULL REFERENCES users (id),
    household_id     uuid NOT NULL REFERENCES households (id),
    visibility       text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    source           text NOT NULL DEFAULT 'manual' CHECK (source IN ('document', 'mail', 'manual')),
    -- The document or email it was read from (no FK: the email is mail's, the document may go).
    source_id        uuid,
    source_key       text CHECK (length(source_key) <= 120),
    stage            text NOT NULL DEFAULT 'mahnung'
                         CHECK (stage IN ('reminder', 'mahnung', 'inkasso', 'lawyer', 'court_order', 'enforcement_order')),
    -- 1., 2., 3. Mahnung («letzte Mahnung» = 3); 0 = not stated.
    level            smallint NOT NULL DEFAULT 0 CHECK (level BETWEEN 0 AND 9),
    title            text NOT NULL DEFAULT '' CHECK (length(title) <= 200),
    -- The original creditor (Gläubiger, Auftraggeber) and whoever writes for it (Inkasso, lawyer).
    creditor         text NOT NULL DEFAULT '' CHECK (length(creditor) <= 200),
    collector        text NOT NULL DEFAULT '' CHECK (length(collector) <= 200),
    -- The writer's file number (Aktenzeichen, Vorgangsnummer).
    reference        text NOT NULL DEFAULT '' CHECK (length(reference) <= 80),
    invoice_refs     text[] NOT NULL DEFAULT '{}' CHECK (cardinality(invoice_refs) <= 8),
    customer_refs    text[] NOT NULL DEFAULT '{}' CHECK (cardinality(customer_refs) <= 8),
    iban             text NOT NULL DEFAULT '' CHECK (iban ~ '^([A-Z]{2}[0-9A-Z]{13,32})?$'),
    letter_date      date,
    received_on      date,
    -- The owner typed received_on (the service day on the court's envelope); a read or defaulted day
    -- (the scan's filing day, today) never moves a Widerspruch/Einspruch deadline later.
    received_manual  boolean NOT NULL DEFAULT false,
    -- When the claim arose (invoice or contract date) and was due; the day the letter asks for.
    claim_date       date,
    due_date         date,
    pay_by           date,
    principal        numeric(14, 2) CHECK (principal >= 0),
    interest         numeric(14, 2) CHECK (interest >= 0),
    interest_rate    numeric(6, 3) CHECK (interest_rate >= 0 AND interest_rate < 100),
    dunning_fees     numeric(14, 2) CHECK (dunning_fees >= 0),
    collection_fees  numeric(14, 2) CHECK (collection_fees >= 0),
    other_fees       numeric(14, 2) CHECK (other_fees >= 0),
    total            numeric(14, 2) CHECK (total >= 0),
    -- The letter charges the flat 40 € of § 288 Abs. 5 BGB (consumers owe none).
    flat_fee_40      boolean NOT NULL DEFAULT false,
    -- A public creditor (Finanzamt, Beitragsservice, Bundes-/Landeskasse, Zoll, Bußgeldstelle): the
    -- AO / Verwaltungsvollstreckung rules apply, not the BGB/RVG checks.
    public_law       boolean NOT NULL DEFAULT false,
    currency         text NOT NULL DEFAULT 'EUR' CHECK (currency ~ '^[A-Z]{3}$'),
    -- The owner corrected what was read: the run no longer overwrites the facts.
    facts_manual     boolean NOT NULL DEFAULT false,
    status           text NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'paid', 'disputed', 'resolved', 'dismissed')),
    status_on        date,
    -- The run set status 'paid' (a payment after the letter); a person's status is never undone.
    status_auto      boolean NOT NULL DEFAULT false,
    note             text NOT NULL DEFAULT '' CHECK (length(note) <= 1000),
    -- What the links point at, as last seen by the run (the list shows it without reading the other
    -- modules): the payment, the original invoice, the contract. Cleared with the link.
    payment_on       date,
    payment_amount   numeric(14, 2),
    payment_name     text NOT NULL DEFAULT '' CHECK (length(payment_name) <= 200),
    payment_account  text NOT NULL DEFAULT '' CHECK (length(payment_account) <= 200),
    invoice_title    text NOT NULL DEFAULT '' CHECK (length(invoice_title) <= 200),
    invoice_date     date,
    invoice_total    numeric(14, 2),
    contract_name    text NOT NULL DEFAULT '' CHECK (length(contract_name) <= 200),
    -- The letter's current to-do (tasks dedupe key), the deadline it was made for and the counter
    -- that makes a new key whenever the deadline moves or the letter is reopened.
    task_key         text NOT NULL DEFAULT '' CHECK (length(task_key) <= 120),
    task_due         date,
    task_seq         integer NOT NULL DEFAULT 0 CHECK (task_seq >= 0),
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    CHECK ((source = 'manual') = (source_key IS NULL))
);
CREATE UNIQUE INDEX dunning_letters_source_key_idx ON dunning_letters (owner_id, source_key) WHERE source_key IS NOT NULL;
CREATE INDEX dunning_letters_owner_status_idx ON dunning_letters (owner_id, status);
SELECT lh_enable_rls('dunning_letters');
CREATE TRIGGER dunning_letters_touch BEFORE UPDATE ON dunning_letters FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

GRANT SELECT, INSERT, UPDATE, DELETE ON dunning_letters TO lifeholder_app;
GRANT SELECT ON dunning_letters TO lifeholder_backup;

-- +goose Down
-- The dunning_letter → … links in evidence_links stay (RLS hides them from the migration role); they
-- point at nothing once the table is gone and nothing reads from_kind 'dunning_letter'.
DROP TABLE dunning_letters;
