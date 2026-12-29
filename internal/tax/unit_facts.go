package tax

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/i18n"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
	"github.com/siriusfreak/lifeholder/sdk/taxsys"
)

// Unit facts and partner privacy (ADR 0006 §5; migrations/20270204200000_tax_unit_facts.sql). A tax
// system may need figures of every member of a unit (NL box 3: each partner's balances on 1
// January), but a member's private items are never added up in another member's scope
// (internal/networth/doc.go): every read runs in the reader's scope, and RLS hides the rest.
//
//   - A member opts in for a unit (SetUnitSharing, the RPC UpdateTaxUnitSharing): a row of
//     tax_unit_fact_shares, household-visible, which only that member writes. The unit is the one the
//     year is linked to; a year whose derivation changes is linked to another unit (units.go), which
//     asks again.
//   - That member's own scoped job (tax.unit_facts, RefreshUnitFacts) gathers the unit-fact kinds the
//     system needs for each year of every shared unit, in the member's scope, and writes one aggregate
//     per kind into tax_unit_facts with household visibility: the member's private items only (the
//     household's are visible to everyone anyway), without account ids or names. The database refuses
//     a shared aggregate without its owner's opt-in, and opting out deletes them. Only the members of
//     the unit read a shared aggregate (owner decision #27: a RESTRICTIVE policy,
//     migrations/20270204220000_tax_unit_facts_members.sql), and only a member opts in.
//   - An evaluation that needs a unit-fact kind reads the other members' aggregates of its year
//     (UnitFacts) and raises core:PRIV01 for every member whose aggregate is missing: "a partner's
//     data is not shared; the advice is incomplete". The finding is the viewer's own (private): it
//     depends on what the viewer can see.
//
// A unit-fact kind is a kind with an aggregator (unitFactAggregators): today balances_at. The German
// system asks for none, so a German household sees the opt-in card say that nothing is needed, its
// opt-in writes nothing, and PRIV01 never appears: its results are unchanged.

// RulePrivNotShared is the engine's finding for a unit member whose aggregate the year needs and the
// viewer cannot read (variant "pending": opted in, the member's job has not written it yet).
const RulePrivNotShared = taxsys.CoreNamespace + ":PRIV01"

// UnitFact is one member's stored aggregate of one fact for a unit and year.
type UnitFact struct {
	OwnerID uuid.UUID
	UnitID  uuid.UUID
	Year    int
	// Key is the stored kind: the fact kind, and for a fact on a date its day ("balances_at.20260101").
	Key        string
	Figures    json.RawMessage
	ComputedAt time.Time
}

// unitFactKey is r's stored kind (tax_unit_facts.kind).
func unitFactKey(r taxsys.FactRequest) string {
	if r.On == nil {
		return string(r.Kind)
	}
	return string(r.Kind) + "." + r.On.Format("20060102")
}

// unitFactAggregator turns what a member's own scope gathered for r into the aggregate the others may
// read: the member's private items only, no account ids, no names.
type unitFactAggregator func(owner uuid.UUID, r taxsys.FactRequest, v any) (any, error)

// unitFactAggregators are the unit-fact kinds: the kinds whose figures a system may need from every
// member of a unit.
var unitFactAggregators = map[taxsys.FactKind]unitFactAggregator{
	taxsys.FactBalancesAt: aggregateBalances,
}

// BalanceAggregate is a member's balances_at aggregate: the member's own private accounts on the day,
// summed by account kind and currency.
type BalanceAggregate struct {
	On string `json:"on"`
	// Accounts counts the accounts summed, Unknown those without a known value (left out of the sums).
	Accounts int            `json:"accounts"`
	Unknown  int            `json:"unknown"`
	Totals   []BalanceTotal `json:"totals"`
}

// BalanceTotal is the sum of one account kind in one currency.
type BalanceTotal struct {
	// Kind is the account kind (checking, savings, …, "broker"), the default of a pack's asset class.
	Kind     string          `json:"kind"`
	Currency string          `json:"currency"`
	Amount   decimal.Decimal `json:"amount"`
	Accounts int             `json:"accounts"`
	Unknown  int             `json:"unknown"`
	// Origins counts the known values by origin (an entered value is the member's word, not a feed).
	Origins map[string]int `json:"origins,omitempty"`
}

