package receivables

import (
	"context"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/internal/receivables/port"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// CheckResult counts what one run did.
type CheckResult struct {
	Proposed int
	Dated    int
	Settled  int
	Reopened int
	Tasks    int
}

// decided reports whether the run decides r's settlement: the caller's own expected receivable, or
// one the run itself marked paid (a credit that vanished reopens it), never one settled by hand.
func decided(r Receivable, me uuid.UUID) bool {
	return r.OwnerID == me && !r.SettleManual && (r.Expected() || r.Status == StatusPaid)
}

// Check is one member's run in their scope: proposals from the bank data and the calendar, the
// Kaution's move-out, the matching of inflows, the story attachment and the to-dos.
func (s *Service) Check(ctx context.Context, sc scope.Scope) (CheckResult, error) {
	var res CheckResult
	today := s.today()
	rules := s.rules(ctx, sc)
	// The receivables are read first: the bookings are read back to the oldest one the run decides
	// (a Kaution's repayment may be older than the usual window), and the stories of their outgoing
	// bookings are read before the run's transaction (finance reads in its own one).
	var pre []Receivable
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		pre, err = listReceivables(ctx, tx, true, false)
		return err
	}); err != nil {
		return res, err
	}
	var from []time.Time
	for _, r := range pre {
		if decided(r, sc.UserID) {
			from = append(from, r.lookFrom())
		}
	}
	bs, err := s.visibleBookings(ctx, sc, from...)
	if err != nil {
		return res, err
	}
	// Proposals look at the usual window only (the first run must not dig out older Kautionen).
	proposeFrom := s.lookbackStart()
	var own, credits []finport.Booking
	shared := make(map[uuid.UUID]bool, len(bs))
	for _, b := range bs {
		shared[b.ID] = b.Shared
		if b.OwnerID == sc.UserID && !b.BookingDate.Before(proposeFrom) {
			own = append(own, b)
		}
		if b.Amount.IsPositive() && !b.IsTransfer {
			credits = append(credits, b)
		}
	}
	var contracts []RentContract
	if s.contracts != nil {
		if contracts, err = s.contracts.RentContracts(ctx, sc); err != nil {
			return res, err
		}
	}
	var trips []CalendarEvent
	if s.calendar != nil {
		if trips, err = s.calendar.CalendarEvents(ctx, sc, today.AddDate(0, 0, -tripLookback), today); err != nil {
			s.logger.WarnContext(ctx, "receivables: calendar unavailable", "err", err)
			trips = nil
		}
	}
	story := map[uuid.UUID][]uuid.UUID{}
	var inStory map[uuid.UUID]bool
	if s.stories != nil {
		for _, r := range pre {
			if o := r.OriginTx(); decided(r, sc.UserID) && o != uuid.Nil {
				if story[r.ID], err = s.stories.StoryCredits(ctx, sc, o); err != nil {
					return res, err
				}
			}
		}
		if inStory, err = s.stories.StoryMembers(ctx, sc, s.lookbackStart(from...)); err != nil {
			return res, err
		}
	}

	var work []Receivable // rows whose to-dos are synced after the commit
	var paidNow []uuid.UUID
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		// 1. Proposals.
		for _, c := range detectDeposits(own) {
			r := Receivable{Kind: port.KindDeposit, Status: StatusProposed, Source: SourceBookings,
				SourceKey: "deposit:" + c.Booking.ID.String(), Title: c.Booking.Name, Counterparty: c.Booking.Name,
				CounterpartyIBAN: c.IBAN, Currency: c.Booking.Currency, Visibility: scope.Private}
			a := c.Amount
			if a.IsZero() {
				a = c.Booking.Amount.Abs()
			}
			d := civil(c.Booking.BookingDate)
			r.Amount, r.OriginOn = &a, &d
			if c.Booking.Shared {
				r.Visibility = scope.Household // the source is household: the joint account's Kaution
			}
			if r.CounterpartyIBAN != "" && !ibanRe.MatchString(r.CounterpartyIBAN) {
				r.CounterpartyIBAN = ""
			}
			id, created, err := insertReceivable(ctx, tx, sc, r, s.clock.Now())
			if err != nil || !created {
				if err != nil {
					return err
				}
				// An older run proposed the whole transfer: a proposal nobody changed takes the
				// Kaution alone (idempotent; a person's amount or decision stays).
				if !a.Equal(c.Booking.Amount.Abs()) {
					if _, err := tx.Exec(ctx, `UPDATE receivables SET amount = $2::numeric WHERE owner_id = lh_user_id()
						AND source_key = $1 AND status = 'proposed' AND amount = $3::numeric`, r.SourceKey, a.StringFixed(2),
						c.Booking.Amount.Abs().StringFixed(2)); err != nil {
						return err
					}
				}
				continue
			}
			r.ID = id
			if err := setLinks(ctx, tx, sc, id, RoleOrigin, []uuid.UUID{c.Booking.ID}, false,
				func(uuid.UUID) bool { return c.Booking.Shared }, r.Visibility == scope.Household); err != nil {
				return err
			}
			if err := s.publish(ctx, tx, sc, KindUpdated, r, "ingest"); err != nil {
				return err
			}
			res.Proposed++
		}
		for _, e := range trips {
			day := civil(e.Day)
			kind, ok := tripKind(e.Summary)
			if !ok || !day.Before(today) || day.Before(today.AddDate(0, 0, -tripLookback)) {
				continue
			}
			title := []rune(e.Summary)
			if len(title) > 200 {
				title = title[:200]
			}
			r := Receivable{Kind: kind, Status: StatusProposed, Source: SourceCalendar, SourceKey: tripKey(e.Ref, day),
				Title: string(title), Counterparty: tripCarrier(e.Summary), OriginOn: &day, Currency: "EUR",
				Visibility: scope.Private}
			r.ClaimDeadline = claimDeadline(rules, kind, &day, nil, nil)
			id, created, err := insertReceivable(ctx, tx, sc, r, s.clock.Now())
			if err != nil {
				return err
			}
			if created {
				r.ID = id
				if err := s.publish(ctx, tx, sc, KindUpdated, r, "ingest"); err != nil {
					return err
				}
				res.Proposed++
			}
		}

		rows, err := listReceivables(ctx, tx, true, true)
		if err != nil {
			return err
		}
		changed := map[uuid.UUID]bool{}

		// 2. The Kaution's move-out and the dates it implies.
		groups := rentGroups(own)
		for i := range rows {
			r := &rows[i]
			if r.Kind != port.KindDeposit || r.DatesManual || !(r.Expected() || r.Status == StatusProposed) {
				continue
			}
			mo, est, cid := moveOut(*r, contracts, groups, today)
			if r.ContractID == nil && cid != nil {
				r.ContractID, changed[r.ID] = cid, true
			}
			if mo == nil || (sameDay(r.EventOn, mo) && r.EventEstimated == est) {
				continue
			}
			r.EventOn, r.EventEstimated, r.ExpectedBy = mo, est, nil
			if exp, ok := depositExpected(rules, *mo); ok {
				r.ExpectedBy = &exp
			}
			r.ClaimDeadline = claimDeadline(rules, r.Kind, r.OriginOn, r.EventOn, r.ExpectedBy)
			changed[r.ID] = true
			res.Dated++
		}

		// 3. Matching.
		decide := map[uuid.UUID]bool{}
		var mine []Receivable
		for _, r := range rows {
			if decided(r, sc.UserID) {
				decide[r.ID] = true
				mine = append(mine, r)
			}
		}
		taken, err := takenCredits(ctx, tx, sc, decide)
		if err != nil {
			return err
		}
		verdicts := matchAll(matchInput{Receivables: mine, Credits: credits, Taken: taken, Story: story, InStory: inStory})
		isShared := func(t uuid.UUID) bool { return shared[t] }
		for i := range rows {
			r := &rows[i]
			v, ok := verdicts[r.ID]
			if !ok {
				continue
			}
			before := map[uuid.UUID]bool{}
			for _, l := range r.Settling() {
				before[l.TransactionID] = true
			}
			same := len(before) == len(v.Credits)
			for _, c := range v.Credits {
				same = same && before[c]
			}
			if !same {
				if err := setLinks(ctx, tx, sc, r.ID, RoleSettles, v.Credits, false, isShared, r.Visibility == scope.Household); err != nil {
					return err
				}
				changed[r.ID] = true
			}
			if !r.Received.Equal(v.Received) {
				r.Received, changed[r.ID] = v.Received, true
			}
			switch {
			case v.Paid && r.Status != StatusPaid:
				r.Status, r.PaidOn, r.StoryAttached = StatusPaid, v.PaidOn, false
				changed[r.ID] = true
				paidNow = append(paidNow, r.ID)
				res.Settled++
			case v.Paid && !sameDay(r.PaidOn, v.PaidOn):
				r.PaidOn, changed[r.ID] = v.PaidOn, true
			case !v.Paid && r.Status == StatusPaid:
				r.Status, r.PaidOn = StatusOpen, nil
				if r.ClaimedOn != nil {
					r.Status = StatusClaimed
				}
				changed[r.ID] = true
				res.Reopened++
			}
		}

		// 4. Overdue episodes (the to-dos follow after the commit).
		for i := range rows {
			r := &rows[i]
			if r.OwnerID != sc.UserID {
				continue
			}
			if overdueEpisode(r, today) {
				changed[r.ID] = true
			}
			if r.Expected() || r.Status == StatusProposed || changed[r.ID] {
				work = append(work, *r)
			}
		}
		for i := range rows {
			r := rows[i]
			if !changed[r.ID] {
				continue
			}
			if err := saveReceivable(ctx, tx, r); err != nil {
				return err
			}
			kind := KindUpdated
			if r.Status == StatusPaid && containsID(paidNow, r.ID) {
				kind = KindSettled
			}
			if err := s.publish(ctx, tx, sc, kind, r, "ingest"); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return res, err
	}
	locale := "en"
	_ = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		locale, err = userLocale(ctx, tx)
		return err
	})
	for _, r := range work {
		n, err := s.syncTasks(ctx, sc, r, today, locale)
		if err != nil {
			return res, err
		}
		res.Tasks += n
	}
	s.attachStories(ctx, sc, paidNow)
	return res, nil
}

