package tax

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Commute facts beyond the calendar (R010): what the viewer paid for public-transport passes in the
// year, read from bank bookings, and the days a tenancy began or ended in the year (the home address
// and so the commuting distance changed). Both are the viewer's own and read only when the calendar
// shows office days. Actual pass costs replace the Entfernungspauschale when higher (§9 Abs. 2 S. 2
// EStG, compared over the calendar year).

// CommuteFacts is the viewer's commute evidence of a year.
type CommuteFacts struct {
	UserID uuid.UUID
	// Charges are the year's pass charges on the viewer's own accounts and on household accounts.
	Charges []TicketCharge
	// Moves are the days a tenancy the viewer sees started or ended inside the year.
	Moves []time.Time
}

// TicketCharge is one charge of a public-transport pass (Deutschlandticket, a BVG/VBB Abo, a
// Jobticket share), positive EUR.
type TicketCharge struct {
	ID     uuid.UUID
	On     time.Time
	Amount decimal.Decimal
	Name   string
	// Shared: booked on a household account, so it may be the spouse's pass.
	Shared bool
}

// minPassCharge is the smallest charge read as a pass: single fares and short-term tickets are
// below it (a single BVG fare is under €4, a monthly Deutschlandticket €58 in 2025 and €63 in 2026).
var minPassCharge = decimal.NewFromInt(25)

// passNameRe names a pass or a transport association in a booking (the finance category
// mobility.public_transport counts as well).
var passNameRe = regexp.MustCompile(`(?i)deutschland-?\s?ticket|\bd-?ticket\b|jobticket|\bbvg\b|berliner verkehrsbetriebe|\bvbb\b|` +
	`\bhvv\b|hochbahn|\bmvg\b|\bmvv\b|\brmv\b|\bvrs\b|\bkvb\b|\bvrr\b|\bvvs\b|\bvgn\b|umweltkarte|monatskarte|abo-?ticket|zeitkarte`)

// isPassCharge reports whether a booking is a pass charge.
func isPassCharge(o Outflow) bool {
	if !o.Amount.IsNegative() || o.Amount.Neg().LessThan(minPassCharge) || o.IsTransfer || o.StoryNone {
		return false
	}
	if o.Currency != "" && o.Currency != "EUR" {
		return false
	}
	if o.CategoryKey == "mobility.public_transport" {
		return true
	}
	return passNameRe.MatchString(o.MerchantName + " " + o.MerchantKey + " " + o.Name + " " + o.Purpose)
}

// passCharges keeps the viewer's pass charges of the year: own accounts and household accounts,
// never a spouse's own account.
func passCharges(viewer uuid.UUID, year int, os []Outflow) []TicketCharge {
	var out []TicketCharge
	for _, o := range os {
		if o.BookingDate.Year() != year || (!o.Shared && o.OwnerID != viewer) || !isPassCharge(o) {
			continue
		}
		name := o.MerchantName
		if name == "" {
			name = o.Name
		}
		out = append(out, TicketCharge{ID: o.ID, On: o.BookingDate, Amount: o.Amount.Neg(), Name: name, Shared: o.Shared})
	}
	slices.SortFunc(out, func(a, b TicketCharge) int { return a.On.Compare(b.On) })
	return out
}

// TransitCost is the pass cost attributed to one person: per month the largest charge, one pass per
// person (a second pass of the same month is likely the spouse's or a child's).
type TransitCost struct {
	Total   decimal.Decimal
	Counted []TicketCharge
	// Months with a charge; Doubled the months with more than one pass, Extra what was left out.
	Months  int
	Doubled []int
	Extra   decimal.Decimal
	// PassMonths are the months (1..12) a counted pass covers: its month, the rest of the year for
	// an annual pass. Their office days are public-transport days, capped at 4 500 € (compute.go).
	PassMonths []int
	// A household-account pass of a month may be either spouse's (passAttribution): Mine are the
	// months whose pass is counted for this person only by the tie-break, Theirs the months whose
	// pass is left to the other spouse by it. Each pass counts for one person, never for both.
	Mine, Theirs []int
}

// annualPassMin is the smallest charge read as an annual pass (a Jahresabo paid at once): it covers
// its month and the rest of the year. Monthly passes (Deutschlandticket, regional monthly Abos)
// stay well below it.
var annualPassMin = decimal.NewFromInt(300)

// passAttribution decides which household-account passes are the viewer's. The viewer sees only
// their own calendar, so the rule uses what both spouses' evaluations see alike: the tax persons
// marked employed (the possible commuters), ranked owner first, and the household-account charges.
// Per month a pass on the viewer's own account is theirs and leaves the household passes to the
// other; else the household passes, dearest first, go one per commuter in rank order. Both views
// rank alike, so a household pass counts once. When that tie-break decided (fewer passes than
// commuters, or passes of different prices) the month is reported as a question (R010.shared_pass).
type passAttribution struct {
	commuters int // employed tax persons
	rank      int // the viewer's place among them; -1 = not one of them
	// office are the viewer's office days per month; known when the calendar splits them by month.
	office      [12]int
	officeKnown bool
}

