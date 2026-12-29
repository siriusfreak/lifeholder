package emergency

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
)

// Part is a unit's contribution to the binder (ADR 0001 §4, ADR 0002 list 15): a register its
// members may mark items from. The binder reads the parts in ascending Rank, parts of one rank in
// the order they were handed over (the units' order); the order decides which source's candidate
// wins when two return the same source key (the pension module's DRV entry before the payslips'),
// so the composition root gives the core's parts the ranks of their order since R1
// (server, wire_emergency.go).
type Part struct {
	Rank   int
	Source Source
}

// UseParts hands the module the parts the units contributed (ADR 0001 §5: the graph's Bind, once
// every unit is built); they replace Deps.Sources. A part without a source is an error. Call it
// once, before anything runs.
func (m *Module) UseParts(parts ...Part) error {
	sorted := slices.Clone(parts)
	slices.SortStableFunc(sorted, func(a, b Part) int { return cmp.Compare(a.Rank, b.Rank) })
	sources := make([]Source, 0, len(sorted))
	var errs []error
	for _, p := range sorted {
		if p.Source == nil {
			errs = append(errs, fmt.Errorf("emergency: the part of rank %d has no source", p.Rank))
			continue
		}
		sources = append(sources, p.Source)
	}
	if err := errors.Join(errs...); err != nil {
		return err
	}
	m.svc.sources, m.deps.Sources = sources, sources
	return nil
}

// Sources lists the registers in the order the binder reads them.
func (m *Module) Sources() []Source { return slices.Clone(m.svc.sources) }
