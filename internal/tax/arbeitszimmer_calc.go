package tax

import (
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	workroom "github.com/siriusfreak/lifeholder/internal/taxworkroom/port"
)

// Häusliches Arbeitszimmer (ARCHITECTURE.md §9.74; params_arbeitszimmer.go for the law): the
// person's setup of a year, the cost lines found for it and the pure comparison of the actual
// costs, the pro-rata Jahrespauschale and the day-based Tagespauschale.

// The setup and its kinds are taxworkroom's (taxworkroom/port): the core reads them through
// port.Store and keeps the comparison.
const (
	AZMittelpunktYes = workroom.MittelpunktYes
	AZMittelpunktNo  = workroom.MittelpunktNo
)

// Cost kinds of a line.
const (
	AZKindRent        = workroom.KindRent
	AZKindNebenkosten = workroom.KindNebenkosten
	AZKindEnergy      = workroom.KindEnergy
	AZKindHausrat     = workroom.KindHausrat
	AZKindCleaning    = workroom.KindCleaning
	AZKindRenovation  = workroom.KindRenovation
	AZKindFurnishing  = workroom.KindFurnishing
	AZKindOther       = workroom.KindOther
)

// Line sources.
const (
	AZSourceTransaction = workroom.SourceTransaction
	AZSourceStatement   = workroom.SourceStatement
	AZSourceInsurance   = workroom.SourceInsurance
	AZSourceManual      = workroom.SourceManual
)

// Why a found line is left out by default (the person may include it).
const (
	AZReasonDeposit  = "deposit"  // Kaution: not a cost
	AZReasonOneOff   = "one_off"  // much more than the monthly rent and no statement explains it
	AZReasonAlso35a  = "also_35a" // a §35a service: not both (§35a Abs. 5 S. 1 EStG)
	AZReasonOutside  = "outside"  // paid in a month without a qualifying room (BMF Rn. 21)
	AZReasonExcluded = "excluded" // the person left it out
	// A statement without a found payment: counted only through its payment (Abflussprinzip).
	AZReasonUnpaid = "unpaid_statement"
	// A statement the rent booking already holds (Guthaben netted, Nachzahlung debited with the rent).
	AZReasonSetOff = "set_off"
	// A booking or statement of a tenancy no period names (a garage, another flat).
	AZReasonOtherLease = "other_lease"
)

// Variants of the comparison.
const (
	AZVariantTages     = "tagespauschale"
	AZVariantActual    = "actual"
	AZVariantPauschale = "pauschale"
)

// Blockers: why the room does not qualify (yet).
const (
	AZBlockNoPeriods   = "no_periods"
	AZBlockExclusive   = "exclusive_use" // unanswered or private use ≥ 10 %
	AZBlockPassage     = "passage"       // unanswered or a Durchgangszimmer
	AZBlockMittelpunkt = "mittelpunkt"   // unanswered or not the Mittelpunkt
)

// Setup types (taxworkroom/port).
type (
	AZPeriod   = workroom.Period
	AZCost     = workroom.Cost
	AZOverride = workroom.Override
	AZSetup    = workroom.Setup
)

// AZLine is one cost line of the comparison.
type AZLine struct {
	Key         string
	Source      string
	SourceID    uuid.UUID // uuid.Nil for a manual cost
	Kind        string
	Date        *time.Time // nil: a yearly amount spread over the months
	Description string
	Amount      decimal.Decimal // signed: positive cost, negative refund
	// Share is the person's part (1, or SharedPct for a household account's booking).
	Share  decimal.Decimal
	Room   bool // the room's alone: no area share
	Shared bool // a household account's booking
	// LeaseID is the tenancy the line belongs to (landlord IBAN or statement), when known.
	LeaseID *uuid.UUID
	// ForMonth is the month the line is for when the person typed it (AZCost.ForMonth); 0: by date.
	ForMonth int
	// Default and Reason: counted unless the person decides otherwise, and why not when not.
	Default bool
	Reason  string
	// Include is the outcome after the person's override; Period the covering period (-1: none).
	Include    bool
	Overridden bool
	Period     int
	Deductible decimal.Decimal
	// Evidence links the line's records (the booking, the statement, the policy).
	Evidence []EvidenceKey
}

