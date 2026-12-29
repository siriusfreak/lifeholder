package tax

import (
	"context"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/riverqueue/river"

	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/scope"
	"github.com/siriusfreak/lifeholder/sdk/taxsys"
)

// The register gate (ADR 0004 §6, ADR 0006 §6): the purchase, insurance, trips, donations and
// notice registers serve only the households whose tax system lists them in its catalogue. The
// household's tax system is its country's (the country of its region, which the module's
// region.Resolver reads from the household settings); Germany's is the only one, and it lists every
// register, so a German household sees no difference. Any other household (a country without a
// system, or the country-neutral region of an installation without packs) gets tax.not_applicable
// from the registers' RPCs (each register's unit wraps its handler, taxsys.CheckRequest), and their
// jobs skip it (gateWorker). A register whose unit the composition did not build (LIFEHOLDER_DISABLE,
// ADR 0001 §6) loses its jobs for every household (Module.UseRegisters).

// SystemFor is the tax system of country (ISO 3166-1 alpha-2), false when there is none.
func SystemFor(country string) (taxsys.System, bool) {
	if country == (deSystem{}).Jurisdiction() {
		return deSystem{}, true
	}
	return nil, false
}

// householdSystem is the tax system of the caller's household (nil = none): its region's country's.
func (s *Service) householdSystem(ctx context.Context, sc scope.Scope) taxsys.System {
	cal, _ := region.Resolve(ctx, s.regions, sc)
	if cal == nil {
		return nil
	}
	country, _, _ := strings.Cut(cal.Code(), "-")
	sys, _ := SystemFor(country)
	return sys
}

var _ taxsys.RegisterGate = (*Service)(nil)

// CheckRegister implements taxsys.RegisterGate: nil when the household's tax system lists register
// (for year, or for any year when year is 0), else the tax.not_applicable answer.
func (s *Service) CheckRegister(ctx context.Context, sc scope.Scope, register string, year int) error {
	return taxsys.Applies(s.householdSystem(ctx, sc), register, year)
}

// gateOf is the register gate of the use cases behind a register's handler (nil = none: a test's
// use cases, which every call passes).
func gateOf(uc UseCases) taxsys.RegisterGate {
	g, _ := uc.(taxsys.RegisterGate)
	return g
}

// RegisterGate is the gate the purchase register's unit puts in front of this handler.
func (r PurchaseRPC) RegisterGate() taxsys.RegisterGate { return gateOf(r.v.uc) }

// RegisterGate is the gate the insurance register's unit puts in front of this handler.
func (r InsuranceRPC) RegisterGate() taxsys.RegisterGate { return gateOf(r.v.uc) }

// RegisterGate is the gate the trips register's unit puts in front of this handler.
func (r TripRPC) RegisterGate() taxsys.RegisterGate { return gateOf(r.v.uc) }

// RegisterGate is the gate the notice register's unit puts in front of this handler.
func (r NoticeRPC) RegisterGate() taxsys.RegisterGate { return gateOf(r.v.uc) }

// RegisterGate is the gate in front of the donations service (DonationRPC gates itself).
func (r DonationRPC) RegisterGate() taxsys.RegisterGate { return gateOf(r.v.uc) }

// gateWorker runs a register's job only for a household whose tax system lists the register: for
// another one the job ends without doing anything (it is not retried). A job without a scope (a
// fan-out over the households) always runs: the jobs it inserts are gated. A worker of a register
// whose unit is not built (off) ends every job, fan-outs included, without doing anything.
type gateWorker[T river.JobArgs] struct {
	river.Worker[T]
	svc      *Service
	register string
	off      bool
}

// gated wraps w in the register gate of register.
func gated[T river.JobArgs](svc *Service, register string, w river.Worker[T]) river.Worker[T] {
	return gateWorker[T]{Worker: w, svc: svc, register: register}
}

// registerGated wraps w in the register gate of register, off when the register's unit is not built
// (UseRegisters).
func registerGated[T river.JobArgs](m *Module, register string, w river.Worker[T]) river.Worker[T] {
	return gateWorker[T]{Worker: w, svc: m.svc, register: register, off: m.registerOff(register)}
}

