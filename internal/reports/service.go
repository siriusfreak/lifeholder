package reports

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	fxport "github.com/siriusfreak/lifeholder/internal/fx/port"
	investport "github.com/siriusfreak/lifeholder/internal/invest/port"
	payport "github.com/siriusfreak/lifeholder/internal/payroll/port"
	subport "github.com/siriusfreak/lifeholder/internal/subscriptions/port"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// DB is the scoped database (platform/db.DB).
type DB interface {
	InScope(ctx context.Context, s scope.Scope, fn func(pgx.Tx) error) error
}

// ModuleDB adds the system path for the monthly fan-out (ids only).
type ModuleDB interface {
	DB
	AsSystem(ctx context.Context, reason string, fn func(pgx.Tx) error) error
}

// Bookings is the part of finance/port.TaxPurchases the review reads: every visible booking of a
// range with its story netting (finance stories, §9.17).
type Bookings interface {
	Outflows(ctx context.Context, s scope.Scope, f finport.OutflowFilter) ([]finport.Outflow, error)
}

// Sources are the read ports, all called in the caller's scope.
type Sources struct {
	Bookings Bookings
	// Wages are payroll's wage summaries (gross → net in the year review); nil: no payroll layer.
	Wages payport.Wages
	// Equity are payroll's share benefits on payslips (RSU vests, ESPP): the part of the net
	// delivered as shares in the year review; nil: none.
	Equity payport.EquityCompensation
	// EquityBasis are invest's RSU tranches with the plan's records (EquatePlus vest lots,
	// sell-to-cover, net settlement); nil: the payslips' figures only.
	EquityBasis investport.EquityBasisReader
	// Subscriptions are the subscriptions with their price changes; nil: no subscription block.
	Subscriptions subport.Reviewer
}

// Tasks creates the monthly review to-do (tasks/port).
type Tasks interface {
	tasksport.Creator
}

// Service holds the use cases.
type Service struct {
	db     ModuleDB
	src    Sources
	tasks  Tasks
	clock  clock.Clock
	loc    *time.Location
	logger *slog.Logger
	// fx converts non-EUR bookings and subscriptions (§9.53; nil: they count nowhere).
	fx fxport.Reader
}

// UseFX hands the review the ECB rates (fx/port, §9.53). Called once while wiring, before serving.
func (s *Service) UseFX(r fxport.Reader) { s.fx = r }

// NewService builds the use cases.
func NewService(db ModuleDB, src Sources, tasks Tasks, clk clock.Clock, loc *time.Location, logger *slog.Logger) *Service {
	return &Service{db: db, src: src, tasks: tasks, clock: clk, loc: loc, logger: logger}
}

// today is the household's calendar day as a UTC date.
func (s *Service) today() time.Time {
	t := s.clock.Now().In(s.loc)
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

// Review computes the review of p in the list scope. A period that has not started is invalid; the
// running one is partial.
func (s *Service) Review(ctx context.Context, sc scope.Scope, ls ListScope, p Period) (Review, error) {
	if !ls.Valid() {
		return Review{}, fmt.Errorf("%w: scope", ErrInvalid)
	}
	today := s.today()
	if p.From.After(today) {
		return Review{}, fmt.Errorf("%w: the period has not started", ErrInvalid)
	}
	from, to := Window(p)
	books, err := s.src.Bookings.Outflows(ctx, sc, finport.OutflowFilter{From: from, To: to, WithInflows: true,
		OwnOnly: ls == ListMine})
	if err != nil {
		return Review{}, err
	}
	// Refunds and reimbursements net against their purchase, which may predate the window.
	seen := make(map[uuid.UUID]bool, len(books))
	for _, b := range books {
		seen[b.ID] = true
	}
	var missing []uuid.UUID
	for _, b := range books {
		if b.StoryNet == finport.StoryNetPurchase && b.StoryAnchor != uuid.Nil && !seen[b.StoryAnchor] {
			seen[b.StoryAnchor] = true
			missing = append(missing, b.StoryAnchor)
		}
	}
	in := Input{Period: p, Scope: ls, Viewer: sc.UserID, Today: today, Bookings: books}
	if len(missing) > 0 {
		if in.Anchors, err = s.src.Bookings.Outflows(ctx, sc, finport.OutflowFilter{IDs: missing}); err != nil {
			return Review{}, err
		}
	}
	if p.Kind == PeriodYear && s.src.Wages != nil {
		if in.Wages, err = s.src.Wages.AnnualWageSummary(ctx, sc, p.From.Year()); err != nil {
			return Review{}, err
		}
		if err := s.loadVests(ctx, sc, p.From.Year(), &in); err != nil {
			return Review{}, err
		}
	}
	if s.src.Subscriptions != nil {
		if in.Subs, err = s.src.Subscriptions.ReviewSubscriptions(ctx, sc, p.From, p.To); err != nil {
			return Review{}, err
		}
	}
	ccys := make([]string, 0, len(books)+len(in.Subs))
	for _, b := range slices.Concat(books, in.Anchors) {
		ccys = append(ccys, b.Currency)
	}
	for _, sub := range in.Subs {
		ccys = append(ccys, sub.Currency)
	}
	rangeFrom := from
	for _, a := range in.Anchors {
		if a.BookingDate.Before(rangeFrom) {
			rangeFrom = a.BookingDate
		}
	}
	if in.FX, err = fxport.Load(ctx, s.fx, sc, ccys, rangeFrom, to); err != nil {
		return Review{}, err
	}
	return Compute(in), nil
}

// loadVests reads the year's share benefits (payroll) and, when wired, the plan's records of them
// (invest). A failing plan read is logged and left out: the payslips' figures still split the net.
func (s *Service) loadVests(ctx context.Context, sc scope.Scope, year int, in *Input) error {
	if s.src.Equity == nil || len(in.Wages) == 0 {
		return nil
	}
	vests, err := s.src.Equity.EquityVests(ctx, sc, time.Date(year, time.January, 1, 0, 0, 0, 0, time.UTC),
		time.Date(year, time.December, 31, 0, 0, 0, 0, time.UTC))
	if err != nil {
		return err
	}
	in.Vests = vests
	if len(vests) == 0 || s.src.EquityBasis == nil {
		return nil
	}
	b, err := s.src.EquityBasis.EquityBasis(ctx, sc, year)
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			s.logger.WarnContext(ctx, "reports: equity basis failed", "error", err)
			return nil
		}
		return err
	}
	in.Tranches = b.Tranches
	return nil
}