func containsID(ids []uuid.UUID, id uuid.UUID) bool {
	for _, x := range ids {
		if x == id {
			return true
		}
	}
	return false
}

// overdueEpisode starts or ends the overdue episode of r; it reports whether r changed. Each episode
// has its own to-do key (overdue_seq): an expected day moved and passed again opens a new to-do.
func overdueEpisode(r *Receivable, today time.Time) bool {
	if r.Overdue(today) {
		if r.OverdueFor != nil && r.OverdueFor.Equal(*r.ExpectedBy) {
			return false
		}
		r.OverdueSeq++
		d := *r.ExpectedBy
		r.OverdueFor = &d
		return true
	}
	if r.OverdueFor != nil {
		r.OverdueFor = nil
		return true
	}
	return false
}

// claimable kinds get a «claim by» to-do while open: the claim must be filed by a deadline.
func claimable(kind string) bool { return kind == port.KindRailComp || kind == port.KindFlightComp }

func overdueKey(r Receivable) string {
	return "receivables.overdue:" + r.ID.String() + ":" + strconv.Itoa(r.OverdueSeq)
}
func claimKey(r Receivable) string { return "receivables.claim:" + r.ID.String() }
func tripTaskKey(r Receivable) string {
	return "receivables.trip:" + r.ID.String()
}

