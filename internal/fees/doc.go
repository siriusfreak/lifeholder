// Package fees is the fee audit («Комиссии», ARCHITECTURE.md §9.46): what the household paid in
// fees over the last 12 months, per kind and per account, with concrete hints («что сделать»).
//
// A per-member run (job fees.audit: event handler on finance, invest, subscription and dunning
// events, daily and on start as the backfill, «Проверить сейчас») reads the member's own payments
// through finance/port.FeeBookings and recognises fees deterministically (detect.go): Kontoführung
// (keywords, the Geschäftsvorfallcode 805, category fees.bank), card fees, Auslandseinsatzentgelt,
// ATM fees, PayPal/Klarna fees, Rücklastschrift fees and Mahngebühren — a fee inside a larger
// booking counts with its printed amount only. A converted card payment (Enable Banking's
// exchange_rate, the Amex details, the purpose) is compared with the ECB reference rate of its value
// day (Rates port, cmd adapter over the ECB data API): the excess over foreign amount / rate is the
// FX markup. Broker commissions come from invest/port.FeeReader, Mahngebühren/Inkassokosten of the
// newest letter of each case from the dunning module (private, §9.42), what a subscription's price
// rise cost since it and the Ratenzuschlag of insurances paid in instalments (estimates) from
// subscriptions/port. Every row has the visibility of its source; a member marks a fee «not a fee»
// (a shared one: either member). Hints per kind and account carry the yearly saving; the three
// biggest of at least 20 € get a to-do through the tasks port. The Kontoführungspauschale (16 €
// Werbungskosten) stays in the tax module; the page links it.
package fees
