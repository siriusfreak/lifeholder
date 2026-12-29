package server

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/internal/calendar"
	"github.com/siriusfreak/lifeholder/internal/finance"
	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/rentlaw"
	"github.com/siriusfreak/lifeholder/internal/receivables"
	"github.com/siriusfreak/lifeholder/internal/subscriptions"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// wireReceivables builds the receivables module («Нам должны», §9.28):
//   - bookings: finance/port.Bookings (matching inflows, Kaution proposals);
//   - fin: finance stories (receivablesStories), which a settlement joins instead of a chain of its own;
//   - purchases: finance's booking register with story membership (a credit explained in another
//     story never settles a receivable);
//   - subs: the contracts register's rent contracts (receivablesContracts: the move-out);
//   - cal: the person's calendar (receivablesCalendar: train and flight trips);
//   - tasks: to-dos (tasks/port Creator + Closer), so notify and the ICS feeds pick them up.
//
// Its component registers Module.EventHandler() with the dispatcher and hands Module.Service()
// (receivables/port.Reader) to the forecast.
func wireReceivables(d wireDeps, bookings finport.Bookings, fin *finance.Service, purchases finport.TaxPurchases,
	subs *subscriptions.Service,
	cal *calendar.Service, tasks receivables.Tasks) (*receivables.Module, error) {
	deps := receivables.Deps{DB: d.Pools.ForModule(), Publisher: d.Publisher, Jobs: d.Jobs, Bookings: bookings,
		Tasks: tasks, Clock: clockFunc(d.Now), Location: d.Loc, Logger: d.Logger, Regions: d.Regions,
		RentLaw: regimes.FromPacks[rentlaw.Law](d.Packs)}
	if fin != nil {
		deps.Stories = receivablesStories{fin: fin, register: purchases}
	}
	if subs != nil {
		deps.Contracts = receivablesContracts{subs: subs}
	}
	if cal != nil {
		deps.Calendar = receivablesCalendar{cal: cal}
	}
	return receivables.New(deps)
}

// receivablesCalendar is receivables.CalendarSource over the calendar module (the caller's own events).
type receivablesCalendar struct{ cal *calendar.Service }

func (a receivablesCalendar) CalendarEvents(ctx context.Context, s scope.Scope, from, to time.Time) ([]receivables.CalendarEvent, error) {
	evs, err := a.cal.Events(ctx, s, from, to)
	if err != nil {
		return nil, err
	}
	out := make([]receivables.CalendarEvent, 0, len(evs))
	for _, e := range evs {
		if e.Status == "cancelled" {
			continue
		}
		out = append(out, receivables.CalendarEvent{Ref: e.ID, Summary: e.Summary, Day: e.StartDate})
	}
	return out, nil
}

// receivablesContracts lists the rent contracts of the contracts register the caller sees (read
// only: contracts owns the Mietvertrag). The tenancy ends on the Kündigung's effective day, else the
// day the contract was cancelled.
type receivablesContracts struct{ subs *subscriptions.Service }

func (a receivablesContracts) RentContracts(ctx context.Context, s scope.Scope) ([]receivables.RentContract, error) {
	l, err := a.subs.Contracts(ctx, s, subscriptions.ContractFilter{Scope: subscriptions.ListAll, Category: "rent"})
	if err != nil {
		return nil, err
	}
	out := make([]receivables.RentContract, 0, len(l.Items))
	for _, x := range l.Items {
		c := receivables.RentContract{ID: x.ID, Name: x.Display, Merchant: x.Merchant, Shared: x.Visibility == scope.Household}
		if c.Name == "" {
			c.Name = x.Name
		}
		switch {
		case x.CancelEffective != nil:
			c.Ends = x.CancelEffective
		case x.CancelledOn != nil:
			c.Ends = x.CancelledOn
		}
		out = append(out, c)
	}
	return out, nil
}

// receivablesStories is receivables.Stories over finance's stories (§9.17).
type receivablesStories struct {
	fin      *finance.Service
	register finport.TaxPurchases
}

// StoryMembers reads the story membership finance's register carries per booking (StoryNet set:
// a member netted against its anchor or a loan's repayment).
func (a receivablesStories) StoryMembers(ctx context.Context, s scope.Scope, since time.Time) (map[uuid.UUID]bool, error) {
	out := map[uuid.UUID]bool{}
	if a.register == nil {
		return out, nil
	}
	os, err := a.register.Outflows(ctx, s, finport.OutflowFilter{From: since, WithInflows: true})
	if err != nil {
		return nil, err
	}
	for _, o := range os {
		if o.StoryNet != "" {
			out[o.ID] = true
		}
	}
	return out, nil
}

func (a receivablesStories) StoryCredits(ctx context.Context, s scope.Scope, id uuid.UUID) ([]uuid.UUID, error) {
	ts, err := a.fin.TransactionStory(ctx, s, id)
	if errors.Is(err, finance.ErrNotFound) {
		return nil, nil
	}
	if err != nil || ts.Story == nil {
		return nil, err
	}
	var out []uuid.UUID
	for _, m := range ts.Story.Members {
		if m.ID != id && m.Amount.IsPositive() {
			out = append(out, m.ID)
		}
	}
	return out, nil
}

func (a receivablesStories) Attach(ctx context.Context, s scope.Scope, origin, credit uuid.UUID, role string) error {
	ts, err := a.fin.TransactionStory(ctx, s, origin)
	if err != nil {
		return err
	}
	in := false
	if ts.Story != nil {
		for _, m := range ts.Story.Members {
			in = in || m.ID == credit
		}
	}
	if !in {
		if ts, err = a.fin.LinkStoryTxs(ctx, s, credit, origin, role); err != nil {
			return err
		}
	}
	if ts.Story != nil {
		for _, e := range ts.Story.Expectations {
			if e.Kind == finance.ExpectOwed {
				_, err = a.fin.ClearStoryExpectation(ctx, s, origin, finance.ExpectOwed)
				return err
			}
		}
	}
	return nil
}

var (
	_ receivables.CalendarSource = receivablesCalendar{}
	_ receivables.Contracts      = receivablesContracts{}
	_ receivables.Stories        = receivablesStories{}
)
