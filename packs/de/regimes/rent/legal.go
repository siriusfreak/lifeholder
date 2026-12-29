package rent

import (
	"slices"
	"time"

	"github.com/shopspring/decimal"
)

// The pure checks of a tenancy (no storage). Sources, checked 2026-11-21 on gesetze-im-internet.de:
//   - §558 Abs. 1 BGB: the landlord may ask for consent up to the local comparative rent when the
//     rent has been unchanged for 15 months when the increase is to take effect; the request may
//     come one year after the last increase at the earliest; §§559–560 increases do not count.
//   - §558 Abs. 3 BGB: within three years at most 20 % (Kappungsgrenze), 15 % where a Verordnung
//     names the area (Berlin, params.go); again without §§559–560 increases.
//   - §558b Abs. 1, 2 BGB: with consent the new rent is owed from the start of the third calendar
//     month after the request reached the tenant; the tenant may consider until the end of the
//     second calendar month after that; the landlord may then sue within three further months.
//   - §561 BGB: after a §558 request the tenant may give notice until the end of the second month
//     after its Zugang, for the end of the month after next.
//   - §557a Abs. 2 BGB: a Staffel stays at least a year; no §558–559b increases during it.
//   - §557b Abs. 2, 3 BGB: an index rent stays at least a year (apart from §§559–560); no §558
//     increase; a change is owed from the start of the month after next after the declaration.
//   - §556d Abs. 1, §556e, §556f, §556g Abs. 2 BGB: Mietpreisbremse, previous rent, new-build and
//     modernisation exceptions, the Rüge and its 30 months.

func civil(t time.Time) time.Time {
	y, m, dd := t.Date()
	return time.Date(y, m, dd, 0, 0, 0, 0, time.UTC)
}

func civilPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	c := civil(*t)
	return &c
}

func firstOfMonth(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
}

// addMonths adds n months by §188 Abs. 3 BGB: the same day number, the month's last day when the
// month has no such day.
func addMonths(t time.Time, n int) time.Time {
	first := time.Date(t.Year(), t.Month()+time.Month(n), 1, 0, 0, 0, 0, time.UTC)
	last := first.AddDate(0, 1, -1).Day()
	return time.Date(first.Year(), first.Month(), min(t.Day(), last), 0, 0, 0, 0, time.UTC)
}

// startOfNextMonth is t when t is a month's first day, else the next month's first day.
func startOfNextMonth(t time.Time) time.Time {
	if t.Day() == 1 {
		return t
	}
	return firstOfMonth(t).AddDate(0, 1, 0)
}

func maxDay(ds ...time.Time) time.Time {
	var out time.Time
	for _, x := range ds {
		if x.After(out) {
			out = x
		}
	}
	return out
}

var hundred = decimal.NewFromInt(100)

// effectiveSteps are the confirmed steps with a net rent, oldest first.
func effectiveSteps(steps []Step) []Step {
	var out []Step
	for _, s := range steps {
		if s.Status == StepConfirmed && s.Net != nil {
			out = append(out, s)
		}
	}
	slices.SortStableFunc(out, func(a, b Step) int { return a.From.Compare(b.From) })
	return out
}

// rentAt is the net rent owed on day (nil: no history that early).
func rentAt(steps []Step, day time.Time) *decimal.Decimal {
	var out *decimal.Decimal
	for _, s := range effectiveSteps(steps) {
		if s.From.After(day) {
			break
		}
		out = s.Net
	}
	return out
}

// firstRent is the earliest net rent of the history.
func firstRent(steps []Step) *Step {
	es := effectiveSteps(steps)
	if len(es) == 0 {
		return nil
	}
	return &es[0]
}

// countsAsChange: §§559–560 increases are left out of the 15-month wait, the one-year Sperrfrist
// and the Kappungsgrenze.
func countsAsChange(kind string) bool { return kind != Step559 && kind != Step560 }

