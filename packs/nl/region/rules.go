package region

import (
	"slices"
	"time"

	port "github.com/siriusfreak/lifeholder/sdk/region"
)

// Dutch deadline law (ADR 0005 §4; docs/research/nl/process-and-deadlines.md §2):
//
//   - Art. 1 (1) Algemene termijnenwet (Atw): a statutory term that ends on a Saturday, Sunday or
//     general holiday runs until the end of the next day that is none of these.
//   - Art. 2 Atw: a term of at least three days is extended where needed so that it contains at
//     least two days that are not a Saturday, Sunday or general holiday.
//   - Art. 3 Atw: the general holidays and the days equated with them by decree (the catalogue's
//     deadline days).
//   - Art. 4 Atw: the law does not apply to terms of more than 90 days, more than twelve weeks, more
//     than three months or one or more years (nor to terms in hours, which the port does not have).
//     Rijksoverheid adds that it does not apply to taxes payable on declaration, and § 15 (1) of the
//     Besluit Fiscaal Bestuursrecht keeps the income-tax filing date ("before 1 May") from rolling:
//     tax terms (region.Tax) are not rolled.
//   - Art. 1 (2) Atw: not for terms counted backwards, which Roll never sees.
//   - Contractual terms are not set by law: the Atw does not govern them, and they are not rolled [V].
//   - Art. 3:41 and 6:8 Awb, art. 22j AWR: the objection term starts on the day after the date on which
//     the decision was sent or made known; Served is the issue date, the six weeks of art. 6:7 Awb run
//     from the day after (ADR 0004 §2: "the date on the decision"). A decision that arrives after its
//     date starts the term later (case law): not modelled [V].
//
// Month arithmetic: the same day number of the end month (the Huurcommissie's reading of a month
// term); the rule for a missing day (31 → 30) was not found on an official page, the last day of the
// month is taken [V].

// Bezwaar is the objection against a decision of an administrative body (art. 6:4, 7:1 Awb), the tax
// assessment included (art. 26 AWR).
const Bezwaar port.AppealKind = "nl:bezwaar"

// checked is when the rules were read (research NL-R); every Dutch source ships verified: false
// until a reviewer other than the author checks it (ADR 0004 §10).
const checked = "2026-12-25"

var srcBezwaar = port.Source{
	Label:   "art. 6:7, 6:8 Awb (bezwaartermijn zes weken, vanaf de dag na bekendmaking); art. 22j AWR; termijnverlenging: art. 1, 2 Algemene termijnenwet",
	URL:     "https://wetten.overheid.nl/BWBR0005537/",
	Checked: checked,
}

var appealKinds = []port.AppealKindSpec{
	{Kind: Bezwaar, Name: "Bezwaar", LabelKey: "region.appeal.nl.bezwaar",
		Term: port.Term{Kind: port.Procedural, Length: port.Duration{Weeks: 6}}, Citation: srcBezwaar,
		Documents: []string{"tax_notice"}},
}

// NewRules returns the Dutch deadline law over cal.
func NewRules(cal port.Calendar) port.DeadlineRules { return rules{cal: cal} }

type rules struct{ cal port.Calendar }

// AddMonths adds n months: the same day number, the last day of a shorter month [V].
func (rules) AddMonths(d time.Time, n int) time.Time { return port.AddMonthsClamped(d, n) }

// Roll applies art. 1 and 2 Atw to a term that started on start (its first day is the day after)
// and ends on end, unless art. 4 Atw or the kind of the term keeps it from applying.
func (r rules) Roll(start, end time.Time, t port.Term) time.Time {
	start, end = port.Day(start), port.Day(end)
	if !atwApplies(start, end, t) {
		return end
	}
	rolled := r.cal.NextWorkday(end, port.ForDeadline) // art. 1
	if end.Sub(start) < 3*24*time.Hour {
		return rolled // art. 2 is for terms of at least three days
	}
	for r.workdays(start, rolled) < 2 { // art. 2
		rolled = r.cal.NextWorkday(rolled.AddDate(0, 0, 1), port.ForDeadline)
	}
	return rolled
}

// atwApplies: the Atw extends statutory and procedural terms of at most three months (art. 4), not
// tax terms (afdrachtbelastingen, the filing date) and not contractual ones.
func atwApplies(start, end time.Time, t port.Term) bool {
	switch t.Kind {
	case port.Tax, port.Contractual:
		return false
	}
	l := t.Length
	if l.Years > 0 || l.Months > 3 || l.Weeks > 12 || l.Days > 90 {
		return false
	}
	// A term combining units (a month and ten days) is longer than three months when its end is. A
	// term of one unit is judged by its own measure only: 90 days are within art. 4 even when they
	// end after the day three months on (1 February + 90 days = 2 May).
	units := 0
	for _, n := range []int{l.Days, l.Weeks, l.Months} {
		if n > 0 {
			units++
		}
	}
	return units < 2 || !end.After(port.AddMonthsClamped(start, 3))
}

// workdays counts the days after start up to and including end that are no Saturday, Sunday or
// general holiday.
func (r rules) workdays(start, end time.Time) int {
	n := 0
	for d := start.AddDate(0, 0, 1); !d.After(end); d = d.AddDate(0, 0, 1) {
		if r.cal.IsWorkday(d, port.ForDeadline) {
			n++
		}
	}
	return n
}

// Served is the date on the decision whatever the channel: the term runs from the day after it
// (art. 6:8 Awb). A decision handed over is served that day as well.
func (rules) Served(issued time.Time, _ port.Channel) time.Time { return port.Day(issued) }

// Appeal returns the objection term against a decision dated issued: six weeks from the day after
// the date, extended by the Atw.
func (r rules) Appeal(kind port.AppealKind, issued time.Time, ch port.Channel) (port.Deadline, bool) {
	i := slices.IndexFunc(appealKinds, func(s port.AppealKindSpec) bool { return s.Kind == kind })
	if i < 0 {
		return port.Deadline{}, false
	}
	spec := appealKinds[i]
	served := r.Served(issued, ch)
	end := port.AddDuration(served, spec.Term.Length, r.AddMonths)
	return port.Deadline{Served: served, Due: r.Roll(served, end, spec.Term), Citation: spec.Citation}, true
}

// AppealKinds lists the bezwaar.
func (rules) AppealKinds() []port.AppealKindSpec {
	out := slices.Clone(appealKinds)
	for i := range out {
		out[i].Documents = slices.Clone(out[i].Documents)
	}
	return out
}
