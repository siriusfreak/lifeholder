package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/emergency"
	"github.com/siriusfreak/lifeholder/internal/export"
	"github.com/siriusfreak/lifeholder/internal/home"
	"github.com/siriusfreak/lifeholder/internal/identity"
	identport "github.com/siriusfreak/lifeholder/internal/identity/port"
	"github.com/siriusfreak/lifeholder/internal/notify"
	"github.com/siriusfreak/lifeholder/sdk/db"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/host"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// componentGraph is the core's graph of the official profile with nothing disabled, without
// building it (no database, no module).
func componentGraph(t *testing.T) *host.Graph {
	t.Helper()
	plan, err := planUnits(components(), profileOfficial, "")
	if err != nil {
		t.Fatal(err)
	}
	hc := plan.graphComponents(components())
	for i := range hc {
		hc[i].Build = func(host.Host) (module.Module, error) { return nil, nil }
	}
	g, err := host.NewGraph(hc...)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

// TestComponentBuildOrder pins the order the core's modules are constructed in: topological over
// the components' requires, ties in the declared order (the start order, which the composition
// golden pins as start_order). A change here comes from a changed edge: review it with that edge.
func TestComponentBuildOrder(t *testing.T) {
	want := []string{"identity", "documents", "invest", "shipments", "mail", "drive", "calendar", "search", "agent",
		"pipelines", "tasks", "finance", "payroll", "subscriptions", "health", "reports", "budget", "notify", "receivables",
		"forecast", "mcp", "networth", "cases", "prices", "dunning", "permits", "emergency", "cash", "history", "fx", "tax",
		"taxworkroom", "taxpurchases", "taxinsurance", "taxextras", "taxunterhalt", "taxbescheid", "taxtrips", "inventory",
		"rent", "pension", "fees", "share", "syshealth", "retention", "utilities", "settle", "llmlog", "comments", "export"}
	if got := componentGraph(t).Order(); !slices.Equal(got, want) {
		t.Errorf("build order changed:\n got %q\nwant %q", got, want)
	}
}

// TestHostRefusesTheSystemRole: the root's host hands no unit the system role (ADR 0001 §7: only a
// declared system fan-out gets AsSystem, and none is declared through the host yet). A Build or
// Bind that asks for it fails naming the unit, in Build as in Bind; the scoped path stays open.
func TestHostRefusesTheSystemRole(t *testing.T) {
	for _, step := range []string{"build", "bind"} {
		t.Run(step, func(t *testing.T) {
			probe := func(h host.Host) { h.DB() }
			c := host.Component{Name: "probe", Build: func(h host.Host) (module.Module, error) {
				if h.Scoped() == nil {
					t.Error("no scoped path")
				}
				if step == "build" {
					probe(h)
				}
				return probeModule{}, nil
			}}
			if step == "bind" {
				c.Bind = func(b host.Binder) error { probe(b); return nil }
			}
			g, err := host.NewGraph(c)
			if err != nil {
				t.Fatal(err)
			}
			err = g.Build(func(unit string) host.Host {
				return &hostImpl{unit: unit, ports: g.Ports(), deps: wireDeps{Pools: &db.Pools{}}}
			})
			if err == nil {
				err = g.Bind()
			}
			var he *host.Error
			if !errors.As(err, &he) || he.Unit != "probe" || he.Op != "DB" || he.Step != step {
				t.Fatalf("the system role through the host: %v", err)
			}
		})
	}
}

// probeModule is the module of a test unit "probe".
type probeModule struct{ module.Base }

func (probeModule) Name() string                       { return "probe" }
func (probeModule) Routes(*http.ServeMux, httpx.Chain) {}

// TestComponentEdges: every edge names a component, and an edge is either hard or soft (the graph
// refuses both); the uses edges are what the binds and Lazy getters read, so a unit used by
// nobody is no hidden dependency.
func TestComponentEdges(t *testing.T) {
	comps := components()
	names := map[string]bool{}
	for _, c := range comps {
		names[c.name] = true
	}
	for _, c := range comps {
		if c.bind == nil && len(c.uses) > 0 && c.name != "tasks" {
			// tasks reads its uses through Lazy getters only (the deadlines list).
			t.Errorf("%s uses %v but has no bind", c.name, c.uses)
		}
		seen := map[string]bool{}
		for _, n := range slices.Concat(c.requires, c.wants, c.uses) {
			if !names[n] {
				t.Errorf("%s names %s, which is no component", c.name, n)
			}
			if seen[n] {
				t.Errorf("%s names %s twice (an edge is hard, wanted or used)", c.name, n)
			}
			seen[n] = true
		}
	}
}

// TestLazyPortsResolve: every Lazy getter of the composed app answers once newApp is done, the
// construction cycles of the graph (tasks' deadlines over subscriptions, tax and finance, which
// need tasks themselves) and the platform's ports (refs, chunkers, tool registries, decision engine,
// triggers, mail scope) alike.
func TestLazyPortsResolve(t *testing.T) {
	e := newE2E(t)
	if got := e.app.graph.Ports().Unresolved(); len(got) != 0 {
		t.Fatalf("Lazy ports nobody provides: %v", got)
	}
	if ph := e.app.graph.Ports().Phase(); ph != host.Bound {
		t.Fatalf("the graph is %s", ph)
	}
	// The cycle's far ends, which tasks reads through its Lazy getters, require tasks.
	comps := components()
	for _, c := range comps {
		if slices.Contains([]string{"subscriptions", "tax", "finance"}, c.name) && !slices.Contains(c.requires, "tasks") {
			t.Errorf("%s no longer requires tasks: tasks could read it at build", c.name)
		}
	}
}

// typeName is the adapter's type without the package ("exportFinance").
func typeName(v any) string {
	s := fmt.Sprintf("%T", v)
	return s[strings.LastIndex(s, ".")+1:]
}

// TestFanInContributions pins the fan-ins of list 15 (ADR 0002), which F2 turned into contributions
// to the extension points of notify, export, emergency and Home. The composition golden does not see
// them, so each is compared with the hand-written list the root had before (wave 0:
// wire_notify.go notifySubjects, wire_export.go exportSources and exportSummaries, wire_emergency.go
// wireEmergency, app.go's home.Deps): the same set, in the same order, of the same adapters.
func TestFanInContributions(t *testing.T) {
	e := newE2E(t)
	g, mods := e.app.graph, e.app.modules.Modules()

	t.Run("notify subjects", func(t *testing.T) {
		// Before: one reader switching over these five kinds (the order of a switch is no order).
		want := map[string]string{"task": "notifyTasks", "subscription": "notifySubscriptions", "tax_year": "notifyTaxYears",
			"bank_connection": "notifyConnections", "proposal": "notifyProposals"}
		got := map[string]string{}
		var kinds []string
		for _, c := range host.Contributions[notify.SubjectSource](g) {
			got[c.Value.Kind] = typeName(c.Value.Reader)
			kinds = append(kinds, c.Value.Kind)
		}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("subject sources %v, want %v", got, want)
		}
		// The module reads exactly the contributed kinds, in the units' order.
		if m := compModule[*notify.Module](t, mods).SubjectKinds(); !slices.Equal(m, kinds) ||
			!slices.Equal(kinds, []string{"bank_connection", "tax_year", "task", "subscription", "proposal"}) {
			t.Errorf("the module reads %v, the units contributed %v", m, kinds)
		}
	})

	t.Run("export parts", func(t *testing.T) {
		m := compModule[*export.Module](t, mods)
		var got []string
		for _, s := range m.Sources() {
			got = append(got, s.Name()+"="+typeName(s))
		}
		// Before: exportSources, in this order (the archive's README and manifest list the tables so).
		want := []string{"finance=exportFinance", "subscriptions=exportContracts", "tax=exportTax", "payroll=exportPayroll",
			"invest=exportInvest", "receivables=exportReceivables", "inventory=exportInventory", "tasks=exportTasks",
			"mail=exportMail", "comments=exportComments", "llmlog=exportLLMLog"}
		if !slices.Equal(got, want) {
			t.Errorf("export sources\n got %v\nwant %v", got, want)
		}
		// Before: one exportSummaries writing the tax sheets, then the binder.
		var sums []string
		for _, s := range m.Summaries() {
			sums = append(sums, typeName(s))
		}
		if want := []string{"exportTaxSheets", "exportBinder"}; !slices.Equal(sums, want) {
			t.Errorf("export summaries %v, want %v", sums, want)
		}
	})

	t.Run("emergency parts", func(t *testing.T) {
		var got []string
		for _, s := range compModule[*emergency.Module](t, mods).Sources() {
			got = append(got, s.Prefix()+"="+typeName(s))
		}
		// Before: wireEmergency's list, in this order (the pension module's DRV entry before the
		// payslips' one: the first of a source key wins).
		want := []string{"account=emergencyAccounts", "broker=emergencyBrokers", "subscription=emergencySubscriptions",
			"receivable=emergencyReceivables", "employer=emergencyEmployers", "pension=emergencyPensionModule",
			"pension=emergencyPension", "health=emergencyHealth", "document=emergencyDocuments", "permit=emergencyPermits",
			"rent=emergencyRent"}
		if !slices.Equal(got, want) {
			t.Errorf("emergency sources\n got %v\nwant %v", got, want)
		}
	})

	t.Run("home cards", func(t *testing.T) {
		var got []string
		for _, c := range host.Contributions[home.Card](g) {
			for _, p := range []struct {
				port string
				v    any
			}{{"money", c.Value.Money}, {"forecast", c.Value.Forecast}, {"sources", c.Value.Sources}} {
				if p.v != nil {
					got = append(got, c.Unit+":"+p.port+"="+typeName(p.v))
				}
			}
		}
		// Before: home.Deps{Money: homeMoney{finance}, Forecast: homeForecast{forecast}, Sources: homeSources{syshealth}}.
		if want := []string{"finance:money=homeMoney", "forecast:forecast=homeForecast", "syshealth:sources=homeSources"}; !slices.Equal(got, want) {
			t.Errorf("home cards %v, want %v", got, want)
		}
	})

	t.Run("derived followers", func(t *testing.T) {
		// List 14 is not in the golden either: the followers per source, in module order, as the
		// root's legacy entries and the modules' own Derived supplied them before.
		d, err := e.app.modules.Derived()
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]string{"documents": typeNames(d.Documents), "transactions": typeNames(d.Transactions),
			"mail": typeNames(d.Mail), "extractions": typeNames(d.Extractions)}
		want := map[string]string{
			"documents": "finance.DocumentDerived payroll.DocumentDerived tax.DocumentDerived tax.NebenkostenDerived " +
				"taxbescheid.NoticeDerived *search.Index tasks.DocumentDerived subscriptions.DocumentDerived " +
				"inventory.DocumentDerived cases.DocumentDerived rent.DocumentDerived retention.DocumentDerived " +
				"utilities.DocumentDerived",
			"transactions": "tax.DonationDerived taxbescheid.NoticePaymentDerived *search.Index tasks.TransactionDerived " +
				"cases.TransactionDerived",
			"mail":        "*search.Index",
			"extractions": "finance.ReceiptDerived tax.ExtractionDerived",
		}
		for src, w := range want {
			if got[src] != w {
				t.Errorf("%s followers\n got %s\nwant %s", src, got[src], w)
			}
		}
	})

	t.Run("event handlers", func(t *testing.T) {
		// The golden sorts the handlers; the dispatcher runs them in this order (module order).
		want := "identity.settings_cache mail.history_start finance shipments.purchases payroll tax tax_notices tax_filed_guard search.index " +
			"pipelines tasks subscriptions health budget notify receivables networth inventory dunning rent pension permits " +
			"fees utilities settle comments"
		if got := strings.Join(e.app.handlerNames, " "); got != want {
			t.Errorf("handlers\n got %s\nwant %s", got, want)
		}
	})
}

