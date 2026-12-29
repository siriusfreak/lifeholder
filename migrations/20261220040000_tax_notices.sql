-- Steuerbescheid check, Vorauszahlungen and their bank payments (roadmap #12, T29, T30;
-- ARCHITECTURE.md §9.37). tax_notices: one row per Einkommensteuer notice (Bescheid or
-- Vorauszahlungsbescheid) the owner has as an extracted document, read deterministically from its
-- transcription; it follows its document's visibility (a private notice stays the owner's).
-- tax_notice_payments: the refund / back-payment and each quarterly prepayment a notice expects,
-- with the bank booking matched to it in the owner's scope. A payment row is household-visible only
-- when its notice is and the matched booking is on a shared account; a verdict without a booking
-- (missing, pending) is the owner's alone, so the spouse never learns what the owner's private
-- accounts show (§1 privacy).
-- +goose Up
CREATE TABLE tax_notices (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id       uuid NOT NULL REFERENCES users (id),
    household_id   uuid NOT NULL REFERENCES households (id),
    visibility     text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    document_id    uuid NOT NULL REFERENCES documents (id) ON DELETE CASCADE,
    kind           text NOT NULL CHECK (kind IN ('assessment', 'prepayment')),
    tax_year       smallint CHECK (tax_year IS NULL OR tax_year BETWEEN 2000 AND 2100),
    title          text NOT NULL DEFAULT '' CHECK (length(title) <= 300),
    -- The notice's date (posted), the deemed Bekanntgabe (§122 Abs. 2 Nr. 1 AO: + 4 days from
    -- 2025, moved off weekends/holidays) and the last day of the Einspruch (§355 Abs. 1 AO).
    issued_on      date,
    bekanntgabe    date,
    appeal_until   date,
    amended        boolean NOT NULL DEFAULT false,
    joint          boolean,
    -- {"brutto": ["62000", "41500"], "festgesetzt": ["14320", "0", "0"], ...} as printed.
    figures        jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(figures) = 'object'),
    -- Positive: Erstattung; negative: Nachzahlung.
    refund         numeric(14, 2),
    provisional    boolean NOT NULL DEFAULT false,
    provisions     text NOT NULL DEFAULT '' CHECK (length(provisions) <= 500),
    review_reserve boolean NOT NULL DEFAULT false,
    deviation      boolean NOT NULL DEFAULT false,
    deviation_text text NOT NULL DEFAULT '' CHECK (length(deviation_text) <= 700),
    -- [{"due": "2026-03-10", "amount": "250"}, ...]
    prepayments    jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(prepayments) = 'array'),
    finanzamt      text NOT NULL DEFAULT '' CHECK (length(finanzamt) <= 120),
    steuernummer   text NOT NULL DEFAULT '' CHECK (length(steuernummer) <= 40),
    parser_version smallint NOT NULL DEFAULT 1,
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, document_id)
);
CREATE INDEX tax_notices_year_idx ON tax_notices (household_id, tax_year);
SELECT lh_enable_rls('tax_notices');
CREATE TRIGGER tax_notices_touch BEFORE UPDATE ON tax_notices FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

CREATE TABLE tax_notice_payments (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id       uuid NOT NULL REFERENCES users (id),
    household_id   uuid NOT NULL REFERENCES households (id),
    visibility     text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    notice_id      uuid NOT NULL REFERENCES tax_notices (id) ON DELETE CASCADE,
    kind           text NOT NULL CHECK (kind IN ('settlement', 'prepayment')),
    -- The day the money is due (back-payment, prepayment) or expected from (refund).
    due            date NOT NULL,
    -- Signed like a booking: a refund is expected as a credit (> 0), a payment as a debit (< 0).
    expected       numeric(14, 2) NOT NULL,
    status         text NOT NULL CHECK (status IN ('matched', 'differs', 'missing', 'pending')),
    transaction_id uuid,
    paid           numeric(14, 2),
    paid_on        date,
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, notice_id, kind, due),
    CHECK (transaction_id IS NOT NULL OR visibility = 'private'),
    CHECK ((transaction_id IS NULL) = (paid IS NULL))
);
CREATE INDEX tax_notice_payments_notice_idx ON tax_notice_payments (notice_id);
SELECT lh_enable_rls('tax_notice_payments');
CREATE TRIGGER tax_notice_payments_touch BEFORE UPDATE ON tax_notice_payments FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

GRANT SELECT, INSERT, UPDATE, DELETE ON tax_notices, tax_notice_payments TO lifeholder_app;
GRANT SELECT ON tax_notices, tax_notice_payments TO lifeholder_backup;

-- +goose Down
DROP TABLE tax_notice_payments;
DROP TABLE tax_notices;
