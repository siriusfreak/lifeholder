// Package home is what Home shows around the decision queue (AGENT-FIRST §3.2 home_brief and
// home_changes_since, §5а): the brief — what waits for the caller, the month's figures, the balance
// forecast as a sparkline, the sources line, what the caller's agents did in the last day — and the
// feed of changes since a cursor. It owns no tables: the figures come from the money modules
// through the ports below (adapted by the composition root), the queue and the sessions from the
// platform's actions package, everything in the caller's scope.
package home

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Whose is the list scope of the figures: "mine", "household" or "all" ("" = all).
type Whose string

// MonthTotals are a period's income and spending (positive) in euros.
type MonthTotals struct {
	Income   decimal.Decimal
	Spending decimal.Decimal
}

// Money reads period totals (finance).
type Money interface {
	Totals(ctx context.Context, s scope.Scope, whose Whose, from, to time.Time) (MonthTotals, error)
}

// Point is one day's or month end's amount in euros.
type Point struct {
	Date   time.Time
	Amount decimal.Decimal
}

// Series is a forecast figure over time, with the accounts it covers and the ones it left out
// (no balance reported, or no ECB rate): with Accounts 0 the figure is not known at all.
type Series struct {
	Points   []Point
	Accounts int
	Excluded int
	// Now is the figure today before the expected items (a balance series: the accounts' bank
	// balances; nil when the series has no such figure, Points[0] stands for it then). DueIn and
	// DueOut are the items dated today or overdue, expected and not booked yet.
	Now           *decimal.Decimal
	DueIn, DueOut decimal.Decimal
	// Unreliable names the accounts left out because their bank feed is stale or drifting.
	Unreliable []string
}

// Forecast reads the projected balance per day and the net worth per month end (forecast).
type Forecast interface {
	Balance(ctx context.Context, s scope.Scope, whose Whose, days int) (Series, error)
	NetWorth(ctx context.Context, s scope.Scope, whose Whose) (Series, error)
}

// Source is one integration's state (syshealth).
type Source struct {
	Key           string
	Status        string // ok, failing, stale, idle
	LastSuccessAt *time.Time
}

// Sources reads the integrations' states.
type Sources interface {
	Sources(ctx context.Context, s scope.Scope) ([]Source, error)
}

// Deps are the ports of the service; a nil figure port leaves its part out of the brief.
type Deps struct {
	Proposals *actions.Proposals
	Sessions  *actions.Sessions
	Money     Money
	Forecast  Forecast
	Sources   Sources
	// Now is the household clock (its zone decides the month and today).
	Now func() time.Time
}

// Service builds the brief and the feed.
type Service struct{ d Deps }

