package archtest

import (
	"bytes"
	"encoding/json"
	"io"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/dbtest"
)

const internalPrefix = "github.com/siriusfreak/lifeholder/internal/"

// shared are internal trees every module may import: the platform, and nothing else.
var shared = []string{"platform"}

// outsideModules are internal trees that are not bounded contexts.
var outsideModules = []string{"platform", "web", "deps", "archtest"}

type goPackage struct {
	ImportPath   string
	Imports      []string
	TestImports  []string
	XTestImports []string
}

// buildTags are the tag sets the package-graph rules run on: the default build. Until R2 wave 7c
// (O2b) the overlay build (-tags private) was the second; that tag is gone (ADR 0010 §2 step 3,
// TestNoPrivateOverlay).
var buildTags = []string{""}

// listPackages lists the module's packages as a build with tags sees them ("" = none).
func listPackages(t *testing.T, tags string) []goPackage {
	t.Helper()
	cmd := exec.Command("go", "list", "-e", "-tags="+tags, "-json=ImportPath,Imports,TestImports,XTestImports", "github.com/siriusfreak/lifeholder/...")
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("go list: %v: %s", err, stderr.String())
	}
	var pkgs []goPackage
	dec := json.NewDecoder(&out)
	for {
		var p goPackage
		if err := dec.Decode(&p); err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		pkgs = append(pkgs, p)
	}
	return pkgs
}

// top returns the first path element under internal/ ("documents" for .../internal/documents/api).
func top(importPath string) (string, bool) {
	rest, ok := strings.CutPrefix(importPath, internalPrefix)
	if !ok {
		return "", false
	}
	name, _, _ := strings.Cut(rest, "/")
	return name, true
}

// modulePrefix is the module path and a slash. The paths below derive from it, so they follow a
// rename of the module.
var modulePrefix = strings.TrimSuffix(internalPrefix, "internal/")

// The composition root is the server (compositionRoot, package server: app.go and the wiring) and
// the official binary's main package (mainPackage), whose units.gen.go links the units of the build
// profile (lhbuild, ADR 0001 §8). Both may import anything.
var compositionRoot, mainPackage = modulePrefix + "server", modulePrefix + "cmd/lifeholder"

func isCompositionRoot(pkg string) bool { return pkg == compositionRoot || pkg == mainPackage }

// violation reports why pkg may not import imp, or "" when it may.
func violation(pkg, imp string) string {
	from, ok := top(pkg)
	if !ok {
		return "" // server, cmd/lifeholder, migrations: the composition root may import anything
	}
	to, ok := top(imp)
	if !ok || to == from {
		return ""
	}
	// The trees outside the modules are leaves next to the platform: they may use the platform
	// and nothing else, so none of them can become a back door into a module's internals.
	if slices.Contains(outsideModules, from) {
		if slices.Contains(shared, to) {
			return ""
		}
		if from == "platform" && !slices.Contains(outsideModules, to) {
			return "the platform must not depend on a module"
		}
		return "internal/" + from + " may import only the platform"
	}
	if slices.Contains(shared, to) {
		return ""
	}
	if !slices.Contains(outsideModules, to) {
		// internal/<a> may import internal/<b>/port only (§9.7).
		port := internalPrefix + to + "/port"
		if imp == port || strings.HasPrefix(imp, port+"/") {
			return ""
		}
		return "modules talk through internal/<b>/port only"
	}
	return "modules may import only the platform"
}

