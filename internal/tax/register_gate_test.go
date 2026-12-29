package tax

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/riverqueue/river"

	taxv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/tax/v1"
	taxunterhaltv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxunterhalt/v1"

	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/scope"
	"github.com/siriusfreak/lifeholder/sdk/taxsys"
)

// TestRegisterGateByHousehold: the German household is served by every register (its system lists
// them all, so nothing changes for it); a household whose region has no tax system (the neutral
// region of an installation without packs) is served by none (ADR 0004 §6).
func TestRegisterGateByHousehold(t *testing.T) {
	if sys, ok := SystemFor("DE"); !ok || sys.Jurisdiction() != "DE" {
		t.Fatalf("SystemFor(DE) = %v, %v", sys, ok)
	}
	for _, c := range []string{"NL", "", "NEUTRAL"} {
		if _, ok := SystemFor(c); ok {
			t.Errorf("SystemFor(%q) has a system", c)
		}
	}
	de, ok := region.Lookup("DE-BY")
	if !ok {
		t.Fatal("DE-BY is not registered")
	}
	sc := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	ctx := context.Background()
	german := (&Service{}).WithRegions(region.Fixed(de))
	neutral := (&Service{}).WithRegions(region.Fixed(region.Neutral()))
	years := SupportedYears()
	for _, register := range taxsys.Registers {
		for _, year := range []int{0, years[0], years[len(years)-1], 2019} {
			if err := german.CheckRegister(ctx, sc, register, year); err != nil {
				t.Errorf("DE %s %d: %v", register, year, err)
			}
			if err := neutral.CheckRegister(ctx, sc, register, year); !taxsys.IsNotApplicable(err) {
				t.Errorf("neutral %s %d: %v, want tax.not_applicable", register, year, err)
			}
		}
	}
	// Without a resolver the installation default (DE-BE) decides, today's behaviour.
	if err := (&Service{}).CheckRegister(ctx, sc, taxsys.RegisterPurchases, 0); err != nil {
		t.Errorf("default: %v", err)
	}
}

type countingWorker struct {
	river.WorkerDefaults[TripsRefreshArgs]
	runs int
}

func (w *countingWorker) Work(context.Context, *river.Job[TripsRefreshArgs]) error {
	w.runs++
	return errors.New("ran")
}

// TestGatedWorker: a register's job of a household the register does not serve ends without doing
// anything; one of a served household and one without a scope (a fan-out) run.
func TestGatedWorker(t *testing.T) {
	sc := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	job := &river.Job[TripsRefreshArgs]{Args: TripsRefreshArgs{Year: 2025}}
	inner := &countingWorker{}
	neutral := (&Service{}).WithRegions(region.Fixed(region.Neutral()))
	w := gated(neutral, taxsys.RegisterTrips, river.Worker[TripsRefreshArgs](inner))
	if err := w.Work(scope.With(context.Background(), sc), job); err != nil || inner.runs != 0 {
		t.Errorf("neutral household: %v, runs %d, want skipped", err, inner.runs)
	}
	if err := w.Work(context.Background(), job); err == nil || inner.runs != 1 {
		t.Errorf("no scope: %v, runs %d, want run", err, inner.runs)
	}
	de := gated((&Service{}).WithRegions(region.Fixed(region.Default())), taxsys.RegisterTrips, river.Worker[TripsRefreshArgs](inner))
	if err := de.Work(scope.With(context.Background(), sc), job); err == nil || inner.runs != 2 {
		t.Errorf("German household: %v, runs %d, want run", err, inner.runs)
	}
}

func TestArgsYear(t *testing.T) {
	for _, c := range []struct {
		args any
		want int
	}{
		{TripsRefreshArgs{Year: 2024}, 2024},
		{&PurchasesRefreshArgs{Year: 2023}, 2023},
		{PurchasesBackfillArgs{Years: []int{2022, 2023}}, 2022},
		{PurchasesBackfillArgs{}, 0},
		{PurchasesFXArgs{}, 0},
		{(*TripsRefreshArgs)(nil), 0},
		{nil, 0},
	} {
		if got := argsYear(c.args); got != c.want {
			t.Errorf("argsYear(%#v) = %d, want %d", c.args, got, c.want)
		}
	}
}

