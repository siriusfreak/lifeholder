// Package syshealth is source health «Состояние» (backlog item 10, ARCHITECTURE.md §9.58): which
// integrations and background jobs fail (Gmail, Drive, calendar, banks, IBKR, DHL, embeddings, the
// ECB rates, LLM extraction), when each last succeeded, the daily LLM spend against
// LLM_DAILY_BUDGET_USD and the LLM jobs' error rate, a «retry» per failed job, a to-do after
// repeated failures and the freshness stamps other pages show («IBKR: 3 days ago»).
//
// It reads River's job table in the caller's scope (River's tables have no RLS: the filter is
// explicit) and keeps, per member, what outlives River's 24 h retention of finished jobs.
//
// Privacy: a member sees and retries only jobs run in their own scope (args.user_id) and unscoped
// system jobs (the ECB sync, fan-outs, the event dispatcher); the spouse's jobs — their mail, their
// bank, their broker — never show. Only the kind, the state, the redacted error class (§9.2) and
// times leave River's rows: never the args. The remembered rows and alerts are private.
package syshealth
