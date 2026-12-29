// Package networth is the net worth bounded context (backlog item 9, ARCHITECTURE.md §9.30): per
// person ("mine") and household net worth over time from finance account balances, broker
// valuations (invest/port), manual assets, receivables (a consumer port the receivables module
// fills), liabilities with a computed schedule, plus savings terms with to-dos and ownership shares
// of household items.
//
// Privacy: "mine" = the caller's private items + their share of household items; "household" =
// household items at 100 % + each member's private items the member opted in (per account, default
// off). The spouse's private items are never added up anywhere: every read runs in the caller's
// scope (RLS hides the rest), and the spouse's opt-in reaches the household view only as the total
// the spouse's own snapshot job stored with household visibility.
package networth
