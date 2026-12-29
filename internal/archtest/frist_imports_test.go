package archtest

import (
	"slices"
	"testing"
)

// The region port (ADR 0005 §3) replaced tasks/port/frist and calendar's Berlin holidays, and both
// are deleted (R-5, K5). Two rules keep it so:
//
//   - frist does not come back: no package has its path and none imports it;
//   - no production package imports internal/platform/region/de, the deprecated alias of the
//     German implementation in packs/de/region (K4), except the composition root, which links it (a
//     blank import, whose init registers the German regions): modules ask a region.Resolver, so they
//     keep working for a household of another country. Tests may link it (region.Default() is DE-BE
//     then).
const (
	fristPath    = internalPrefix + "tasks/port/frist"
	regionDEPath = internalPrefix + "platform/region/de"
)

var regionDEImporters = []string{compositionRoot, mainPackage}

func TestRegionImports(t *testing.T) {
	for _, tags := range buildTags {
		pkgs := listPackages(t, tags)
		if len(pkgs) < 20 {
			t.Fatalf("go list -tags=%q found only %d packages", tags, len(pkgs))
		}
		for _, p := range pkgs {
			if p.ImportPath == fristPath {
				t.Errorf("%s exists again (tags %q): it was deleted for the region port (sdk/region, ADR 0005)",
					fristPath, tags)
			}
			if slices.Contains(slices.Concat(p.Imports, p.TestImports, p.XTestImports), fristPath) {
				t.Errorf("%s imports %s (tags %q): use a region.Resolver (sdk/region, ADR 0005)",
					p.ImportPath, fristPath, tags)
			}
			if slices.Contains(p.Imports, regionDEPath) && !slices.Contains(regionDEImporters, p.ImportPath) {
				t.Errorf("%s imports %s (tags %q): use a region.Resolver, not the German implementation",
					p.ImportPath, regionDEPath, tags)
			}
		}
	}
}
