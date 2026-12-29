package tax

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	workroom "github.com/siriusfreak/lifeholder/internal/taxworkroom/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Use cases of the häusliches Arbeitszimmer (§9.74). Everything is the caller's own: the setup row
// is private, the cost lines are read in the caller's scope, and the outcome changes only the
// caller's Anlage N in their own calculation.

// WithWorkroom wires taxworkroom's store of the setups (nil: no setups, the Tagespauschale only).
func (s *Service) WithWorkroom(w workroom.Store) *Service {
	s.workroom = w
	return s
}

// getAZSetup reads the caller's setup of a year through taxworkroom (nil: none).
func (s *Service) getAZSetup(ctx context.Context, tx pgx.Tx, year int) (*AZSetup, error) {
	if s.workroom == nil {
		return nil, nil
	}
	return s.workroom.Setup(ctx, tx, year)
}

var errNoWorkroom = fmt.Errorf("%w: the Arbeitszimmer store is not connected", ErrInvalid)

func (s *Service) putAZSetup(ctx context.Context, tx pgx.Tx, sc scope.Scope, setup AZSetup) error {
	if s.workroom == nil {
		return errNoWorkroom
	}
	return s.workroom.Put(ctx, tx, sc, setup)
}

func (s *Service) deleteAZSetup(ctx context.Context, tx pgx.Tx, year int) (bool, error) {
	if s.workroom == nil {
		return false, errNoWorkroom
	}
	return s.workroom.Delete(ctx, tx, year)
}

// WithHousing wires the rent module's tenancies and statements (late-bound: rent is built after tax).
func (s *Service) WithHousing(h HousingSource) *Service {
	s.housing = h
	return s
}

// attachArbeitszimmer evaluates the viewer's setup (Facts.AZ). Without a setup no source is asked;
// a failing source is logged and named in the evaluation, never fatal.
func (s *Service) attachArbeitszimmer(ctx context.Context, sc scope.Scope, snap *Snapshot, setup *AZSetup) {
	snap.Facts.Arbeitszimmer = setup
	p, ok := AZParamsFor(snap.Year.Year)
	if !ok {
		return
	}
	var wd *WorkdaySummary
	for i := range snap.Facts.Workdays {
		if snap.Facts.Workdays[i].UserID == sc.UserID {
			wd = &snap.Facts.Workdays[i]
		}
	}
	var lines []AZLine
	var failed []string
	var housing Housing
	if setup != nil {
		housing, failed = s.azHousing(ctx, sc)
		var outflows []Outflow
		if s.sources.Outflows != nil {
			from, to := azWindow(snap.Year.Year)
			var err error
			if outflows, err = s.sources.Outflows.Outflows(ctx, sc, OutflowFilter{From: from, To: to, WithInflows: true}); err != nil {
				if !errors.Is(err, context.Canceled) {
					s.logger.WarnContext(ctx, "tax: arbeitszimmer bookings failed", "error", err)
				}
				failed = append(failed, "bookings")
			}
		}
		lines = azCollect(snap.Year.Year, outflows, housing, snap.Facts.Insurances, setup.LinkedLeases())
	}
	e := EvaluateArbeitszimmer(p, sc.UserID, setup, wd, lines)
	e.SourcesFailed, e.housing = failed, housing
	snap.Facts.AZ = &e
}

func (s *Service) azHousing(ctx context.Context, sc scope.Scope) (Housing, []string) {
	if s.housing == nil {
		return Housing{}, nil
	}
	h, err := s.housing.Housing(ctx, sc)
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			s.logger.WarnContext(ctx, "tax: arbeitszimmer tenancies failed", "error", err)
		}
		return Housing{}, []string{"rent"}
	}
	return h, nil
}

// AZStatus is the Arbeitszimmer page: the evaluation, the tenancies to pick a flat from, periods
// suggested from them, and what the chosen option saves in tax against the Tagespauschale alone.
type AZStatus struct {
	Year       int
	Evaluation AZEvaluation
	Leases     []HousingLease
	Suggested  []AZPeriod
	// Effect is the household's tax saved by the chosen option (0 with the Tagespauschale);
	// Potential what the best option would save once the questionnaire allows it.
	Effect    decimal.Decimal
	Potential decimal.Decimal
	// LumpSum: the person's Werbungskosten stay below the Arbeitnehmer-Pauschbetrag anyway.
	LumpSum bool
}

