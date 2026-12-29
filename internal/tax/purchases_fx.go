package tax

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/shopspring/decimal"

	fxport "github.com/siriusfreak/lifeholder/internal/fx/port"
	purport "github.com/siriusfreak/lifeholder/internal/taxpurchases/port"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Foreign-currency purchases (ARCHITECTURE.md §9.72). The EUR amount of a purchase comes, in this
// order, from a line amount the owner entered (amount_user, kept by the refresh), from the EUR
// bookings linked as its payment (fx_source "booking"), or from the ECB reference rate of the day it
// was paid — the invoice or receipt day when no booking is linked — or the last earlier fixing
// (weekends and TARGET holidays have none), within fxMaxGap (fx_source "ecb", the fixing stored on
// the purchase). Only without any of these it waits as needs_fx (R019 «fx»). The conversion is
// recomputed by every refresh, so an EUR booking linked later replaces it.

// fxSourceECB marks an amount converted at the ECB reference rate.
const fxSourceECB = purport.FXSourceECB

// fxMaxGap is how far back the fixing of a purchase day may lie: Easter's four TARGET days off are
// the longest regular gap; a currency the ECB stopped quoting (RUB since 2022) has no rate at all.
// A day after the last sync (today before the 16:00 fixing) does not wait: it converts at the last
// earlier fixing, and the next full refresh (nightly, or a source change) moves it to its own.
const fxMaxGap = 7 * 24 * time.Hour

// minConvertedEUR is what a positive foreign amount converts to at least: a 0.01 USD invoice is a
// real charge, never 0.00 €.
var minConvertedEUR = decimal.RequireFromString("0.01")

// convertECB converts amount in ccy paid on day at the table's fixing; not ok without a fixing
// within fxMaxGap.
func convertECB(t fxport.Table, amount decimal.Decimal, ccy string, day time.Time) (decimal.Decimal, fxport.Quote, bool) {
	if fxport.IsEUR(ccy) || t.Empty() {
		return decimal.Zero, fxport.Quote{}, false
	}
	eur, q, ok := t.ToEUR(amount, ccy, day)
	if !ok || q.Day.IsZero() || dayOnly(day).Sub(q.Day) > fxMaxGap {
		return decimal.Zero, fxport.Quote{}, false
	}
	if amount.IsPositive() && eur.LessThan(minConvertedEUR) {
		eur = minConvertedEUR
	}
	return eur, q, true
}

// fxStampKey is the fixing in the fingerprint ("" unless converted at the ECB rate, so the
// fingerprints of every other purchase are unchanged).
func fxStampKey(p Purchase) string {
	if p.FXSource != fxSourceECB || p.FXRateDay == nil {
		return ""
	}
	return "@" + p.FXRate.String() + "/" + p.FXRateDay.Format(time.DateOnly)
}

// purchaseCurrencies are the foreign currencies the sources of a refresh carry.
func purchaseCurrencies(in groupInput) []string {
	var out []string
	add := func(c string) {
		if !fxport.IsEUR(c) {
			out = append(out, fxport.Normalize(c))
		}
	}
	for _, m := range in.Mail {
		add(m.Currency)
	}
	for _, d := range in.Docs {
		add(d.Currency)
	}
	for _, o := range in.Outflows {
		add(o.Currency)
	}
	if len(in.Mail) > 0 || len(in.Docs) > 0 {
		out = append(out, itemCurrencies...) // item lists in another currency than the total (§9.83)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// loadFX reads the fixings the refresh of a window may need (nothing when fx is not wired or every
// source is in euros).
func (s *Service) loadFX(ctx context.Context, sc scope.Scope, in groupInput, from, to time.Time) (fxport.Table, error) {
	if s.sources.FX == nil {
		return fxport.Table{}, nil
	}
	t, err := fxport.Load(ctx, s.sources.FX, sc, purchaseCurrencies(in), from, to)
	if err != nil {
		return fxport.Table{}, fmt.Errorf("tax: exchange rates: %w", err)
	}
	return t, nil
}

// fxCandidate is a stored purchase still waiting for an EUR amount, or (Items set) one whose item
// lines may be in another currency than its total (§9.83).
type fxCandidate struct {
	Year     int
	Currency string
	PaidOn   time.Time
	Amount   decimal.Decimal
	Items    *decimal.Decimal
}

// ready reports a candidate the next refresh converts or repairs with table.
func (c fxCandidate) ready(table fxport.Table) bool {
	if c.Items != nil {
		_, ok := itemsCurrency(table, *c.Items, c.Amount, c.Currency, c.PaidOn)
		return ok
	}
	_, _, ok := convertECB(table, c.Amount, c.Currency, c.PaidOn)
	return ok
}

// RecheckPurchaseFX queues the caller's register refresh for every open year with a purchase that
// waits for an EUR amount while a fixing for it exists now (after a deploy that wired the
// conversion, after a sync that brought the day's fixing). It also queues the years holding a receipt whose
// items were stored in the total's currency although they are in USD, GBP or CHF (§9.83), so a deploy
// repairs them without waiting for the nightly refresh. It returns the years queued.
func (s *Service) RecheckPurchaseFX(ctx context.Context, sc scope.Scope) ([]int, error) {
	if s.sources.FX == nil || s.jobs == nil {
		return nil, nil
	}
	var cands []fxCandidate
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		years, err := refreshYears(ctx, tx, s.clock.Now())
		if err != nil || len(years) == 0 {
			return err
		}
		needs, err := s.purchases.NeedsFX(ctx, tx, years)
		if err != nil {
			return err
		}
		// Receipts whose items were taken in the total's currency although they are in another
		// one: their item lines and the difference line (999) add up to the total, the items
		// alone do not (a refresh built before §9.83 stored them so). A negative or estimated item
		// line is never rescaled (foreignItemsFixed), so such a purchase would requeue its year on
		// every recheck.
		mixed, err := s.purchases.ItemsInOtherCurrency(ctx, tx, years, differenceLineNo)
		if err != nil {
			return err
		}
		for _, c := range append(needs, mixed...) {
			cands = append(cands, fxCandidate(c))
		}
		return nil
	})
	if err != nil || len(cands) == 0 {
		return nil, err
	}
	ccys := make([]string, 0, len(cands))
	from, to := cands[0].PaidOn, cands[0].PaidOn
	for _, c := range cands {
		ccys = append(ccys, c.Currency)
		if c.Items != nil {
			ccys = append(ccys, itemCurrencies...)
		}
		from, to = minTime(from, c.PaidOn), maxTime(to, c.PaidOn)
	}
	slices.Sort(ccys)
	ccys = slices.Compact(ccys)
	table, err := fxport.Load(ctx, s.sources.FX, sc, ccys, from, to)
	if err != nil {
		return nil, fmt.Errorf("tax: exchange rates: %w", err)
	}
	var years []int
	for _, c := range cands {
		if c.ready(table) && !slices.Contains(years, c.Year) {
			years = append(years, c.Year)
		}
	}
	slices.Sort(years)
	if len(years) == 0 {
		return nil, nil
	}
	now := s.clock.Now()
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		for _, y := range years {
			if err := queueRefresh(ctx, s.jobs, tx, sc, y, 0, now); err != nil {
				return err
			}
		}
		return nil
	})
	return years, err
}