// aggregateBalances sums the owner's private balances of the day ([]taxsys.Balance).
func aggregateBalances(owner uuid.UUID, r taxsys.FactRequest, v any) (any, error) {
	bs, ok := v.([]taxsys.Balance)
	if !ok && v != nil {
		return nil, fmt.Errorf("%w: %s holds %T", taxsys.ErrFactType, r.Key(), v)
	}
	out := BalanceAggregate{Totals: []BalanceTotal{}}
	if r.On != nil {
		out.On = r.On.Format(time.DateOnly)
	}
	idx := map[[2]string]int{}
	for _, b := range bs {
		if b.Shared || b.OwnerID != owner {
			continue // the household's accounts are everyone's to read; another member's are not ours to tell
		}
		k := [2]string{b.Kind, b.Currency}
		i, ok := idx[k]
		if !ok {
			i = len(out.Totals)
			idx[k] = i
			out.Totals = append(out.Totals, BalanceTotal{Kind: b.Kind, Currency: b.Currency, Amount: decimal.Zero})
		}
		t := &out.Totals[i]
		if !b.Known() {
			t.Unknown++
			out.Unknown++
			continue
		}
		t.Accounts++
		out.Accounts++
		t.Amount = t.Amount.Add(*b.Amount)
		if t.Origins == nil {
			t.Origins = map[string]int{}
		}
		t.Origins[string(b.Origin)]++
	}
	slices.SortFunc(out.Totals, func(a, b BalanceTotal) int {
		return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Currency, b.Currency))
	})
	for i := range out.Totals {
		out.Totals[i].Amount = out.Totals[i].Amount.Round(2)
	}
	return out, nil
}

// unitFactNeeds are the unit-fact kinds sys needs for year, in its order.
func (s *Service) unitFactNeeds(sys taxsys.System, year int) []taxsys.FactRequest {
	var needs []taxsys.FactRequest
	if s.unitNeedsFor != nil {
		needs = s.unitNeedsFor(year)
	} else {
		needs = taxsys.Needs(sys, year)
	}
	var out []taxsys.FactRequest
	for _, r := range needs {
		if _, ok := unitFactAggregators[r.Kind]; ok && r.Validate() == nil && taxsys.FactKind(unitFactKey(r)).Valid() {
			out = append(out, r)
		}
	}
	return out
}

// unitFactNeedsOf are the unit-fact needs of year (none for a year without a system).
func (s *Service) unitFactNeedsOf(year int) []taxsys.FactRequest {
	sys, err := s.system(year)
	if err != nil {
		return nil
	}
	return s.unitFactNeeds(sys, year)
}

// ---- who shares ----

// UnitSharing is a year's unit with who of its members shares their aggregates.
type UnitSharing struct {
	Year int
	// Available: the year is linked to a stored unit (a household with persons); nothing can be
	// shared otherwise.
	Available bool
	UnitID    uuid.UUID
	UnitKind  string
	// Needed are the stored kinds of the unit facts the year's system asks every member for; empty
	// when it needs no member's private figures (every German year).
	Needed  []string
	Members []UnitSharingMember
}

// UnitSharingMember is a member of the unit with a login.
type UnitSharingMember struct {
	PersonID    uuid.UUID
	UserID      uuid.UUID
	DisplayName string
	Role        string
	Me          bool
	Shared      bool
	SharedAt    *time.Time
	// ComputedAt is when the member's newest aggregate of the year was written (nil: none the
	// caller can read).
	ComputedAt *time.Time
}

// UnitSharing is year's unit as the caller sees it, with who shares.
func (s *Service) UnitSharing(ctx context.Context, sc scope.Scope, year int) (UnitSharing, error) {
	if _, err := s.system(year); err != nil {
		return UnitSharing{}, err
	}
	var out UnitSharing
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		y, err := findYear(ctx, tx, year, false)
		if errors.Is(err, ErrNotFound) {
			out = UnitSharing{Year: year, Needed: neededKeys(s.unitFactNeedsOf(year))}
			return nil
		}
		if err != nil {
			return err
		}
		out, err = s.readUnitSharing(ctx, tx, sc, y)
		return err
	})
	return out, err
}