// alone: the household passes are the viewer's (no other commuter, or nobody marked employed).
func (a passAttribution) alone() bool {
	return a.commuters == 0 || (a.commuters == 1 && a.rank == 0)
}

// passAttributionFor ranks the snapshot's employed persons and reads the viewer's office months.
func (s Snapshot) passAttributionFor(user uuid.UUID) passAttribution {
	var commuters []Person
	for _, p := range s.Persons {
		if p.Employed {
			commuters = append(commuters, p)
		}
	}
	slices.SortFunc(commuters, func(a, b Person) int {
		if ao, bo := a.Role == RoleOwner, b.Role == RoleOwner; ao != bo {
			if ao {
				return -1
			}
			return 1
		}
		return strings.Compare(a.UserID.String(), b.UserID.String())
	})
	a := passAttribution{commuters: len(commuters), rank: -1}
	for i, p := range commuters {
		if p.UserID == user {
			a.rank = i
		}
	}
	total := 0
	for _, w := range s.Facts.Workdays {
		if w.UserID != user {
			continue
		}
		for m := range w.Months {
			a.office[m] += w.Months[m].Office
			total += w.Months[m].Office
		}
	}
	a.officeKnown = total > 0
	return a
}

// transitCost sums the pass charges per month (one pass per person and month); a nil attribution
// counts every charge as the viewer's.
func transitCost(charges []TicketCharge, att *passAttribution) TransitCost {
	if att == nil {
		att = &passAttribution{}
	}
	var own, shared []TicketCharge
	for _, ch := range charges {
		if ch.Shared && !att.alone() {
			shared = append(shared, ch)
		} else {
			own = append(own, ch)
		}
	}
	ownBy, sharedBy := byMonth(own), byMonth(shared)
	// Each set drifts on its own: the household set is the same in both spouses' views, so its
	// months (and so the tie-break) do not depend on either one's own account.
	shiftDrifted(ownBy)
	shiftDrifted(sharedBy)
	t := TransitCost{Total: decimal.Zero, Extra: decimal.Zero}
	covered := [13]bool{}
	for m := time.January; m <= time.December; m++ {
		cs := ownBy[m]
		if ss := sharedBy[m]; len(ss) > 0 && len(cs) > 0 && len(ss) < att.commuters {
			// The viewer's own pass leaves the household one to the other, whose evaluation cannot
			// see this account: it counts the pass only by its rank, so it is a question here too.
			t.Theirs = append(t.Theirs, int(m))
		}
		if ss := sharedBy[m]; len(ss) > 0 && len(cs) == 0 {
			slices.SortFunc(ss, func(a, b TicketCharge) int {
				if c := b.Amount.Cmp(a.Amount); c != 0 {
					return c
				}
				return strings.Compare(a.ID.String(), b.ID.String())
			})
			n := att.commuters
			tie := len(ss) < n || !ss[0].Amount.Equal(ss[n-1].Amount)
			// A month without an office day has no commute for the pass to cover (§9 Abs. 1 S. 3 Nr. 4).
			commutes := !att.officeKnown || att.office[m-1] > 0
			switch {
			case att.rank >= 0 && att.rank < len(ss) && commutes:
				cs = []TicketCharge{ss[att.rank]}
				if tie {
					t.Mine = append(t.Mine, int(m))
				}
			case tie:
				t.Theirs = append(t.Theirs, int(m))
			}
		}
		if len(cs) == 0 {
			continue
		}
		best := 0
		for i, ch := range cs {
			if ch.Amount.GreaterThan(cs[best].Amount) {
				best = i
			}
		}
		t.Months++
		t.Total = t.Total.Add(cs[best].Amount)
		t.Counted = append(t.Counted, cs[best])
		last := m
		if cs[best].Amount.GreaterThanOrEqual(annualPassMin) {
			last = time.December
		}
		for k := m; k <= last; k++ {
			covered[k] = true
		}
		if len(cs) > 1 {
			t.Doubled = append(t.Doubled, int(m))
			for i, ch := range cs {
				if i != best {
					t.Extra = t.Extra.Add(ch.Amount)
				}
			}
		}
	}
	for m := 1; m <= 12; m++ {
		if covered[m] {
			t.PassMonths = append(t.PassMonths, m)
		}
	}
	return t
}

// byMonth groups charges by their booking month.
func byMonth(cs []TicketCharge) map[time.Month][]TicketCharge {
	out := map[time.Month][]TicketCharge{}
	for _, ch := range cs {
		out[ch.On.Month()] = append(out[ch.On.Month()], ch)
	}
	return out
}

// driftDays is how close to a month boundary a booking may land and still belong to the
// neighbouring month: a monthly debit due on the 1st is often booked on the last working day before
// it (or a few days late), leaving one month with two charges and its neighbour with none.
const driftDays = 5