// Prefs are a member's own review settings.
type Prefs struct {
	MonthlyTask bool
}

// Prefs returns the caller's settings (the defaults when none are saved).
func (s *Service) Prefs(ctx context.Context, sc scope.Scope) (Prefs, error) {
	var p Prefs
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		p, err = loadPrefs(ctx, tx)
		return err
	})
	return p, err
}

// SetPrefs saves the caller's settings.
func (s *Service) SetPrefs(ctx context.Context, sc scope.Scope, p Prefs) (Prefs, error) {
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error { return savePrefs(ctx, tx, sc, p) })
	return p, err
}

// TaskKeyPrefix starts the dedupe key of the review to-dos (reports.review:2026-10, reports.review:2025).
const TaskKeyPrefix = "reports.review:"

// taskWindow is how many days into a month the review to-do may still open (the job also runs on
// start, so a server that was down on the 1st catches up).
const taskWindow = 7

// ReviewTaskRun is what one run of the monthly check did.
type ReviewTaskRun struct {
	Created []string // dedupe keys
}

// OpenReviewTasks opens the caller's private to-do «review last month» in the first days of a
// month (and «review the year» in January), once (dedupe key per period), unless the caller
// switched it off or there is nothing to review (no income and no spending in view).
func (s *Service) OpenReviewTasks(ctx context.Context, sc scope.Scope) (ReviewTaskRun, error) {
	var run ReviewTaskRun
	if s.tasks == nil {
		return run, nil
	}
	today := s.today()
	if today.Day() > taskWindow {
		return run, nil
	}
	var prefs Prefs
	var locale string
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if prefs, err = loadPrefs(ctx, tx); err != nil {
			return err
		}
		locale, err = userLocale(ctx, tx)
		return err
	}); err != nil {
		return run, err
	}
	if !prefs.MonthlyTask {
		return run, nil
	}
	last := today.AddDate(0, 0, -today.Day()) // the last day of the previous month
	periods := []Period{MonthPeriod(last.Year(), last.Month())}
	if today.Month() == time.January {
		periods = append(periods, YearPeriod(last.Year()))
	}
	for _, p := range periods {
		r, err := s.Review(ctx, sc, ListAll, p)
		if err != nil {
			return run, err
		}
		if r.Totals.Income.IsZero() && r.Totals.Spending.IsZero() && r.Totals.Invested.IsZero() {
			continue
		}
		title, notes := taskText(locale, p)
		due := today.AddDate(0, 0, taskWindow-today.Day())
		if p.Kind == PeriodYear {
			due = time.Date(today.Year(), time.January, 31, 0, 0, 0, 0, time.UTC)
		}
		key := TaskKeyPrefix + p.String()
		if _, created, err := s.tasks.CreateTask(ctx, sc, tasksport.NewTask{Title: title, Notes: notes, Due: &due,
			DedupeKey: key, Visibility: scope.Private}); err != nil {
			return run, err
		} else if created {
			run.Created = append(run.Created, key)
		}
	}
	return run, nil
}

var ruMonths = [...]string{"январь", "февраль", "март", "апрель", "май", "июнь", "июль", "август", "сентябрь", "октябрь",
	"ноябрь", "декабрь"}

// taskText is the to-do's title and notes in the owner's locale (§9.8); no amounts (a push carries
// the title).
func taskText(locale string, p Period) (string, string) {
	link := "/review?period=" + p.String()
	if p.Kind == PeriodYear {
		y := p.From.Year()
		if locale != "ru" {
			return fmt.Sprintf("Year in review: %d", y),
				fmt.Sprintf("Where the money went in %d: income, categories, savings rate, subscriptions. Also the pre-read for the %d tax return. %s", y, y, link)
		}
		return fmt.Sprintf("Обзор %d года", y),
			fmt.Sprintf("Куда ушли деньги за %d: доходы, категории, доля сбережений, подписки. Заодно подготовка к декларации за %d. %s", y, y, link)
	}
	if locale != "ru" {
		return "Month in review: " + p.From.Format("January 2006"),
			"Income, spending by category, savings rate, what changed and new subscriptions. " + link
	}
	return fmt.Sprintf("Обзор месяца: %s %d", ruMonths[p.From.Month()-1], p.From.Year()),
		"Доходы, расходы по категориям, доля сбережений, что изменилось и новые подписки. " + link
}
