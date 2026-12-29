package forecast

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	budgetport "github.com/siriusfreak/lifeholder/internal/budget/port"
	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	fxport "github.com/siriusfreak/lifeholder/internal/fx/port"
	identityport "github.com/siriusfreak/lifeholder/internal/identity/port"
	investport "github.com/siriusfreak/lifeholder/internal/invest/port"
	payport "github.com/siriusfreak/lifeholder/internal/payroll/port"
	recport "github.com/siriusfreak/lifeholder/internal/receivables/port"
	subport "github.com/siriusfreak/lifeholder/internal/subscriptions/port"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Errors the HTTP layer maps.
var (
	ErrInvalid  = errors.New("forecast: invalid input")
	ErrNotFound = errors.New("forecast: not found")
)

// DB is the scoped database access the module needs (§9.1).
type DB interface {
	InScope(ctx context.Context, s scope.Scope, fn func(pgx.Tx) error) error
}

// ModuleDB adds the system path for the daily fan-out (ids only).
type ModuleDB interface {
	DB
	AsSystem(ctx context.Context, reason string, fn func(pgx.Tx) error) error
}

// PrepaymentSource lists the Vorauszahlungsbescheide visible to the caller (the documents adapter
// in server).
type PrepaymentSource interface {
	PrepaymentNotices(ctx context.Context, s scope.Scope) ([]PrepaymentNotice, error)
}

// Tasks creates and closes the «мало денег на счёте» to-do (tasks/port).
type Tasks interface {
	tasksport.Creator
	tasksport.Closer
}

// Sources are the other modules' ports the forecast reads, always in the caller's scope. Finance
// and Bookings are required; a nil optional source contributes nothing.
type Sources struct {
	Finance  finport.ForecastReader
	Bookings finport.Bookings
	// Health marks the accounts whose bank feed is stale or drifting (§9.24): not projected.
	Health finport.FeedHealth
	// Salary is payroll's salary matches (payroll/port): the payslip's payout, the credit that paid
	// it and the bonus months, generic fields of any country's payslips (ADR 0007 §4).
	Salary        payport.Salary
	Subscriptions subport.Planner
	Prepayments   PrepaymentSource
	Valuations    investport.ValuationReader
	HistoryStart  identityport.HistoryStart
	// Receivables are the money owed to the caller (Kaution, loans, compensation; §9.28): expected
	// inflows.
	Receivables recport.Reader
	// Budget is the budget module's planned spend (envelopes, allowance, pot contributions); budget
	// owns them, the forecast only reads them (bound late: Module.UseBudget).
	Budget budgetport.Planner
}

// Service holds the use cases.
type Service struct {
	db     DB
	src    Sources
	tasks  Tasks
	clock  clock.Clock
	loc    *time.Location
	logger *slog.Logger
	// fx converts payments and accounts in other currencies (§9.53; nil: they stay out).
	fx fxport.Reader
	// regions resolves the household's calendar (Deps.Regions; nil: the installation default).
	regions region.Resolver
}

// NewService builds the service; tasks may be nil (no to-dos).
func NewService(db DB, src Sources, tasks Tasks, c clock.Clock, loc *time.Location, logger *slog.Logger) *Service {
	if loc == nil {
		loc = time.UTC
	}
	return &Service{db: db, src: src, tasks: tasks, clock: c, loc: loc, logger: logger}
}

// today is the household's calendar day.
func (s *Service) today() time.Time { return day(s.clock.Now().In(s.loc)) }

// lookback is how far back the forecast reads bookings: a year and a bit covers the quarterly
// prepayments, instalment plans and the main-account choice.
const lookback = 400

// Forecast computes the forecast in the caller's scope.
func (s *Service) Forecast(ctx context.Context, sc scope.Scope, ls ListScope, horizon int) (Forecast, error) {
	if !ls.Valid() || horizon < 0 || horizon > 366 {
		return Forecast{}, fmt.Errorf("%w: scope or days", ErrInvalid)
	}
	in, err := s.inputs(ctx, sc, s.today())
	if err != nil {
		return Forecast{}, err
	}
	in.Scope, in.Horizon = ls, horizon
	return Compute(in), nil
}

