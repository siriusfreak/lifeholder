// Package dunning is «Mahnungen» (ARCHITECTURE.md §9.42): payment reminders, Mahnungen,
// debt-collection (Inkasso) and lawyers' letters and court orders (Mahnbescheid,
// Vollstreckungsbescheid) the owner received.
//
// A per-member run reads the caller's **own** extracted documents and own mailbox (the mail port
// hands over only emails that look like dunning letters; mail is private, §9.11, and so is every
// letter row: CHECK visibility = 'private', no sharing), classifies and parses them
// deterministically by the household's dunning law (dunninglaw.Law; the German one is
// packs/de/regimes/dunning: stage, creditor, collector, references, dates, principal, fees,
// interest), links the original invoice (a document or mail extraction — the receipt-matching
// sources), the contract (contracts register) and the payment (the booking the receipt matching
// linked to that invoice, else a debit of the claimed amount to the creditor or collector) through
// evidence_links, and checks under that law: paid already, Verjährung (§§ 195, 199 BGB),
// Inkassokosten against the RVG cap (§ 13e RDG, Nr. 2300 VV RVG), Mahngebühren, Verzugszinsen
// (§ 288 BGB), § 13a RDG information and the court's two-week deadlines (§ 692 Abs. 1 Nr. 3, § 339
// ZPO). The newest open letter of a claim gets a private to-do through the tasks port (so notify
// and the ICS feeds pick it up). Reply letters in the law's legal language (German: bereits bezahlt,
// Verjährung, Forderung bestritten, Kosten) are built on request; nothing is ever sent
// automatically. Without a law for the household's country the register keeps letters entered by
// hand, links, payments, statuses and to-dos, and judges nothing (legal.go).
package dunning
