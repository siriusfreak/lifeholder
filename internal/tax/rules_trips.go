package tax

import (
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// Findings of the trips register (§9.38), ids R100–R104. They read only the viewer's own register
// (Facts.Trips, private rows), so every one of them is private: the spouse never sees a trip, an
// application or a move, only an item the owner chose to share.
//
//	R100 trips to decide (review) / accepted but counted only in the owner's view (private)
//	R101 tax-free employer reimbursements (§3 Nr. 16 EStG) not entered (unknown) or taken from credits:
//	     equal to the Verpflegungspauschalen, so meals (credits), or split travel first by assumption (credits_assumed)
//	R102 days past the three-month limit at the same place (§9 Abs. 4a Satz 6 EStG)
//	R103 Bewerbungskosten from application mails (review / private)
//	R104 Umzugskosten: a new rent close to a new employer (review / private)

// tripRules is appended to the catalogue (rules.go Rules).
func tripRules() []Rule {
	return []Rule{
		{"R100", ruleTrips},
		{"R101", ruleTripReimbursements},
		{"R102", ruleTripThreeMonths},
		{"R103", ruleApplications},
		{"R104", ruleMoves},
	}
}

// tripRuleVariants lists every variant the rules above produce (TestTextsComplete).
var tripRuleVariants = map[string][]string{
	"R100": {"review", "private"},
	"R101": {"unknown", "credits", "credits_assumed"},
	"R102": {""},
	"R103": {"review", "private"},
	"R104": {"review", "private", "no_office"},
}

// tripContext is the viewer's register with its calculation.
type tripContext struct {
	p      TripParams
	x      ExtraParams
	person int // index of the viewer in the calculation; -1 when not a person of the year
	name   string
}

func (c *RuleContext) trips() (tripContext, bool) {
	p, ok := TripParamsFor(c.Params.Year)
	x, ok2 := ExtraParamsFor(c.Params.Year)
	if !ok || !ok2 || c.Viewer == uuid.Nil {
		return tripContext{}, false
	}
	i := c.personIndex(c.Viewer)
	if i < 0 {
		return tripContext{}, false
	}
	return tripContext{p: p, x: x, person: i, name: c.Persons[i].DisplayName}, true
}

// workExpensesSaving is the tax saved by amount more Werbungskosten of the viewer.
func (c *RuleContext) workExpensesSaving(i int, amount decimal.Decimal) *decimal.Decimal {
	if !amount.IsPositive() {
		return nil
	}
	return positive(c.Saving(func(in *Input) { in.Persons[i].WorkExpenses = in.Persons[i].WorkExpenses.Add(amount) }))
}

// costCites cites the trip costs the viewer may open (receipts, documents, bookings), at most n.
func costCites(trips []Trip, n int) []Citation {
	var out []Citation
	for _, t := range trips {
		for _, k := range t.Costs {
			if !k.Counts() || k.SourceID == nil || len(out) >= n {
				continue
			}
			out = append(out, evidenceCite(k.SourceKind, *k.SourceID, k.Label+" · "+date(k.On)))
		}
	}
	return out
}

// --- R100: trips to decide ---

func ruleTrips(c *RuleContext) []Draft {
	tc, ok := c.trips()
	if !ok || len(c.Facts.Trips.Trips) == 0 {
		return nil
	}
	f := c.Facts.Trips
	calcs := TripCalcs(tc.p, tc.x, f.Trips, f.Context...)
	claim, hasClaim := f.Claim(ClaimTrips, "")
	accepted := hasClaim && claim.Status == ClaimAccepted
	open := SumTrips(tc.x, f.Trips, calcs, func(t Trip) bool {
		return t.Status == TripSuggested || (!accepted && t.Status == TripAccepted)
	})
	cites := []Citation{lawCite(srcEStG9Abs4a), lawCite(srcEStG9Abs1Nr4a), lawCite(srcAnlageN2025),
		paramCite("Verpflegungsmehraufwand > 8 h", tc.x.VerpflegungPartial), paramCite("Verpflegungsmehraufwand 24 h", tc.x.VerpflegungFull),
		paramCite("Kilometersatz Pkw", tc.p.KmCar)}
	var pending []Trip
	for _, t := range f.Trips {
		if t.Kind == TripBusiness && (t.Status == TripSuggested || (!accepted && t.Status == TripAccepted)) {
			pending = append(pending, t)
		}
	}
	var out []Draft
	if open.Trips > 0 && open.Net.IsPositive() {
		days := open.DaysOver8h + open.DaysArrDep + open.DaysFull
		for _, t := range pending {
			if t.Foreign() {
				days += t.Days() - calcs[t.ID].Limited
			}
		}
		out = append(out, Draft{Key: c.Viewer.String() + ":review", Variant: "review", Severity: SevHint, Form: FormN,
			Person: uid(c.Viewer), Private: true, Effect: c.workExpensesSaving(tc.person, open.Net),
			Params: map[string]string{"person": tc.name, "trips": strconv.Itoa(open.Trips), "days": strconv.Itoa(days),
				"amount_eur": money(open.Net), "meals_eur": money(open.MealsOver8h.Add(open.MealsArrDep).Add(open.MealsFull).
						Sub(open.MealCut).Add(open.MealsForeign)), "travel_eur": money(open.Travel())},
			Cites: append(cites, costCites(pending, 8)...)})
	}
	if accepted && !claim.Share && c.couple() { // "not in the joint return": a couple's (units.go)
		acc := SumTrips(tc.x, f.Trips, calcs, func(t Trip) bool { return t.Status == TripAccepted })
		if acc.Net.IsPositive() {
			out = append(out, Draft{Key: c.Viewer.String() + ":private", Variant: "private", Severity: SevInfo, Form: FormN,
				Person: uid(c.Viewer), Private: true,
				Params: map[string]string{"person": tc.name, "trips": strconv.Itoa(acc.Trips), "amount_eur": money(acc.Net)},
				Cites:  []Citation{lawCite(srcAnlageN2025)}})
		}
	}
	return out
}

// --- R101: employer reimbursements ---

func ruleTripReimbursements(c *RuleContext) []Draft {
	tc, ok := c.trips()
	if !ok {
		return nil
	}
	f := c.Facts.Trips
	calcs := TripCalcs(tc.p, tc.x, f.Trips, f.Context...)
	var unknown, credited []Trip
	var credits decimal.Decimal
	assumed := 0
	for _, t := range f.Trips {
		if t.Status == TripExcluded || t.ReimbursementKnown || t.Kind != TripBusiness || !calcs[t.ID].Net.IsPositive() &&
			calcs[t.ID].Credits.IsZero() {
			continue
		}
		if cr := calcs[t.ID].Credits; cr.IsPositive() {
			credited = append(credited, t)
			credits = credits.Add(cr)
			if calcs[t.ID].ReimbSplit == ReimbSplitAssumed {
				assumed++
			}
			continue
		}
		unknown = append(unknown, t)
	}
	cites := []Citation{lawCite(Source{"§3 Nr. 16 EStG (steuerfreie Reisekostenvergütungen)", "https://www.gesetze-im-internet.de/estg/__3.html", true}),
		lawCite(srcAnlageN2025)}
	var out []Draft
	if len(unknown) > 0 {
		out = append(out, Draft{Key: c.Viewer.String() + ":unknown", Variant: "unknown", Severity: SevWarn, Form: FormN,
			Person: uid(c.Viewer), Private: true,
			Params: map[string]string{"person": tc.name, "trips": strconv.Itoa(len(unknown)), "date": date(unknown[0].StartOn)},
			Cites:  cites})
	}
	if len(credited) > 0 {
		// One finding per viewer (the key stays "credits" whichever text): the assumed variant as soon
		// as one trip's split is not read from its Verpflegungspauschalen.
		variant := "credits"
		if assumed > 0 {
			variant = "credits_assumed"
		}
		out = append(out, Draft{Key: c.Viewer.String() + ":credits", Variant: variant, Severity: SevHint, Form: FormN,
			Person: uid(c.Viewer), Private: true,
			Params: map[string]string{"person": tc.name, "trips": strconv.Itoa(len(credited)), "amount_eur": money(credits),
				"assumed": strconv.Itoa(assumed)},
			Cites: append(cites, costCites(credited, 8)...)})
	}
	return out
}

// --- R102: three-month limit ---

func ruleTripThreeMonths(c *RuleContext) []Draft {
	tc, ok := c.trips()
	if !ok {
		return nil
	}
	f := c.Facts.Trips
	calcs := TripCalcs(tc.p, tc.x, f.Trips, f.Context...)
	days := 0
	var lost decimal.Decimal
	places := map[string]bool{}
	var first time.Time
	for _, t := range f.Trips {
		cl := calcs[t.ID]
		if t.Status == TripExcluded || cl.Limited == 0 {
			continue
		}
		days += cl.Limited
		places[t.Destination] = true
		for _, d := range cl.Days {
			if d.Limited {
				if first.IsZero() || d.Date.Before(first) {
					first = d.Date
				}
				full := cl.Rate.Partial.Value
				if d.Rate == DayFull {
					full = cl.Rate.Full.Value
				}
				lost = lost.Add(full)
			}
		}
	}
	if days == 0 {
		return nil
	}
	return []Draft{{Key: c.Viewer.String(), Severity: SevInfo, Form: FormN, Person: uid(c.Viewer), Private: true,
		Params: map[string]string{"person": tc.name, "days": strconv.Itoa(days), "places": strconv.Itoa(len(places)),
			"amount_eur": money(lost), "date": date(first)},
		Cites: []Citation{lawCite(srcEStG9Abs4a), lawCite(srcEStG9Abs4aS7), lawCite(srcBMFReise2020),
			paramCite("Unterbrechung", tc.p.Interruption)}}}
}

// --- R103: Bewerbungskosten ---

func ruleApplications(c *RuleContext) []Draft {
	tc, ok := c.trips()
	if !ok {
		return nil
	}
	f := c.Facts.Trips
	claim, has := f.Claim(ClaimApplication, "")
	if !has || claim.Status == ClaimDismissed {
		return nil
	}
	n, rate, amount := ApplicationAmount(tc.p, claim, f.Applications)
	trips := InterviewTripsNet(TripCalcs(tc.p, tc.x, f.Trips, f.Context...), f.Trips)
	amount = amount.Add(trips)
	interviews := 0
	var cites []Citation
	for _, a := range f.Applications {
		if a.Excluded {
			continue
		}
		if a.Kind == ApplicationInterview {
			interviews++
		}
		if len(cites) < 8 {
			cites = append(cites, evidenceCite("email", a.EmailID, a.Portal+" · "+date(a.ReceivedOn)))
		}
	}
	law := []Citation{lawCite(Source{"§9 Abs. 1 Satz 1 EStG (Werbungskosten; Bewerbungskosten als vorweggenommene Werbungskosten)", "https://www.gesetze-im-internet.de/estg/__9.html", true}),
		paramCite("Bewerbung pauschal", tc.p.ApplicationFlat), lawCite(srcAnlageN2025)}
	params := map[string]string{"person": tc.name, "count": strconv.Itoa(n), "rate_eur": money(rate), "amount_eur": money(amount),
		"interviews": strconv.Itoa(interviews), "trips_eur": money(trips)}
	switch claim.Status {
	case ClaimSuggested:
		if !amount.IsPositive() {
			return nil
		}
		return []Draft{{Key: c.Viewer.String(), Variant: "review", Severity: SevHint, Form: FormN, Person: uid(c.Viewer),
			Private: true, Effect: c.workExpensesSaving(tc.person, amount), Params: params, Cites: append(law, cites...)}}
	case ClaimAccepted:
		if claim.Share || !c.couple() || !amount.IsPositive() {
			return nil
		}
		return []Draft{{Key: c.Viewer.String() + ":private", Variant: "private", Severity: SevInfo, Form: FormN,
			Person: uid(c.Viewer), Private: true, Params: params, Cites: law}}
	}
	return nil
}

// --- R104: Umzugskosten ---

func ruleMoves(c *RuleContext) []Draft {
	tc, ok := c.trips()
	if !ok {
		return nil
	}
	var out []Draft
	for _, claim := range c.Facts.Trips.Claims {
		if claim.Kind != ClaimMove || claim.Status == ClaimDismissed {
			continue
		}
		pausch, removal, amount, ok := MoveAmount(claim)
		if !ok {
			continue
		}
		persons := 1
		if claim.Persons != nil {
			persons = *claim.Persons
		}
		cites := []Citation{lawCite(srcR99LStR), lawCite(srcBUKG10), paramCite("Pauschale sonstige Umzugsauslagen", pausch),
			lawCite(srcAnlageN2025)}
		for _, k := range claim.Costs {
			if k.Counts() && k.SourceID != nil {
				cites = append(cites, evidenceCite(k.SourceKind, *k.SourceID, k.Label+" · "+date(k.On)))
			}
		}
		params := map[string]string{"person": tc.name, "date": claim.Key, "persons": strconv.Itoa(persons),
			"pauschale_eur": money(pausch.Value), "removal_eur": money(removal), "amount_eur": money(amount)}
		switch claim.Status {
		case ClaimSuggested:
			if c.noOfficeDays() {
				// No office day in the year: the move shortens no commute, so it is no beruflich
				// veranlasster Umzug; the movers' labour is a haushaltsnahe Dienstleistung (§35a Abs. 2).
				// The bound goes through the year's calculation (cap shared with other claims, at most the tax).
				credit := c.Saving(func(in *Input) { in.Haushaltsnah = in.Haushaltsnah.Add(removal) })
				params["credit_eur"] = money(credit)
				out = append(out, Draft{Key: c.Viewer.String() + ":" + claim.Key, Variant: "no_office", Severity: SevInfo,
					Form: FormHaushaltsnah, Person: uid(c.Viewer), Private: true, Effect: positive(credit), Params: params,
					Cites: append([]Citation{lawCite(srcEStG35aAbs2), lawCite(srcBMF35a2016), lawCite(srcR99LStR)}, cites[4:]...)})
				continue
			}
			out = append(out, Draft{Key: c.Viewer.String() + ":" + claim.Key, Variant: "review", Severity: SevHint, Form: FormN,
				Person: uid(c.Viewer), Private: true, Effect: c.workExpensesSaving(tc.person, amount), Params: params, Cites: cites})
		case ClaimAccepted:
			if !claim.Share && c.couple() {
				out = append(out, Draft{Key: c.Viewer.String() + ":" + claim.Key + ":private", Variant: "private", Severity: SevInfo,
					Form: FormN, Person: uid(c.Viewer), Private: true, Params: params, Cites: cites[:3]})
			}
		}
	}
	return out
}

// tripsRegistered reports whether the viewer keeps a trips register for the year (R065's calendar
// estimate then stays silent: R100 covers the same trips with their costs).
func (c *RuleContext) tripsRegistered(user uuid.UUID) bool {
	return c.Viewer == user && len(c.Facts.Trips.Trips) > 0
}
