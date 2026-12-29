package syshealth

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/siriusfreak/lifeholder/sdk/module"
)

// The capabilities the platform collects from this module (ADR 0002 §1, sdk/module).

var _ module.HealthSourcesProvider = (*Module)(nil)

// HealthSources implements module.HealthSourcesProvider: the LLM (every job on an LLM queue that no
// other source names) and the remaining background jobs.
func (*Module) HealthSources() []module.HealthSource {
	return []module.HealthSource{{Key: SourceLLM, Integration: true}, {Key: SourceJobs}}
}

// CheckSources compares the sources the modules declare (module.Set.HealthSources) with the table
// the service classifies jobs by (sources, model.go). Until the service reads the declared sources
// itself, a source a module adds, drops or changes stops startup here instead of going unseen.
func (*Module) CheckSources(declared []module.HealthSource) error {
	byKey := map[string]module.HealthSource{}
	for _, d := range declared {
		byKey[d.Key] = d
	}
	var diffs []string
	for _, def := range sources {
		d, ok := byKey[def.Key]
		delete(byKey, def.Key)
		switch {
		case !ok:
			diffs = append(diffs, def.Key+": not declared by any module")
		case !slices.Equal(slices.Sorted(slices.Values(d.Kinds)), slices.Sorted(slices.Values(def.Kinds))) ||
			d.StaleAfter != def.StaleAfter || d.Integration != def.Integration || d.PerMember != def.PerMember:
			diffs = append(diffs, fmt.Sprintf("%s: declared %+v, the service has %+v", def.Key, d, def))
		}
	}
	for _, k := range slices.Sorted(maps.Keys(byKey)) {
		diffs = append(diffs, k+": declared, unknown to the service")
	}
	if len(diffs) > 0 {
		return fmt.Errorf("syshealth: health sources differ: %s", strings.Join(diffs, "; "))
	}
	return nil
}