func minTime(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

func maxTime(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// PurchaseFXRechecker is the service part the recheck job needs.
type PurchaseFXRechecker interface {
	RecheckPurchaseFX(ctx context.Context, sc scope.Scope) ([]int, error)
}

// PurchasesFXArgs rechecks one member's purchases waiting for an EUR amount. Ids only (§9.2).
type PurchasesFXArgs struct {
	jobs.ScopedArgs
}

// Kind implements river.JobArgs.
func (PurchasesFXArgs) Kind() string { return "tax.purchases_fx" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (PurchasesFXArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 3,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: unfinished}}
}

// PurchasesFXWorker runs PurchasesFXArgs.
type PurchasesFXWorker struct {
	river.WorkerDefaults[PurchasesFXArgs]
	svc PurchaseFXRechecker
}

// NewPurchasesFXWorker builds the worker.
func NewPurchasesFXWorker(svc PurchaseFXRechecker) *PurchasesFXWorker {
	return &PurchasesFXWorker{svc: svc}
}

// Timeout implements river.Worker.
func (w *PurchasesFXWorker) Timeout(*river.Job[PurchasesFXArgs]) time.Duration { return time.Minute }

// Work implements river.Worker.
func (w *PurchasesFXWorker) Work(ctx context.Context, job *river.Job[PurchasesFXArgs]) error {
	if _, err := w.svc.RecheckPurchaseFX(ctx, job.Args.Scope()); err != nil {
		return jobs.Safe("tax purchase fx recheck failed", err)
	}
	return nil
}

// PurchasesFXAllArgs is the fan-out: one PurchasesFXArgs per member.
type PurchasesFXAllArgs struct{}

// Kind implements river.JobArgs.
func (PurchasesFXAllArgs) Kind() string { return "tax.purchases_fx_all" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (PurchasesFXAllArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 1,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: time.Hour}}
}

// PurchasesFXAllWorker fans out over the members on the system path (ids only, §9.1).
type PurchasesFXAllWorker struct {
	river.WorkerDefaults[PurchasesFXAllArgs]
	db  SystemDB
	ins jobs.ManyInserter
}

// NewPurchasesFXAllWorker builds the worker.
func NewPurchasesFXAllWorker(db SystemDB, ins jobs.ManyInserter) *PurchasesFXAllWorker {
	return &PurchasesFXAllWorker{db: db, ins: ins}
}

// Work implements river.Worker.
func (w *PurchasesFXAllWorker) Work(ctx context.Context, _ *river.Job[PurchasesFXAllArgs]) error {
	_, err := jobs.FanOut(ctx, w.db, w.ins, "tax: purchase fx recheck per member",
		fanOutMembersSQL,
		func(t jobs.Target) (river.JobArgs, *river.InsertOpts) {
			return PurchasesFXArgs{ScopedArgs: jobs.Scoped(t.Scope)}, nil
		})
	return err
}

// PeriodicPurchasesFX runs the recheck daily at 17:15 in the household's zone (after the ECB's
// 16:00 fixing reached fx.sync at 16:40) and once at start, so a deploy converts what waited: a
// member without a convertible purchase queues nothing.
func PeriodicPurchasesFX(loc *time.Location) *river.PeriodicJob {
	if loc == nil {
		loc = time.UTC
	}
	return river.NewPeriodicJob(dailyAt{loc: loc, hour: 17, mins: 15},
		func() (river.JobArgs, *river.InsertOpts) { return PurchasesFXAllArgs{}, nil },
		&river.PeriodicJobOpts{RunOnStart: true})
}
