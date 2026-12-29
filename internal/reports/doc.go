// Package reports is the month and year in review (backlog item 10, ARCHITECTURE.md §9.31): where
// the money went — income, spending by category, invested and kept, the savings rate, the largest
// changes against the previous period and the same month last year, unusual spending, merchants,
// subscription news — and a Sankey flow from (gross) pay to categories and savings.
//
// Read-only: the review is computed on request in the caller's scope from finance (bookings with
// their story netting, transfers between own accounts excluded), payroll (wage summaries, share
// benefits), invest (the equity plan's vest records) and subscriptions, all through their ports (§9.7). The household scope keeps shared data only. The
// module stores only each member's private settings (report_prefs) and opens a private to-do
// «review last month» on the 1st through the tasks port, so notify and the ICS feed pick it up.
package reports
