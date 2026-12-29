// Package settle is the settle-up between the household's adults («Кто кому должен», ARCHITECTURE.md §9.54):
// a running balance of who paid the household's costs and a monthly settle-up proposal.
//
// A per-member run (job settle.run: after the member's bookings or pay change, daily and on start,
// «Проверить сейчас») reads only the member's own bookings since the household's start month
// through finance/port and classifies them (compute.go): a payment from a private account in a
// counted category (a top-level key covers its children; split parts count by their category), or
// from a shared account its owner marked «paid by me», is a household cost; money into a joint
// account is a deposit; a transfer to or from an IBAN of the other member (matched by the hashes
// their run stored, never the IBAN itself) is a settlement; transfers between own accounts, loans
// to a person (stories) and non-EUR bookings count nowhere; the member may count or exclude any of
// their bookings by hand. The run stores monthly per-category totals (household-visible) and the
// recognised transfers, and opens the debtor's to-do through tasks/port when the balance reaches
// the threshold. The split is equal, a fixed percentage or by net pay (payroll: the last payslips'
// Auszahlungsbetrag, sealed in the member's row; only the resulting percentage leaves the module).
// The balance is computed on read: per month each member's paid − share of the month's total, plus
// settlements and adjustments (a transfer both runs recorded counts once).
//
// Settling up is N-way (ADR 0008 §5): every member's balance, and a plan of at most N−1 transfers
// that settles them all (greedy matching, compute.go settlements); a transfer between any two
// members is a settlement, and the payer of a due transfer gets the to-do. The split is equal, by net
// pay, or fixed: one member's percentage in a household of two (fixed_user_id, fixed_pct), every
// member's share summing to 100 in a larger one (fixed_shares). A household of two keeps its single
// balance and proposal, computed as before. The RPC API serves a household of two or more; REST and
// settle_balance keep the two-member shape and serve exactly two (gate.go); a household of one gets
// settle_needs_two_adults.
package settle