// lastChange is the latest step on or before day that counts as a change of the rent (the start
// included); increase says whether it was an increase rather than the start.
func lastChange(steps []Step, day time.Time) (when *time.Time, increase bool) {
	for _, s := range effectiveSteps(steps) {
		if s.From.After(day) {
			break
		}
		if countsAsChange(s.Kind) {
			f := s.From
			when, increase = &f, s.Kind != StepStart
		}
	}
	return when, increase
}

// ReplyDeadline is the end of the second calendar month after the Zugang (§558b Abs. 2 BGB).
func replyDeadline(received time.Time) time.Time {
	return firstOfMonth(received).AddDate(0, 3, -1)
}

// CheckRequest implements rentlaw.Law: a request against the tenancy l (its history in l.Steps).
func (Law) CheckRequest(l Lease, r Request) RequestCheck {
	if r.Kind == Req557b {
		return checkIndex(l, r)
	}
	return check558(l, r)
}

func issue(c *RequestCheck, code string) { c.Issues = append(c.Issues, code) }

func compare(c *RequestCheck) {
	if c.Current == nil {
		return
	}
	inc := c.Requested.Sub(*c.Current)
	c.Increase = &inc
	if c.Current.IsPositive() {
		pct := inc.Div(*c.Current).Mul(hundred).Round(1)
		c.IncreasePct = &pct
	}
}

func check558(l Lease, r Request) RequestCheck {
	recv := civil(r.ReceivedOn)
	c := RequestCheck{Kind: Req558, Requested: r.RequestedRent, Current: rentAt(l.Steps, recv)}
	reply := replyDeadline(recv)
	sue := addMonths(reply.AddDate(0, 0, 1), 3).AddDate(0, 0, -1)
	c.ReplyBy, c.SueBy = &reply, &sue
	compare(&c)
	switch l.RentKind {
	case KindIndex:
		issue(&c, IssueExcludedIndex)
		c.Void = true
	case KindStaffel:
		issue(&c, IssueExcludedStaffel)
		c.Void = true
	}
	// §558b Abs. 1: from the start of the third calendar month after the Zugang.
	owed := firstOfMonth(recv).AddDate(0, 3, 0)
	if r.RequestedFrom != nil && civil(*r.RequestedFrom).Before(owed) {
		issue(&c, IssueEarlyEffective)
	}
	if r.RequestedFrom != nil {
		owed = maxDay(owed, civil(*r.RequestedFrom))
	}
	last, increase := lastChange(l.Steps, recv)
	c.LastChange = last
	if last != nil {
		// §558 Abs. 1 Satz 2: the year also runs from the start of the tenancy (the agreed start rent);
		// a request that reaches the tenant within it is void, not merely delayed (BGH, RE of
		// 16.06.1993, VIII ARZ 2/93; Berliner Mieterverein Info 20).
		if recv.Before(addMonths(*last, 12)) {
			if increase {
				issue(&c, IssueSperrfrist)
			} else {
				issue(&c, IssueEarlyAfterStart)
			}
			c.Void = true
		}
		wait := startOfNextMonth(addMonths(*last, 15))
		if owed.Before(wait) {
			if r.RequestedFrom == nil || civil(*r.RequestedFrom).Before(wait) {
				issue(&c, IssueWait15)
			}
			owed = wait
		}
	}
	c.OwedFrom = owed

	pct, reduced := capFor(l.City, recv)
	c.CapPct, c.CapReduced = pct.Mul(hundred), reduced
	c.CapBaseDate = owed.AddDate(-3, 0, 0)
	base := rentAt(l.Steps, c.CapBaseDate)
	if base == nil {
		if f := firstRent(l.Steps); f != nil {
			base = f.Net
		}
	}
	if base != nil {
		limit := base.Mul(decimal.NewFromInt(1).Add(pct)).Add(sum559(l.Steps, c.CapBaseDate, owed)).Round(2)
		c.CapBase, c.CapLimit = base, &limit
		if c.Requested.GreaterThan(limit) {
			issue(&c, IssueOverCap)
		}
	}

	ref, src := l.MS.Ref()
	switch {
	case l.AreaM2 == nil || !l.AreaM2.IsPositive():
		issue(&c, IssueNoArea)
	case ref == nil && l.MS.Upper == nil:
		issue(&c, IssueNoRef)
	default:
		per := c.Requested.Div(*l.AreaM2).Round(2)
		c.RequestedPerM2 = &per
		if ref != nil {
			lim := ref.Mul(*l.AreaM2).Round(2)
			c.RefPerM2, c.RefSource, c.RefLimit = ref, src, &lim
			if c.Requested.GreaterThan(lim) {
				issue(&c, IssueOverRef)
			}
		}
		if l.MS.Upper != nil {
			lim := l.MS.Upper.Mul(*l.AreaM2).Round(2)
			c.UpperLimit = &lim
			if c.Requested.GreaterThan(lim) {
				issue(&c, IssueOverUpper)
			}
		}
	}
	if c.Current == nil {
		issue(&c, IssueNoHistory)
	}
	c.Allowed = allowed(c)
	return c
}

