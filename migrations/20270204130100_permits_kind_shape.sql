-- The permits register's German law moves behind permits.ResidenceLaw (ADR 0004 §5, roadmap K9): a
-- document's kind becomes a shape (ADR 0002 §3). The stored values stay; 'fiktion',
-- 'eat_pin_letter' and 'health_card' are German documents and stay as the German law's legacy
-- keys, never rewritten; another country's law writes namespaced kinds ("nl:verblijfsdocument"),
-- which the register checks in Go against the household's law.
-- Expand only: every value the previous release writes still passes, nothing is rewritten.
-- +goose Up
ALTER TABLE permit_documents
    DROP CONSTRAINT permit_documents_kind_check,
    ADD CONSTRAINT permit_documents_kind_check CHECK (kind ~ '^([a-z]{2}:)?[a-z][a-z0-9_]{0,39}$');

-- +goose Down
-- Restores the closed list; fails while another law's kind is stored, which is the point.
ALTER TABLE permit_documents
    DROP CONSTRAINT permit_documents_kind_check,
    ADD CONSTRAINT permit_documents_kind_check CHECK (kind IN ('passport', 'id_card', 'residence_permit', 'blue_card',
        'settlement_permit', 'eu_permanent', 'fiktion', 'driving_licence', 'eat_pin_letter', 'health_card', 'other'));