// syncTasks opens the to-dos r needs and closes those it no longer does; it returns how many it
// opened.
func (s *Service) syncTasks(ctx context.Context, sc scope.Scope, r Receivable, today time.Time, locale string) (int, error) {
	if s.tasks == nil {
		return 0, nil
	}
	n := 0
	vis := r.Visibility
	create := func(key string, due *time.Time, title, notes string) error {
		_, created, err := s.tasks.CreateTask(ctx, sc, tasksport.NewTask{Title: title, Notes: notes, Due: due,
			SourceKind: SubjectReceivable, SourceID: r.ID, DedupeKey: key, Visibility: vis})
		if created {
			n++
		}
		return err
	}
	if r.OverdueFor != nil && r.Overdue(today) {
		t, notes := overdueText(r, locale)
		if err := create(overdueKey(r), &today, t, notes); err != nil {
			return n, err
		}
	}
	if r.Status == StatusOpen && claimable(r.Kind) && r.ClaimDeadline != nil {
		t, notes := claimText(r, locale)
		if err := create(claimKey(r), r.ClaimDeadline, t, notes); err != nil {
			return n, err
		}
	}
	if r.Status == StatusProposed && r.Source == SourceCalendar && r.ClaimDeadline != nil {
		t, notes := tripText(r, locale)
		if err := create(tripTaskKey(r), r.ClaimDeadline, t, notes); err != nil {
			return n, err
		}
	}
	s.closeTasks(ctx, sc, r)
	return n, nil
}

