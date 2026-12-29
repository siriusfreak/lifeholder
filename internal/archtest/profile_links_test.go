package archtest

import (
	"os/exec"
	"strings"
	"testing"
)

// The build profile decides which units an image links (ADR 0001 §8, F9): lifeholder.units.yaml →
// lhbuild → the binary's units.gen.go. Package server is the library every binary and every
// distribution imports (ADR 0010 §1), so nothing it links may be a unit a profile could leave out:
// no plugin (plugins/**) and no pack's registering package (packs/<cc>). Otherwise a distribution
// that drops a plugin from its profile would still compile, register and run it. Its test files
// link the official profile (units_gen_test.go) and are not part of this. A distribution's own
// plugins are linked by its main package, never by server (ADR 0010 §1).
func TestServerLinksNoUnitOfTheProfile(t *testing.T) {
	for _, tags := range buildTags {
		cmd := exec.Command("go", "list", "-deps", "-tags="+tags, "-f", "{{.ImportPath}}", modulePrefix+"server")
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("go list (tags %q): %v", tags, err)
		}
		deps := strings.Fields(string(out))
		if len(deps) < 10 {
			t.Fatalf("go list (tags %q) found %d packages: the rule checks nothing", tags, len(deps))
		}
		for _, d := range deps {
			if _, ok := pluginOf(d); ok {
				t.Errorf("server links plugin package %s (tags %q): only units.gen.go of a binary links a plugin", d, tags)
			}
			if rest, ok := strings.CutPrefix(d, packsPrefix); ok && !strings.Contains(rest, "/") {
				t.Errorf("server links pack %s (tags %q): only units.gen.go of a binary links a pack", d, tags)
			}
		}
	}
}
