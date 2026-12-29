package receivables

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/rentlaw"
	"github.com/siriusfreak/lifeholder/internal/receivables/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Service holds the use cases.
type Service struct {
	db        ModuleDB
	publisher events.Publisher
	jobs      JobClient
	bookings  finport.Bookings
	calendar  CalendarSource
	contracts Contracts
	stories   Stories
	tasks     Tasks
	regions   region.Resolver               // nil: the installation default
	rent      regimes.Resolver[rentlaw.Law] // nil: no Kaution review period
	clock     clock.Clock
	loc       *time.Location
	logger    *slog.Logger
}

var (
	_ port.Reader   = (*Service)(nil)
	_ port.Proposer = (*Service)(nil)
)

// today is the household day as a UTC date.
func (s *Service) today() time.Time { return civil(s.clock.Now().In(s.loc)) }

// bookingLookback is how far back bookings are read: a Kaution comes back years after it was paid.
const bookingLookback = 5

// lookbackStart is the first day bookings are read from: bookingLookback years back, or earlier
// when a receivable started earlier (from the day before its since: its outgoing booking and every
// credit that may settle it), so an old settlement never falls out of the window and reopens it.
func (s *Service) lookbackStart(from ...time.Time) time.Time {
	start := s.today().AddDate(-bookingLookback, 0, 0)
	for _, d := range from {
		if !d.IsZero() && d.Before(start) {
			start = civil(d)
		}
	}
	return start
}

// lookFrom is the first booking day that matters for r (see lookbackStart).
func (r Receivable) lookFrom() time.Time { return r.since().AddDate(0, 0, -1) }

func (s *Service) visibleBookings(ctx context.Context, sc scope.Scope, from ...time.Time) ([]finport.Booking, error) {
	if s.bookings == nil {
		return nil, nil
	}
	return s.bookings.Bookings(ctx, sc, finport.BookingFilter{Since: s.lookbackStart(from...)})
}

func (s *Service) publish(ctx context.Context, tx pgx.Tx, sc scope.Scope, kind string, r Receivable, origin string) error {
	vis := r.Visibility
	if vis == "" {
		vis = scope.Private
	}
	payload, err := json.Marshal(map[string]string{"status": r.Status})
	if err != nil {
		return err
	}
	return s.publisher.Publish(ctx, tx, events.Event{Kind: kind, SubjectKind: SubjectReceivable, SubjectID: r.ID,
		OwnerID: sc.UserID, HouseholdID: sc.HouseholdID, Visibility: vis, Payload: payload, Origin: origin})
}

// ---- reading ----

// ListScope narrows the list like the other modules: own, shared, everything visible.
type ListScope string

// List scopes.
const (
	ListMine      ListScope = "mine"
	ListHousehold ListScope = "household"
	ListAll       ListScope = "all"
)

// StatusGroup narrows the list by status.
type StatusGroup string

// Status groups.
const (
	GroupActive StatusGroup = "active" // proposed, open, claimed
	GroupClosed StatusGroup = "closed" // paid, written off
	GroupAll    StatusGroup = "all"    // everything but dismissed proposals
)

// ListFilter narrows List.
type ListFilter struct {
	Scope  ListScope
	Status StatusGroup
}

// Summary counts what the list shows (EUR only in the sums).
type Summary struct {
	// Outstanding sums what is still expected (open and claimed, known amounts).
	Outstanding  decimal.Decimal
	Expected     int
	UnknownCount int
	Overdue      int
	Proposed     int
	// ClaimSoon counts open claims whose deadline is within 30 days.
	ClaimSoon int
}

// List is the page's answer.
type List struct {
	Items   []Receivable
	Summary Summary
}

const claimSoonDays = 30

func keep(ls ListScope, viewer uuid.UUID, r Receivable) bool {
	switch ls {
	case ListMine:
		return r.OwnerID == viewer
	case ListHousehold:
		return r.Visibility == scope.Household
	}
	return true
}