// allowed is the requested rent cut to every known limit, never below the current rent; the
// current rent for a void request.
func allowed(c RequestCheck) decimal.Decimal {
	out := c.Requested
	for _, lim := range []*decimal.Decimal{c.CapLimit, c.RefLimit, c.UpperLimit, c.IndexLimit} {
		if lim != nil && lim.LessThan(out) {
			out = *lim
		}
	}
	if c.Current != nil && (c.Void || out.LessThan(*c.Current)) {
		out = *c.Current
	}
	return out
}

// sum559 adds the §559 increases (the rise against the rent before) in (from, to].
func sum559(steps []Step, from, to time.Time) decimal.Decimal {
	var out decimal.Decimal
	es := effectiveSteps(steps)
	for i, s := range es {
		if s.Kind != Step559 || !s.From.After(from) || s.From.After(to) || i == 0 {
			continue
		}
		if rise := s.Net.Sub(*es[i-1].Net); rise.IsPositive() {
			out = out.Add(rise)
		}
	}
	return out
}

func checkIndex(l Lease, r Request) RequestCheck {
	recv := civil(r.ReceivedOn)
	c := RequestCheck{Kind: Req557b, Requested: r.RequestedRent, Current: rentAt(l.Steps, recv)}
	compare(&c)
	if l.RentKind != KindIndex {
		issue(&c, IssueNotIndex)
	}
	// §557b Abs. 3 Satz 3: from the start of the month after next after the Zugang.
	owed := firstOfMonth(recv).AddDate(0, 2, 0)
	if r.RequestedFrom != nil && civil(*r.RequestedFrom).Before(owed) {
		issue(&c, IssueEarlyEffective)
	}
	if r.RequestedFrom != nil {
		owed = maxDay(owed, civil(*r.RequestedFrom))
	}
	last, _ := lastChange(l.Steps, recv)
	c.LastChange = last
	if last != nil {
		if year := addMonths(*last, 12); owed.Before(year) {
			issue(&c, IssueIndexTooSoon)
			owed = startOfNextMonth(year)
		}
	}
	c.OwedFrom = owed
	old := r.IndexOld
	if old == nil {
		old = l.IndexBaseValue
	}
	switch {
	case old == nil || r.IndexNew == nil:
		issue(&c, IssueNoIndex)
	case c.Current == nil:
		issue(&c, IssueNoHistory)
	default:
		lim := c.Current.Mul(*r.IndexNew).Div(*old).Round(2)
		c.IndexLimit = &lim
		if c.Requested.GreaterThan(lim) {
			issue(&c, IssueOverIndex)
		}
	}
	c.Allowed = allowed(c)
	return c
}

