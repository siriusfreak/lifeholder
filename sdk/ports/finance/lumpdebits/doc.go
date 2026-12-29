// Package lumpdebits is finance's extension point for lump debits (roadmap X7): a payment
// intermediary that collects several orders with one debit naming no shop contributes a
// LumpDebitSplitter, which tells its debits and the orders that paid them; finance reads the
// bookings and mails, plans and applies the split.
//
// Its declarations moved here from internal/finance (roadmap F10b), which aliases them for the
// module and the core.
//
// Stability: experimental
package lumpdebits
