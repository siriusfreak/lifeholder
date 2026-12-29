-- Masking of MCP results per token (AGENT-FIRST §3.5, «Подключения»): what the server hides in a
-- tool's result before it leaves for the MCP client — identifiers the LLM redaction knows (iban,
-- card, social_security, tax_id, id_document, phone), amounts, the other members' names and the
-- text of scanned documents. Existing tokens keep their current behaviour (nothing masked); the app
-- proposes the identifiers for a new token.
-- +goose Up
ALTER TABLE mcp_tokens ADD COLUMN mask text[] NOT NULL DEFAULT '{}'
    CHECK (mask <@ ARRAY['iban', 'card', 'social_security', 'tax_id', 'id_document', 'phone', 'amount', 'member_name',
                         'document_text']::text[]);

-- +goose Down
ALTER TABLE mcp_tokens DROP COLUMN mask;