// TestDonationGate: the donations service and its deprecated alias on UnterhaltService answer
// tax.not_applicable for a household whose region has no tax system, before reading anything.
func TestDonationGate(t *testing.T) {
	sc := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	ctx := scope.With(context.Background(), sc)
	neutral := (&Service{}).WithRegions(region.Fixed(region.Neutral()))
	year := int32(SupportedYears()[0])
	if _, err := NewDonationRPC(neutral).ListTaxDonations(ctx, &taxv1.ListTaxDonationsRequest{Year: year}); !taxsys.IsNotApplicable(err) {
		t.Errorf("ListTaxDonations: %v, want tax.not_applicable", err)
	}
	if _, err := NewDonationRPC(neutral).UpdateTaxDonation(ctx, &taxv1.UpdateTaxDonationRequest{Year: year, Id: uuid.NewString()}); !taxsys.IsNotApplicable(err) {
		t.Errorf("UpdateTaxDonation: %v, want tax.not_applicable", err)
	}
	if _, err := NewUnterhaltRPC(neutral).UpdateTaxDonation(ctx, &taxunterhaltv1.UpdateTaxDonationRequest{Year: year, Id: uuid.NewString()}); !taxsys.IsNotApplicable(err) {
		t.Errorf("alias UpdateTaxDonation: %v, want tax.not_applicable", err)
	}
}

// TestUseRegisters: a register whose unit the composition did not build (LIFEHOLDER_DISABLE) loses
// its jobs: its workers, still registered so the core's inserts do not fail, end every job without
// running it, even a German household's and a fan-out; the registers' periodic fan-outs are their
// units' (PeriodicJobs), so the core schedules only its own, whichever registers are built.
func TestUseRegisters(t *testing.T) {
	newModule := func() *Module {
		t.Helper()
		m, err := NewModule(Deps{DB: nopDB{}, Jobs: &recordingInserter{}, Logger: discard, Regions: region.Fixed(region.Default())})
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	m := newModule()
	if err := m.UseRegisters(map[string]bool{taxsys.RegisterTrips: false, taxsys.RegisterPurchases: true}); err != nil {
		t.Fatal(err)
	}
	c := jobs.NewCollector()
	if err := m.Jobs(c); err != nil {
		t.Fatal(err)
	}
	if len(c.Periodic()) != 4 { // evaluation, filed guard, ELSTER notices, unit facts (T9)
		t.Errorf("periodic jobs = %d, want the core's 4", len(c.Periodic()))
	}
	inner := &countingWorker{}
	w := registerGated(m, taxsys.RegisterTrips, river.Worker[TripsRefreshArgs](inner))
	sc := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	job := &river.Job[TripsRefreshArgs]{Args: TripsRefreshArgs{Year: 2025}}
	if err := w.Work(scope.With(context.Background(), sc), job); err != nil || inner.runs != 0 {
		t.Errorf("trips off, German household: %v, runs %d, want skipped", err, inner.runs)
	}
	if err := w.Work(context.Background(), job); err != nil || inner.runs != 0 {
		t.Errorf("trips off, no scope: %v, runs %d, want skipped", err, inner.runs)
	}
	for _, register := range []string{taxsys.RegisterInsurances, taxsys.RegisterPurchases} {
		before := inner.runs
		on := registerGated(m, register, river.Worker[TripsRefreshArgs](inner))
		if err := on.Work(scope.With(context.Background(), sc), job); err == nil || inner.runs != before+1 {
			t.Errorf("%s built: %v, runs %d, want run", register, err, inner.runs-before)
		}
	}
	// Without the call every register is served, as before.
	plain := registerGated(newModule(), taxsys.RegisterTrips, river.Worker[TripsRefreshArgs](inner))
	if err := plain.Work(scope.With(context.Background(), sc), job); err == nil {
		t.Error("no UseRegisters: the trips job was skipped")
	}
	for _, bad := range []string{taxsys.RegisterDonations, "unterhalt", ""} {
		if err := m.UseRegisters(map[string]bool{bad: false}); err == nil {
			t.Errorf("UseRegisters(%q) accepted", bad)
		}
	}
	for _, r := range taxsys.Registers {
		if (RegisterUnit(r) == "") != (r == taxsys.RegisterDonations) {
			t.Errorf("RegisterUnit(%s) = %q", r, RegisterUnit(r))
		}
	}
}

// TestRegisterPeriodicJobs: the purchase register's handler names its two fan-outs in the
// household's zone and the notice register's its daily refresh, which their units schedule.
func TestRegisterPeriodicJobs(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	if got := len(NewPurchaseRPC((&Service{}).WithLocation(berlin)).PeriodicJobs()); got != 2 {
		t.Errorf("purchase register: %d periodic jobs, want 2", got)
	}
	if got := len(NewNoticeRPC(&Service{}).PeriodicJobs()); got != 1 {
		t.Errorf("notice register: %d periodic jobs, want 1", got)
	}
	if locationOf(&Service{}) != time.UTC || locationOf((&Service{}).WithLocation(berlin)) != berlin || locationOf(nil) != time.UTC {
		t.Error("locationOf")
	}
}
