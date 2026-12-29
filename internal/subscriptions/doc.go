// Package subscriptions tracks subscriptions and other recurring payments: it detects them in bank
// bookings (SEPA creditor id and mandate, IBAN or payee name, amount band and cadence) and in mail
// receipts no booking paid, links the merchant behind PayPal/Klarna bookings through the receipts
// the finance matcher linked, reads subscription news from mail (price changes, trial ends,
// cancellations), computes Kündigung deadlines from contract terms (German rules, §309 Nr. 9 BGB),
// raises price increases, missing and double charges, and offers tax-relevant subscriptions
// (insurances, phone and internet) to the tax module. A subscription has the visibility of the
// account it is paid from; mail signals stay their mailbox owner's (§9.11).
package subscriptions
