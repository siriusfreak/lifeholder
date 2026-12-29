package tax

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	tripsport "github.com/siriusfreak/lifeholder/internal/taxtrips/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Use cases of the trips register (§9.38). Everything runs in the owner's scope over the owner's own
// data: the calendar, the owner's mail receipts and application mails, documents and bookings, the
// owner's payslips. The rows are private; the only thing that can reach the household is the amount
// of an accepted claim, as an item the owner shares.

// TripRefreshStats counts what a refresh changed.
type TripRefreshStats struct {
	Trips        int // calendar trips stored (new or updated)
	Pruned       int
	Costs        int // new cost links
	Applications int // new application mails
	Moves        int
}

func (st TripRefreshStats) changed() bool {
	return st.Trips+st.Pruned+st.Costs+st.Applications+st.Moves > 0
}

func (s *Service) tripParams(year int) (TripParams, ExtraParams, error) {
	p, ok := TripParamsFor(year)
	x, ok2 := ExtraParamsFor(year)
	if !ok || !ok2 {
		return TripParams{}, ExtraParams{}, fmt.Errorf("%w: %d", ErrUnsupported, year)
	}
	return p, x, nil
}

// tripInput is what the sources returned for a refresh.
type tripInput struct {
	spans []TripSpan
	cands []CostCandidate
	apps  []ApplicationSignal
	// appsScanned: the mail scan ran (a mail source is wired and did not fail), so rows it no longer
	// finds may be dropped.
	appsScanned bool
	rents       []RentContract
	employers   []EmployerStart
	sourcesOK   bool
	// tail is the year before's last trip when it went on into this year (joined; it belongs to the
	// year it started in).
	tail *TripSpan
}

// joinYearEnd joins the calendar's parts of trips across the year end: the year's last trip that
// continues takes the next year's first trip starting on 1 January as its end; the year's first trip
// starting on 1 January is, when the year before's last trip continues, that trip's tail: it is left
// out of the year's spans and returned (from the year before's start to its end here).
func joinYearEnd(year int, prev, cur, next []TripSpan) ([]TripSpan, *TripSpan) {
	cur = slices.Clone(cur)
	if n := len(cur); n > 0 && cur[n-1].Continues && len(next) > 0 &&
		next[0].From.Equal(time.Date(year+1, time.January, 1, 0, 0, 0, 0, time.UTC)) {
		cur[n-1].To = next[0].To
		cur[n-1].Days = int(cur[n-1].To.Sub(cur[n-1].From).Hours()/24) + 1
	}
	var tail *TripSpan
	if len(cur) > 0 && len(prev) > 0 && prev[len(prev)-1].Continues &&
		cur[0].From.Equal(time.Date(year, time.January, 1, 0, 0, 0, 0, time.UTC)) {
		t := prev[len(prev)-1]
		t.To = cur[0].To
		t.Days = int(t.To.Sub(t.From).Hours()/24) + 1
		tail = &t
		cur = cur[1:]
	}
	return cur, tail
}