func (s *Service) inputs(ctx context.Context, sc scope.Scope, today time.Time) (Inputs, error) {
	in := Inputs{Viewer: sc.UserID, Today: today}
	in.Calendar, _ = region.Resolve(ctx, s.regions, sc)
	var err error
	if in.Accounts, err = s.src.Finance.AccountBalances(ctx, sc); err != nil {
		return in, err
	}
	if in.Bookings, err = s.src.Bookings.Bookings(ctx, sc, finport.BookingFilter{Since: today.AddDate(0, 0, -lookback)}); err != nil {
		return in, err
	}
	if in.Invoices, err = s.src.Finance.OpenInvoices(ctx, sc); err != nil {
		return in, err
	}
	if s.src.Health != nil {
		hs, err := s.src.Health.AccountHealth(ctx, sc)
		if err != nil {
			return in, err
		}
		for _, h := range hs {
			if !h.Reliable {
				if in.Unreliable == nil {
					in.Unreliable = map[uuid.UUID]string{}
				}
				in.Unreliable[h.AccountID] = h.Status
			}
		}
	}
	if s.src.Salary != nil {
		for _, y := range []int{today.Year() - 1, today.Year()} {
			ms, err := s.src.Salary.SalaryMatches(ctx, sc, y)
			if err != nil {
				return in, err
			}
			in.Salary = append(in.Salary, ms...)
		}
	}
	if s.src.Subscriptions != nil {
		if in.Subscriptions, err = s.src.Subscriptions.PlannedSubscriptions(ctx, sc); err != nil {
			return in, err
		}
	}
	if s.src.Prepayments != nil {
		if in.Prepayments, err = s.src.Prepayments.PrepaymentNotices(ctx, sc); err != nil {
			return in, err
		}
	}
	if s.src.Receivables != nil {
		if in.Receivables, err = s.src.Receivables.OpenReceivables(ctx, sc); err != nil {
			return in, err
		}
	}
	if s.src.Budget != nil {
		if in.Planned, err = s.src.Budget.PlannedSpend(ctx, sc, today, today.AddDate(0, 0, 366)); err != nil {
			return in, err
		}
	}
	ccys := make([]string, 0, len(in.Accounts)+len(in.Subscriptions)+len(in.Invoices)+len(in.Receivables))
	for _, a := range in.Accounts {
		ccys = append(ccys, a.Currency)
	}
	for _, x := range in.Subscriptions {
		ccys = append(ccys, x.Currency)
	}
	for _, x := range in.Invoices {
		ccys = append(ccys, x.Currency)
	}
	for _, x := range in.Receivables {
		ccys = append(ccys, x.Currency)
	}
	if in.FX, err = fxport.Load(ctx, s.fx, sc, ccys, today, today); err != nil {
		return in, err
	}
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		in.Thresholds, err = thresholds(ctx, tx)
		return err
	})
	return in, err
}

// UseFX hands the forecast the ECB rates (fx/port, §9.53). Called once while wiring, before serving.
func (s *Service) UseFX(r fxport.Reader) { s.fx = r }

// NetWorth computes the monthly timeline since the household's history start.
func (s *Service) NetWorth(ctx context.Context, sc scope.Scope, ls ListScope) (NetWorth, error) {
	if !ls.Valid() {
		return NetWorth{}, fmt.Errorf("%w: scope", ErrInvalid)
	}
	today := s.today()
	start := identityport.DefaultHistoryStart
	if s.src.HistoryStart != nil {
		hs, err := s.src.HistoryStart.HistoryStart(ctx, sc)
		if err != nil {
			return NetWorth{}, err
		}
		start = hs
	}
	in := NetWorthInputs{Viewer: sc.UserID, Scope: ls, Days: MonthDays(start, today)}
	var err error
	if in.Accounts, err = s.src.Finance.AccountBalances(ctx, sc); err != nil {
		return NetWorth{}, err
	}
	// Every booking from the first day on: walking a balance back needs all of them.
	if in.Bookings, err = s.src.Bookings.Bookings(ctx, sc, finport.BookingFilter{Since: day(start)}); err != nil {
		return NetWorth{}, err
	}
	if s.src.Valuations != nil {
		if in.Valuations, err = s.src.Valuations.Valuations(ctx, sc, in.Days); err != nil {
			return NetWorth{}, err
		}
	}
	ccys := make([]string, 0, len(in.Accounts))
	for _, a := range in.Accounts {
		ccys = append(ccys, a.Currency)
	}
	if len(in.Days) > 0 {
		if in.FX, err = fxport.Load(ctx, s.fx, sc, ccys, in.Days[0], in.Days[len(in.Days)-1]); err != nil {
			return NetWorth{}, err
		}
	}
	return ComputeNetWorth(in), nil
}

// SetThreshold stores the caller's own low-balance threshold for an account they see (nil: back
// to the default).
func (s *Service) SetThreshold(ctx context.Context, sc scope.Scope, accountID uuid.UUID, low *decimal.Decimal) error {
	if low != nil && (low.LessThan(decimal.NewFromInt(-1000000)) || low.GreaterThan(decimal.NewFromInt(10000000))) {
		return fmt.Errorf("%w: low_balance", ErrInvalid)
	}
	accs, err := s.src.Finance.AccountBalances(ctx, sc)
	if err != nil {
		return err
	}
	found := false
	for _, a := range accs {
		found = found || a.ID == accountID
	}
	if !found {
		return ErrNotFound
	}
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error { return setThreshold(ctx, tx, sc, accountID, low) })
}
