package archtest

import (
	"slices"
	"strings"
	"testing"
)

// The import rules of the country packs (ADR 0004 §6), test imports included:
//
//   - no core package imports packs/**: a pack is found through the pack registry, never by name.
//     Only the composition root links them (the blank import of packs/de), and corePackImporters
//     lists the exceptions on their way out;
//   - packs/<p>/** imports the platform (internal/platform/**), the modules' ports
//     (internal/<m>/port/**), the generated API code (gen/**: a pack module serves its own
//     services, as pension and health do since K12), sdk/** once it exists, other packages of its
//     own pack and, during R2, internal/tax, internal/payroll and internal/invest for the adapters;
//     never another pack.

var packsPrefix = modulePrefix + "packs/"

// corePackImporters are the core packages that still import a pack. The list only shrinks.
var corePackImporters = []string{
	// The deprecated alias of packs/de/region (K4) for the importers region/de had: the
	// composition root's blank import and the region tests of ten modules (frist is deleted and
	// calendar's production code no longer imports it, K5).
	internalPrefix + "platform/region/de",
	// T5's one surcharge table, packs/de/data/social_insurance (ADR 0007 §3), read directly by
	// payroll's joint KV/PV split and tax's payroll parameters until it is a catalogue kind read
	// through the pack registry (K4's loader). German code on its way into packs/de: the tax system
	// (packs/de/tax) and payroll's German pack (ADR 0004 §6-7); health moved in with K12.
	internalPrefix + "payroll",
	internalPrefix + "tax",
}

// regimeTestImporters are the core modules whose German law moved into packs/de/regimes (K9, ADR
// 0004 §5): their tests run the register with that law, so they may import it, from test files
// only, until those tests move into the pack. The list only shrinks.
var regimeTestImporters = []string{
	internalPrefix + "dunning",
	internalPrefix + "inventory",
	internalPrefix + "permits",
	internalPrefix + "receivables",
	internalPrefix + "rent",
	internalPrefix + "shipments",
	internalPrefix + "subscriptions",
	internalPrefix + "utilities",
}

// regimeTestImport reports whether a test of pkg may import imp: the German regimes for the modules
// whose law they are.
func regimeTestImport(pkg, imp string) bool {
	return strings.HasPrefix(imp, packsPrefix+"de/regimes") && slices.Contains(regimeTestImporters, pkg)
}

// packR2Adapters are the module trees a pack may import during R2, for its adapters.
var packR2Adapters = []string{"tax", "payroll", "invest"}

// packOf returns the pack of a package path ("de" for .../packs/de/region), false outside packs/.
func packOf(importPath string) (string, bool) {
	rest, ok := strings.CutPrefix(importPath, packsPrefix)
	if !ok {
		return "", false
	}
	id, _, _ := strings.Cut(rest, "/")
	return id, true
}

// packViolation reports why pkg may not import imp under the pack rules, or "" when it may.
func packViolation(pkg, imp string) string {
	from, fromPack := packOf(pkg)
	to, toPack := packOf(imp)
	if !fromPack {
		if toPack && !isCompositionRoot(pkg) && !slices.Contains(corePackImporters, pkg) {
			return "no core package imports a pack: ask the pack registry (sdk/pack)"
		}
		return ""
	}
	switch {
	case toPack && to == from:
		return ""
	case toPack:
		return "packs do not import each other"
	case !strings.HasPrefix(imp, modulePrefix):
		return "" // the standard library and third-party modules
	case strings.HasPrefix(imp, internalPrefix+"platform/") || strings.HasPrefix(imp, modulePrefix+"sdk/") ||
		strings.HasPrefix(imp, modulePrefix+"gen/"):
		return ""
	}
	m, ok := top(imp)
	if !ok {
		return "a pack imports the platform, the modules' ports and sdk/ only"
	}
	if port := internalPrefix + m + "/port"; imp == port || strings.HasPrefix(imp, port+"/") {
		return ""
	}
	if slices.Contains(packR2Adapters, m) {
		return "" // R2: the German adapters over tax, payroll and invest
	}
	return "a pack talks to a module through internal/<m>/port only"
}