func inGroup(g StatusGroup, status string) bool {
	switch g {
	case GroupActive:
		return status == StatusProposed || status == StatusOpen || status == StatusClaimed
	case GroupClosed:
		return status == StatusPaid || status == StatusWrittenOff
	}
	return status != StatusDismissed
}

// List reads the receivables the caller sees with the bookings behind them.
func (s *Service) List(ctx context.Context, sc scope.Scope, f ListFilter) (List, error) {
	if f.Scope == "" {
		f.Scope = ListAll
	}
	if f.Status == "" {
		f.Status = GroupActive
	}
	if (f.Scope != ListMine && f.Scope != ListHousehold && f.Scope != ListAll) ||
		(f.Status != GroupActive && f.Status != GroupClosed && f.Status != GroupAll) {
		return List{}, fmt.Errorf("%w: scope or status", ErrInvalid)
	}
	var all []Receivable
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		all, err = listReceivables(ctx, tx, false, false)
		return err
	}); err != nil {
		return List{}, err
	}
	today := s.today()
	out := List{Items: []Receivable{}}
	needBookings := false
	for _, r := range all {
		if !keep(f.Scope, sc.UserID, r) {
			continue
		}
		if r.Status == StatusProposed {
			out.Summary.Proposed++
		}
		if r.Expected() {
			out.Summary.Expected++
			if o := r.Outstanding(); o != nil && r.Currency == "EUR" {
				out.Summary.Outstanding = out.Summary.Outstanding.Add(*o)
			} else if o == nil {
				out.Summary.UnknownCount++
			}
			if r.Overdue(today) {
				out.Summary.Overdue++
			}
			if r.Status == StatusOpen && r.ClaimDeadline != nil && claimable(r.Kind) && !r.ClaimDeadline.Before(today) &&
				!r.ClaimDeadline.After(today.AddDate(0, 0, claimSoonDays)) {
				out.Summary.ClaimSoon++
			}
		}
		if !inGroup(f.Status, r.Status) {
			continue
		}
		needBookings = needBookings || len(r.Links) > 0
		out.Items = append(out.Items, r)
	}
	if needBookings {
		var from []time.Time
		for _, r := range out.Items {
			from = append(from, r.lookFrom())
		}
		bs, err := s.visibleBookings(ctx, sc, from...)
		if err != nil {
			return List{}, err
		}
		byID := make(map[uuid.UUID]finport.Booking, len(bs))
		for _, b := range bs {
			byID[b.ID] = b
		}
		for i := range out.Items {
			fillLinks(out.Items[i].Links, byID)
		}
	}
	slices.SortStableFunc(out.Items, func(a, b Receivable) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), cmpDate(a.ExpectedBy, b.ExpectedBy), b.CreatedAt.Compare(a.CreatedAt))
	})
	return out, nil
}

// rank orders the list: proposals, then what is expected, then the closed ones.
func rank(r Receivable) int {
	switch r.Status {
	case StatusProposed:
		return 0
	case StatusOpen, StatusClaimed:
		return 1
	}
	return 2
}

func cmpDate(a, b *time.Time) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return 1
	case b == nil:
		return -1
	}
	return a.Compare(*b)
}

func fillLinks(ls []Link, byID map[uuid.UUID]finport.Booking) {
	for i, l := range ls {
		if b, ok := byID[l.TransactionID]; ok {
			ls[i].Seen, ls[i].Date, ls[i].Amount, ls[i].Currency = true, civil(b.BookingDate), b.Amount, b.Currency
			ls[i].Name, ls[i].AccountName = b.Name, b.AccountName
		}
	}
}

