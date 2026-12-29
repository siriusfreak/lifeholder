-- Balance-drift to-dos (seeded rule finance.balance_drift, internal/pipelines/seeds_feedguard.go) quote the drift as
-- finance writes it, «-7.82 EUR». New to-dos get the UI's «-7,82 €» when the task is created (tasks.ruAmounts,
-- applied to every generated title), but one made before that keeps its title: the rule's dedupe key finds the
-- existing to-do and nothing rewrites it. One-off and idempotent: the trailing sum of the Russian titles is rewritten
-- like ruAmounts does (no-break spaces between thousands and before «€»); English titles stay. FORCE RLS is lifted
-- for the statement, as in 20261201030000_tasks_recurring.sql.
-- +goose Up
ALTER TABLE tasks NO FORCE ROW LEVEL SECURITY;
UPDATE tasks t
   SET title = left(t.title, length(t.title) - length(m.raw))
            || CASE WHEN m.amount < 0 THEN '-' ELSE '' END
            || translate(to_char(abs(m.amount), 'FM999,999,999,990.00'), ',.', chr(160) || ',')
            || chr(160) || '€'
  FROM (SELECT id,
               substring(title FROM '-?[0-9]+\.[0-9]{2} EUR$') AS raw,
               substring(title FROM '(-?[0-9]+\.[0-9]{2}) EUR$')::numeric AS amount
          FROM tasks
         WHERE dedupe_key LIKE 'feed.drift:%'
           AND title ~ '[А-яЁё]'
           AND title ~ '-?[0-9]+\.[0-9]{2} EUR$') m
 WHERE t.id = m.id;
ALTER TABLE tasks FORCE ROW LEVEL SECURITY;

-- +goose Down
-- Data only: the titles keep the UI's format.
SELECT 1;