func TestPackImportRules(t *testing.T) {
	for _, tc := range []struct {
		pkg, imp string
		ok       bool
	}{
		{compositionRoot, packsPrefix + "de", true},
		{mainPackage, packsPrefix + "de", true},
		{internalPrefix + "platform/region/de", packsPrefix + "de/region", true},
		{internalPrefix + "platform/region", packsPrefix + "de/region", false},
		{internalPrefix + "calendar", packsPrefix + "de", false},
		{modulePrefix + "cmd/lhcodemod", packsPrefix + "de", false},
		{packsPrefix + "de", packsPrefix + "de/region", true},
		{packsPrefix + "de/region", internalPrefix + "platform/region", true},
		{packsPrefix + "de", internalPrefix + "tax", true},
		{packsPrefix + "de/tax", internalPrefix + "payroll/datev", true},
		{packsPrefix + "de", internalPrefix + "finance/port", true},
		{packsPrefix + "de", internalPrefix + "finance", false},
		{packsPrefix + "de", packsPrefix + "nl", false},
		{packsPrefix + "nl/region", packsPrefix + "de/region", false},
		{packsPrefix + "de", modulePrefix + "sdk/pack", true},
		{packsPrefix + "de", modulePrefix + "migrations", false},
		{packsPrefix + "de", "go.yaml.in/yaml/v3", true},
		// K12: the pack modules pension and health serve their generated services and keep their
		// own port; a core module reaches them only through the composition root.
		{packsPrefix + "de/pension", modulePrefix + "gen/go/lifeholder/pension/v1/pensionv1connect", true},
		{packsPrefix + "de/pension", packsPrefix + "de/pension/port", true},
		{packsPrefix + "de/health", packsPrefix + "de/data/social_insurance", true},
		{packsPrefix + "de/health", internalPrefix + "tasks/port", true},
		{packsPrefix + "de/health", internalPrefix + "tasks", false},
		{packsPrefix + "de/pension", internalPrefix + "documents", false},
		{internalPrefix + "emergency", packsPrefix + "de/health", false},
		{internalPrefix + "reports", packsPrefix + "de/health/port", false},
		{compositionRoot, packsPrefix + "de/pension", true},
		{packsPrefix + "nl", packsPrefix + "de/pension/port", false},
	} {
		if got := packViolation(tc.pkg, tc.imp) == ""; got != tc.ok {
			t.Errorf("%s -> %s: allowed=%v, want %v", tc.pkg, tc.imp, got, tc.ok)
		}
	}
	for _, tc := range []struct {
		pkg, imp string
		ok       bool
	}{
		{internalPrefix + "rent", packsPrefix + "de/regimes/rent", true},
		{internalPrefix + "rent", packsPrefix + "de/region", false},
		{internalPrefix + "finance", packsPrefix + "de/regimes/rent", false},
	} {
		if got := regimeTestImport(tc.pkg, tc.imp); got != tc.ok {
			t.Errorf("test of %s -> %s: allowed=%v, want %v", tc.pkg, tc.imp, got, tc.ok)
		}
	}
}

// TestPackImports enforces the rules on the real package graph.
func TestPackImports(t *testing.T) {
	still := map[string]bool{}
	for _, tags := range buildTags {
		pkgs := listPackages(t, tags)
		if len(pkgs) < 20 {
			t.Fatalf("go list -tags=%q found only %d packages", tags, len(pkgs))
		}
		for _, p := range pkgs {
			tests := slices.Concat(p.TestImports, p.XTestImports)
			for _, imp := range slices.Concat(p.Imports, tests) {
				if why := packViolation(p.ImportPath, imp); why != "" &&
					!(slices.Contains(tests, imp) && !slices.Contains(p.Imports, imp) && regimeTestImport(p.ImportPath, imp)) {
					t.Errorf("%s imports %s (tags %q): %s", p.ImportPath, imp, tags, why)
				}
				if _, toPack := packOf(imp); toPack && slices.Contains(corePackImporters, p.ImportPath) {
					still[p.ImportPath] = true
				}
			}
		}
	}
	for _, p := range corePackImporters {
		if !still[p] {
			t.Logf("%s no longer imports a pack: drop it from corePackImporters", p)
		}
	}
}
