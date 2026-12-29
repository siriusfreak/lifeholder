-- §35a from the Nebenkostenabrechnung and the §556 Abs. 3 BGB deadlines (roadmap #4 / T12 / T13,
-- ARCHITECTURE.md §9.34).
--
-- tax_nebenkosten: one row per Neben-, Betriebs- or Heizkostenabrechnung document of its owner,
-- parsed by the tax module's refresh (internal/tax/nebenkosten*.go): the Abrechnungszeitraum, the
-- issue date, when it reached lifeholder (received_on) and the Zugang the person entered
-- (received_manual), the result (balance: positive = Nachzahlung, negative = Guthaben), the
-- advances, whether the statement carries a §35a section / Bescheinigung, and the §35a lines as
-- JSON ({desc, kind, class, amount, labour|null, recurring, source}). allocation is the tenant's
-- choice of BMF 09.11.2016 Rn. 47/48 ('abrechnung' = all in the year of the statement,
-- 'vorauszahlung' = recurring services in the period's years). The row has the document's
-- visibility (tax.NebenkostenDerived follows a share/unshare; the FK removes it with the document);
-- only the owner refreshes or edits it (standard policies: UPDATE/DELETE owner only).
-- +goose Up
CREATE TABLE tax_nebenkosten (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id        uuid NOT NULL REFERENCES users (id),
    household_id    uuid NOT NULL REFERENCES households (id),
    visibility      text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    document_id     uuid NOT NULL REFERENCES documents (id) ON DELETE CASCADE,
    title           text NOT NULL DEFAULT '' CHECK (length(title) <= 300),
    landlord        text NOT NULL DEFAULT '' CHECK (length(landlord) <= 200),
    issued_on       date,
    received_on     date,
    received_manual date,
    period_from     date,
    period_to       date,
    balance         numeric(14, 2),
    advances        numeric(14, 2) CHECK (advances >= 0),
    has_certificate boolean NOT NULL DEFAULT false,
    lines           jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(lines) = 'array'),
    allocation      text NOT NULL DEFAULT 'abrechnung' CHECK (allocation IN ('abrechnung', 'vorauszahlung')),
    parser_version  int NOT NULL DEFAULT 1,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, document_id),
    CHECK (period_from IS NULL OR period_to IS NULL OR period_from <= period_to)
);
CREATE INDEX tax_nebenkosten_household_idx ON tax_nebenkosten (household_id, issued_on);
CREATE INDEX tax_nebenkosten_document_idx ON tax_nebenkosten (document_id);
SELECT lh_enable_rls('tax_nebenkosten');
CREATE TRIGGER tax_nebenkosten_touch BEFORE UPDATE ON tax_nebenkosten FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

-- +goose Down
DROP TABLE tax_nebenkosten;