// closeTasks closes the to-dos r's state no longer needs (best effort: a failure is logged, the
// next run tries again).
func (s *Service) closeTasks(ctx context.Context, sc scope.Scope, r Receivable) {
	var keys []string
	if r.Status != StatusProposed && r.Source == SourceCalendar {
		keys = append(keys, tripTaskKey(r))
	}
	if r.Status != StatusOpen && claimable(r.Kind) {
		keys = append(keys, claimKey(r))
	}
	if r.OverdueSeq > 0 && (r.OverdueFor == nil || !r.Expected()) {
		keys = append(keys, overdueKey(r))
	}
	if r.OverdueSeq > 1 {
		prev := r
		prev.OverdueSeq--
		keys = append(keys, overdueKey(prev))
	}
	s.closeKeys(ctx, sc, keys)
}

// closeAll closes every to-do r may have (it was deleted or dismissed).
func (s *Service) closeAll(ctx context.Context, sc scope.Scope, r Receivable) {
	keys := []string{tripTaskKey(r), claimKey(r)}
	for seq := max(r.OverdueSeq-1, 1); seq <= r.OverdueSeq; seq++ {
		x := r
		x.OverdueSeq = seq
		keys = append(keys, overdueKey(x))
	}
	s.closeKeys(ctx, sc, keys)
}

func (s *Service) closeKeys(ctx context.Context, sc scope.Scope, keys []string) {
	if s.tasks == nil {
		return
	}
	for _, k := range keys {
		if _, err := s.tasks.CloseTask(ctx, sc, k); err != nil {
			s.logger.WarnContext(ctx, "receivables: closing a to-do failed", "err", err)
		}
	}
}

// storyRole is the finance story link a settlement of kind makes (none: not a story of bookings).
func storyRole(kind string) string {
	switch kind {
	case port.KindLoanToPerson, port.KindDeposit:
		return "returned_to"
	case port.KindReimbursement:
		return "reimbursed_by"
	}
	return ""
}

// attachStories attaches each paid receivable's credits to the story of its outgoing booking, once.
func (s *Service) attachStories(ctx context.Context, sc scope.Scope, ids []uuid.UUID) {
	if s.stories == nil || len(ids) == 0 {
		return
	}
	for _, id := range ids {
		var r Receivable
		if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
			var err error
			r, err = getReceivable(ctx, tx, id, false)
			return err
		}); err != nil {
			continue
		}
		origin := r.OriginTx()
		role := storyRole(r.Kind)
		if r.Status != StatusPaid || r.StoryAttached || r.OwnerID != sc.UserID {
			continue
		}
		if origin != uuid.Nil && role != "" {
			for _, l := range r.Settling() {
				if err := s.stories.Attach(ctx, sc, origin, l.TransactionID, role); err != nil {
					s.logger.InfoContext(ctx, "receivables: story not attached", "err", err)
				}
			}
		}
		if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `UPDATE receivables SET story_attached = true WHERE id = $1 AND owner_id = lh_user_id()`, id)
			return err
		}); err != nil {
			s.logger.WarnContext(ctx, "receivables: marking the story attachment failed", "err", err)
		}
	}
}