// loadTripInput asks the owner's sources outside the transaction. A failing source is logged and
// skipped: the refresh then only adds, it never prunes what that source made.
func (s *Service) loadTripInput(ctx context.Context, sc scope.Scope, year int) tripInput {
	in := tripInput{sourcesOK: true}
	fail := func(name string, err error) {
		s.logger.WarnContext(ctx, "tax: trips source failed", "source", name, "error", err)
		in.sourcesOK = false
	}
	from := time.Date(year, time.January, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(year, time.December, 31, 0, 0, 0, 0, time.UTC)
	src := s.sources
	if src.Workdays != nil {
		spans := func(y int) []TripSpan {
			ws, err := src.Workdays.Workdays(ctx, sc, y)
			if err != nil {
				fail("workdays", err)
			}
			var out []TripSpan
			for _, w := range ws {
				if w.UserID == sc.UserID {
					out = append(out, w.Trips...)
				}
			}
			return out
		}
		in.spans = spans(year)
		// A trip across the year end: the calendar cuts it at 31.12; join the parts (the day kinds
		// follow the whole trip; each day still counts in its own year).
		var prev, next []TripSpan
		if n := len(in.spans); n > 0 && in.spans[n-1].Continues && year+1 <= s.clock.Now().Year()+1 {
			next = spans(year + 1)
		}
		if len(in.spans) > 0 && in.spans[0].From.Equal(from) && year > 2000 {
			prev = spans(year - 1)
		}
		in.spans, in.tail = joinYearEnd(year, prev, in.spans, next)
	}
	cFrom, cTo := from.AddDate(0, 0, -earlyBooking), to.AddDate(0, 0, reimbursementWindow)
	if src.MailPurchases != nil {
		ms, err := src.MailPurchases.MailPurchases(ctx, sc, MailPurchaseFilter{From: cFrom, To: cTo})
		if err != nil {
			fail("mail", err)
		}
		for _, m := range ms {
			if m.OwnerID != sc.UserID {
				continue
			}
			if c, ok := CandidateFromMail(m); ok {
				in.cands = append(in.cands, c)
			}
		}
	}
	if src.DocPurchases != nil {
		ds, err := src.DocPurchases.DocumentPurchases(ctx, sc, cFrom, cTo, nil)
		if err != nil {
			fail("documents", err)
		}
		for _, d := range ds {
			if d.OwnerID != sc.UserID {
				continue
			}
			if c, ok := CandidateFromDocument(d); ok {
				in.cands = append(in.cands, c)
			}
		}
	}
	if src.Outflows != nil {
		os, err := src.Outflows.Outflows(ctx, sc, OutflowFilter{From: cFrom, To: cTo, OwnOnly: true, WithInflows: true})
		if err != nil {
			fail("bank", err)
		}
		for _, o := range os {
			if o.OwnerID != sc.UserID {
				continue
			}
			if c, ok := CandidateFromOutflow(o); ok {
				in.cands = append(in.cands, c)
			}
		}
	}
	if src.Reimbursements != nil {
		rs, err := src.Reimbursements.TripReimbursements(ctx, sc, cFrom, to.AddDate(0, 0, 1))
		if err != nil {
			fail("mail reimbursements", err)
		}
		for _, r := range rs {
			if c, ok := CandidateFromMailReimbursement(r); ok {
				in.cands = append(in.cands, c)
			}
		}
	}
	if src.Applications != nil {
		as, err := src.Applications.ApplicationSignals(ctx, sc, from, to.AddDate(0, 0, 1))
		if err != nil {
			fail("applications", err)
		} else {
			in.apps, in.appsScanned = as, true
		}
	}
	if src.Rents != nil {
		rs, err := src.Rents.RentContracts(ctx, sc)
		if err != nil {
			fail("rents", err)
		}
		in.rents = rs
	}
	if src.Wages != nil {
		cur, err := src.Wages.AnnualWages(ctx, sc, year)
		if err != nil {
			fail("wages", err)
		}
		prev, err := src.Wages.AnnualWages(ctx, sc, year-1)
		if err != nil {
			fail("wages", err)
		}
		in.employers = employerStarts(sc.UserID, year, cur, prev)
	}
	return in
}

// RefreshTrips rebuilds the owner's trips register of a year: calendar trips, their costs and
// reimbursement credits, application mails, detected moves with their removal costs; then it keeps
// the accepted claims' items in step and queues the year's evaluation when something changed.
func (s *Service) RefreshTrips(ctx context.Context, sc scope.Scope, year int) (TripRefreshStats, error) {
	p, x, err := s.tripParams(year)
	if err != nil {
		return TripRefreshStats{}, err
	}
	in := s.loadTripInput(ctx, sc, year)
	var st TripRefreshStats
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		st = TripRefreshStats{}
		if err := s.trips.Lock(ctx, tx, sc.UserID); err != nil {
			return err
		}
		if err := s.refreshTripsTx(ctx, tx, sc, year, in, &st); err != nil {
			return err
		}
		changed, err := s.syncTripItems(ctx, tx, sc, year, p, x)
		if err != nil {
			return err
		}
		if st.changed() || changed {
			if err := s.queueEvaluate(ctx, tx, sc, year); err != nil {
				return err
			}
		}
		return s.refreshTail(ctx, tx, sc, year-1, in.tail)
	})
	return st, err
}

// refreshTail stores the year before's trip that went on into this year with its full end, and keeps
// that year's items in step (its last days are no longer arrival days).
func (s *Service) refreshTail(ctx context.Context, tx pgx.Tx, sc scope.Scope, prevYear int, span *TripSpan) error {
	if span == nil {
		return nil
	}
	p, x, err := s.tripParams(prevYear)
	if err != nil {
		return nil //nolint:nilerr // a year without parameters has no register to keep in step
	}
	dest, key := guessPlace(span.Title, span.Location)
	if _, err := s.trips.UpsertCalendarTrip(ctx, tx, sc, Trip{Year: prevYear, SourceKey: "calendar:" + span.From.Format(time.DateOnly),
		StartOn: span.From, EndOn: span.To, Title: strings.TrimSpace(span.Title), Destination: dest, RateKey: key}); err != nil {
		return err
	}
	changed, err := s.syncTripItems(ctx, tx, sc, prevYear, p, x)
	if err != nil || !changed {
		return err
	}
	return s.queueEvaluate(ctx, tx, sc, prevYear)
}