// typeNames are the dynamic types of xs, space-separated.
func typeNames[T any](xs []T) string {
	out := make([]string, len(xs))
	for i, x := range xs {
		out[i] = fmt.Sprintf("%T", x)
	}
	return strings.Join(out, " ")
}

// TestHouseholdRegions: the host's region resolver reads the household's own region and time zone
// from the settings port, and falls back to the installation default when they cannot be read.
func TestHouseholdRegions(t *testing.T) {
	ctx, sc := context.Background(), scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	res := householdRegions(identport.FixedSettings{Region: "DE-BY", Timezone: "Europe/Vienna"}, discardLogger())
	cal, rules := res.For(ctx, sc)
	if cal.Code() != "DE-BY" || cal.Location().String() != "Europe/Vienna" || rules == nil {
		t.Fatalf("calendar %s in %s", cal.Code(), cal.Location())
	}
	cal, _ = householdRegions(failingSettings{}, discardLogger()).For(ctx, sc)
	if def := region.Default(); cal.Code() != def.Code {
		t.Fatalf("calendar %s, want the default %s", cal.Code(), def.Code)
	}
}

type failingSettings struct{}

func (failingSettings) Settings(context.Context, scope.Scope) (identport.Household, error) {
	return identport.Household{}, fmt.Errorf("settings down")
}