// SetUnitSharing opts the caller in for year's unit (shared) or out. The year and its unit are
// written first, as an evaluation writes them. Opting in queues the caller's job, which writes the
// aggregates the year's system needs; opting out deletes them at once (the database's trigger). A
// change either way queues the unit's evaluations of the years that need a unit fact: their
// core:PRIV01 about the caller changes.
func (s *Service) SetUnitSharing(ctx context.Context, sc scope.Scope, year int, shared bool) (UnitSharing, error) {
	if _, err := s.system(year); err != nil {
		return UnitSharing{}, err
	}
	var out UnitSharing
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		y, _, err := ensureYear(ctx, tx, sc, year)
		if err != nil {
			return err
		}
		if err := unsupportedJurisdiction(y); err != nil {
			return err
		}
		if _, err := ensureYearUnit(ctx, tx, sc, y); err != nil {
			return err
		}
		unit, err := yearUnitID(ctx, tx, y.ID)
		if err != nil {
			return err
		}
		if unit == uuid.Nil {
			return fmt.Errorf("%w: the year has no tax unit to share with yet", ErrInvalid)
		}
		member, err := isUnitMember(ctx, tx, unit, sc.UserID)
		if err != nil {
			return err
		}
		if !member {
			return fmt.Errorf("%w: not a member of the year's tax unit", ErrForbidden)
		}
		if shared {
			added, err := insertUnitShare(ctx, tx, sc, unit)
			if err != nil {
				return err
			}
			if added && s.jobs != nil {
				if err := queueDebounced(ctx, s.jobs, tx, UnitFactsArgs{ScopedArgs: jobs.Scoped(sc)}, 0, s.clock.Now()); err != nil {
					return err
				}
			}
			// The others' core:PRIV01 about the caller turns "pending" (their evaluations read it).
			if added {
				if err := s.queueUnitEvaluations(ctx, tx, sc, unit); err != nil {
					return err
				}
			}
		} else {
			// The trigger deletes the caller's shared aggregates of the unit with the opt-in; the
			// others' evaluations read that, and a "pending" PRIV01 written before the job ran is
			// no longer true either.
			removed, err := deleteUnitShare(ctx, tx, sc, unit)
			if err != nil {
				return err
			}
			if removed {
				if err := s.queueUnitEvaluations(ctx, tx, sc, unit); err != nil {
					return err
				}
			}
		}
		out, err = s.readUnitSharing(ctx, tx, sc, y)
		return err
	})
	return out, err
}

// readUnitSharing is y's unit with its members of a login and who shares, in tx.
func (s *Service) readUnitSharing(ctx context.Context, tx pgx.Tx, sc scope.Scope, y Year) (UnitSharing, error) {
	out := UnitSharing{Year: y.Year, Needed: neededKeys(s.unitFactNeedsOf(y.Year))}
	unit, err := yearUnitID(ctx, tx, y.ID)
	if err != nil || unit == uuid.Nil {
		return out, err
	}
	out.Available, out.UnitID = true, unit
	if out.UnitKind, err = unitKind(ctx, tx, unit); err != nil {
		return out, err
	}
	members, err := listUnitSharingMembers(ctx, tx, sc, unit, y.Year)
	if err != nil {
		return out, err
	}
	// The year's order of its persons (the owner role first), as the tax page lists them.
	persons, err := listPersons(ctx, tx, y.ID)
	if err != nil {
		return out, err
	}
	pos := func(user uuid.UUID) int {
		if i := slices.IndexFunc(persons, func(p Person) bool { return p.UserID == user }); i >= 0 {
			return i
		}
		return len(persons)
	}
	slices.SortStableFunc(members, func(a, b UnitSharingMember) int { return cmp.Compare(pos(a.UserID), pos(b.UserID)) })
	out.Members = members
	return out, nil
}

func neededKeys(needs []taxsys.FactRequest) []string {
	out := make([]string, 0, len(needs))
	for _, r := range needs {
		out = append(out, unitFactKey(r))
	}
	return out
}

// queueUnitEvaluations queues, for every open year linked to unit that needs a unit fact, the
// evaluation of every member: what they read of the unit changed.
func (s *Service) queueUnitEvaluations(ctx context.Context, tx pgx.Tx, sc scope.Scope, unit uuid.UUID) error {
	years, err := listUnitYears(ctx, tx, unit)
	if err != nil {
		return err
	}
	for _, y := range years {
		if len(s.unitFactNeedsOf(y.Year)) == 0 {
			continue
		}
		if err := queueEvaluation(ctx, s.jobs, tx, sc, y, 0, s.clock.Now(), true); err != nil {
			return err
		}
	}
	return nil
}

// ---- the member's job ----

// UnitFactsRun is what one member's refresh did.
type UnitFactsRun struct {
	// Written aggregates changed or new, Kept unchanged, Removed deleted (the system no longer needs
	// them), Skipped not gathered (the provider failed or is not connected: the stored one stays).
	Written, Kept, Removed, Skipped int
}