func (s *Service) refreshTripsTx(ctx context.Context, tx pgx.Tx, sc scope.Scope, year int, in tripInput, st *TripRefreshStats) error {
	// 1. Calendar trips.
	var keys []string
	for _, span := range in.spans {
		if span.From.Year() != year {
			continue
		}
		dest, key := guessPlace(span.Title, span.Location)
		t := Trip{Year: year, SourceKey: "calendar:" + span.From.Format(time.DateOnly), StartOn: span.From, EndOn: span.To,
			Title: strings.TrimSpace(span.Title), Destination: dest, RateKey: key}
		if _, err := s.trips.UpsertCalendarTrip(ctx, tx, sc, t); err != nil {
			return err
		}
		keys = append(keys, t.SourceKey)
		st.Trips++
	}
	if in.sourcesOK {
		n, err := s.trips.PruneCalendarTrips(ctx, tx, year, keys)
		if err != nil {
			return err
		}
		st.Pruned = n
	}
	facts, err := s.trips.Facts(ctx, tx, year)
	if err != nil {
		return err
	}
	// 2. Costs: candidates not yet decided on another trip and not already a Werbungskosten item.
	inReturn, err := wkDedupeKeys(ctx, tx, year)
	if err != nil {
		return err
	}
	decided, err := s.trips.DecidedCostSources(ctx, tx)
	if err != nil {
		return err
	}
	var cands []CostCandidate
	for _, c := range in.cands {
		if decided[c.SourceKind+":"+c.SourceID.String()] || inReturn[costDedupeKey(c)] ||
			inReturn[c.SourceKind+":"+c.SourceID.String()] {
			continue
		}
		cands = append(cands, c)
	}
	var open []Trip
	for _, t := range facts.Trips {
		if t.Status != TripExcluded && t.Year == year { // another year's trip gets its costs from its own refresh
			open = append(open, t)
		}
	}
	var keep []uuid.UUID
	link := func(trip, claim *uuid.UUID, c CostCandidate) error {
		added, err := s.trips.InsertCost(ctx, tx, sc, TripCost{TripID: trip, ClaimID: claim, Kind: c.Kind, SourceKind: c.SourceKind,
			SourceID: &c.SourceID, Label: c.Label, On: c.On, Amount: c.Amount, Breakfast: c.Breakfast})
		if err != nil {
			return err
		}
		if added {
			st.Costs++
		}
		id, err := s.trips.CostIDBySource(ctx, tx, trip, claim, c.SourceKind, c.SourceID)
		if err != nil && !isNotFound(err) {
			return err
		}
		if id != uuid.Nil {
			keep = append(keep, id)
		}
		return nil
	}
	for i, cs := range MatchCosts(open, cands) {
		for _, c := range cs {
			if err := link(&open[i].ID, nil, c); err != nil {
				return err
			}
		}
	}
	if len(facts.Trips) > 0 || st.Trips > 0 {
		if _, err := s.trips.EnsureClaim(ctx, tx, sc, year, ClaimTrips, "", nil, nil); err != nil {
			return err
		}
	}
	// 3. Application mails.
	sent := 0
	var seenApps []uuid.UUID
	for _, a := range in.apps {
		if a.ReceivedOn.Year() != year {
			continue
		}
		seenApps = append(seenApps, a.EmailID)
		added, err := s.trips.InsertApplication(ctx, tx, sc, year, a)
		if err != nil {
			return err
		}
		if added {
			st.Applications++
		}
		if a.Kind == ApplicationSent {
			sent++
		}
	}
	if in.appsScanned {
		n, err := s.trips.PruneDetectedApplications(ctx, tx, year, seenApps)
		if err != nil {
			return err
		}
		st.Pruned += n
	}
	if sent > 0 || len(facts.Applications) > 0 {
		if _, err := s.trips.EnsureClaim(ctx, tx, sc, year, ClaimApplication, "", nil, nil); err != nil {
			return err
		}
	}
	// 4. Moves: a new rent and a new employer close together.
	var moveKeys []string
	persons, err := householdPersons(ctx, tx)
	if err != nil {
		return err
	}
	for _, day := range DetectMoves(year, in.rents, in.employers) {
		key := day.Format(time.DateOnly)
		if _, err := s.trips.EnsureClaim(ctx, tx, sc, year, ClaimMove, key, &day, &persons); err != nil {
			return err
		}
		moveKeys = append(moveKeys, key)
		st.Moves++
	}
	if in.sourcesOK {
		var keepMoves []string
		keepMoves = append(keepMoves, moveKeys...)
		for _, c := range facts.Claims {
			if c.Kind == ClaimMove && c.Status != ClaimSuggested {
				keepMoves = append(keepMoves, c.Key)
			}
		}
		if err := s.trips.PruneSuggestedMoves(ctx, tx, year, keepMoves); err != nil {
			return err
		}
	}
	facts, err = s.trips.Facts(ctx, tx, year)
	if err != nil {
		return err
	}
	for _, c := range facts.Claims {
		if c.Kind != ClaimMove || c.MoveOn == nil || c.Status == ClaimDismissed {
			continue
		}
		for _, k := range MatchRemoval(*c.MoveOn, cands) {
			if err := link(nil, &c.ID, k); err != nil {
				return err
			}
		}
	}
	if in.sourcesOK {
		n, err := s.trips.PruneSuggestedCosts(ctx, tx, year, keep)
		if err != nil {
			return err
		}
		st.Pruned += n
	}
	return nil
}

// costDedupeKey is the register's payment key of a candidate ("transaction:<id>", "extraction:<id>",
// "document:<id>").
func costDedupeKey(c CostCandidate) string {
	switch c.SourceKind {
	case CostSourceMail:
		return "extraction:" + c.SourceID.String()
	default:
		return c.SourceKind + ":" + c.SourceID.String()
	}
}