// Get reads one receivable the caller sees.
func (s *Service) Get(ctx context.Context, sc scope.Scope, id uuid.UUID) (Receivable, error) {
	var r Receivable
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		r, err = getReceivable(ctx, tx, id, false)
		return err
	})
	if err != nil || len(r.Links) == 0 {
		return r, err
	}
	bs, err := s.visibleBookings(ctx, sc, r.lookFrom())
	if err != nil {
		return r, err
	}
	byID := map[uuid.UUID]finport.Booking{}
	for _, b := range bs {
		byID[b.ID] = b
	}
	fillLinks(r.Links, byID)
	return r, nil
}

// OpenReceivables implements port.Reader: the expected receivables the caller sees.
func (s *Service) OpenReceivables(ctx context.Context, sc scope.Scope) ([]port.Receivable, error) {
	var all []Receivable
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		all, err = listReceivables(ctx, tx, false, false)
		return err
	}); err != nil {
		return nil, err
	}
	var out []port.Receivable
	for _, r := range all {
		if !r.Expected() {
			continue
		}
		out = append(out, port.Receivable{ID: r.ID, OwnerID: r.OwnerID, Kind: r.Kind, Status: r.Status, Title: r.Title,
			Counterparty: r.Counterparty, Amount: r.Amount, Received: r.Received, Outstanding: r.Outstanding(),
			Currency: r.Currency, ExpectedBy: r.ExpectedBy, ClaimDeadline: r.ClaimDeadline, OriginOn: r.OriginOn,
			Shared: r.Visibility == scope.Household})
	}
	return out, nil
}

// ---- writing ----

// Input is a receivable as the owner enters or edits it.
type Input struct {
	Kind             string
	Title            string
	Counterparty     string
	CounterpartyIBAN string
	Reference        string
	Note             string
	Amount           *decimal.Decimal
	OriginOn         *time.Time
	EventOn          *time.Time
	ExpectedBy       *time.Time
	// ClaimDeadline nil: the default of the kind (legal.go).
	ClaimDeadline *time.Time
	Shared        bool
	// OriginTx is the outgoing booking (the loan, the Kaution, the purchase); nil: none.
	OriginTx *uuid.UUID
}

var ibanRe = regexp.MustCompile(`^[A-Z]{2}[0-9A-Z]{13,32}$`)

var maxAmount = decimal.NewFromInt(10_000_000)

func (in *Input) normalize() error {
	in.Title, in.Counterparty = strings.TrimSpace(in.Title), strings.TrimSpace(in.Counterparty)
	in.Reference, in.Note = strings.TrimSpace(in.Reference), strings.TrimSpace(in.Note)
	in.CounterpartyIBAN = normIBAN(in.CounterpartyIBAN)
	switch {
	case !validKind(in.Kind):
		return fmt.Errorf("%w: kind", ErrInvalid)
	case utf8.RuneCountInString(in.Title) > 200 || utf8.RuneCountInString(in.Counterparty) > 200:
		return fmt.Errorf("%w: title or counterparty too long", ErrInvalid)
	case utf8.RuneCountInString(in.Reference) > 80 || utf8.RuneCountInString(in.Note) > 1000:
		return fmt.Errorf("%w: reference or note too long", ErrInvalid)
	case in.CounterpartyIBAN != "" && !ibanRe.MatchString(in.CounterpartyIBAN):
		return fmt.Errorf("%w: iban", ErrInvalid)
	case in.Amount != nil && (!in.Amount.IsPositive() || in.Amount.GreaterThan(maxAmount)):
		return fmt.Errorf("%w: amount", ErrInvalid)
	}
	for _, d := range []**time.Time{&in.OriginOn, &in.EventOn, &in.ExpectedBy, &in.ClaimDeadline} {
		*d = civilPtr(*d)
		if *d != nil && ((*d).Year() < 2000 || (*d).Year() > 2100) {
			return fmt.Errorf("%w: date", ErrInvalid)
		}
	}
	if in.Amount != nil {
		a := in.Amount.Round(2)
		in.Amount = &a
	}
	if in.ExpectedBy != nil && in.OriginOn != nil && in.ExpectedBy.Before(*in.OriginOn) {
		return fmt.Errorf("%w: expected before the money went out", ErrInvalid)
	}
	return nil
}