// unitYear is a year of a unit the caller shares.
type unitYear struct {
	unit, yearID uuid.UUID
	year         int
}

// RefreshUnitFacts writes the caller's aggregates for every year of every unit the caller shares:
// the unit-fact kinds the year's system needs, gathered in the caller's own scope. The evaluations
// of a year whose aggregates changed are queued for every member.
func (s *Service) RefreshUnitFacts(ctx context.Context, sc scope.Scope) (UnitFactsRun, error) {
	var run UnitFactsRun
	var targets []unitYear
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		// A year relinked to another unit (its derivation changed) leaves the caller's aggregates of the
		// old unit behind: nobody reads them any more (UnitFacts reads the year's unit), and the card
		// shows only the year's unit, so the caller could not opt out of them. They go here.
		removed, err := deleteUnlinkedUnitFacts(ctx, tx, sc)
		if err != nil {
			return err
		}
		run.Removed += removed
		targets, err = listSharedUnitYears(ctx, tx, sc)
		return err
	})
	if err != nil {
		return run, err
	}
	fs, err := s.factSources()
	if err != nil {
		return run, err
	}
	var errs []error
	for _, t := range targets {
		needs := s.unitFactNeedsOf(t.year)
		set := fs.Gather(ctx, sc, t.year, needs, func(r taxsys.FactRequest, err error) {
			if !errors.Is(err, context.Canceled) {
				s.logger.WarnContext(ctx, "tax: unit fact source failed", "fact", r.Key(), "error", err)
			}
		})
		figures := map[string][]byte{}
		keep := map[string]bool{}
		for _, f := range set.Facts() {
			key := unitFactKey(f.Request)
			if f.State == taxsys.SourceFailed || f.State == taxsys.SourceNotConnected {
				keep[key] = true
				run.Skipped++
				continue
			}
			agg, err := unitFactAggregators[f.Request.Kind](sc.UserID, f.Request, f.Value)
			if err == nil {
				figures[key], err = json.Marshal(agg)
			}
			if err != nil {
				errs = append(errs, fmt.Errorf("tax: unit fact %s of %d: %w", key, t.year, err))
				keep[key] = true
				run.Skipped++
			}
		}
		if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
			r, err := s.writeUnitFacts(ctx, tx, sc, t, figures, keep)
			run.Written, run.Kept, run.Removed = run.Written+r.Written, run.Kept+r.Kept, run.Removed+r.Removed
			return err
		}); err != nil {
			errs = append(errs, fmt.Errorf("tax: unit facts of %d: %w", t.year, err))
		}
	}
	return run, errors.Join(errs...)
}

// writeUnitFacts stores the caller's aggregates of one unit and year, under the caller's opt-in (a
// concurrent opt-out waits for this transaction and then deletes what it wrote), and removes the
// stored ones the system no longer needs (keys neither written nor kept).
func (s *Service) writeUnitFacts(ctx context.Context, tx pgx.Tx, sc scope.Scope, t unitYear, figures map[string][]byte,
	keep map[string]bool) (UnitFactsRun, error) {
	var run UnitFactsRun
	ok, err := lockUnitShare(ctx, tx, sc, t.unit)
	if err != nil || !ok {
		return run, err // !ok: opted out since
	}
	now := s.clock.Now()
	keys := make([]string, 0, len(figures))
	for k := range figures {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		changed, err := upsertUnitFact(ctx, tx, sc, t, k, figures[k], now)
		if err != nil {
			return run, err
		}
		if changed {
			run.Written++
		} else {
			run.Kept++
		}
	}
	held := append(keys, mapKeys(keep)...)
	if run.Removed, err = deleteUnitFactsExcept(ctx, tx, sc, t, held); err != nil {
		return run, err
	}
	if run.Written+run.Removed > 0 {
		y, err := getYearByID(ctx, tx, t.yearID)
		if err != nil {
			return run, err
		}
		if err := queueEvaluation(ctx, s.jobs, tx, sc, y, 0, now, true); err != nil {
			return run, err
		}
	}
	return run, nil
}

func mapKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// ---- what an evaluation reads ----

// UnitFacts are the aggregates of year's unit the caller can read from the other members (their
// shared ones), by owner and kind: what a system that needs a unit fact adds to what the caller's own
// scope gathered. Nil when the year has no stored unit or the caller is not a member of it.
func (s *Service) UnitFacts(ctx context.Context, sc scope.Scope, year int) ([]UnitFact, error) {
	var out []UnitFact
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		y, err := findYear(ctx, tx, year, false)
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		unit, err := yearUnitID(ctx, tx, y.ID)
		if err != nil || unit == uuid.Nil {
			return err
		}
		out, err = listUnitFacts(ctx, tx, sc, unit, year)
		return err
	})
	return out, err
}

