package export

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
)

// UseParts hands the module the parts the units contributed (ADR 0001 §5: the graph's Bind, once
// every unit is built); they replace Deps.Sources and Deps.Summaries. A part with neither, or a
// source name two parts use, is an error. Call it once, before anything runs.
func (m *Module) UseParts(parts ...Part) error {
	sorted := slices.Clone(parts)
	slices.SortStableFunc(sorted, func(a, b Part) int { return cmp.Compare(a.Rank, b.Rank) })
	var sources []Source
	var summaries []Summaries
	seen := map[string]bool{}
	var errs []error
	for _, p := range sorted {
		if p.Source == nil && p.Summaries == nil {
			errs = append(errs, fmt.Errorf("export: the part of rank %d has neither a source nor summaries", p.Rank))
			continue
		}
		if p.Source != nil {
			if seen[p.Source.Name()] {
				errs = append(errs, fmt.Errorf("export: two parts name the source %q", p.Source.Name()))
				continue
			}
			seen[p.Source.Name()] = true
			sources = append(sources, p.Source)
		}
		if p.Summaries != nil {
			summaries = append(summaries, p.Summaries)
		}
	}
	if err := errors.Join(errs...); err != nil {
		return err
	}
	m.svc.sources, m.svc.summaries = sources, summaries
	m.deps.Sources, m.deps.Summaries = sources, summaries
	return nil
}

// Sources lists the module's table sources in the archive's order.
func (m *Module) Sources() []Source { return slices.Clone(m.svc.sources) }

// Summaries lists the module's summary sources in the archive's order.
func (m *Module) Summaries() []Summaries { return slices.Clone(m.svc.summaries) }