// shiftDrifted moves a month's second charge into an empty neighbouring month of the same year
// when it was booked within driftDays of that boundary, so a shifted booking date neither drops a
// month's pass nor reads as a second person's ticket. Both still count (§11 Abs. 2 EStG: paid in
// the year).
func shiftDrifted(byMonth map[time.Month][]TicketCharge) {
	for m := time.January; m <= time.December; m++ {
		cs := byMonth[m]
		if len(cs) < 2 {
			continue
		}
		for i := len(cs) - 1; i >= 0 && len(cs) > 1; i-- {
			ch := cs[i]
			last := time.Date(ch.On.Year(), m+1, 0, 0, 0, 0, 0, time.UTC).Day()
			target := time.Month(0)
			switch {
			case m < time.December && ch.On.Day() > last-driftDays && len(byMonth[m+1]) == 0:
				target = m + 1
			case m > time.January && ch.On.Day() <= driftDays && len(byMonth[m-1]) == 0:
				target = m - 1
			}
			if target == 0 {
				continue
			}
			byMonth[target] = []TicketCharge{ch}
			cs = slices.Delete(cs, i, i+1)
		}
		byMonth[m] = cs
	}
}

// transit returns the pass cost of a person (zero without commute facts for them).
func (s Snapshot) transit(user uuid.UUID) TransitCost {
	if f := s.Facts.Commute; f != nil && f.UserID == user {
		att := s.passAttributionFor(user)
		return transitCost(f.Charges, &att)
	}
	return TransitCost{Total: decimal.Zero, Extra: decimal.Zero}
}

// transitOfficeDays are the office days of a person in the months a counted pass covers: the
// public-transport days whose Entfernungspauschale is capped at 4 500 € (§9 Abs. 1 S. 3 Nr. 4 S. 2
// EStG). Without a monthly split the office days are spread evenly over the year.
func (s Snapshot) transitOfficeDays(user uuid.UUID, tc TransitCost, office int) int {
	if len(tc.PassMonths) == 0 || office == 0 {
		return 0
	}
	byMonth, total := [12]int{}, 0
	for _, w := range s.Facts.Workdays {
		if w.UserID == user {
			for m := range w.Months {
				byMonth[m] += w.Months[m].Office
				total += w.Months[m].Office
			}
		}
	}
	if total == 0 {
		return office * len(tc.PassMonths) / 12
	}
	days := 0
	for _, m := range tc.PassMonths {
		days += byMonth[m-1]
	}
	return min(days, office)
}

// leaseMoves returns the days inside the year a tenancy started (after 1 January) or ended (before
// 31 December); a start within a month of an end is the same move.
func leaseMoves(year int, leases []HousingLease) []time.Time {
	first, last := time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(year, 12, 31, 0, 0, 0, 0, time.UTC)
	var days []time.Time
	for _, l := range leases {
		if l.StartOn != nil && l.StartOn.After(first) && !l.StartOn.After(last) {
			days = append(days, civilDay(*l.StartOn))
		}
		if l.EndOn != nil && !l.EndOn.Before(first) && l.EndOn.Before(last) {
			days = append(days, civilDay(l.EndOn.AddDate(0, 0, 1))) // the first day at the new address
		}
	}
	slices.SortFunc(days, func(a, b time.Time) int { return a.Compare(b) })
	var out []time.Time
	for _, d := range days {
		if len(out) > 0 && d.Sub(out[len(out)-1]) <= 31*24*time.Hour {
			continue
		}
		out = append(out, d)
	}
	return out
}

// attachCommute reads the viewer's pass charges and moves when the calendar shows office days. A
// failing source is logged and leaves that part empty, never fatal.
func (s *Service) attachCommute(ctx context.Context, sc scope.Scope, snap *Snapshot) {
	office := false
	for _, w := range snap.Facts.Workdays {
		office = office || (w.UserID == sc.UserID && w.OfficeDays > 0)
	}
	if !office {
		return
	}
	year := snap.Year.Year
	f := &CommuteFacts{UserID: sc.UserID}
	if s.sources.Outflows != nil {
		os, err := s.sources.Outflows.Outflows(ctx, sc, OutflowFilter{From: time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC),
			To: time.Date(year, 12, 31, 0, 0, 0, 0, time.UTC)})
		if err != nil {
			if !errors.Is(err, context.Canceled) {
				s.logger.WarnContext(ctx, "tax: commute bookings failed", "error", err)
			}
		} else {
			f.Charges = passCharges(sc.UserID, year, os)
		}
	}
	if h, failed := s.azHousing(ctx, sc); len(failed) == 0 {
		f.Moves = leaseMoves(year, h.Leases)
	}
	snap.Facts.Commute = f
}

// moveList renders move days as "01.04.2026, 15.09.2026".
func moveList(ds []time.Time) string {
	parts := make([]string, len(ds))
	for i, d := range ds {
		parts[i] = d.Format("02.01.2006")
	}
	return strings.Join(parts, ", ")
}
