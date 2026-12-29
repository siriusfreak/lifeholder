package server

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/host"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/pack"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The startup report (ADR 0001 §11): every compiled unit with what became of it, the units that
// hold the system role, their egress, the agent tools they add and where their code comes from.
// One log line at the start ("units"), and GET /api/units for Settings → System's «Units» card.

// UnitsPath answers the report to a signed-in member.
const UnitsPath = "/api/units"

// Unit statuses.
const (
	unitEnabled       = "enabled"
	unitDisabled      = "disabled"       // LIFEHOLDER_DISABLE names it
	unitDependency    = "dependency"     // a unit it requires is left out
	unitNotConfigured = "not_configured" // activation when_configured without its configuration
	unitNotApplicable = "not_applicable" // no enabled pack is for its countries; a pack not enabled
)

// unitEntry is one unit of the report.
type unitEntry struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Status   string `json:"status"`
	Requires string `json:"requires,omitempty"`
	Version  string `json:"version"`
	// Module and Package are its provenance: the Go module (from the build info) and package.
	Module       string   `json:"module"`
	Package      string   `json:"package,omitempty"`
	Title        string   `json:"title,omitempty"`
	SystemFanout string   `json:"system_fanout,omitempty"`
	Egress       []string `json:"egress,omitempty"`
	Tools        []string `json:"tools,omitempty"`
	Countries    []string `json:"countries,omitempty"`
}

// unitReport is the report's JSON.
type unitReport struct {
	Profile string      `json:"profile"`
	Units   []unitEntry `json:"units"`
}

// buildUnitReport lists the core's components, the plugins and the compiled packs, each with its
// status: the plan's (configuration, dependency), the graph's absent units (not configured, not
// applicable, dependency) and the enabled packs.
func buildUnitReport(plan unitPlan, absent []host.Absent, packs *pack.Set, tools *agenttools.Registry) unitReport {
	off := map[string]unitOff{}
	for _, o := range plan.off {
		off[o.unit] = o
	}
	gone := map[string]host.Absent{}
	for _, a := range absent {
		gone[a.Unit] = a
	}
	var toolNames []string
	if tools != nil {
		toolNames = tools.Names()
	}
	rep := unitReport{Profile: plan.profile}
	for _, c := range plan.comps {
		e := unitEntry{ID: c.name, Kind: "module", Status: unitEnabled, Version: version, Module: modulePathOfBinary()}
		if d := c.plugin; d != nil {
			prov := plugin.ProvenanceOf(d.Package())
			e.Kind, e.Version, e.Module, e.Package = string(plugin.KindPlugin), d.Manifest.Version, prov.Module, prov.Package
			e.Title, e.SystemFanout, e.Egress, e.Countries = d.Manifest.Title["en"], d.Manifest.SystemFanout,
				d.Manifest.Egress, d.Manifest.Countries
			for _, n := range toolNames {
				if strings.HasPrefix(n, c.name+"_") {
					e.Tools = append(e.Tools, n)
				}
			}
		}
		if o, ok := off[c.name]; ok {
			e.Status, e.Requires = unitDisabled, o.requires
			switch {
			case o.pack != "":
				e.Status = unitNotApplicable
			case o.requires != "":
				e.Status = unitDependency
			}
		} else if a, ok := gone[c.name]; ok {
			switch {
			case a.Requires != "":
				e.Status, e.Requires = unitDependency, a.Requires
			case errors.Is(a.Err, errNotApplicable):
				e.Status = unitNotApplicable
			default:
				e.Status = unitNotConfigured
			}
		} else if !plan.known[c.name] {
			continue
		}
		rep.Units = append(rep.Units, e)
	}
	enabled := packs.IDs()
	for _, m := range pack.Compiled() {
		e := unitEntry{ID: m.ID, Kind: string(plugin.KindPack), Status: unitNotApplicable, Version: m.Version,
			Module: modulePathOfBinary(), Countries: []string{m.Country}}
		if slices.Contains(enabled, m.ID) {
			e.Status = unitEnabled
		}
		rep.Units = append(rep.Units, e)
	}
	return rep
}

// modulePathOfBinary is the module of the server and the core ("lifeholder"; in a distribution the
// public module it requires, not the distribution's own).
func modulePathOfBinary() string {
	return plugin.ProvenanceOf("github.com/siriusfreak/lifeholder/server").Module
}

// logUnitReport writes the report's log line: the unit ids per status, the units with the system
// role and the plugins with their versions and egress. A process whose every unit is enabled and
// that links no plugin logs only the counts.
func logUnitReport(ctx context.Context, logger *slog.Logger, rep unitReport) {
	byStatus := map[string][]string{}
	var fanout, plugins []string
	for _, u := range rep.Units {
		byStatus[u.Status] = append(byStatus[u.Status], u.ID)
		if u.SystemFanout != "" && u.Status == unitEnabled {
			fanout = append(fanout, u.ID)
		}
		if u.Kind == string(plugin.KindPlugin) {
			p := u.ID + "@" + u.Version + " (" + u.Status
			if len(u.Egress) > 0 {
				p += "; egress " + strings.Join(u.Egress, " ")
			}
			plugins = append(plugins, p+")")
		}
	}
	attrs := []any{"profile", rep.Profile, "enabled", len(byStatus[unitEnabled])}
	for _, st := range []string{unitDisabled, unitDependency, unitNotConfigured, unitNotApplicable} {
		if ids := byStatus[st]; len(ids) > 0 {
			attrs = append(attrs, st, strings.Join(ids, ","))
		}
	}
	if len(fanout) > 0 {
		attrs = append(attrs, "system_fanout", strings.Join(fanout, ","))
	}
	if len(plugins) > 0 {
		attrs = append(attrs, "plugins", strings.Join(plugins, ", "))
	}
	logger.InfoContext(ctx, "units", attrs...)
}

// unitsHandler is GET /api/units: the report for any signed-in member.
func unitsHandler(rep *atomic.Pointer[unitReport]) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := scope.Require(r.Context()); err != nil {
			httpx.WriteProblem(w, r, http.StatusUnauthorized, "unauthenticated", "no member")
			return
		}
		cur := rep.Load()
		if cur == nil {
			cur = &unitReport{Units: []unitEntry{}}
		}
		httpx.WriteJSON(w, http.StatusOK, cur)
	})
}
