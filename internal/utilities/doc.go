// Package utilities is energy and utilities «Счётчики» (ARCHITECTURE.md §9.60): electricity, gas, water
// and district heating contracts with their meter readings, the check of the Abschlag against the
// consumption, and the Preisgarantie end.
//
// A contract (utility_contracts: tariff, Grundpreis, monthly Abschlag, billing year, Preisgarantie end,
// optionally the «Договоры» subscription it belongs to) is household-visible by default and co-edited by
// both members; readings (manual, from a meter photo read by the LLM and confirmed by the person, or from
// a bill) belong to the contract's owner with who entered them. A per-member run (job utilities.run: on
// bookings, daily, on start only for households with a contract) sums the member's own debits to each
// contract per month (utility_payments: sums only, never the account, so a contract paid from a private
// account shows the Abschlag sum to the spouse) and, for the member's own contracts, keeps the to-dos
// through the tasks port: the Preisgarantie deadline six weeks before the end, «Nachzahlung/Guthaben
// expected» when the projected balance is off by more than 15 %, and a reading reminder each month on the
// 1st (one to-do per month; reminders off or the last contract deleted closes it). The projection (projection.go) is the consumption per day from the
// readings (gas and heat weighted by the Gradtagzahlen) × tariff against the Abschläge paid; the
// Jahresabrechnung (documents naming the meter or customer number) is checked against the readings and
// the Abschläge on read.
//
// The supplier switch (§9.71): readings belong to a meter (utility_meters), a contract is one supplier on one meter
// for one supply period (normal, Grundversorgung or Ersatzversorgung; status derived), with price steps
// (utility_prices); a switch (utility_switches) links old → basic → new and its steps are computed (switchSteps)
// and kept as to-dos; the energy-letter pass (energy_letter.v1, job utilities.letter) reads supplier letters from
// documents into utility_letters, matches them to the meter and contract and proposes field-by-field changes;
// legal.go holds the dated deadlines; refunds and bonuses become receivables; a debit after the supply end alerts.
//
// Agent tools (UtilitiesAgentService, agent.go): energy_status reads it all; utilities_plan_reading (readings),
// utilities_plan_contract (a new contract or corrections of one) and utilities_plan_switch (a switch's links, dates,
// closing and step marks) record plans whose actions run the page's own writes in the plan's transaction and revert
// exactly while the records are as they left them.
package utilities