// CheckStart implements rentlaw.Law: the start rent of l against the Mietpreisbremse.
func (Law) CheckStart(l Lease, today time.Time) MPBCheck {
	var c MPBCheck
	first := firstRent(l.Steps)
	start := l.StartOn
	if start == nil && first != nil {
		start = &first.From
	}
	switch {
	case start == nil:
		c.Reason = "no_start"
		return c
	case !mpbApplies(l.City, *start):
		c.Reason = "outside"
		if l.City != CityBerlin {
			c.Reason = "not_berlin"
		}
		return c
	case l.NewBuild:
		c.Reason = "new_build"
		return c
	case l.Modernised:
		c.Reason = "modernised"
		return c
	}
	c.Applies = true
	// The start of a tenancy is the start of a day (§187 Abs. 2 BGB), so the 30 months end on the day
	// before the start's day number (§188 Abs. 2 BGB): 01.06.2024 → 30.11.2026.
	ruege := addMonths(*start, ruegeMonths).AddDate(0, 0, -1)
	c.RuegeBy = &ruege
	if first == nil {
		return c
	}
	c.StartRent = first.Net
	if l.StartRef != nil && l.AreaM2 != nil {
		lim := l.StartRef.Mul(*l.AreaM2).Mul(decimal.NewFromInt(1).Add(mpbMargin)).Round(2)
		c.RefLimit = &lim
		limit := lim
		if l.PrevRent != nil && l.PrevRent.GreaterThan(limit) { // §556e Abs. 1: the previous rent stays allowed
			limit = *l.PrevRent
		}
		c.Limit = &limit
	}
	if c.Limit != nil && c.StartRent.GreaterThan(*c.Limit) {
		c.Over = true
		ex := c.StartRent.Sub(*c.Limit)
		c.Excess = &ex
		c.Issues = append(c.Issues, IssueMPBOver)
		if civil(today).After(ruege) {
			c.Issues = append(c.Issues, IssueRuegeLate)
		}
	}
	return c
}

// Outlook implements rentlaw.Law: the outlook of l on today.
func (Law) Outlook(l Lease, today time.Time) Outlook {
	today = civil(today)
	o := Outlook{Current: rentAt(l.Steps, today)}
	if o.Current != nil && l.AreaM2 != nil && l.AreaM2.IsPositive() {
		p := o.Current.Div(*l.AreaM2).Round(2)
		o.PerM2 = &p
	}
	switch l.RentKind {
	case KindStaffel:
		var prev *Step
		for _, s := range effectiveSteps(l.Steps) {
			if s.Kind != Step557a && s.Kind != StepStart {
				continue
			}
			if prev != nil && s.From.Before(addMonths(prev.From, 12)) && !slices.Contains(o.Issues, IssueStaffelGap) {
				o.Issues = append(o.Issues, IssueStaffelGap)
			}
			if s.Kind == Step557a && s.From.After(today) && o.NextStaffel == nil {
				x := s
				o.NextStaffel = &x
			}
			x := s
			prev = &x
		}
	case KindStandard:
		last, _ := lastChange(l.Steps, today)
		if last == nil {
			return o
		}
		req := maxDay(addMonths(*last, 12), today) // §558 Abs. 1 Satz 2, from the start too
		eff := maxDay(startOfNextMonth(addMonths(*last, 15)), firstOfMonth(req).AddDate(0, 3, 0))
		o.EarliestRequest, o.EarliestEffective = &req, &eff
		pct, _ := capFor(l.City, req)
		o.CapPct = pct.Mul(hundred)
		base := rentAt(l.Steps, eff.AddDate(-3, 0, 0))
		if base == nil {
			if f := firstRent(l.Steps); f != nil {
				base = f.Net
			}
		}
		if base != nil {
			lim := base.Mul(decimal.NewFromInt(1).Add(pct)).Add(sum559(l.Steps, eff.AddDate(-3, 0, 0), eff)).Round(2)
			o.CapLimit = &lim
		}
		if ref, _ := l.MS.Ref(); ref != nil && l.AreaM2 != nil {
			lim := ref.Mul(*l.AreaM2).Round(2)
			o.RefLimit = &lim
		}
	}
	return o
}