// tripOrigins are the item origins the sync owns.
var tripOrigins = []string{originTrips, originApplication, originMove}

// syncTripItems keeps the caller's items of accepted claims equal to what the register says: new
// ones are confirmed (the owner decided by accepting), changed ones updated, ones no claim calls for
// any more deleted. A rejected item is the owner's decision and stays as it is. changed reports
// whether anything was written; the evaluation queued after it publishes tax.year_evaluated, which
// refreshes both members' views of a shared item.
func (s *Service) syncTripItems(ctx context.Context, tx pgx.Tx, sc scope.Scope, year int, p TripParams, x ExtraParams) (bool, error) {
	facts, err := s.trips.Facts(ctx, tx, year)
	if err != nil {
		return false, err
	}
	want := wantedItems(p, x, sc.UserID, facts)
	y, err := findYear(ctx, tx, year, false)
	if isNotFound(err) {
		if len(want) == 0 {
			return false, nil
		}
		y, _, err = ensureYear(ctx, tx, sc, year)
	}
	if err != nil {
		return false, err
	}
	have, err := ownItemsOf(ctx, tx, y.ID, tripOrigins)
	if err != nil {
		return false, err
	}
	byKey := map[string]Item{}
	for _, it := range have {
		byKey[it.Origin+"|"+it.OriginKey] = it
	}
	changed := false
	wanted := map[string]bool{}
	for _, w := range want {
		k := w.Origin + "|" + w.Key
		wanted[k] = true
		cur, ok := byKey[k]
		if !ok {
			if _, _, err := insertItem(ctx, tx, newItemRow{scope: sc, visibility: w.Visibility, yearID: y.ID, person: uid(sc.UserID),
				category: CatWKOther, desc: w.Desc, amount: w.Amount, share: decimal.NewFromInt(1), status: ItemConfirmed,
				origin: w.Origin, originKey: w.Key, kz: w.Kz, adjustment: w.Adjustment}); err != nil {
				return false, err
			}
			changed = true
			continue
		}
		if cur.Status == ItemRejected {
			continue
		}
		if cur.Description != w.Desc || !cur.Amount.Equal(w.Amount) || cur.Kz != w.Kz || cur.Adjustment != w.Adjustment ||
			cur.Visibility != w.Visibility {
			if err := setTripItem(ctx, tx, cur.ID, w); err != nil {
				return false, err
			}
			changed = true
		}
	}
	for k, it := range byKey {
		if wanted[k] {
			continue
		}
		if err := deleteOwnItem(ctx, tx, it.ID); err != nil {
			return false, err
		}
		changed = true
	}
	return changed, nil
}

// --- the overview and the owner's edits ---

// TripView is a trip with its calculation.
type TripView struct {
	Trip
	Calc TripCalc
}

// ApplicationView is the Bewerbungskosten of the year.
type ApplicationView struct {
	Claim      WorkClaim
	Exists     bool
	Detected   int // application mails not excluded
	Interviews int
	// InterviewTrips is the accepted interview trips' amount, included in Amount.
	InterviewTrips decimal.Decimal
	Count          int
	Rate           decimal.Decimal
	Amount         decimal.Decimal
	Items          []Application
}

// MoveView is one move with its amounts.
type MoveView struct {
	Claim     WorkClaim
	Pauschale Param
	Removal   decimal.Decimal
	Amount    decimal.Decimal
}

// TripOverview is the trips register of a year as its owner sees it.
type TripOverview struct {
	Year        int
	Params      TripParams
	Extra       ExtraParams
	Trips       []TripView
	TripsClaim  WorkClaim
	HasClaim    bool
	Accepted    TripTotals // accepted trips
	Open        TripTotals // trips not excluded (an estimate before accepting)
	Application ApplicationView
	Moves       []MoveView
	Rates       []ForeignRate
	Today       time.Time
}

// TripsOverview reads the register of a year.
func (s *Service) TripsOverview(ctx context.Context, sc scope.Scope, year int) (TripOverview, error) {
	p, x, err := s.tripParams(year)
	if err != nil {
		return TripOverview{}, err
	}
	var f TripFacts
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if f, err = s.trips.Facts(ctx, tx, year); err != nil {
			return err
		}
		return s.resolveTripCosts(ctx, tx, &f)
	}); err != nil {
		return TripOverview{}, err
	}
	return buildTripOverview(p, x, f, s.clock.Now()), nil
}

// resolveTripCosts fills the costs' links to the caller's receipts and bookings.
func (s *Service) resolveTripCosts(ctx context.Context, tx pgx.Tx, f *TripFacts) error {
	var links []*EvidenceLink
	var costs []*TripCost
	add := func(cs []TripCost) {
		for i := range cs {
			if cs[i].SourceID != nil {
				links = append(links, &EvidenceLink{Kind: cs[i].SourceKind, ToID: *cs[i].SourceID})
				costs = append(costs, &cs[i])
			}
		}
	}
	for i := range f.Trips {
		add(f.Trips[i].Costs)
	}
	for i := range f.Claims {
		add(f.Claims[i].Costs)
	}
	if err := s.resolveEvidence(ctx, tx, links); err != nil {
		return err
	}
	for i, l := range links {
		if !l.Hidden {
			costs[i].URL = l.URL
		}
	}
	return nil
}