// Work implements river.Worker.
func (w gateWorker[T]) Work(ctx context.Context, job *river.Job[T]) error {
	if w.off {
		if w.svc != nil && w.svc.logger != nil {
			w.svc.logger.DebugContext(ctx, "tax register is not built, job skipped", "register", w.register, "kind", job.Args.Kind())
		}
		return nil
	}
	sc, ok := scope.From(ctx)
	if !ok || w.svc == nil {
		return w.Worker.Work(ctx, job)
	}
	if err := w.svc.CheckRegister(ctx, sc, w.register, argsYear(job.Args)); err != nil {
		if taxsys.IsNotApplicable(err) {
			if w.svc.logger != nil {
				w.svc.logger.DebugContext(ctx, "tax register does not apply to the household, job skipped",
					"register", w.register, "kind", job.Args.Kind(), "household", sc.HouseholdID)
			}
			return nil
		}
		return err
	}
	return w.Worker.Work(ctx, job)
}

// registerUnits are the registers whose jobs the tax module registers and their units: the
// donations register is the core's own and always built.
var registerUnits = map[string]string{
	taxsys.RegisterPurchases:  "taxpurchases",
	taxsys.RegisterInsurances: "taxinsurance",
	taxsys.RegisterTrips:      "taxtrips",
	taxsys.RegisterNotices:    "taxbescheid",
}

// RegisterUnit is the unit that serves register ("" for the donations register, which is the core's,
// and for a name that is no register).
func RegisterUnit(register string) string { return registerUnits[register] }

// UseRegisters tells the module which registers' units the composition built (ADR 0001 §6), by
// register name (taxsys.RegisterPurchases, ...). A register's periodic fan-outs are its unit's
// (PeriodicJobs), so a disabled one schedules none; its workers stay the core's, because the core's
// event handler and triggers insert their jobs (River refuses to insert a kind without a worker). A
// register mapped to false (its unit disabled with LIFEHOLDER_DISABLE, or along a hard dependency)
// therefore ends every job of its kinds without doing anything. A register not named is served, as
// every register is without the call. The composition root calls it in the tax unit's bind, before
// Jobs.
func (m *Module) UseRegisters(built map[string]bool) error {
	off := map[string]bool{}
	for register, ok := range built {
		if RegisterUnit(register) == "" {
			return fmt.Errorf("tax: UseRegisters: %q is no register with jobs of its own (%s)", register,
				strings.Join(slices.Sorted(maps.Keys(registerUnits)), ", "))
		}
		if !ok {
			off[register] = true
		}
	}
	m.off = off
	return nil
}

// registerOff reports whether register's unit is not built (UseRegisters).
func (m *Module) registerOff(register string) bool { return m.off[register] }

// PeriodicJobs are the purchase register's periodic fan-outs (the nightly refresh and the fx
// recheck, in the household's zone), which the register's unit schedules in its Jobs, so a disabled
// register schedules none.
func (r PurchaseRPC) PeriodicJobs() []*river.PeriodicJob {
	loc := locationOf(r.v.uc)
	return []*river.PeriodicJob{PeriodicPurchases(loc), PeriodicPurchasesFX(loc)}
}

// PeriodicJobs are the notice register's periodic fan-outs (the daily refresh), which the register's
// unit schedules in its Jobs.
func (NoticeRPC) PeriodicJobs() []*river.PeriodicJob { return []*river.PeriodicJob{PeriodicNotices()} }

// locationOf is the household's zone of the use cases (Service.WithLocation), UTC for others.
func locationOf(uc UseCases) *time.Location {
	if s, ok := uc.(*Service); ok {
		return s.location()
	}
	return time.UTC
}

// argsYear is the tax year job args name: an int field Year, else the first of an []int field
// Years, else 0 (none).
func argsYear(args any) int {
	v := reflect.ValueOf(args)
	for v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return 0
		}
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return 0
	}
	if f := v.FieldByName("Year"); f.IsValid() && f.CanInt() {
		return int(f.Int())
	}
	if f := v.FieldByName("Years"); f.IsValid() && f.Kind() == reflect.Slice && f.Len() > 0 && f.Index(0).CanInt() {
		return int(f.Index(0).Int())
	}
	return 0
}