// AZVariant is one option of the comparison: the Arbeitszimmer part and the Tagespauschale of
// the remaining days.
type AZVariant struct {
	Key           string
	Allowed       bool
	Arbeitszimmer decimal.Decimal
	TagesDays     int
	Tages         decimal.Decimal
	Total         decimal.Decimal
}

// AZEvaluation is the outcome for one person and year.
type AZEvaluation struct {
	Year   int
	UserID uuid.UUID
	Params AZParams
	Setup  *AZSetup // nil: no setup
	// Qualifying months (index 0 = January) and their count, when Ready.
	Months      [12]bool
	MonthsCount int
	Ready       bool
	Blockers    []string
	// Evidence from the workdays of the setup's months (all months without one): days at home,
	// at the office and on trips, and the home share of them (Rn. 14).
	HomeDays, OfficeDays, TripDays int
	HomeShare                      decimal.Decimal
	EvidenceKnown                  bool
	EvidenceSupports               bool
	// AllHomeDays are the year's Tagespauschale days; InMonthsDays those in qualifying months.
	AllHomeDays  int
	InMonthsDays int
	Lines        []AZLine
	Actual       decimal.Decimal // the deductible actual costs
	Pauschale    decimal.Decimal // the pro-rata Jahrespauschale
	Variants     []AZVariant
	Chosen       AZVariant
	// SourcesFailed names the sources that did not answer ("bookings", "rent").
	SourcesFailed []string
	housing       Housing
}

// Applies reports that the Arbeitszimmer replaces (part of) the Tagespauschale.
func (e AZEvaluation) Applies() bool {
	return e.Ready && e.Chosen.Key != AZVariantTages
}

// tagesFor is the Tagespauschale of days (6 € a day, at most 210 days).
func (p AZParams) tagesFor(days int) (int, decimal.Decimal) {
	counted := min(max(0, days), int(p.TagesMaxDays.Value.IntPart()))
	return counted, decimal.Min(p.TagesMax.Value, p.TagesPerDay.Value.Mul(decimal.NewFromInt(int64(counted))))
}

// EvaluateArbeitszimmer compares the options for one person. wd is the person's workdays (nil
// when the calendar is not configured); lines are the found and typed cost lines before the
// person's overrides (azCollect).
func EvaluateArbeitszimmer(p AZParams, user uuid.UUID, setup *AZSetup, wd *WorkdaySummary, lines []AZLine) AZEvaluation {
	e := AZEvaluation{Year: p.Year, UserID: user, Params: p, Setup: setup}
	if wd != nil {
		e.AllHomeDays = wd.HomeofficeDays
	}
	tagesDays, tages := p.tagesFor(e.AllHomeDays)
	base := AZVariant{Key: AZVariantTages, Allowed: true, TagesDays: tagesDays, Tages: tages, Total: tages}
	e.Variants, e.Chosen = []AZVariant{base}, base
	inSetup := [12]bool{}
	if setup != nil {
		for _, per := range setup.Periods {
			for m := per.FromMonth; m <= per.ToMonth; m++ {
				inSetup[m-1] = true
			}
		}
	}
	e.evidence(wd, inSetup)
	if setup == nil {
		return e
	}
	e.Blockers = setupBlockers(setup)
	e.Ready = len(e.Blockers) == 0
	n := 0
	for _, q := range inSetup {
		if q {
			n++
		}
	}
	if e.Ready {
		e.Months, e.MonthsCount = inSetup, n
	}
	e.applyLines(setup, lines, inSetup)
	if n == 0 {
		return e
	}
	// The setup's months, also before the questionnaire allows them (Allowed false): the page
	// shows what the room would bring.
	if wd != nil {
		for m, q := range inSetup {
			if q {
				e.InMonthsDays += wd.Months[m].Home
			}
		}
		// The months' Home counts sum to HomeofficeDays; an older summary without months puts
		// every day outside, which only errs towards the Tagespauschale.
		e.InMonthsDays = min(e.InMonthsDays, e.AllHomeDays)
	}
	restDays, rest := p.tagesFor(e.AllHomeDays - e.InMonthsDays)
	e.Pauschale = p.MonthlyPauschale().Mul(decimal.NewFromInt(int64(n)))
	if n == 12 {
		e.Pauschale = p.Jahrespauschale.Value
	}
	actual := AZVariant{Key: AZVariantActual, Allowed: e.Ready, Arbeitszimmer: e.Actual, TagesDays: restDays, Tages: rest,
		Total: e.Actual.Add(rest)}
	pausch := AZVariant{Key: AZVariantPauschale, Allowed: e.Ready, Arbeitszimmer: e.Pauschale, TagesDays: restDays,
		Tages: rest, Total: e.Pauschale.Add(rest)}
	e.Variants = append(e.Variants, actual, pausch)
	// The best allowed option; on a tie the simpler one (Tagespauschale, then the Pauschale).
	for _, v := range []AZVariant{pausch, actual} {
		if v.Allowed && v.Total.GreaterThan(e.Chosen.Total) {
			e.Chosen = v
		}
	}
	return e
}