func buildTripOverview(p TripParams, x ExtraParams, f TripFacts, now time.Time) TripOverview {
	ov := TripOverview{Year: p.Year, Params: p, Extra: x, Rates: ForeignRateKeys(p.Year), Today: now}
	calcs := TripCalcs(p, x, f.Trips, f.Context...)
	for _, t := range f.Trips {
		ov.Trips = append(ov.Trips, TripView{Trip: t, Calc: calcs[t.ID]})
	}
	ov.Accepted = SumTrips(x, f.Trips, calcs, func(t Trip) bool { return t.Status == TripAccepted })
	ov.Open = SumTrips(x, f.Trips, calcs, func(t Trip) bool { return t.Status != TripExcluded })
	ov.TripsClaim, ov.HasClaim = f.Claim(ClaimTrips, "")
	app, ok := f.Claim(ClaimApplication, "")
	av := ApplicationView{Claim: app, Exists: ok, Items: f.Applications}
	for _, a := range f.Applications {
		if a.Excluded {
			continue
		}
		switch a.Kind {
		case ApplicationSent:
			av.Detected++
		case ApplicationInterview:
			av.Interviews++
		}
	}
	av.Count, av.Rate, av.Amount = ApplicationAmount(p, app, f.Applications)
	av.InterviewTrips = InterviewTripsNet(calcs, f.Trips)
	av.Amount = av.Amount.Add(av.InterviewTrips)
	ov.Application = av
	for _, c := range f.Claims {
		if c.Kind != ClaimMove {
			continue
		}
		mv := MoveView{Claim: c}
		mv.Pauschale, mv.Removal, mv.Amount, _ = MoveAmount(c)
		ov.Moves = append(ov.Moves, mv)
	}
	return ov
}

// mutateTrips runs an owner edit: lock, change, keep the items in step, queue the evaluation; it
// returns the new overview.
func (s *Service) mutateTrips(ctx context.Context, sc scope.Scope, year int, fn func(tx pgx.Tx) error) (TripOverview, error) {
	p, x, err := s.tripParams(year)
	if err != nil {
		return TripOverview{}, err
	}
	var f TripFacts
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if err := s.mutateTripsTx(ctx, tx, sc, year, p, x, fn); err != nil {
			return err
		}
		if f, err = s.trips.Facts(ctx, tx, year); err != nil {
			return err
		}
		return s.resolveTripCosts(ctx, tx, &f)
	})
	if err != nil {
		return TripOverview{}, err
	}
	return buildTripOverview(p, x, f, s.clock.Now()), nil
}

// mutateTripsTx is mutateTrips in a transaction the caller holds (the MCP plan action, §9.81):
// lock, change, keep the items in step, queue the evaluation.
func (s *Service) mutateTripsTx(ctx context.Context, tx pgx.Tx, sc scope.Scope, year int, p TripParams, x ExtraParams,
	fn func(tx pgx.Tx) error) error {
	if err := s.trips.Lock(ctx, tx, sc.UserID); err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		return err
	}
	if _, err := s.syncTripItems(ctx, tx, sc, year, p, x); err != nil {
		return err
	}
	return s.queueEvaluate(ctx, tx, sc, year)
}

// TripInput is a trip typed by hand or the owner's changes (nil = unchanged).
type TripInput struct {
	Kind               *TripKind
	StartOn, EndOn     *time.Time
	Title              *string
	Destination        *string
	RateKey            *string
	CarKm              *decimal.Decimal
	Breakfasts         *int
	Lunches            *int
	Dinners            *int
	HotelBreakfast     *bool
	ReimbursedTravel   *decimal.Decimal
	ReimbursedMeals    *decimal.Decimal
	ReimbursementKnown *bool
	Status             *TripStatus
	Note               *string
}

