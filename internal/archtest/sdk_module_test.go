package archtest

import (
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The SDK as a module of its own (ADR 0001 §8, roadmap F10):
//
//   - sdk/** imports nothing of the core module (lifeholder/** outside lifeholder/sdk/**), test
//     imports included, so sdk/go.mod requires no lifeholder (roadmap F10b: the last ties, the
//     protos, the core's schema, the redaction words and the ports, moved or are handed in);
//   - the platform's packages that moved into sdk/ do not come back to internal/platform/: what is
//     left there under a moved name is the generated deprecated alias (lhgen sdk, compat in
//     cmd/lhgen/facades.go), which no package of this module imports;
//   - every package of the SDK says how stable it is: one "Stability: experimental|stable" line in
//     its package comment (deprecated for the aliases), which the apidiff job of CI reads; the
//     generated proto packages under sdk/gen answer to buf breaking instead.

// movedPlatform are the platform packages that moved into sdk/ (F10). internal/platform/<name> of
// one of them is the deprecated alias, if it exists at all.
var movedPlatform = []string{
	"actions", "agenttools", "apicommon", "apperr", "blob", "catalog", "clock", "crypto", "db", "dbtest", "embed",
	"events", "history", "host", "httpx", "i18n", "index", "jobctl", "jobs", "jobstest", "llm", "migtest", "module",
	"money", "netguard", "observability", "pack", "page", "plugin", "protoconv", "refs", "region", "rpc", "scope",
	"taxsys", "vocab",
}

var sdkPrefixSlash = modulePrefix + "sdk/"

// coreImportOf is imp relative to the module ("internal/export"), false for the standard library,
// other modules and the SDK itself.
func coreImportOf(imp string) (string, bool) {
	if strings.HasPrefix(imp, sdkPrefixSlash) || imp == modulePrefix+"sdk" {
		return "", false
	}
	rest, ok := strings.CutPrefix(imp, modulePrefix)
	return rest, ok
}

func TestSDKModuleImports(t *testing.T) {
	sdkPkgs := 0
	for _, tags := range buildTags {
		for _, p := range listPackages(t, tags) {
			if !strings.HasPrefix(p.ImportPath, sdkPrefixSlash) {
				continue
			}
			sdkPkgs++
			for _, imp := range slices.Concat(p.Imports, p.TestImports, p.XTestImports) {
				if core, ok := coreImportOf(imp); ok {
					t.Errorf("%s imports %s (tags %q): the SDK imports nothing of the core module (%s is the core's; ADR 0001 §8)",
						p.ImportPath, imp, tags, core)
				}
			}
		}
	}
	if sdkPkgs < 30 {
		t.Fatalf("only %d packages under sdk/: the rule checks nothing", sdkPkgs)
	}
}

func TestNoMovedPlatformImports(t *testing.T) {
	root := filepath.Join("..", "..")
	for _, name := range movedPlatform {
		dir := filepath.Join(root, "internal", "platform", name)
		entries, err := os.ReadDir(dir)
		if os.IsNotExist(err) {
			continue
		} else if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			// region/de is the deprecated alias of packs/de/region (K4), a package of its own.
			if e.Name() == "facade_gen.go" || (name == "region" && e.Name() == "de" && e.IsDir()) {
				continue
			}
			t.Errorf("internal/platform/%s/%s: the package moved to sdk/%s (roadmap F10); "+
				"internal/platform/%s holds only its generated alias", name, e.Name(), name, name)
		}
	}
	for _, tags := range buildTags {
		for _, p := range listPackages(t, tags) {
			for _, imp := range slices.Concat(p.Imports, p.TestImports, p.XTestImports) {
				rest, ok := strings.CutPrefix(imp, internalPrefix+"platform/")
				if !ok || !slices.Contains(movedPlatform, rest) {
					continue
				}
				t.Errorf("%s imports %s (tags %q): the deprecated alias of %s%s, which is for code outside this module",
					p.ImportPath, imp, tags, sdkPrefixSlash, rest)
			}
		}
	}
}

// stabilityLine is the line of a package comment that says how stable the package is.
var stabilityLine = regexp.MustCompile(`(?m)^Stability: (\S+)$`)

func TestSDKStability(t *testing.T) {
	root := filepath.Join("..", "..")
	check := func(tree string, want []string) int {
		dirs := map[string][]string{}
		err := filepath.WalkDir(filepath.Join(root, tree), func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() && (d.Name() == "testdata" || strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			// sdk/gen is generated from proto/ (buf.gen.sdk.yaml): protoc writes the package
			// comments, and what may change there is buf breaking's to say (FILE + WIRE_JSON);
			// sdk-apidiff lists those packages with stability "none".
			if d.IsDir() && path == filepath.Join(root, "sdk", "gen") {
				return filepath.SkipDir
			}
			if !d.IsDir() && strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go") {
				dirs[filepath.Dir(path)] = append(dirs[filepath.Dir(path)], path)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		fset := token.NewFileSet()
		for _, dir := range slices.Sorted(maps.Keys(dirs)) {
			var found []string
			for _, path := range dirs[dir] {
				f, err := parser.ParseFile(fset, path, nil, parser.PackageClauseOnly|parser.ParseComments)
				if err != nil {
					t.Fatal(err)
				}
				if f.Doc == nil {
					continue
				}
				for _, m := range stabilityLine.FindAllStringSubmatch(f.Doc.Text(), -1) {
					found = append(found, m[1])
				}
			}
			rel, _ := filepath.Rel(root, dir)
			switch {
			case len(found) != 1:
				t.Errorf("%s: %d Stability lines in its package comment, want one (%s)", rel, len(found), strings.Join(want, "|"))
			case !slices.Contains(want, found[0]):
				t.Errorf("%s: Stability: %s, want %s", rel, found[0], strings.Join(want, "|"))
			}
		}
		return len(dirs)
	}
	if n := check("sdk", []string{"experimental", "stable"}); n < 30 {
		t.Fatalf("only %d packages under sdk/", n)
	}
	for _, name := range movedPlatform {
		if _, err := os.Stat(filepath.Join(root, "internal", "platform", name, "facade_gen.go")); err == nil {
			check(filepath.Join("internal", "platform", name), []string{"deprecated"})
		}
	}
}