func setupBlockers(s *AZSetup) []string {
	var out []string
	if len(s.Periods) == 0 {
		out = append(out, AZBlockNoPeriods)
	}
	if s.ExclusiveUse == nil || !*s.ExclusiveUse {
		out = append(out, AZBlockExclusive)
	}
	if s.NotPassage == nil || !*s.NotPassage {
		out = append(out, AZBlockPassage)
	}
	if s.Mittelpunkt != AZMittelpunktYes {
		out = append(out, AZBlockMittelpunkt)
	}
	return out
}

// evidence counts the days of the setup's months (the whole year without periods) and whether
// more than half of the working days were at home (Rn. 14: the test when the same work is done at
// home and outside; for other jobs only an indication, Rn. 13).
func (e *AZEvaluation) evidence(wd *WorkdaySummary, months [12]bool) {
	if wd == nil {
		return
	}
	hasMonths := slices.Contains(months[:], true)
	for m := range 12 {
		if hasMonths && !months[m] {
			continue
		}
		e.HomeDays += wd.Months[m].Home
		e.OfficeDays += wd.Months[m].Office
		e.TripDays += wd.Months[m].Trip
	}
	if !hasMonths && e.HomeDays == 0 && wd.HomeofficeDays > 0 { // a summary without months
		e.HomeDays, e.OfficeDays, e.TripDays = wd.HomeofficeDays, wd.OfficeDays, wd.BusinessTripDays
	}
	total := e.HomeDays + e.OfficeDays + e.TripDays
	if total == 0 {
		return
	}
	e.EvidenceKnown = true
	e.HomeShare = decimal.NewFromInt(int64(e.HomeDays)).Div(decimal.NewFromInt(int64(total))).Round(4)
	e.EvidenceSupports = 2*e.HomeDays > total
}

