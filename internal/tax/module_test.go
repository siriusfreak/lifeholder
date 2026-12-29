package tax

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

type nopDB struct{}

func (nopDB) InScope(context.Context, scope.Scope, func(pgx.Tx) error) error {
	return errors.New("no db")
}
func (nopDB) AsSystem(context.Context, string, func(pgx.Tx) error) error { return errors.New("no db") }

func TestModuleWiring(t *testing.T) {
	m, err := NewModule(Deps{DB: nopDB{}, Jobs: &recordingInserter{}, Logger: discard})
	if err != nil {
		t.Fatal(err)
	}
	set, err := module.NewSet(m)
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := set.EventCatalog()
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{KindFindingCreated, KindPurchasesProgress, KindPurchasesBackfill} {
		if _, ok := catalog.Lookup(k); !ok {
			t.Errorf("%s not declared", k)
		}
	}
	c := jobs.NewCollector()
	if err := set.RegisterJobs(c); err != nil {
		t.Fatal(err)
	}
	if len(c.Periodic()) != 4 { // nightly evaluation + filed guard + ELSTER notices + unit facts; the registers' are their units'
		t.Errorf("periodic jobs = %d", len(c.Periodic()))
	}
	tools, err := set.ToolRegistry()
	if err != nil {
		t.Fatal(err)
	}
	// The core's own tools; the registers' are their units' (TestRegisterAgents).
	if got := tools.Names(); !slices.Equal(got, []string{"estimate_tax", "list_tax_findings", "tax_sheet", "tax_summary"}) {
		t.Errorf("tools %v", got)
	}
	for _, tl := range m.Tools() {
		if tl.Mutating() {
			t.Errorf("%s mutates", tl.Name())
		}
	}
	reg, err := set.ActionRegistry()
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.ValidateParams(AttachEvidenceKind, []byte(`{"item_id":"00000000-0000-0000-0000-000000000001","subject_kind":"document",
		"subject_id":"00000000-0000-0000-0000-000000000002","role":"invoice"}`)); err != nil {
		t.Errorf("valid params rejected: %v", err)
	}
	if err := reg.ValidateParams(AttachEvidenceKind, []byte(`{"item_id":"x","subject_kind":"email","subject_id":"y","role":"invoice"}`)); err == nil {
		t.Error("an email cannot be tax evidence (mail stays private) and ids must be uuids")
	}
	refs, err := set.RefRegistry()
	if err != nil || !slices.Equal(refs.Kinds(), []string{SubjectFinding, SubjectItem}) {
		t.Errorf("resolvers %v %v", refs.Kinds(), err)
	}
	// The module's routes are the sheet downloads; the JSON operations are RPCs only (ADR 0006 §6).
	mux := http.NewServeMux()
	m.Routes(mux, httpx.Chain{withScope(me)})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/tax/years/2026/params", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("params route: %d %s, want 404 (the REST twin is retired)", rec.Code, rec.Body)
	}
	if _, pattern := mux.Handler(httptest.NewRequest("GET", "/api/tax/years/2026/sheet.csv", nil)); pattern != SheetPaths[0] {
		t.Errorf("sheet download route: %q", pattern)
	}
}

// TestRegisterAgents: each of the four registers gets its read tool, its plan tool only with a
// planner, and the action its plan records (taxworkroom's action is its own), and the core keeps
// none of them, so a register disabled on its own takes them with it (ADR 0001 §6).
func TestRegisterAgents(t *testing.T) {
	type agentOf func(*Module) (RegisterAgent, error)
	registers := []struct {
		name       string
		agent      agentOf
		read, plan string
		action     string
	}{
		{"taxtrips", (*Module).TripsAgent, ToolListTrips, ToolPlanTrip, ActionTripPlan},
		{"taxpurchases", (*Module).PurchasesAgent, ToolListPurchases, ToolPlanPurchases, ActionPurchaseDecide},
		{"taxinsurance", (*Module).InsuranceAgent, ToolListInsurances, ToolPlanInsurance, ActionInsuranceSet},
		{"taxworkroom", (*Module).ArbeitszimmerAgent, ToolArbeitszimmerStatus, ToolPlanArbeitszimmer, ""},
	}
	for _, planner := range []agenttools.Planner{nil, nopPlanner{}} {
		m, err := NewModule(Deps{DB: nopDB{}, Jobs: &recordingInserter{}, Logger: discard, Planner: planner})
		if err != nil {
			t.Fatal(err)
		}
		core := map[string]bool{}
		for _, tl := range m.Tools() {
			core[tl.Name()] = true
		}
		kinds := map[string]bool{}
		for _, a := range m.Actions() {
			kinds[a.Kind()] = true
		}
		for _, r := range registers {
			ag, err := r.agent(m)
			if err != nil {
				t.Fatalf("%s: %v", r.name, err)
			}
			want := []string{r.read}
			if planner != nil {
				want = append(want, r.plan)
			}
			var got []string
			for _, tl := range ag.Tools {
				got = append(got, tl.Name())
				if core[tl.Name()] {
					t.Errorf("%s: the core registers %s too", r.name, tl.Name())
				}
			}
			if !slices.Equal(got, want) {
				t.Errorf("%s (planner %v): tools %v, want %v", r.name, planner != nil, got, want)
			}
			var acts []string
			for _, a := range ag.Actions {
				acts = append(acts, a.Kind())
				if kinds[a.Kind()] {
					t.Errorf("%s: the core registers the action %s too", r.name, a.Kind())
				}
			}
			if wantActs := slices.DeleteFunc([]string{r.action}, func(k string) bool { return k == "" }); !slices.Equal(acts, wantActs) {
				t.Errorf("%s: actions %v, want %v", r.name, acts, wantActs)
			}
		}
	}
}

