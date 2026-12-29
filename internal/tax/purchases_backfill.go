package tax

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Backfill of the purchase register (spec §6.5): a cost estimate over the caller's own sources,
// then the confirmed run. Each spouse runs their own; there is no cross-owner fan-out (mail is
// private), and progress events are private to the caller (the counts alone reveal how much mail
// a spouse has).

// KindPurchasesProgress reports the backfill's progress; payload {year, done, total}.
const KindPurchasesProgress = "tax.purchases_progress"

// BackfillEstimate is the pre-flight estimate of a year's backfill.
type BackfillEstimate struct {
	Year            int
	Sources         SourceCounts
	Purchases       int // purchases the sources make
	Lines           int
	Existing        int // purchases already in the register
	LinesNeedingLLM int // distinct texts the deterministic layer and the cache leave
	LLMCalls        int
	EstUSD          float64
	// BudgetLeftUSD is what remains of today's LLM budget; nil = no daily limit.
	BudgetLeftUSD   *float64
	ClassifyEnabled bool
	// Confirmed: the caller already ran this year's backfill, so its new lines are classified as
	// they arrive.
	Confirmed bool
}

// PurchaseBackfillEstimate computes the estimate for year from the caller's own sources (nothing
// is written).
func (s *Service) PurchaseBackfillEstimate(ctx context.Context, sc scope.Scope, year int) (BackfillEstimate, error) {
	if _, err := s.system(year); err != nil {
		return BackfillEstimate{}, err
	}
	in, counts, err := s.loadPurchaseInput(ctx, sc, year)
	if err != nil {
		return BackfillEstimate{}, err
	}
	drafts := groupPurchases(in)
	est := BackfillEstimate{Year: year, Sources: counts, ClassifyEnabled: s.classify.Enabled && s.extractor != nil}
	need := map[string]bool{}
	for _, d := range drafts {
		if d.Purchase.Year != year {
			continue
		}
		est.Purchases++
		for _, l := range d.Lines {
			est.Lines++
			if !classifyDeterministic(l.Rule).Final {
				need[l.Line.TextHash] = true
			}
		}
	}
	hashes := make([]string, 0, len(need))
	for h := range need {
		hashes = append(hashes, h)
	}
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		known, err := s.purchases.LinesByTextHash(ctx, tx, hashes)
		if err != nil {
			return err
		}
		for h, c := range known {
			if c.Version == classVersion && (strings.HasPrefix(c.Classifier, "llm:") || c.Classifier == classifierUser ||
				c.Classifier == classifierPref) {
				delete(need, h)
			}
		}
		if est.Existing, err = s.purchases.CountOwnPurchases(ctx, tx, year); err != nil {
			return err
		}
		est.Confirmed, err = backfillConfirmed(ctx, tx, year)
		return err
	})
	if err != nil {
		return BackfillEstimate{}, err
	}
	est.LinesNeedingLLM = len(need)
	est.LLMCalls = (est.LinesNeedingLLM + classifyBatchSize - 1) / classifyBatchSize
	cfg := s.classify
	if price, ok := cfg.Pricing.Lookup(cfg.Model); ok {
		est.EstUSD = price.Cost(llm.Usage{
			InputTokens:  int64(est.LinesNeedingLLM*estimateInTokensPerLine + est.LLMCalls*estimateSystemTokensBatch),
			OutputTokens: int64(est.LinesNeedingLLM * estimateOutTokensPerLine)})
	}
	if cfg.DailyBudgetUSD > 0 {
		left := cfg.DailyBudgetUSD
		if s.spend != nil {
			left -= s.spend.SpentToday(ctx)
		}
		left = max(left, 0)
		est.BudgetLeftUSD = &left
	}
	return est, nil
}

// StartPurchaseBackfill queues the caller's backfill of year after the caller confirmed the
// estimate; without confirm it is refused.
func (s *Service) StartPurchaseBackfill(ctx context.Context, sc scope.Scope, year int, confirm bool) error {
	if _, err := s.system(year); err != nil {
		return err
	}
	if !confirm {
		return fmt.Errorf("%w: confirm the estimate first", ErrInvalid)
	}
	if s.jobs == nil {
		return fmt.Errorf("tax: jobs are not wired")
	}
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		y, _, err := ensureYear(ctx, tx, sc, year)
		if err != nil {
			return err
		}
		if err := s.publish(ctx, tx, sc, KindPurchasesBackfill, SubjectYear, y.ID, scope.Private, "user",
			fmt.Appendf(nil, `{"year":%d}`, year)); err != nil {
			return err
		}
		_, err = s.jobs.InsertTx(ctx, tx, PurchasesBackfillArgs{ScopedArgs: jobs.Scoped(sc), Years: []int{year},
			Confirmed: true}, nil)
		return err
	})
}

// RunPurchaseBackfill refreshes each year (the classification follows on the bulk queue) and
// reports progress privately to the caller.
func (s *Service) RunPurchaseBackfill(ctx context.Context, sc scope.Scope, years []int) error {
	for i, y := range years {
		if _, ok := ParamsFor(y); !ok {
			continue
		}
		if _, err := s.RefreshPurchases(ctx, sc, y, true); err != nil {
			return err
		}
		if _, err := s.RefreshInsurances(ctx, sc, y); err != nil {
			return err
		}
		if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
			yr, _, err := ensureYear(ctx, tx, sc, y)
			if err != nil {
				return err
			}
			return s.publish(ctx, tx, sc, KindPurchasesProgress, SubjectYear, yr.ID, scope.Private, "system",
				fmt.Appendf(nil, `{"year":%d,"done":%d,"total":%d}`, y, i+1, len(years)))
		}); err != nil {
			return err
		}
	}
	return nil
}
