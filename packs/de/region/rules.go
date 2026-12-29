package region

import (
	"slices"
	"time"

	port "github.com/siriusfreak/lifeholder/sdk/region"
)

// German deadline law (Fristberechnung), moved here from tasks/port/frist:
//
//   - §108 Abs. 3 AO / §193 BGB: a deadline ending on a Saturday, Sunday or public holiday ends on
//     the next working day.
//   - §122 Abs. 2 Nr. 1 AO (and §41 Abs. 2 VwVfG, §37 Abs. 2 SGB X): a Bescheid sent by post is
//     deemed received (Bekanntgabe) on the fourth day after it was posted, for Bescheide posted
//     from 1 January 2025 on (Postrechtsmodernisierungsgesetz; before: the third day). When that
//     day is a weekend or holiday it moves to the next working day (BFH 14.10.2003 IX R 68/98).
//   - §355 Abs. 1 AO (Einspruch), §70 VwGO / §84 SGG (Widerspruch): one month after Bekanntgabe,
//     counted by §§187 Abs. 1, 188 Abs. 2, 3 BGB (same day number of the next month, the month's
//     last day when it has no such day), again moved off weekends and holidays.
//
// Holidays are the region's: frist used Berlin's for every household.

// Appeal kinds of the German regions.
const (
	Einspruch   port.AppealKind = "de:einspruch"   // §347 ff. AO: against a tax Bescheid
	Widerspruch port.AppealKind = "de:widerspruch" // §68 ff. VwGO, §78 ff. SGG: against other Bescheide
)

// FourDayRuleFrom is the first posting day the four-day Bekanntgabe rule applies to.
var FourDayRuleFrom = time.Date(2025, time.January, 1, 0, 0, 0, 0, time.UTC)

// checked is when the rules frist implemented were checked against the cited law (they shipped
// with frist on that day and are the behaviour of every installation since).
const checked = "2026-11-20"

var (
	srcEinspruch = port.Source{Label: "§355 Abs. 1, §122 Abs. 2 Nr. 1 AO (Einspruchsfrist ein Monat nach Bekanntgabe); Fristende: §108 Abs. 3 AO",
		URL: "https://www.gesetze-im-internet.de/ao_1977/__355.html", Verified: true, Checked: checked}
	srcWiderspruch = port.Source{Label: "§70 Abs. 1 VwGO, §84 Abs. 1 SGG (Widerspruchsfrist ein Monat nach Bekanntgabe); §41 Abs. 2 VwVfG, §37 Abs. 2 SGB X; Fristende: §193 BGB",
		URL: "https://www.gesetze-im-internet.de/vwgo/__70.html", Verified: true, Checked: checked}
)

var appealKinds = []port.AppealKindSpec{
	{Kind: Einspruch, Name: "Einspruch", LabelKey: "region.appeal.de.einspruch",
		Term: port.Term{Kind: port.Procedural, Length: port.Duration{Months: 1}}, Citation: srcEinspruch,
		Documents: []string{"tax_notice"}},
	{Kind: Widerspruch, Name: "Widerspruch", LabelKey: "region.appeal.de.widerspruch",
		Term: port.Term{Kind: port.Procedural, Length: port.Duration{Months: 1}}, Citation: srcWiderspruch},
}

// NewRules returns the German deadline law over cal, the calendar of one Land.
func NewRules(cal port.Calendar) port.DeadlineRules { return rules{cal: cal} }

type rules struct{ cal port.Calendar }

// AddMonths adds n months by §188 Abs. 2, 3 BGB: the same day number, or the last day of the
// target month when it is shorter (31 January + 1 month = 28/29 February).
func (rules) AddMonths(d time.Time, n int) time.Time { return port.AddMonthsClamped(d, n) }

// Roll moves end off weekends and the Land's holidays (§193 BGB, §108 Abs. 3 AO), for every kind
// of term, as frist.NextWorkday did.
func (r rules) Roll(_, end time.Time, _ port.Term) time.Time {
	return r.cal.NextWorkday(end, port.ForDeadline)
}

// Served is the Bekanntgabe of a Bescheid dated (posted) on issued: four days later for Bescheide
// from 2025 on, three before, moved off weekends and holidays (§122 Abs. 2 Nr. 1 AO). The
// fiction is the same for a registered letter (§4 Abs. 2 VwZG) and an electronic one (§122 Abs. 2a,
// §122a Abs. 4 AO); a Bescheid handed over counts as served that day (§5 VwZG). The channels other
// than post are not used by any caller yet and are unverified [V].
func (r rules) Served(issued time.Time, ch port.Channel) time.Time {
	issued = port.Day(issued)
	if ch == port.ChannelHanded {
		return issued
	}
	days := 4
	if issued.Before(FourDayRuleFrom) {
		days = 3
	}
	return r.cal.NextWorkday(issued.AddDate(0, 0, days), port.ForDeadline)
}

// Appeal returns the Bekanntgabe of a Bescheid dated issued and the last day for an Einspruch
// (§355 AO) or Widerspruch (§70 VwGO, §84 SGG): one month after Bekanntgabe, moved off weekends
// and holidays.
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

// AppealKinds lists Einspruch and Widerspruch.
func (rules) AppealKinds() []port.AppealKindSpec {
	out := slices.Clone(appealKinds)
	for i := range out {
		out[i].Documents = slices.Clone(out[i].Documents)
	}
	return out
}
