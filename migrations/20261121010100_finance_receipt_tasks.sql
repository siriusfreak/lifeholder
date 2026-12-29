-- «Pay by» to-dos of invoices awaiting payment (finance → tasks/port). task_state remembers that
-- the to-do was issued ('open') and later closed because the invoice got paid ('closed'), so a
-- to-do the owner deleted is not created again by the next matching run.
-- +goose Up
ALTER TABLE finance_receipt_matches
    ADD COLUMN task_state text CONSTRAINT finance_receipt_matches_task_state_check CHECK (task_state IN ('open', 'closed'));

-- +goose Down
ALTER TABLE finance_receipt_matches DROP COLUMN task_state;