// findBooking looks the booking up among those the caller sees.
func (s *Service) findBooking(ctx context.Context, sc scope.Scope, id uuid.UUID) (finport.Booking, error) {
	bs, err := s.visibleBookings(ctx, sc)
	if err != nil {
		return finport.Booking{}, err
	}
	for _, b := range bs {
		if b.ID == id {
			return b, nil
		}
	}
	return finport.Booking{}, fmt.Errorf("%w: booking", ErrInvalid)
}

// apply copies the input onto r, filling what the outgoing booking and the kind imply (the dates by
// the household's deadline rules).
func apply(rules legal, r *Receivable, in Input, origin *finport.Booking) {
	r.Kind, r.Title, r.Counterparty, r.CounterpartyIBAN = in.Kind, in.Title, in.Counterparty, in.CounterpartyIBAN
	r.Reference, r.Note, r.Amount = in.Reference, in.Note, in.Amount
	r.OriginOn, r.EventOn, r.ExpectedBy = in.OriginOn, in.EventOn, in.ExpectedBy
	if origin != nil {
		if r.OriginOn == nil {
			d := civil(origin.BookingDate)
			r.OriginOn = &d
		}
		if r.Counterparty == "" {
			r.Counterparty = origin.Name
		}
		if r.CounterpartyIBAN == "" {
			r.CounterpartyIBAN = normIBAN(origin.CounterpartyIBAN)
		}
		if r.Amount == nil && origin.Amount.IsNegative() {
			a := origin.Amount.Abs()
			r.Amount = &a
		}
		if origin.Currency != "" {
			r.Currency = origin.Currency
		}
	}
	if r.Title == "" {
		r.Title = r.Counterparty
	}
	r.Visibility = scope.Private
	if in.Shared {
		r.Visibility = scope.Household
	}
	if r.Kind == port.KindDeposit && r.ExpectedBy == nil && r.EventOn != nil {
		if d, ok := depositExpected(rules, *r.EventOn); ok {
			r.ExpectedBy = &d
		}
	}
	r.ClaimDeadline = in.ClaimDeadline
	if r.ClaimDeadline == nil {
		r.ClaimDeadline = claimDeadline(rules, r.Kind, r.OriginOn, r.EventOn, r.ExpectedBy)
	}
}

// Create records a receivable by hand.
func (s *Service) Create(ctx context.Context, sc scope.Scope, in Input) (Receivable, error) {
	if err := in.normalize(); err != nil {
		return Receivable{}, err
	}
	var origin *finport.Booking
	if in.OriginTx != nil {
		b, err := s.findBooking(ctx, sc, *in.OriginTx)
		if err != nil {
			return Receivable{}, err
		}
		origin = &b
	}
	r := Receivable{Status: StatusOpen, Source: SourceManual, Currency: "EUR"}
	apply(s.rules(ctx, sc), &r, in, origin)
	r.DatesManual = in.EventOn != nil || in.ExpectedBy != nil
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		id, _, err := insertReceivable(ctx, tx, sc, r, s.clock.Now())
		if err != nil {
			return err
		}
		r.ID = id
		if origin != nil {
			if err := setLinks(ctx, tx, sc, id, RoleOrigin, []uuid.UUID{origin.ID}, true, func(uuid.UUID) bool { return origin.Shared },
				r.Visibility == scope.Household); err != nil {
				return err
			}
		}
		if err := s.publish(ctx, tx, sc, KindUpdated, r, "user"); err != nil {
			return err
		}
		return queueCheck(ctx, s.jobs, tx, sc, nil)
	})
	if err != nil {
		return Receivable{}, err
	}
	return s.Get(ctx, sc, r.ID)
}