// unitFactsState is what an evaluation knows about its unit's shared aggregates.
type unitFactsState struct {
	needs []taxsys.FactRequest
	// members are the unit's other members with a login; shared those who opted in.
	members []UnitSharingMember
	facts   []UnitFact
}

// readUnitFactsState reads the state of year's unit for the caller, after the year was linked: nothing
// when the system needs no unit fact (no query) or the year has no stored unit.
func (s *Service) readUnitFactsState(ctx context.Context, sc scope.Scope, sys taxsys.System, year int, yearID uuid.UUID) (unitFactsState, error) {
	st := unitFactsState{needs: s.unitFactNeeds(sys, year)}
	if len(st.needs) == 0 || yearID == uuid.Nil {
		return st, nil
	}
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		y, err := getYearByID(ctx, tx, yearID)
		if err != nil {
			return err
		}
		sh, err := s.readUnitSharing(ctx, tx, sc, y)
		if err != nil || !sh.Available {
			return err
		}
		// A viewer outside the year's unit reads no member's aggregate, shared or not (owner decision
		// #27), and no opt-in would change that: core:PRIV01 tells a member what another member can
		// do, so the viewer gets none. The evaluation computes on what the viewer sees, as it does
		// for every other figure.
		if !slices.ContainsFunc(sh.Members, func(m UnitSharingMember) bool { return m.Me }) {
			return nil
		}
		for _, m := range sh.Members {
			if !m.Me {
				st.members = append(st.members, m)
			}
		}
		st.facts, err = listUnitFacts(ctx, tx, sc, sh.UnitID, year)
		return err
	})
	return st, err
}

// drafts are core:PRIV01 of every other member whose aggregate of a needed kind the caller cannot
// read: private to the caller, keyed by the member's person.
func (st unitFactsState) drafts(year int) []Draft {
	var out []Draft
	for _, m := range st.members {
		var missing []string
		for _, r := range st.needs {
			key := unitFactKey(r)
			if !slices.ContainsFunc(st.facts, func(f UnitFact) bool { return f.OwnerID == m.UserID && f.Key == key }) {
				missing = append(missing, key)
			}
		}
		if len(missing) == 0 {
			continue
		}
		variant := ""
		if m.Shared {
			variant = "pending"
		}
		out = append(out, Draft{RuleID: RulePrivNotShared, Key: m.PersonID.String(), Variant: variant, Severity: SevInfo,
			Form: FormMain, Private: true, Params: map[string]string{"year": strconv.Itoa(year), "member": m.DisplayName,
				"facts": strings.Join(missing, ", ")}})
	}
	return out
}

func init() {
	findingTexts[RulePrivNotShared] = texts{
		i18n.RU: text{"{member} не делится своими данными: расчёт {year} года неполный",
			"Для этого года налоговой системе нужны итоги личных счетов каждого участника ({facts}). {member} пока не " +
				"разрешил(а) делиться ими, поэтому расчёт и советы учитывают только то, что видите вы. Разрешить может " +
				"только {member} сам(а) — на странице налогов, в карточке «Данные партнёров». Номера счетов и отдельные " +
				"операции при этом не видны никому, только суммы."},
		i18n.EN: text{"{member} does not share their figures: the {year} advice is incomplete",
			"For this year the tax system needs the totals of every member's private accounts ({facts}). {member} has not " +
				"opted in to share them, so the calculation and the advice use only what you can see. Only {member} can opt " +
				"in, on the tax page in the card \"Partners' figures\". Nobody sees account numbers or single bookings, only totals."},
	}
	findingTexts[RulePrivNotShared+".pending"] = texts{
		i18n.RU: text{"Итоги {member} за {year} год ещё готовятся",
			"{member} разрешил(а) делиться итогами личных счетов ({facts}), но они ещё не посчитаны. Пока расчёт " +
				"учитывает только то, что видите вы; он обновится сам, когда итоги появятся."},
		i18n.EN: text{"{member}'s figures for {year} are on their way",
			"{member} opted in to share the totals of their private accounts ({facts}), but they are not computed yet. Until " +
				"then the calculation uses only what you can see; it updates itself once they arrive."},
	}
}