func TestViolationRules(t *testing.T) {
	tests := []struct {
		pkg, imp string
		ok       bool
	}{
		{"github.com/siriusfreak/lifeholder/internal/documents", "github.com/siriusfreak/lifeholder/sdk/db", true},
		{"github.com/siriusfreak/lifeholder/internal/documents", "github.com/siriusfreak/lifeholder/internal/documents/api", true},
		{"github.com/siriusfreak/lifeholder/internal/tax", "github.com/siriusfreak/lifeholder/internal/documents/port", true},
		{"github.com/siriusfreak/lifeholder/internal/tax", "github.com/siriusfreak/lifeholder/internal/documents/port/fake", true},
		{"github.com/siriusfreak/lifeholder/internal/tax", "github.com/siriusfreak/lifeholder/internal/documents", false},
		{"github.com/siriusfreak/lifeholder/internal/tax", "github.com/siriusfreak/lifeholder/internal/documents/api", false},
		{"github.com/siriusfreak/lifeholder/internal/tax", "github.com/siriusfreak/lifeholder/internal/documents/portability", false},
		{"github.com/siriusfreak/lifeholder/internal/tax", "github.com/siriusfreak/lifeholder/internal/web", false},
		// The platform left in internal/ after the flip (roadmap F10); sdk/** has its own rule
		// (sdk_module_test.go).
		{"github.com/siriusfreak/lifeholder/internal/platform/verify", "github.com/siriusfreak/lifeholder/internal/documents/port", false},
		{"github.com/siriusfreak/lifeholder/internal/platform/verify", "github.com/siriusfreak/lifeholder/internal/platform/regimes", true},
		{"github.com/siriusfreak/lifeholder/internal/platform/verify", "github.com/siriusfreak/lifeholder/sdk/db", true},
		{"github.com/siriusfreak/lifeholder/internal/platform/config", "github.com/siriusfreak/lifeholder/internal/web", false},
		{"github.com/siriusfreak/lifeholder/internal/platform/prompts", "github.com/siriusfreak/lifeholder/internal/deps", false},
		{"github.com/siriusfreak/lifeholder/internal/platform/prompts", "github.com/siriusfreak/lifeholder/internal/archtest", false},
		{"github.com/siriusfreak/lifeholder/internal/web", "github.com/siriusfreak/lifeholder/internal/documents", false},
		{"github.com/siriusfreak/lifeholder/internal/web", "github.com/siriusfreak/lifeholder/internal/documents/port", false},
		{"github.com/siriusfreak/lifeholder/internal/web", "github.com/siriusfreak/lifeholder/sdk/httpx", true},
		{"github.com/siriusfreak/lifeholder/internal/deps", "github.com/siriusfreak/lifeholder/internal/shipments", false},
		{"github.com/siriusfreak/lifeholder/internal/archtest", "github.com/siriusfreak/lifeholder/sdk/dbtest", true},
		{"github.com/siriusfreak/lifeholder/internal/archtest", "github.com/siriusfreak/lifeholder/internal/tax", false},
		{"github.com/siriusfreak/lifeholder/cmd/lifeholder", "github.com/siriusfreak/lifeholder/internal/documents", true},
		{"github.com/siriusfreak/lifeholder/server", "github.com/siriusfreak/lifeholder/internal/documents", true},
		{"github.com/siriusfreak/lifeholder/internal/documents", "github.com/jackc/pgx/v5", true},
		{"github.com/siriusfreak/lifeholder/internal/tax", "github.com/siriusfreak/lifeholder/internal/taxworkroom", false},
		{"github.com/siriusfreak/lifeholder/internal/tax", "github.com/siriusfreak/lifeholder/internal/taxworkroom/port", true},
		{"github.com/siriusfreak/lifeholder/internal/taxworkroom", "github.com/siriusfreak/lifeholder/internal/tax", false},
		{"github.com/siriusfreak/lifeholder/internal/taxworkroom", "github.com/siriusfreak/lifeholder/internal/tax/port", true},
	}
	for _, tc := range tests {
		if got := violation(tc.pkg, tc.imp) == ""; got != tc.ok {
			t.Errorf("%s -> %s: allowed=%v, want %v", tc.pkg, tc.imp, got, tc.ok)
		}
	}
	testTests := []struct {
		pkg, imp string
		ok       bool
	}{
		{"github.com/siriusfreak/lifeholder/internal/tax", "github.com/siriusfreak/lifeholder/internal/taxworkroom", true},
		{"github.com/siriusfreak/lifeholder/internal/tax", "github.com/siriusfreak/lifeholder/internal/documents", false},
		{"github.com/siriusfreak/lifeholder/internal/tax/api", "github.com/siriusfreak/lifeholder/internal/taxworkroom", false},
		{"github.com/siriusfreak/lifeholder/internal/taxworkroom", "github.com/siriusfreak/lifeholder/internal/tax", false},
	}
	for _, tc := range testTests {
		if got := testViolation(tc.pkg, tc.imp) == ""; got != tc.ok {
			t.Errorf("test %s -> %s: allowed=%v, want %v", tc.pkg, tc.imp, got, tc.ok)
		}
	}
}

// testComposition lets the tests of a module build the real modules it reads through their ports
// (ARCH §4.3: the tax core's tests keep their logic after the cut, so they wire taxworkroom's store
// instead of a fake). Test imports only: the module's own code still sees the ports alone.
var testComposition = map[string][]string{
	"tax": {"taxworkroom", "taxbescheid", "taxunterhalt", "taxtrips", "taxinsurance", "taxextras", "taxpurchases"},
}

// testViolation is violation for a test import of pkg.
func testViolation(pkg, imp string) string {
	why := violation(pkg, imp)
	if why == "" {
		return ""
	}
	from, _ := top(pkg)
	to, _ := top(imp)
	if pkg == internalPrefix+from && imp == internalPrefix+to && slices.Contains(testComposition[from], to) {
		return ""
	}
	return why
}

// TestImportBoundaries enforces §9.7 on the real package graph, test imports included.
func TestImportBoundaries(t *testing.T) {
	for _, tags := range buildTags {
		pkgs := listPackages(t, tags)
		if len(pkgs) < 20 {
			t.Fatalf("go list -tags=%q found only %d packages", tags, len(pkgs))
		}
		for _, p := range pkgs {
			for _, imp := range p.Imports {
				if why := violation(p.ImportPath, imp); why != "" {
					t.Errorf("%s imports %s (tags %q): %s", p.ImportPath, imp, tags, why)
				}
			}
			for _, imp := range slices.Concat(p.TestImports, p.XTestImports) {
				if why := testViolation(p.ImportPath, imp); why != "" {
					t.Errorf("%s (tests) imports %s (tags %q): %s", p.ImportPath, imp, tags, why)
				}
			}
		}
	}
}

// moduleAllowlist names tables without owner_id that modules add, each with its reason. River's
// tables and the platform's are covered by dbtest.PlatformAllowlist.
var moduleAllowlist = map[string]string{}

// TestSchemaRLS runs the §9.1 schema check against a database migrated with every migration in
// the repository: each table with owner_id has forced RLS and policies for every granted command.
func TestSchemaRLS(t *testing.T) {
	d := dbtest.New(t)
	dbtest.SchemaRLSCheck(t, d, moduleAllowlist)
}