// Update edits the caller's own receivable.
func (s *Service) Update(ctx context.Context, sc scope.Scope, id uuid.UUID, in Input) (Receivable, error) {
	if err := in.normalize(); err != nil {
		return Receivable{}, err
	}
	var origin *finport.Booking
	var shared map[uuid.UUID]bool
	var prev Receivable
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		prev, err = ownReceivable(ctx, tx, sc, id)
		return err
	}); err != nil {
		return Receivable{}, err
	}
	from := []time.Time{prev.lookFrom()}
	if in.OriginOn != nil {
		from = append(from, *in.OriginOn)
	}
	bs, err := s.visibleBookings(ctx, sc, from...)
	if err != nil {
		return Receivable{}, err
	}
	shared = map[uuid.UUID]bool{}
	for i, b := range bs {
		shared[b.ID] = b.Shared
		if in.OriginTx != nil && b.ID == *in.OriginTx {
			origin = &bs[i]
		}
	}
	if in.OriginTx != nil && origin == nil {
		return Receivable{}, fmt.Errorf("%w: booking", ErrInvalid)
	}
	rules := s.rules(ctx, sc)
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		r, err := ownReceivable(ctx, tx, sc, id)
		if err != nil {
			return err
		}
		datesChanged := !sameDay(r.EventOn, in.EventOn) || !sameDay(r.ExpectedBy, in.ExpectedBy)
		// The form sends the stored claim deadline back: a deadline set by hand or by the proposing
		// module stays; one that was only the kind's default follows the new dates and kind.
		if in.ClaimDeadline != nil && sameDay(in.ClaimDeadline, r.ClaimDeadline) &&
			sameDay(r.ClaimDeadline, claimDeadline(rules, r.Kind, r.OriginOn, r.EventOn, r.ExpectedBy)) {
			in.ClaimDeadline = nil
		}
		apply(rules, &r, in, origin)
		if datesChanged {
			r.DatesManual, r.EventEstimated = true, false
		}
		if err := saveReceivable(ctx, tx, r); err != nil {
			return err
		}
		var origins []uuid.UUID
		if origin != nil {
			origins = []uuid.UUID{origin.ID}
		}
		recShared := r.Visibility == scope.Household
		isShared := func(t uuid.UUID) bool { return shared[t] }
		if err := setLinks(ctx, tx, sc, id, RoleOrigin, origins, true, isShared, recShared); err != nil {
			return err
		}
		if err := relinkVisibility(ctx, tx, id, recShared, isShared); err != nil {
			return err
		}
		if err := s.publish(ctx, tx, sc, KindUpdated, r, "user"); err != nil {
			return err
		}
		return queueCheck(ctx, s.jobs, tx, sc, nil)
	})
	if err != nil {
		return Receivable{}, err
	}
	return s.Get(ctx, sc, id)
}

func sameDay(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return civil(*a).Equal(civil(*b))
}

// Status actions.
const (
	ActionConfirm  = "confirm"   // a proposal becomes a receivable
	ActionDismiss  = "dismiss"   // a proposal (or an open one) is dropped; it stays as a tombstone
	ActionClaim    = "claim"     // the claim was filed (on)
	ActionUnclaim  = "unclaim"   // back to open
	ActionPaid     = "paid"      // the money came outside the connected accounts (on)
	ActionWriteOff = "write_off" // it will not come
	ActionReopen   = "reopen"    // paid, written off or dismissed back to expected
)

