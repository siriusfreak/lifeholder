// Package fx is the euro reference rates module (backlog item 5, ARCHITECTURE.md §9.53): a daily
// job copies the ECB's euro foreign exchange reference rates into fx_rates (the full history on the
// first run, the last 90 days afterwards), and other modules convert non-EUR amounts through
// fx/port (Table.ToEUR: the day's fixing, a weekend or holiday falls back to the last earlier one).
//
// Privacy: the rates are public data. Only two fixed URLs are fetched (no currency, date or
// household data leaves the app); nothing from a household is stored here. fx_rates has no owner:
// the sync writes on the system path, reads go through the system path too (fees has no scope at
// hand) and a scoped session may read them (RLS: any signed-in scope).
package fx
