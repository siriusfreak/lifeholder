// Package mail holds the German pack's mail signals (roadmap X6, mail/port.Signal): what a German
// tax office's notice mail and a German dunning letter look like. The patterns are the ones the
// mail module read before packs (internal/mail/elster.go and dunning.go), moved here unchanged;
// the mail module runs them for German households in the mailbox owner's own scope. The known
// senders, freemail providers and the readers' other patterns stay the pack's data catalogues
// (packs/de/data/mail); a payroll portal's "new payslip" notice is a known sender's kind there
// (payslip_notice), not a signal.
package mail

import (
	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
)

// ELSTER (§9.64): a Bescheid (not a Bescheinigung) made available, in the subject or the head of
// the body of a mail from a verified elster.de sender (§122a AO: the notice counts as delivered
// from the day of availability, so a forged one must open nothing).
const (
	elsterSender  = `(^|[@.])elster\.de$`
	elsterSubject = `(abruf\s+bereitgestellte[rn]?\s+(steuer)?bescheid|bescheid\w*\s+(liegt|steht|ist)\s.{0,40}(postfach|abruf)|` +
		`neue[rn]?\s+(steuer)?bescheid)`
	elsterBody = `(bescheid|verwaltungsakt)\w*\s.{0,120}(zum\s+(elektronischen\s+)?abruf|postfach|bereitgestellt)`
)

// Dunning (§9.42): a Mahnung, a payment reminder, Inkasso or a court order, by subject or by the
// head of the body (a reminder whose subject is only «Ihre Rechnung 4711»).
const (
	dunningSubject = `(mahnung|zahlungserinnerung|zahlungsaufforderung|inkasso|forderungsmanagement|mahnbescheid|` +
		`vollstreckungsbescheid|payment reminder|overdue|zahlungsverzug|offene forderung|offener betrag|final notice)`
	dunningBody = `(\m[1-3]\.\s*mahnung|letzte mahnung|zahlungserinnerung|inkassounternehmen|inkassokosten|mahngeb(ü|ue)hr|` +
		`hauptforderung|mahnbescheid)`
)

// Signals are the German pack's mail signals.
func Signals() mailport.SignalList {
	return mailport.SignalList{
		{Purpose: mailport.SignalTaxNotice, Key: "de.elster", Sender: elsterSender, VerifiedSender: true,
			Subject: elsterSubject, Body: elsterBody},
		{Purpose: mailport.SignalDunning, Key: "de.dunning", Subject: dunningSubject, Body: dunningBody},
	}
}