// NewService builds the service.
func NewService(d Deps) (*Service, error) {
	if d.Proposals == nil || d.Sessions == nil {
		return nil, errors.New("home: the proposals and sessions services are required")
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	return &Service{d: d}, nil
}

// DefaultDays is the forecast horizon of the brief.
const DefaultDays = 60

// ActivityWindow is how far back the brief's «what the agents did» reaches.
const ActivityWindow = 24 * time.Hour

// Forecast is the brief's balance sparkline.
type ForecastLine struct {
	Points []Point
	// Now is today before the expected items: the money on the accounts. Points[0] is the end of
	// today, with the items dated today or overdue (DueIn, DueOut) that are not booked yet.
	Now           Point
	DueIn, DueOut decimal.Decimal
	Low           Point
	End           Point
	// Excluded accounts have no balance: the line leaves them out.
	Excluded int
	// Unreliable names the accounts the line leaves out for a stale or drifting bank feed.
	Unreliable []string
}

// Kpis are the month's figures; a nil field is not known (its port is missing or failed).
type Kpis struct {
	Spending, PrevSpending *decimal.Decimal
	Income                 *decimal.Decimal
	FreeUntilMonthEnd      *decimal.Decimal
	NetWorth, PrevNetWorth *decimal.Decimal
	// NetWorthExcluded counts the accounts the net worth leaves out (no balance, no rate).
	NetWorthExcluded int
}

// Brief is Home's brief. OthersChanges counts the shared records the other members' agents changed
// in the last day.
type Brief struct {
	Today         time.Time
	Decisions     actions.Counts
	Kpis          Kpis
	Forecast      *ForecastLine
	Sources       []Source
	Activity      []actions.SessionSummary
	OthersChanges int
}

// Part is one part of the brief, read on its own so a page can show it as soon as it is there.
type Part uint8

// The parts; a part not read stays zero (nil figures, no forecast, no sources).
const (
	PartDecisions Part = 1 << iota // Brief.Decisions
	PartActivity                   // Brief.Activity and OthersChanges
	PartMoney                      // Kpis.Spending, PrevSpending, Income
	PartForecast                   // Forecast and Kpis.FreeUntilMonthEnd
	PartNetWorth                   // Kpis.NetWorth, PrevNetWorth, NetWorthExcluded
	PartSources                    // Sources

	AllParts = PartDecisions | PartActivity | PartMoney | PartForecast | PartNetWorth | PartSources
)

// Brief reads the whole brief for s. The figures are best effort: a module that fails leaves its
// figure out rather than failing Home; the decisions and the activity are not.
func (s *Service) Brief(ctx context.Context, sc scope.Scope, whose Whose, days int) (Brief, error) {
	return s.BriefParts(ctx, sc, whose, days, AllParts)
}

// BriefParts reads the parts of the brief in parts (0 = all).
func (s *Service) BriefParts(ctx context.Context, sc scope.Scope, whose Whose, days int, parts Part) (Brief, error) {
	if parts == 0 {
		parts = AllParts
	}
	want := func(p Part) bool { return parts&p != 0 }
	if days <= 0 {
		days = DefaultDays
	}
	now := s.d.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	monthStart := today.AddDate(0, 0, 1-today.Day())
	monthEnd := monthStart.AddDate(0, 1, -1)
	prevStart := monthStart.AddDate(0, -1, 0)
	b := Brief{Today: today}

	var g group
	gctx := ctx
	if want(PartDecisions) {
		g.Go(func() error {
			c, err := s.d.Proposals.CountOpen(gctx, sc)
			b.Decisions = c
			return err
		})
	}
	if want(PartActivity) {
		g.Go(func() error {
			a, err := s.d.Sessions.Recent(gctx, sc, now.Add(-ActivityWindow), 20)
			b.Activity = a
			return err
		})
		g.Go(func() error {
			n, err := s.d.Proposals.SpouseSharedChanges(gctx, sc, now.Add(-ActivityWindow))
			b.OthersChanges = n
			return err
		})
	}
	var cur, prev MonthTotals
	var curErr, prevErr, fcErr, nwErr, srcErr error
	var balance, worth Series
	money := s.d.Money != nil && want(PartMoney)
	if money {
		g.Go(func() error {
			cur, curErr = s.d.Money.Totals(gctx, sc, whose, monthStart, today)
			return nil
		})
		g.Go(func() error {
			prev, prevErr = s.d.Money.Totals(gctx, sc, whose, prevStart, monthStart.AddDate(0, 0, -1))
			return nil
		})
	}
	if s.d.Forecast != nil && want(PartForecast) {
		g.Go(func() error {
			balance, fcErr = s.d.Forecast.Balance(gctx, sc, whose, days)
			return nil
		})
	}
	if s.d.Forecast != nil && want(PartNetWorth) {
		g.Go(func() error {
			worth, nwErr = s.d.Forecast.NetWorth(gctx, sc, whose)
			return nil
		})
	}
	if s.d.Sources != nil && want(PartSources) {
		g.Go(func() error {
			b.Sources, srcErr = s.d.Sources.Sources(gctx, sc)
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return Brief{}, fmt.Errorf("home: %w", err)
	}
	if ctx.Err() != nil {
		return Brief{}, ctx.Err()
	}
	if money && curErr == nil {
		b.Kpis.Spending, b.Kpis.Income = &cur.Spending, &cur.Income
		if prevErr == nil {
			b.Kpis.PrevSpending = &prev.Spending
		}
	}
	if s.d.Forecast != nil && fcErr == nil && len(balance.Points) > 0 && balance.Accounts > 0 {
		pts := balance.Points
		f := &ForecastLine{Points: pts, Now: pts[0], Low: pts[0], End: pts[len(pts)-1], Excluded: balance.Excluded,
			DueIn: balance.DueIn, DueOut: balance.DueOut, Unreliable: balance.Unreliable}
		if balance.Now != nil {
			f.Now = Point{Date: pts[0].Date, Amount: *balance.Now}
		}
		for _, p := range pts {
			if p.Amount.LessThan(f.Low.Amount) {
				f.Low = p
			}
			if dayOf(p.Date) <= dayOf(monthEnd) {
				v := p.Amount
				b.Kpis.FreeUntilMonthEnd = &v
			}
		}
		b.Forecast = f
	}
	// Without one account with a balance the figures are unknown, not zero: they are left out.
	if s.d.Forecast != nil && nwErr == nil && len(worth.Points) > 0 && worth.Accounts > 0 {
		pts := worth.Points
		last := pts[len(pts)-1].Amount
		b.Kpis.NetWorth, b.Kpis.NetWorthExcluded = &last, worth.Excluded
		for i := len(pts) - 1; i >= 0; i-- {
			if dayOf(pts[i].Date) < dayOf(monthStart) {
				v := pts[i].Amount
				b.Kpis.PrevNetWorth = &v
				break
			}
		}
	}
	if srcErr != nil {
		b.Sources = nil
	}
	return b, nil
}

// dayOf is a calendar day as text: the ports' dates are days in whatever zone they were parsed.
func dayOf(t time.Time) string { return t.Format(time.DateOnly) }

// group runs functions concurrently and keeps the first error.
type group struct {
	wg   sync.WaitGroup
	mu   sync.Mutex
	errs []error
}

func (g *group) Go(fn func() error) {
	g.wg.Go(func() {
		if err := fn(); err != nil {
			g.mu.Lock()
			g.errs = append(g.errs, err)
			g.mu.Unlock()
		}
	})
}

func (g *group) Wait() error {
	g.wg.Wait()
	return errors.Join(g.errs...)
}

// FeedWindow is where the feed starts without a cursor.
const FeedWindow = 24 * time.Hour

// FeedSettle is how far back the last page's cursor stays: longer than any transaction that
// writes a plan, so a change committed late is still returned once.
const FeedSettle = 5 * time.Minute

// Changes is the feed as q selects it (a zero cursor: FeedWindow ago).
func (s *Service) Changes(ctx context.Context, sc scope.Scope, q actions.FeedQuery) ([]actions.Change, bool, error) {
	if q.Cursor.At.IsZero() {
		q.Cursor.At = s.d.Now().Add(-FeedWindow)
	}
	return s.d.Proposals.Changes(ctx, sc, q)
}
