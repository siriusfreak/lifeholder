// Package forecast is the cashflow forecast (roadmap #15, ARCHITECTURE.md §9.22): the balance of
// every bank account the caller sees over the next days, from the balance the bank last reported
// plus what is known to come — salaries learnt from the payroll matches, the next charges of
// confirmed subscriptions, the caller's own invoices awaiting payment, Einkommensteuer-
// Vorauszahlungen and Klarna instalments still running — with a warning where an account falls
// below its threshold; the yearly and half-yearly payments spread into a monthly set-aside; and the
// net-worth timeline (bank balances walked back through the bookings plus broker valuations) per
// month since the household's history start.
//
// Nothing is stored but each member's thresholds and the state of their «мало денег» to-do: the
// forecast is computed on request in the caller's scope from other modules' ports, so it only
// ever contains what the caller may see (RLS decides), and the household view keeps only shared
// accounts and shared items — owner-private items never reach the spouse.
package forecast