// ArbeitszimmerStatus returns the caller's Arbeitszimmer view of a year.
func (s *Service) ArbeitszimmerStatus(ctx context.Context, sc scope.Scope, year int) (AZStatus, error) {
	if _, ok := AZParamsFor(year); !ok {
		return AZStatus{}, fmt.Errorf("%w: %d", ErrUnsupported, year)
	}
	snap, err := s.Snapshot(ctx, sc, year)
	if err != nil {
		return AZStatus{}, err
	}
	if snap.Facts.AZ == nil {
		return AZStatus{}, fmt.Errorf("%w: %d", ErrUnsupported, year)
	}
	st := AZStatus{Year: year, Evaluation: *snap.Facts.AZ}
	housing := snap.Facts.AZ.housing
	if snap.Facts.Arbeitszimmer == nil {
		housing, _ = s.azHousing(ctx, sc)
	}
	st.Leases, st.Suggested = housing.Leases, azSuggestPeriods(year, housing)
	c := NewRuleContext(snap)
	st.Effect, st.Potential, st.LumpSum = azEffects(c, st.Evaluation)
	return st, nil
}

// azEffects: the saving of the chosen option against the Tagespauschale alone, the saving the best
// option of the setup's months would bring, and whether the person stays at the lump sum.
func azEffects(c *RuleContext, e AZEvaluation) (effect, potential decimal.Decimal, lump bool) {
	i := c.personIndex(e.UserID)
	if i < 0 {
		return decimal.Zero, decimal.Zero, false
	}
	lump = c.Result.Persons[i].LumpSum
	if e.Applies() {
		effect = positive0(c.Worth(func(in *Input) {
			in.Persons[i].Arbeitszimmer, in.Persons[i].ArbeitszimmerDays = decimal.Zero, 0
		}))
	}
	best := e.bestPossible()
	if best.Key == AZVariantTages {
		return effect, effect, lump
	}
	days := e.InMonthsDays
	base := c.Input.Clone()
	base.Persons[i].Arbeitszimmer, base.Persons[i].ArbeitszimmerDays = decimal.Zero, 0
	with := base.Clone()
	with.Persons[i].Arbeitszimmer, with.Persons[i].ArbeitszimmerDays = best.Arbeitszimmer, days
	potential = positive0(c.total(base).Sub(c.total(with)).Round(0))
	return effect, potential, lump
}

func positive0(d decimal.Decimal) decimal.Decimal { return decimal.Max(decimal.Zero, d) }

// bestPossible is the best option of the setup's months whether or not it is allowed yet.
func (e AZEvaluation) bestPossible() AZVariant {
	best := e.Variants[0]
	for _, v := range e.Variants[1:] {
		if v.Total.GreaterThan(best.Total) {
			best = v
		}
	}
	return best
}

// PutArbeitszimmer stores the caller's setup of a year and queues the year's evaluation.
func (s *Service) PutArbeitszimmer(ctx context.Context, sc scope.Scope, setup AZSetup) (AZStatus, error) {
	if err := sc.Validate(); err != nil {
		return AZStatus{}, err
	}
	if _, ok := AZParamsFor(setup.Year); !ok {
		return AZStatus{}, fmt.Errorf("%w: %d", ErrUnsupported, setup.Year)
	}
	if err := setup.Validate(); err != nil {
		return AZStatus{}, err
	}
	if err := s.checkLeases(ctx, sc, setup); err != nil {
		return AZStatus{}, err
	}
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if err := s.putAZSetup(ctx, tx, sc, setup); err != nil {
			return err
		}
		return s.queueEvaluate(ctx, tx, sc, setup.Year)
	}); err != nil {
		return AZStatus{}, err
	}
	return s.ArbeitszimmerStatus(ctx, sc, setup.Year)
}

// DeleteArbeitszimmer removes the caller's setup of a year (back to the Tagespauschale).
func (s *Service) DeleteArbeitszimmer(ctx context.Context, sc scope.Scope, year int) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		ok, err := s.deleteAZSetup(ctx, tx, year)
		if err != nil {
			return err
		}
		if !ok {
			return ErrNotFound
		}
		return s.queueEvaluate(ctx, tx, sc, year)
	})
}

// NewAZSetup is an empty setup of a year with the defaults.
func NewAZSetup(year int) AZSetup {
	return workroom.NewSetup(year)
}

// checkLeases refuses a period naming a tenancy the caller does not see.
func (s *Service) checkLeases(ctx context.Context, sc scope.Scope, setup AZSetup) error {
	var ids []uuid.UUID
	for _, p := range setup.Periods {
		if p.LeaseID != nil {
			ids = append(ids, *p.LeaseID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	h, failed := s.azHousing(ctx, sc)
	if len(failed) > 0 || s.housing == nil {
		return fmt.Errorf("%w: tenancies cannot be checked now", ErrInvalid)
	}
	seen := h.leaseIDs()
	for _, id := range ids {
		if !seen[id] {
			return fmt.Errorf("%w: lease_id", ErrInvalid)
		}
	}
	return nil
}

// leaseIDs are the tenancy ids the caller sees (to check a period's lease_id).
func (h Housing) leaseIDs() map[uuid.UUID]bool {
	out := map[uuid.UUID]bool{}
	for _, l := range h.Leases {
		out[l.ID] = true
	}
	return out
}