// SetStatus moves the caller's own receivable through its life.
func (s *Service) SetStatus(ctx context.Context, sc scope.Scope, id uuid.UUID, action string, on *time.Time) (Receivable, error) {
	today := s.today()
	day := today
	if on != nil {
		day = civil(*on)
	}
	var closed Receivable
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		r, err := ownReceivable(ctx, tx, sc, id)
		if err != nil {
			return err
		}
		kind := KindUpdated
		switch {
		case action == ActionConfirm && r.Status == StatusProposed:
			r.Status = StatusOpen
		case action == ActionDismiss && (r.Status == StatusProposed || r.Status == StatusOpen):
			r.Status = StatusDismissed
		case action == ActionClaim && r.Status == StatusOpen:
			r.Status, r.ClaimedOn = StatusClaimed, &day
		case action == ActionUnclaim && r.Status == StatusClaimed:
			r.Status, r.ClaimedOn = StatusOpen, nil
		case action == ActionPaid && r.Expected():
			r.Status, r.PaidOn, r.SettleManual = StatusPaid, &day, true
			if r.Amount != nil {
				r.Received = decimal.Max(r.Received, *r.Amount)
			}
			kind = KindSettled
		case action == ActionWriteOff && r.Expected():
			r.Status = StatusWrittenOff
		case action == ActionReopen && (r.Status == StatusPaid || r.Status == StatusWrittenOff || r.Status == StatusDismissed):
			r.Status, r.PaidOn, r.SettleManual, r.OverdueFor = StatusOpen, nil, false, nil
			if r.ClaimedOn != nil {
				r.Status = StatusClaimed
			}
			if _, err := tx.Exec(ctx, `DELETE FROM evidence_links WHERE owner_id = lh_user_id() AND from_kind = 'receivable'
				AND from_id = $1 AND role = 'settles'`, id); err != nil {
				return err
			}
			r.Received = decimal.Zero
		default:
			return fmt.Errorf("%w: %s from %s", ErrInvalid, action, r.Status)
		}
		if err := saveReceivable(ctx, tx, r); err != nil {
			return err
		}
		closed = r
		if err := s.publish(ctx, tx, sc, kind, r, "user"); err != nil {
			return err
		}
		return queueCheck(ctx, s.jobs, tx, sc, nil)
	})
	if err != nil {
		return Receivable{}, err
	}
	if closed.Expected() {
		s.closeTasks(ctx, sc, closed)
	} else {
		s.closeAll(ctx, sc, closed)
	}
	return s.Get(ctx, sc, id)
}

// Delete removes a receivable entered by hand; one the bank data, the calendar or a module proposed
// stays as a dismissed tombstone so it is never proposed again.
func (s *Service) Delete(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	var r Receivable
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if r, err = ownReceivable(ctx, tx, sc, id); err != nil {
			return err
		}
		if err := deleteLinks(ctx, tx, id); err != nil {
			return err
		}
		if r.Source == SourceManual {
			if _, err := tx.Exec(ctx, `DELETE FROM receivables WHERE id = $1`, id); err != nil {
				return err
			}
		} else {
			r.Status, r.PaidOn, r.Received, r.SettleManual = StatusDismissed, nil, decimal.Zero, false
			if err := saveReceivable(ctx, tx, r); err != nil {
				return err
			}
		}
		return s.publish(ctx, tx, sc, KindUpdated, r, "user")
	})
	if err != nil {
		return err
	}
	s.closeAll(ctx, sc, r)
	return nil
}

// Candidates lists the credits the owner may pick to settle the receivable.
func (s *Service) Candidates(ctx context.Context, sc scope.Scope, id uuid.UUID) ([]Candidate, error) {
	var r Receivable
	var taken map[uuid.UUID]bool
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if r, err = getReceivable(ctx, tx, id, false); err != nil {
			return err
		}
		if r.OwnerID != sc.UserID {
			return ErrForbidden
		}
		taken, err = takenCredits(ctx, tx, sc, map[uuid.UUID]bool{id: true})
		return err
	})
	if err != nil {
		return nil, err
	}
	for _, l := range r.Settling() {
		delete(taken, l.TransactionID)
	}
	bs, err := s.visibleBookings(ctx, sc, r.lookFrom())
	if err != nil {
		return nil, err
	}
	story, err := s.storyCredits(ctx, sc, r)
	if err != nil {
		return nil, err
	}
	return candidates(r, bs, taken, story), nil
}

