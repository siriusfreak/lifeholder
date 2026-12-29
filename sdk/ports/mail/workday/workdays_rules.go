package workday

import (
	"slices"
	"strings"
	"time"

	port "github.com/siriusfreak/lifeholder/sdk/ports/mail"
)

// WorkdayRule is one provider's reader.
type WorkdayRule struct {
	// Name is a fixed id for logs and tests.
	Name string
	// Signals are the rule's preselection: mail signals of the workday purposes (port.Signal; a
	// signal of another purpose, or one port.CheckSignals refuses, is left out). A mail one of them
	// matches is a candidate of the scan, which then asks Match.
	Signals []port.Signal
	// Senders and Subjects are the shorthand rules written before the signals use (kept for them):
	// case-insensitive regular expressions, plain alternations that PostgreSQL and Go read alike,
	// on the (original) sender address and on the subject ("" adds nothing). Each is one more
	// signal of purpose workday_office, keyed "<Name>.senders" and "<Name>.subjects".
	Senders, Subjects string
	// Match says whether a candidate is this provider's mail.
	Match func(WorkdayMail) bool
	// Read returns what the mail says; a zero Kind is nothing (a cancellation, an invoice).
	Read func(WorkdayMail) WorkdayRead
}

// WorkdayMail is one candidate as a rule sees it.
type WorkdayMail struct {
	// FromAddr is the (forwarded message's) sender address, lower case.
	FromAddr string
	Subject  string
	Body     string
	// Sent is the (forwarded) message's day in the household's zone, as a date.
	Sent      time.Time
	Forwarded bool
}

// WorkdayRead is what a rule found: Kind is a port.Workday* kind (office for a desk or a check-in),
// From and To the first and last day (dates), Place a city the mail names.
type WorkdayRead struct {
	Kind     string
	From, To time.Time
	HalfDay  bool
	Place    string
}

// FromProvider reports whether the sender's domain names the provider, or a forward whose header
// block had no address names it in its text.
func (m WorkdayMail) FromProvider(name string) bool {
	if strings.Contains(senderDomain(m.FromAddr), name) {
		return true
	}
	return m.Forwarded && strings.Contains(strings.ToLower(m.Subject+" "+truncateRunes(m.Body, 3000)), name)
}

// BodyStart is the first n runes of the body.
func (m WorkdayMail) BodyStart(n int) string { return truncateRunes(m.Body, n) }

// Dates are the dates text writes, in order (ISO, day-first numeric, month names in English,
// German or Russian); a date without a year takes the mail's.
func (m WorkdayMail) Dates(text string) []time.Time {
	var out []time.Time
	for _, d := range FindDates(text, m.Sent) {
		out = append(out, d.Day)
	}
	return out
}

// LabelledDates are the values of «Date: …» lines in text («Datum», «When», «Booking date», …),
// at most four.
func LabelledDates(text string) []string {
	var out []string
	for _, l := range dateLabel.FindAllStringSubmatch(text, 4) {
		out = append(out, l[2])
	}
	return out
}

// KnownCity is the first city of the scan's city list text names ("" when none).
func KnownCity(text string) string { return cityRe.FindString(text) }

// AllSignals are the rule's workday signals: Signals and the shorthand's (Senders, Subjects), as the
// scan preselects with them.
func (r WorkdayRule) AllSignals() []port.Signal {
	out := slices.Clone(r.Signals)
	if p := strings.TrimSpace(r.Senders); p != "" {
		out = append(out, port.Signal{Purpose: port.SignalWorkdayOffice, Key: r.Name + ".senders", Sender: p})
	}
	if p := strings.TrimSpace(r.Subjects); p != "" {
		out = append(out, port.Signal{Purpose: port.SignalWorkdayOffice, Key: r.Name + ".subjects", Subject: p})
	}
	return out
}