// applyLines applies the overrides, the periods (months: those of the setup, so the lines show
// what they would count before the questionnaire is done) and the shares, and sums the actual costs.
func (e *AZEvaluation) applyLines(setup *AZSetup, found []AZLine, months [12]bool) {
	over := map[string]bool{}
	for _, o := range setup.Overrides {
		over[o.Key] = o.Include
	}
	shared := decimal.NewFromInt(int64(setup.SharedPct)).Div(decimal.NewFromInt(100))
	all := slices.Clone(found)
	for _, c := range setup.Costs {
		all = append(all, AZLine{Key: "manual:" + c.ID, Source: AZSourceManual, Kind: c.Kind, Date: c.PaidOn,
			ForMonth: c.ForMonth, Description: c.Description, Amount: c.Amount, Room: c.Room, Default: true})
	}
	twelve := decimal.NewFromInt(12)
	for i := range all {
		l := &all[i]
		l.Period, l.Share = -1, decimal.NewFromInt(1)
		if l.Shared {
			l.Share = shared
		}
		l.Include = l.Default
		if inc, ok := over[l.Key]; ok && l.Source != AZSourceManual {
			l.Include, l.Overridden = inc, true
			if !inc && l.Reason == "" {
				l.Reason = AZReasonExcluded
			}
		}
		var ded decimal.Decimal
		switch {
		case l.Date != nil:
			if pi := azPeriodOf(setup.Periods, months, *l); pi >= 0 {
				l.Period = pi
				ded = l.Amount.Mul(l.Share)
				if !l.Room {
					ded = ded.Mul(setup.Periods[pi].Ratio())
				}
			}
			if l.Period < 0 && l.Reason == "" {
				l.Reason = AZReasonOutside
			}
		default: // a yearly amount: each qualifying period takes its months' part
			for pi, per := range setup.Periods {
				n := 0
				for m := per.FromMonth; m <= per.ToMonth; m++ {
					if months[m-1] {
						n++
					}
				}
				if n == 0 {
					continue
				}
				if l.Period < 0 {
					l.Period = pi
				}
				part := l.Amount.Mul(l.Share).Mul(decimal.NewFromInt(int64(n))).Div(twelve)
				if !l.Room {
					part = part.Mul(per.Ratio())
				}
				ded = ded.Add(part)
			}
		}
		l.Deductible = ded.Round(2)
		if l.Include && l.Period >= 0 {
			e.Actual = e.Actual.Add(l.Deductible)
		}
	}
	e.Actual = decimal.Max(decimal.Zero, e.Actual)
	slices.SortStableFunc(all, func(a, b AZLine) int {
		da, db := azLineDay(a), azLineDay(b)
		if c := da.Compare(db); c != 0 {
			return c
		}
		return strings.Compare(a.Key, b.Key)
	})
	e.Lines = all
}

// azPeriodOf is the period a dated line counts in (-1: none). A line of a tenancy a period names
// counts in that tenancy's period: rent only in its months, other costs (a statement settled after
// the move) by that period's ratio whenever that period has a qualifying month. A tenancy's rent
// outside its own periods counts nowhere. Other lines go by their month.
func azPeriodOf(periods []AZPeriod, months [12]bool, l AZLine) int {
	m := azLineMonth(l)
	if m < 1 || m > 12 {
		return -1
	}
	inMonth := func(per AZPeriod) bool { return per.Covers(m) && months[m-1] }
	if l.LeaseID != nil {
		named, fallback := false, -1
		for pi, per := range periods {
			if per.LeaseID == nil || *per.LeaseID != *l.LeaseID {
				continue
			}
			named = true
			if inMonth(per) {
				return pi
			}
			if fallback < 0 && l.Kind != AZKindRent && slices.Contains(months[per.FromMonth-1:per.ToMonth], true) {
				fallback = pi
			}
		}
		if named {
			return fallback
		}
	}
	for pi, per := range periods {
		if inMonth(per) {
			return pi
		}
	}
	return -1
}

// rentAdvanceDay: rent is due in advance (§556b Abs. 1 BGB, by the third working day of the
// month), so a rent payment on or after this day of a month is the next month's rent.
const rentAdvanceDay = 20

// azLineMonth is the month (1..12) a dated line is for: the person's ForMonth, a rent payment late
// in a month the next month (13: the next year's January, outside this year), else the paid month.
// Aufwendungen count in the months they fall on (BMF 15.08.2023 Rn. 21), so the rent of the first
// month with the room counts though it was paid the month before.
func azLineMonth(l AZLine) int {
	if l.ForMonth > 0 {
		return l.ForMonth
	}
	m := int(l.Date.Month())
	if l.Kind == AZKindRent && l.Date.Day() >= rentAdvanceDay {
		m++
	}
	return m
}

func azLineDay(l AZLine) time.Time {
	if l.Date == nil {
		return time.Time{}
	}
	return *l.Date
}
