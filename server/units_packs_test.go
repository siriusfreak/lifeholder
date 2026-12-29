package server

import (
	"slices"
	"testing"
)

// A pack module is built only when its pack is enabled (ADR 0004 §6, K10's root request): the
// official binary with no pack enabled leaves the German modules out, and the startup report says
// not_applicable; an optional component requiring one goes with it; one that may not be left out
// stops the start.
func TestPlanWithPacks(t *testing.T) {
	plan, err := planUnits(allComponents(nil), profileOfficial, "")
	if err != nil {
		t.Fatal(err)
	}
	same, err := plan.withPacks([]string{"de"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(same.enabled, plan.enabled) || len(same.off) != 0 {
		t.Fatalf("with de enabled the plan changed: %v off %v", same.enabled, same.off)
	}
	none, err := plan.withPacks(nil)
	if err != nil {
		t.Fatal(err)
	}
	var gone []string
	for _, o := range none.off {
		if o.pack != "de" || o.reason() != "pack" {
			t.Errorf("%+v: want pack de", o)
		}
		gone = append(gone, o.unit)
	}
	slices.Sort(gone)
	if want := []string{"health", "pension", "taxextras", "taxunterhalt", "taxworkroom"}; !slices.Equal(gone, want) {
		t.Fatalf("left out %v, want %v", gone, want)
	}
	for _, u := range gone {
		if none.has(u) || !none.absent(u) {
			t.Errorf("%s is still built", u)
		}
	}
	if !none.has("retention") || !none.has("tax") {
		t.Error("retention (wants pension) and tax (uses health) must stay")
	}
	rep := buildUnitReport(none, nil, nil, nil)
	for _, e := range rep.Units {
		if slices.Contains(gone, e.ID) && e.Status != unitNotApplicable {
			t.Errorf("report: %s is %s, want %s", e.ID, e.Status, unitNotApplicable)
		}
	}

	// Along requires: an optional dependent goes, a mandatory one stops the start.
	comps := []component{{name: "core"}, {name: "de-only", optional: true, pack: "de"},
		{name: "follower", optional: true, requires: []string{"de-only"}}}
	p, err := planUnits(comps, profileOfficial, "")
	if err != nil {
		t.Fatal(err)
	}
	q, err := p.withPacks(nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(q.enabled, []string{"core"}) || q.off[1].requires != "de-only" || q.off[1].reason() != "dependency" {
		t.Fatalf("enabled %v off %+v", q.enabled, q.off)
	}
	comps[2].optional = false
	if p, err = planUnits(comps, profileOfficial, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := p.withPacks(nil); err == nil {
		t.Fatal("a mandatory unit requiring a pack module whose pack is off must stop the start")
	}
}
