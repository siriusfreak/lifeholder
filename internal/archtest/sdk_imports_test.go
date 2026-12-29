package archtest

import (
	"slices"
	"strings"
	"testing"
)

// The SDK's import rules (ADR 0001 §8):
//
//   - a plugin (plugins/<id>/**) imports, of this module, only the SDK (sdk/**) and its own
//     packages, tests included, so it leaves the repository unchanged and builds from outside the
//     module (the example plugin's CI job proves it);
//   - only the composition root (cmd/lifeholder's units.gen.go, the build profile; the tests of
//     package server) imports a plugin, besides the plugin itself.

var (
	sdkPrefix     = modulePrefix + "sdk"
	pluginsPrefix = modulePrefix + "plugins/"
)

func under(importPath, prefix string) bool {
	return importPath == prefix || strings.HasPrefix(importPath, prefix+"/")
}

// pluginOf is the plugin of a package path ("example" for .../plugins/example/register).
func pluginOf(importPath string) (string, bool) {
	rest, ok := strings.CutPrefix(importPath, pluginsPrefix)
	if !ok {
		return "", false
	}
	id, _, _ := strings.Cut(rest, "/")
	return id, id != ""
}

// sdkViolation reports why pkg may not import imp under the SDK's rules ("" when it may); test
// says the import comes from a test file only.
func sdkViolation(pkg, imp string, test bool) string {
	if !strings.HasPrefix(imp, modulePrefix) {
		return "" // the standard library and third-party modules
	}
	if to, ok := pluginOf(imp); ok {
		from, fromPlugin := pluginOf(pkg)
		if !(fromPlugin && from == to) && !isCompositionRoot(pkg) {
			return "only the composition root (cmd/lifeholder, server) imports a plugin"
		}
	}
	if id, ok := pluginOf(pkg); ok {
		if under(imp, sdkPrefix) || under(imp, pluginsPrefix+id) {
			return ""
		}
		return "a plugin imports only lifeholder/sdk/** and its own packages"
	}
	return ""
}

func TestSDKImportRules(t *testing.T) {
	for _, tc := range []struct {
		pkg, imp string
		test     bool
		bad      bool
	}{
		{pluginsPrefix + "example", sdkPrefix + "/plugin", false, false},
		{pluginsPrefix + "example/register", pluginsPrefix + "example", false, false},
		{pluginsPrefix + "example", internalPrefix + "platform/db", false, true},
		{pluginsPrefix + "example", internalPrefix + "platform/dbtest", true, true},
		{pluginsPrefix + "example", pluginsPrefix + "other", false, true},
		{pluginsPrefix + "example", "github.com/jackc/pgx/v5", false, false},
		{compositionRoot, pluginsPrefix + "example", false, false},
		{mainPackage, pluginsPrefix + "example", false, false},
		{internalPrefix + "finance", pluginsPrefix + "example", false, true},
		{sdkPrefix + "/host", internalPrefix + "platform/host", false, false},
	} {
		if got := sdkViolation(tc.pkg, tc.imp, tc.test) != ""; got != tc.bad {
			t.Errorf("%s -> %s (test %v): violation %v, want %v", tc.pkg, tc.imp, tc.test, got, tc.bad)
		}
	}
}

// TestSDKImports enforces the rules on the real package graph.
func TestSDKImports(t *testing.T) {
	plugins := 0
	for _, tags := range buildTags {
		for _, p := range listPackages(t, tags) {
			if _, ok := pluginOf(p.ImportPath); ok {
				plugins++
			}
			tests := slices.Concat(p.TestImports, p.XTestImports)
			for _, imp := range p.Imports {
				if why := sdkViolation(p.ImportPath, imp, false); why != "" {
					t.Errorf("%s imports %s (tags %q): %s", p.ImportPath, imp, tags, why)
				}
			}
			for _, imp := range tests {
				if slices.Contains(p.Imports, imp) {
					continue
				}
				if why := sdkViolation(p.ImportPath, imp, true); why != "" {
					t.Errorf("a test of %s imports %s (tags %q): %s", p.ImportPath, imp, tags, why)
				}
			}
		}
	}
	if plugins == 0 {
		t.Fatal("no package under plugins/: the rule checks nothing")
	}
}
