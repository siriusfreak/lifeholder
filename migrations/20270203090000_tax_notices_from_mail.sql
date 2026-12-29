-- tax_notices.from_mail: the notice was read from a document that came as a mail attachment
-- (documents.source = 'gmail'). tax_bescheid hands its texts out as the owner's mail, and keeps them
-- back from a token without mail access, as documents_list does with the document itself.
-- +goose Up
ALTER TABLE tax_notices ADD COLUMN from_mail boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE tax_notices DROP COLUMN from_mail;