func (in TripInput) apply(t *Trip) error {
	set := func(dst *string, v *string, n int, field string) error {
		if v == nil {
			return nil
		}
		if len([]rune(*v)) > n {
			return fmt.Errorf("%w: %s too long", ErrInvalid, field)
		}
		*dst = strings.TrimSpace(*v)
		return nil
	}
	if in.Kind != nil {
		if *in.Kind != TripBusiness && *in.Kind != TripInterview {
			return fmt.Errorf("%w: kind", ErrInvalid)
		}
		t.Kind = *in.Kind
	}
	if in.StartOn != nil {
		t.StartOn = dayOnly(*in.StartOn)
	}
	if in.EndOn != nil {
		t.EndOn = dayOnly(*in.EndOn)
	}
	if t.EndOn.Before(t.StartOn) || t.Days() > 367 {
		return fmt.Errorf("%w: dates", ErrInvalid)
	}
	if err := set(&t.Title, in.Title, 200, "title"); err != nil {
		return err
	}
	if err := set(&t.Destination, in.Destination, 200, "destination"); err != nil {
		return err
	}
	if in.RateKey != nil {
		k := strings.TrimSpace(*in.RateKey)
		if k != "" && !slices.ContainsFunc(ForeignRateKeys(t.Year), func(r ForeignRate) bool { return r.Key == k }) {
			return fmt.Errorf("%w: rate_key", ErrInvalid)
		}
		t.RateKey = k
	}
	nonNeg := func(dst *decimal.Decimal, v *decimal.Decimal, field string) error {
		if v == nil {
			return nil
		}
		if v.IsNegative() || v.GreaterThan(decimal.NewFromInt(100000)) {
			return fmt.Errorf("%w: %s", ErrInvalid, field)
		}
		*dst = v.Round(2)
		return nil
	}
	if err := nonNeg(&t.CarKm, in.CarKm, "car_km"); err != nil {
		return err
	}
	t.CarKm = t.CarKm.Round(1)
	if err := nonNeg(&t.ReimbursedTravel, in.ReimbursedTravel, "reimbursed_travel"); err != nil {
		return err
	}
	if err := nonNeg(&t.ReimbursedMeals, in.ReimbursedMeals, "reimbursed_meals"); err != nil {
		return err
	}
	meals := func(dst *int, v *int, field string) error {
		if v == nil {
			return nil
		}
		if *v < 0 || *v > 400 {
			return fmt.Errorf("%w: %s", ErrInvalid, field)
		}
		*dst = *v
		return nil
	}
	if err := meals(&t.Breakfasts, in.Breakfasts, "breakfasts"); err != nil {
		return err
	}
	if err := meals(&t.Lunches, in.Lunches, "lunches"); err != nil {
		return err
	}
	if err := meals(&t.Dinners, in.Dinners, "dinners"); err != nil {
		return err
	}
	if in.HotelBreakfast != nil {
		t.HotelBreakfast = *in.HotelBreakfast
	}
	if in.ReimbursementKnown != nil {
		t.ReimbursementKnown = *in.ReimbursementKnown
	}
	if in.Status != nil {
		switch *in.Status {
		case TripSuggested, TripAccepted, TripExcluded:
			t.Status = *in.Status
		default:
			return fmt.Errorf("%w: status", ErrInvalid)
		}
	}
	return set(&t.Note, in.Note, 1000, "note")
}

// CreateTrip adds a trip by hand (accepted: the owner typed it).
func (s *Service) CreateTrip(ctx context.Context, sc scope.Scope, year int, in TripInput) (TripOverview, error) {
	t, err := newManualTrip(year, in)
	if err != nil {
		return TripOverview{}, err
	}
	return s.mutateTrips(ctx, sc, year, func(tx pgx.Tx) error {
		_, err := s.createTripTx(ctx, tx, sc, year, t)
		return err
	})
}

// newManualTrip is a trip typed by hand (accepted), validated.
func newManualTrip(year int, in TripInput) (Trip, error) {
	if in.StartOn == nil || in.EndOn == nil {
		return Trip{}, fmt.Errorf("%w: start_on and end_on", ErrInvalid)
	}
	t := Trip{Year: year, Kind: TripBusiness, Status: TripAccepted, CarKm: decimal.Zero, ReimbursedTravel: decimal.Zero,
		ReimbursedMeals: decimal.Zero}
	if err := in.apply(&t); err != nil {
		return Trip{}, err
	}
	if t.StartOn.Year() != year {
		return Trip{}, fmt.Errorf("%w: the trip starts in another year", ErrInvalid)
	}
	return t, nil
}

// createTripTx stores a trip typed by hand and makes sure the year has its trips claim.
func (s *Service) createTripTx(ctx context.Context, tx pgx.Tx, sc scope.Scope, year int, t Trip) (uuid.UUID, error) {
	id, err := s.trips.InsertTrip(ctx, tx, sc, t)
	if err != nil {
		return uuid.Nil, err
	}
	_, err = s.trips.EnsureClaim(ctx, tx, sc, year, ClaimTrips, "", nil, nil)
	return id, err
}

// UpdateTrip changes a trip of the owner.
func (s *Service) UpdateTrip(ctx context.Context, sc scope.Scope, id uuid.UUID, in TripInput) (TripOverview, error) {
	year, err := s.tripYear(ctx, sc, id)
	if err != nil {
		return TripOverview{}, err
	}
	return s.mutateTrips(ctx, sc, year, func(tx pgx.Tx) error { return s.updateTripTx(ctx, tx, id, in) })
}

// updateTripTx applies the owner's changes to a trip of theirs.
func (s *Service) updateTripTx(ctx context.Context, tx pgx.Tx, id uuid.UUID, in TripInput) error {
	t, err := s.trips.GetTrip(ctx, tx, id)
	if err != nil {
		return err
	}
	year := t.Year
	if t.Source == TripFromCalendar && (in.StartOn != nil || in.EndOn != nil) {
		// The calendar owns a calendar trip's dates; the owner corrects them in the calendar.
		return fmt.Errorf("%w: a calendar trip's dates follow the calendar", ErrInvalid)
	}
	if err := in.apply(&t); err != nil {
		return err
	}
	if t.StartOn.Year() != year {
		return fmt.Errorf("%w: the trip starts in another year", ErrInvalid)
	}
	return s.trips.UpdateTrip(ctx, tx, t)
}