// nopPlanner is a planner that is never called: the plan tools are only built.
type nopPlanner struct{}

func (nopPlanner) Plan(context.Context, scope.Scope, agenttools.Proposal) (agenttools.PlanResult, error) {
	return agenttools.PlanResult{}, errors.New("not called")
}

type fakeToolUC struct{ uc *fakeUseCases }

func (f fakeToolUC) Overview(ctx context.Context, sc scope.Scope, y int) (Overview, error) {
	return f.uc.Overview(ctx, sc, y)
}
func (f fakeToolUC) Findings(ctx context.Context, sc scope.Scope, y int, all bool) ([]Finding, Locale, error) {
	return f.uc.Findings(ctx, sc, y, all)
}
func (f fakeToolUC) FindingsFreshness(_ context.Context, sc scope.Scope, y int) (Year, Freshness, error) {
	return defaultYear(y, sc), f.uc.fresh, nil
}
func (f fakeToolUC) Snapshot(context.Context, scope.Scope, int) (Snapshot, error) {
	return f.uc.snap, nil
}

func TestToolHandlers(t *testing.T) {
	uc := fakeToolUC{fakeUC()}
	ctx := context.Background()
	sum, err := taxSummary(ctx, uc, me, YearInput{Year: 2025})
	if err != nil {
		t.Fatal(err)
	}
	if len(sum.Variants) != 2 || sum.Recommended != "joint" || sum.OpenFinds != 1 || sum.Disclaimer == "" || len(sum.Persons) != 2 {
		t.Errorf("summary %+v", sum)
	}
	fs, err := listFindingsForAgent(ctx, uc, me, FindingsInput{Year: 2025})
	if err != nil || len(fs.Findings) != 1 || fs.Findings[0].Effect != "300.00" || fs.Findings[0].Ref == "" ||
		fs.Findings[0].Deadline != "2026-12-15" || len(fs.Findings[0].Sources) != 1 || fs.Groups != nil {
		t.Errorf("findings %+v %v", fs, err)
	}
	// Grouped by rule, with a plan_tax_findings hint naming the ids.
	fs, err = listFindingsForAgent(ctx, uc, me, FindingsInput{Year: 2025, GroupByRule: true, IDsOnly: true})
	if err != nil || len(fs.Groups) != 1 || fs.Groups[0].Count != 1 || fs.Groups[0].Fix.Tool != ToolPlanFindings ||
		fs.Findings[0].Title != "" || fs.Groups[0].IDs[0] != fs.Findings[0].ID {
		t.Errorf("grouped %+v %v", fs, err)
	}

	gross := 80000.0
	cases := []struct {
		name string
		in   ScenarioInput
		ok   bool
		best string
	}{
		{"one earner from scratch", ScenarioInput{Year: 2026, Persons: []ScenarioPerson{{Role: "owner", GrossWage: &gross}, {Role: "spouse"}}}, true, "joint"},
		{"single", ScenarioInput{Year: 2026, Persons: []ScenarioPerson{{Role: "owner", GrossWage: &gross}}}, true, "separate"},
		{"based on current data", ScenarioInput{Year: 2025, BaseOnCurrent: true, Persons: []ScenarioPerson{{Role: "owner", Ruerup: 5000}}}, true, "joint"},
		{"no persons", ScenarioInput{Year: 2026}, false, ""},
		{"unsupported year", ScenarioInput{Year: 2019, Persons: []ScenarioPerson{{Role: "owner"}}}, false, ""},
	}
	for _, c := range cases {
		out, err := estimate(ctx, uc, me, c.in)
		if (err == nil) != c.ok || (c.ok && out.Best != c.best) {
			t.Errorf("%s: %+v %v", c.name, out, err)
		}
	}
	// A Rürup contribution lowers the estimate against the current data.
	base, _ := estimate(ctx, uc, me, ScenarioInput{Year: 2025, BaseOnCurrent: true})
	more, _ := estimate(ctx, uc, me, ScenarioInput{Year: 2025, BaseOnCurrent: true, Persons: []ScenarioPerson{{Role: "owner", Ruerup: 5000}}})
	if !dec(more.Variants[0].Total).LessThan(dec(base.Variants[0].Total)) {
		t.Errorf("Rürup does not lower the tax: %s vs %s", more.Variants[0].Total, base.Variants[0].Total)
	}
}
