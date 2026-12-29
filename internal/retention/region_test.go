package retention

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/siriusfreak/lifeholder/internal/platform/region/de"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// fixedRegions is a Deps.Regions that answers one region for every household and records who
// asked.
type fixedRegions struct {
	region.Region
	mu    sync.Mutex
	asked []scope.Scope
}

func (f *fixedRegions) For(_ context.Context, sc scope.Scope) (region.Calendar, region.DeadlineRules) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, sc)
	return f.Calendar, f.Rules
}

func (f *fixedRegions) askedFor(sc scope.Scope) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Contains(f.asked, sc)
}

// slowAppeal is a region whose appeal against a tax notice runs ten years, so it, and not the
// Festsetzungsfrist, decides how long tax papers are kept.
type slowAppeal struct{ region.DeadlineRules }

func (slowAppeal) AppealKinds() []region.AppealKindSpec {
	return []region.AppealKindSpec{{Kind: "xx:slow", Documents: []string{"tax_notice"},
		Term: region.Term{Kind: region.Procedural, Length: region.Duration{Years: 10}}}}
}

func (slowAppeal) Appeal(kind region.AppealKind, issued time.Time, _ region.Channel) (region.Deadline, bool) {
	if kind != "xx:slow" {
		return region.Deadline{}, false
	}
	return region.Deadline{Served: issued, Due: issued.AddDate(10, 0, 0)}, true
}

// region/de registers the German regions, so region.Default() is DE-BE: the installation default
// the other tests of this package were written for (their Deps.Regions stay nil).
func TestRegionDefaultIsBerlin(t *testing.T) {
	if d := region.Default(); d.Code != de.DefaultRegion {
		t.Fatalf("installation default %s; the tests assume %s", d.Code, de.DefaultRegion)
	}
}

// The Einspruch is the appeal against a tax notice of a German region; a region without one adds
// no bound; a region whose appeal outlasts the Festsetzungsfrist keeps the papers until it ends.
func TestTaxAppealOfTheRegion(t *testing.T) {
	issued := day("2027-09-27")
	if a, ok := taxAppeal(de.Berlin().Rules, issued); !ok || !a.Due.Equal(day("2027-11-01")) {
		t.Errorf("Berlin: %v %v", a.Due, ok)
	}
	by, _ := region.Lookup("DE-BY")
	if a, ok := taxAppeal(by.Rules, issued); !ok || !a.Due.Equal(day("2027-11-02")) {
		t.Errorf("Bavaria (Allerheiligen): %v %v", a.Due, ok)
	}
	if _, ok := taxAppeal(region.Neutral().Rules, issued); ok {
		t.Error("neutral region has an appeal")
	}

	d := doc("receipt", "Fachbuch", "Werbungskosten", "2026-03-10")
	d.TaxYear = ptr(2026)
	c := Context{Viewer: me, Bescheide: map[int]Bescheid{2026: {Issued: issued}}}
	if dec := Decide(d, c); dec.KeepUntil == nil || !dec.KeepUntil.Equal(day("2031-12-31")) {
		t.Errorf("default rules: %+v", dec)
	}
	c.Rules = region.Neutral().Rules
	if dec := Decide(d, c); dec.KeepUntil == nil || !dec.KeepUntil.Equal(day("2031-12-31")) {
		t.Errorf("neutral rules: %+v", dec)
	}
	c.Rules = slowAppeal{region.Neutral().Rules}
	if dec := Decide(d, c); dec.KeepUntil == nil || !dec.KeepUntil.Equal(day("2037-09-27")) {
		t.Errorf("slow appeal: %+v", dec)
	}
}

// Deps.Regions reaches the service, which asks it in the caller's scope.
func TestRegionsOfTheHousehold(t *testing.T) {
	slow := &fixedRegions{Region: region.Region{Code: "XX", Calendar: region.Neutral().Calendar,
		Rules: slowAppeal{region.Neutral().Rules}}}
	f := newFixture(t, "2027-12-01")
	catalog, err := events.NewCatalog(KindSpecs()...)
	if err != nil {
		t.Fatal(err)
	}
	m, err := New(Deps{DB: f.db, Publisher: events.NewOutbox(catalog, f.jobs, f.clk), Jobs: f.jobs, Logger: discard,
		Regions: slow})
	if err != nil || m.svc.regions != slow {
		t.Fatalf("New: %v, regions %v", err, m.svc.regions)
	}
	f.svc.regions = slow
	a := f.hh.A
	c, err := f.svc.ruleContext(context.Background(), a, nil)
	if err != nil {
		t.Fatal(err)
	}
	if ks := c.rules().AppealKinds(); len(ks) != 1 || ks[0].Kind != "xx:slow" {
		t.Errorf("context rules %+v, want the household's", ks)
	}
	if !slow.askedFor(a) {
		t.Errorf("regions not asked in the caller's scope: %+v", slow.asked)
	}
}