// DeleteTrip deletes a trip typed by hand (a calendar trip is excluded instead).
func (s *Service) DeleteTrip(ctx context.Context, sc scope.Scope, id uuid.UUID) (TripOverview, error) {
	year, err := s.tripYear(ctx, sc, id)
	if err != nil {
		return TripOverview{}, err
	}
	return s.mutateTrips(ctx, sc, year, func(tx pgx.Tx) error { return s.trips.DeleteManualTrip(ctx, tx, id) })
}

func (s *Service) tripYear(ctx context.Context, sc scope.Scope, id uuid.UUID) (int, error) {
	var year int
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		t, err := s.trips.GetTrip(ctx, tx, id)
		year = t.Year
		return err
	})
	return year, err
}

// CostInput is a cost typed by hand or the owner's changes to a linked one.
type CostInput struct {
	Kind      *CostKind
	Label     *string
	On        *time.Time
	Amount    *decimal.Decimal
	Breakfast *bool
	Status    *CostStatus
}

func validCostKind(k CostKind) bool {
	switch k {
	case CostTransport, CostLodging, CostOther, CostReimbursement, CostRemoval:
		return true
	}
	return false
}

func (in CostInput) apply(c *TripCost) error {
	if in.Kind != nil {
		if !validCostKind(*in.Kind) {
			return fmt.Errorf("%w: kind", ErrInvalid)
		}
		c.Kind = *in.Kind
	}
	if in.Label != nil {
		if len([]rune(*in.Label)) > 200 {
			return fmt.Errorf("%w: label", ErrInvalid)
		}
		c.Label = strings.TrimSpace(*in.Label)
	}
	if in.On != nil {
		c.On = dayOnly(*in.On)
	}
	if in.Amount != nil {
		if in.Amount.IsNegative() || in.Amount.GreaterThan(decimal.NewFromInt(1000000)) {
			return fmt.Errorf("%w: amount", ErrInvalid)
		}
		if c.SourceKind != CostSourceManual && !in.Amount.Equal(c.Amount) {
			return fmt.Errorf("%w: the amount of a receipt or booking is not edited (exclude it and add one by hand)", ErrInvalid)
		}
		c.Amount = in.Amount.Round(2)
	}
	if in.Breakfast != nil {
		c.Breakfast = *in.Breakfast
	}
	if in.Status != nil {
		switch *in.Status {
		case CostSuggested, CostLinked, CostExcluded:
			c.Status = *in.Status
		default:
			return fmt.Errorf("%w: status", ErrInvalid)
		}
	}
	return nil
}

// AddTripCost adds a cost by hand to a trip (or, with claim, to a move).
func (s *Service) AddTripCost(ctx context.Context, sc scope.Scope, trip, claim *uuid.UUID, in CostInput) (TripOverview, error) {
	if (trip == nil) == (claim == nil) || in.Amount == nil || in.On == nil || in.Kind == nil {
		return TripOverview{}, fmt.Errorf("%w: trip or claim, kind, on and amount", ErrInvalid)
	}
	var year int
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if trip != nil {
			t, err := s.trips.GetTrip(ctx, tx, *trip)
			year = t.Year
			return err
		}
		var err error
		year, err = s.trips.ClaimYear(ctx, tx, *claim)
		return err
	}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return TripOverview{}, ErrNotFound
		}
		return TripOverview{}, err
	}
	c := TripCost{TripID: trip, ClaimID: claim, SourceKind: CostSourceManual, Status: CostLinked}
	if err := in.apply(&c); err != nil {
		return TripOverview{}, err
	}
	return s.mutateTrips(ctx, sc, year, func(tx pgx.Tx) error {
		_, err := s.trips.InsertCost(ctx, tx, sc, c)
		return err
	})
}

// UpdateTripCost links, excludes or edits a cost.
func (s *Service) UpdateTripCost(ctx context.Context, sc scope.Scope, id uuid.UUID, in CostInput, remove bool) (TripOverview, error) {
	var year int
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		year, err = s.trips.CostYear(ctx, tx, id)
		return err
	}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return TripOverview{}, ErrNotFound
		}
		return TripOverview{}, err
	}
	return s.mutateTrips(ctx, sc, year, func(tx pgx.Tx) error { return s.updateTripCostTx(ctx, tx, id, in, remove) })
}

// updateTripCostTx links, excludes, edits or (typed by hand) deletes a cost of the owner.
func (s *Service) updateTripCostTx(ctx context.Context, tx pgx.Tx, id uuid.UUID, in CostInput, remove bool) error {
	c, err := s.trips.GetCost(ctx, tx, id)
	if err != nil {
		return err
	}
	if remove {
		if c.SourceKind != CostSourceManual {
			return fmt.Errorf("%w: exclude a detected cost instead", ErrInvalid)
		}
		return s.trips.DeleteManualCost(ctx, tx, id)
	}
	if err := in.apply(&c); err != nil {
		return err
	}
	return s.trips.UpdateCost(ctx, tx, c)
}

