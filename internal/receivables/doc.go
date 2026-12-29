// Package receivables is «Нам должны» (backlog item 7, ARCHITECTURE.md §9.28): money owed to the
// household or to one member that has not arrived yet — a Mietkaution, a loan to a friend, train
// (Fahrgastrechte) and flight (EU 261/2004) compensation, reimbursements, insurance payouts and
// bonuses — with the day it is expected, the last day to claim it, and the credit that settled it.
//
// Sources: the person (manual), the bank data (a Kaution: the first large transfer to the landlord's
// IBAN or one naming a Kaution; the move-out from the rent contract's end or the rent stopping), the
// calendar (a train or flight trip proposes «delayed? claim it» the day after) and other modules
// through port.Proposer. A per-member run matches inflows from the counterparty (IBAN, reference,
// name; the story of the outgoing booking first) and closes the receivable through evidence_links
// receivable → transaction (role settles), attaching the credit to the finance story of the
// outgoing booking instead of building a chain of its own. Open receivables reach the forecast
// (port.Reader) as expected inflows; overdue ones and claim deadlines become to-dos through the
// tasks port (so notify and the ICS feeds pick them up). Everything is private by default.
package receivables