func (s *Service) storyCredits(ctx context.Context, sc scope.Scope, r Receivable) ([]uuid.UUID, error) {
	o := r.OriginTx()
	if s.stories == nil || o == uuid.Nil {
		return nil, nil
	}
	return s.stories.StoryCredits(ctx, sc, o)
}

// Settle marks the receivable paid by the credits the owner picked (manual links the run keeps).
func (s *Service) Settle(ctx context.Context, sc scope.Scope, id uuid.UUID, txIDs []uuid.UUID) (Receivable, error) {
	if len(txIDs) == 0 || len(txIDs) > 20 {
		return Receivable{}, fmt.Errorf("%w: transactions", ErrInvalid)
	}
	var prev Receivable
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		prev, err = ownReceivable(ctx, tx, sc, id)
		return err
	}); err != nil {
		return Receivable{}, err
	}
	bs, err := s.visibleBookings(ctx, sc, prev.lookFrom())
	if err != nil {
		return Receivable{}, err
	}
	byID := map[uuid.UUID]finport.Booking{}
	for _, b := range bs {
		byID[b.ID] = b
	}
	var picked []finport.Booking
	seen := map[uuid.UUID]bool{}
	for _, t := range txIDs {
		if seen[t] {
			continue
		}
		seen[t] = true
		b, ok := byID[t]
		if !ok || !b.Amount.IsPositive() {
			return Receivable{}, fmt.Errorf("%w: not a visible credit", ErrInvalid)
		}
		picked = append(picked, b)
	}
	var r Receivable
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if r, err = ownReceivable(ctx, tx, sc, id); err != nil {
			return err
		}
		if r.Status == StatusProposed || r.Status == StatusDismissed {
			return fmt.Errorf("%w: confirm it first", ErrInvalid)
		}
		taken, err := takenCredits(ctx, tx, sc, map[uuid.UUID]bool{id: true})
		if err != nil {
			return err
		}
		own := map[uuid.UUID]bool{}
		for _, l := range r.Settling() {
			own[l.TransactionID] = true
		}
		ids := make([]uuid.UUID, 0, len(picked))
		r.Received = decimal.Zero
		var last time.Time
		for _, b := range picked {
			if taken[b.ID] && !own[b.ID] {
				return fmt.Errorf("%w: the credit settles another receivable", ErrInvalid)
			}
			ids = append(ids, b.ID)
			r.Received = r.Received.Add(b.Amount)
			if b.BookingDate.After(last) {
				last = civil(b.BookingDate)
			}
		}
		if err := setLinks(ctx, tx, sc, id, RoleSettles, ids, true, func(t uuid.UUID) bool { return byID[t].Shared },
			r.Visibility == scope.Household); err != nil {
			return err
		}
		r.Status, r.PaidOn, r.SettleManual, r.StoryAttached = StatusPaid, &last, true, false
		if err := saveReceivable(ctx, tx, r); err != nil {
			return err
		}
		return s.publish(ctx, tx, sc, KindSettled, r, "user")
	})
	if err != nil {
		return Receivable{}, err
	}
	s.closeAll(ctx, sc, r)
	s.attachStories(ctx, sc, []uuid.UUID{id})
	return s.Get(ctx, sc, id)
}