// ClaimInput is the owner's decision on a claim (nil = unchanged).
type ClaimInput struct {
	Status   *ClaimStatus
	Share    *bool
	Count    *int
	ClearCnt bool // back to the detected count
	Rate     *decimal.Decimal
	Persons  *int
	MoveOn   *time.Time
	Extra    *decimal.Decimal
	Note     *string
}

// SetWorkClaim records the owner's decision on the trips, the Bewerbungskosten or a move (key = the
// moving day). A move typed by hand is created with it.
func (s *Service) SetWorkClaim(ctx context.Context, sc scope.Scope, year int, kind ClaimKind, key string, in ClaimInput) (TripOverview, error) {
	switch kind {
	case ClaimTrips, ClaimApplication:
		key = ""
	case ClaimMove:
		d, err := time.Parse(time.DateOnly, key)
		if err != nil || d.Year() != year {
			return TripOverview{}, fmt.Errorf("%w: a move's key is its day in the year", ErrInvalid)
		}
	default:
		return TripOverview{}, fmt.Errorf("%w: kind", ErrInvalid)
	}
	return s.mutateTrips(ctx, sc, year, func(tx pgx.Tx) error { return s.setWorkClaimTx(ctx, tx, sc, year, kind, key, in) })
}

// setWorkClaimTx is SetWorkClaim's change (kind and key checked) in the caller's transaction.
func (s *Service) setWorkClaimTx(ctx context.Context, tx pgx.Tx, sc scope.Scope, year int, kind ClaimKind, key string, in ClaimInput) error {
	var moveOn *time.Time
	var persons *int
	if kind == ClaimMove {
		d, _ := time.Parse(time.DateOnly, key)
		moveOn = &d
		n, err := householdPersons(ctx, tx)
		if err != nil {
			return err
		}
		persons = &n
	}
	c, err := s.trips.EnsureClaim(ctx, tx, sc, year, kind, key, moveOn, persons)
	if err != nil {
		return err
	}
	if in.Status != nil {
		switch *in.Status {
		case ClaimSuggested, ClaimAccepted, ClaimDismissed:
			c.Status = *in.Status
		default:
			return fmt.Errorf("%w: status", ErrInvalid)
		}
		if kind == ClaimTrips && c.Status == ClaimAccepted {
			// Accepting the year takes the trips still to decide along; the owner excludes single ones.
			// A trip of another year that counts in this one (across the year end) comes along too.
			if err := s.trips.AcceptSuggestedTrips(ctx, tx, year); err != nil {
				return err
			}
		}
	}
	if in.Share != nil {
		c.Share = *in.Share
	}
	if in.ClearCnt {
		c.Count = nil
	}
	if in.Count != nil {
		if *in.Count < 0 || *in.Count > 1000 {
			return fmt.Errorf("%w: count", ErrInvalid)
		}
		c.Count = in.Count
	}
	if in.Rate != nil {
		if in.Rate.IsNegative() || in.Rate.GreaterThan(decimal.NewFromInt(1000)) {
			return fmt.Errorf("%w: rate", ErrInvalid)
		}
		c.Rate = in.Rate
	}
	if in.Persons != nil {
		if *in.Persons < 1 || *in.Persons > 20 {
			return fmt.Errorf("%w: persons", ErrInvalid)
		}
		c.Persons = in.Persons
	}
	if in.Extra != nil {
		if in.Extra.IsNegative() || in.Extra.GreaterThan(decimal.NewFromInt(1000000)) {
			return fmt.Errorf("%w: extra", ErrInvalid)
		}
		c.Extra = in.Extra.Round(2)
	}
	if in.Note != nil {
		if len([]rune(*in.Note)) > 1000 {
			return fmt.Errorf("%w: note", ErrInvalid)
		}
		c.Note = strings.TrimSpace(*in.Note)
	}
	return s.trips.UpdateClaim(ctx, tx, c)
}

// SetApplicationExcluded leaves an application mail out of the count (or takes it back in).
func (s *Service) SetApplicationExcluded(ctx context.Context, sc scope.Scope, id uuid.UUID, excluded bool) (TripOverview, error) {
	var year int
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		year, err = s.trips.ApplicationYear(ctx, tx, id)
		return err
	}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return TripOverview{}, ErrNotFound
		}
		return TripOverview{}, err
	}
	return s.mutateTrips(ctx, sc, year, func(tx pgx.Tx) error { return s.trips.SetApplicationExcluded(ctx, tx, id, excluded) })
}

// WithTrips wires taxtrips's store of the register; t is required (main wires it).
func (s *Service) WithTrips(t tripsport.Store) *Service {
	if t == nil {
		panic("tax: WithTrips(nil)")
	}
	s.trips = t
	return s
}

// tripFacts reads the caller's register for a snapshot (empty when taxtrips is not wired).
func (s *Service) tripFacts(ctx context.Context, tx pgx.Tx, year int) (TripFacts, error) {
	if s.trips == nil {
		return TripFacts{}, nil
	}
	return s.trips.Facts(ctx, tx, year)
}