// TestIdentitySettingsHandler: the household settings cache follows identity.household_updated
// through the dispatcher, so a change another process made reaches this one with the event rather
// than after the cache's 30 s.
func TestIdentitySettingsHandler(t *testing.T) {
	e := newE2E(t)
	sc := compMember(t, e)
	settings := compModule[*identity.Module](t, e.app.modules.Modules()).Service()
	before, err := settings.Settings(e.ctx, sc)
	if err != nil {
		t.Fatal(err)
	}
	// Another process changes the region: this one still answers from its cache.
	if err := e.db.AsSystem(e.ctx, "test: another process", func(tx pgx.Tx) error {
		_, err := tx.Exec(e.ctx, `UPDATE households SET region = 'DE-BY' WHERE id = $1`, sc.HouseholdID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if h, _ := settings.Settings(e.ctx, sc); h.Region != before.Region {
		t.Fatalf("the cache answered %s before the event", h.Region)
	}
	handlers, err := e.app.modules.EventHandlers()
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(handlers, func(h events.Handler) bool { return h.Name() == "identity.settings_cache" })
	if i < 0 {
		t.Fatal("the dispatcher has no identity.settings_cache handler")
	}
	if err := handlers[i].HandleEvent(e.ctx, events.Event{Kind: identport.KindHouseholdUpdated, HouseholdID: sc.HouseholdID}); err != nil {
		t.Fatal(err)
	}
	if h, err := settings.Settings(e.ctx, sc); err != nil || h.Region != "DE-BY" {
		t.Fatalf("after the event: %s, %v", h.Region, err)
	}
}