// Unsettle drops the owner's settlement: the run matches the receivable again.
func (s *Service) Unsettle(ctx context.Context, sc scope.Scope, id uuid.UUID) (Receivable, error) {
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		r, err := ownReceivable(ctx, tx, sc, id)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM evidence_links WHERE owner_id = lh_user_id() AND from_kind = 'receivable'
			AND from_id = $1 AND role = 'settles'`, id); err != nil {
			return err
		}
		if r.Status == StatusPaid {
			r.Status = StatusOpen
			if r.ClaimedOn != nil {
				r.Status = StatusClaimed
			}
		}
		r.PaidOn, r.SettleManual, r.Received = nil, false, decimal.Zero
		if err := saveReceivable(ctx, tx, r); err != nil {
			return err
		}
		if err := s.publish(ctx, tx, sc, KindUpdated, r, "user"); err != nil {
			return err
		}
		return queueCheck(ctx, s.jobs, tx, sc, nil)
	})
	if err != nil {
		return Receivable{}, err
	}
	return s.Get(ctx, sc, id)
}

// originLookback: the outgoing booking of a new receivable is from the last ~13 months.
const originLookback = 400

// OriginCandidates lists the caller's visible debits a new receivable may start from (newest first).
func (s *Service) OriginCandidates(ctx context.Context, sc scope.Scope) ([]finport.Booking, error) {
	bs, err := s.visibleBookings(ctx, sc)
	if err != nil {
		return nil, err
	}
	since := s.today().AddDate(0, 0, -originLookback)
	var out []finport.Booking
	for _, b := range bs {
		if b.Amount.IsNegative() && !b.IsTransfer && !b.BookingDate.Before(since) && b.Amount.Abs().GreaterThanOrEqual(decimal.NewFromInt(5)) {
			out = append(out, b)
		}
	}
	slices.SortFunc(out, func(a, b finport.Booking) int { return b.BookingDate.Compare(a.BookingDate) })
	if len(out) > 300 {
		out = out[:300]
	}
	return out, nil
}

// ProposeReceivable implements port.Proposer: another module proposes a receivable for the caller.
func (s *Service) ProposeReceivable(ctx context.Context, sc scope.Scope, n port.NewReceivable) (uuid.UUID, bool, error) {
	in := Input{Kind: n.Kind, Title: n.Title, Counterparty: n.Counterparty, CounterpartyIBAN: n.CounterpartyIBAN,
		Reference: n.Reference, Amount: n.Amount, ExpectedBy: n.ExpectedBy, ClaimDeadline: n.ClaimDeadline,
		Shared: n.Visibility == scope.Household}
	if err := in.normalize(); err != nil {
		return uuid.Nil, false, err
	}
	if n.SourceKey == "" || len(n.SourceKey) > 120 {
		return uuid.Nil, false, fmt.Errorf("%w: source key", ErrInvalid)
	}
	r := Receivable{Status: StatusProposed, Source: SourceModule, SourceKey: "module:" + n.SourceKey, Currency: "EUR"}
	apply(s.rules(ctx, sc), &r, in, nil)
	if len(r.SourceKey) > 120 {
		r.SourceKey = r.SourceKey[:120]
	}
	var id uuid.UUID
	var created bool
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if id, created, err = insertReceivable(ctx, tx, sc, r, s.clock.Now()); err != nil || !created {
			return err
		}
		r.ID = id
		return s.publish(ctx, tx, sc, KindUpdated, r, "ingest")
	})
	return id, created, err
}

// RequestCheck queues the caller's run now («check now»).
func (s *Service) RequestCheck(ctx context.Context, sc scope.Scope) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error { return queueCheck(ctx, s.jobs, tx, sc, nil) })
}

// ReceivableStatuses implements port.StatusReader: the status of the receivables proposed with these source
// keys that the caller sees.
func (s *Service) ReceivableStatuses(ctx context.Context, sc scope.Scope, keys []string) (map[string]string, error) {
	out := map[string]string{}
	if len(keys) == 0 {
		return out, nil
	}
	full := make([]string, len(keys))
	for i, k := range keys {
		full[i] = "module:" + k
		if len(full[i]) > 120 {
			full[i] = full[i][:120]
		}
	}
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT source_key, status FROM receivables WHERE source_key = ANY($1)`, full)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var k, st string
			if err := rows.Scan(&k, &st); err != nil {
				return err
			}
			out[strings.TrimPrefix(k, "module:")] = st
		}
		return rows.Err()
	})
	return out, err
}

var _ port.StatusReader = (*Service)(nil)
