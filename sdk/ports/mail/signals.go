package mail

import (
	"errors"
	"fmt"
	"regexp"
)

// Mail signals (roadmap X6): the deterministic preselections over a member's own mailbox that tell
// another module a mail of a kind arrived (a tax office says a notice is ready, a creditor dunns).
// What such a mail looks like is a country's: a pack contributes its signals (pack.Provide of a
// Signals value, packs/de/mail for Germany), and the mail module runs them for the households of
// that pack's country, in the member's own scope. A household whose pack contributes none, or
// without a pack, reads no signal of that purpose: the readers answer nothing (the country-neutral
// default, as the mail catalogues' patterns do).

// SignalPurpose is what a signal tells; each purpose has its reader (ElsterNotices, DunningMail).
type SignalPurpose string

const (
	// SignalTaxNotice: a tax office says a notice (Bescheid) is ready in its postbox. Read by
	// ElsterNotices; a signal of this purpose must name its sender and require it verified, so a
	// forged From opens no to-do with made-up deadlines.
	SignalTaxNotice SignalPurpose = "tax_notice"
	// SignalDunning: a payment reminder, a dunning letter, a debt collector or a court order. Read
	// by DunningMail (newsletters, offers, payslip notices, parcels and the owner's own sent mail
	// never count).
	SignalDunning SignalPurpose = "dunning"

	// The workday purposes (roadmap X8): the preselection of the workday evidence scan (ARCHITECTURE.md
	// §9.73). A mail one of them matches is a candidate; the scan's readers decide what it says (the
	// built-in desk-booking reader, the workday rules plugins contribute, the travel extraction), and a
	// mail no reader claims is recorded as saying nothing. Unlike the other purposes, a workday signal
	// may name only its sender (every mail of that sender is a candidate), and its sender is matched on
	// inner messages too (an attached or forwarded booking), where DMARC is unknown: a signal that
	// requires a verified sender never matches those.

	// SignalWorkdayOffice: an office or coworking mail (a desk booking, a check-in, a day pass).
	SignalWorkdayOffice SignalPurpose = "workday_office"
	// SignalWorkdayTrip: a travel booking (flight, train, hotel) or an employer's travel expense
	// statement. A trip signal's sender also hands the provider's mails to the travel extraction.
	SignalWorkdayTrip SignalPurpose = "workday_trip"
	// SignalWorkdayTimeOff: an HR system's time-off notice (approved, cancelled).
	SignalWorkdayTimeOff SignalPurpose = "workday_time_off"
)

// SignalPurposes are the purposes, in order.
var SignalPurposes = []SignalPurpose{SignalTaxNotice, SignalDunning, SignalWorkdayOffice, SignalWorkdayTrip, SignalWorkdayTimeOff}

// WorkdayPurposes are the workday purposes, in order.
var WorkdayPurposes = []SignalPurpose{SignalWorkdayOffice, SignalWorkdayTrip, SignalWorkdayTimeOff}

// Workday reports whether p is one of the workday purposes.
func (p SignalPurpose) Workday() bool {
	return p == SignalWorkdayOffice || p == SignalWorkdayTrip || p == SignalWorkdayTimeOff
}

// Signal is one preselection: a mail matches when its sender matches Sender (if set, and verified
// by DMARC if VerifiedSender) and its subject matches Subject or the head of its body (the first
// 2000 characters) matches Body; a workday signal without either matches on its sender alone. The
// patterns are PostgreSQL regular expressions (ARE): Sender is matched against the lower-cased From
// address, Subject and Body case-insensitively.
type Signal struct {
	Purpose SignalPurpose
	// Key names the signal in logs and tests ("de.elster"), unique within a pack's signals.
	Key            string
	Sender         string
	VerifiedSender bool
	Subject        string
	Body           string
}

// Signals is the contribution point a pack implements (pack.Provide[port.Signals]).
type Signals interface {
	MailSignals() []Signal
}

// SignalList is a Signals over a fixed list.
type SignalList []Signal

// MailSignals implements Signals.
func (l SignalList) MailSignals() []Signal { return l }

// CheckSignals reports what is wrong with a set of signals: an unknown purpose, a duplicate or
// empty key, no subject and no body pattern (a workday signal may have a sender instead), a pattern RE2 cannot compile (a cheap syntax check;
// PostgreSQL's own escapes such as \m are accepted), and a tax-notice signal without a verified
// sender.
func CheckSignals(ss []Signal) error {
	var errs []error
	seen := map[string]bool{}
	for _, s := range ss {
		switch {
		case s.Key == "":
			errs = append(errs, errors.New("mail signal without a key"))
			continue
		case seen[s.Key]:
			errs = append(errs, fmt.Errorf("mail signal %s: duplicate key", s.Key))
		}
		seen[s.Key] = true
		known := false
		for _, p := range SignalPurposes {
			known = known || p == s.Purpose
		}
		if !known {
			errs = append(errs, fmt.Errorf("mail signal %s: unknown purpose %q", s.Key, s.Purpose))
		}
		if s.Subject == "" && s.Body == "" && (!s.Purpose.Workday() || s.Sender == "") {
			errs = append(errs, fmt.Errorf("mail signal %s: neither a subject nor a body pattern", s.Key))
		}
		if s.Purpose == SignalTaxNotice && (s.Sender == "" || !s.VerifiedSender) {
			errs = append(errs, fmt.Errorf("mail signal %s: a tax notice needs a verified sender", s.Key))
		}
		for name, p := range map[string]string{"sender": s.Sender, "subject": s.Subject, "body": s.Body} {
			if p == "" {
				continue
			}
			if _, err := regexp.Compile(rePortable.ReplaceAllString(p, "")); err != nil {
				errs = append(errs, fmt.Errorf("mail signal %s: %s pattern: %w", s.Key, name, err))
			}
		}
	}
	return errors.Join(errs...)
}

// rePortable drops PostgreSQL's word-boundary escapes, which RE2 does not know, before the syntax
// check.
var rePortable = regexp.MustCompile(`\\[mMyY]`)
