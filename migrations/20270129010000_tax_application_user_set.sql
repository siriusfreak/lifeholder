-- Application mails the person decided on (ARCHITECTURE.md §9.38). A refresh drops the detected rows the mail scan
-- no longer finds (a tenancy application, a thread reply), but never a row the person excluded or brought back by
-- hand: user_set marks those.
-- +goose Up
ALTER TABLE tax_applications ADD COLUMN user_set boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE tax_applications DROP COLUMN user_set;
