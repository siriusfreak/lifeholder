package archtest

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// TestDockerfileCopiesEveryPackageDir fails when the server binary imports a package from a top-level
// directory the image build does not copy. r2.0's first image build broke exactly so: packs/ was new
// and the Dockerfile still copied only cmd, gen, internal, api and migrations.
func TestDockerfileCopiesEveryPackageDir(t *testing.T) {
	if testing.Short() {
		t.Skip("runs go list")
	}
	root := filepath.Join("..", "..")
	dockerfile, err := os.ReadFile(filepath.Join(root, "Dockerfile"))
	if err != nil {
		t.Fatal(err)
	}
	copied := map[string]bool{}
	// "COPY <src> <dst>/" lines of the go stage; a wildcard like privat[e] names the directory too.
	re := regexp.MustCompile(`(?m)^COPY\s+(?:--\S+\s+)*([^\s/]+)/?\s+\S+`)
	for _, m := range re.FindAllStringSubmatch(string(dockerfile), -1) {
		copied[strings.NewReplacer("[", "", "]", "").Replace(m[1])] = true
	}
	for _, tags := range buildTags {
		cmd := exec.Command("go", "list", "-deps", "-tags", tags, "-f", "{{if not .Standard}}{{.ImportPath}}{{end}}", "./cmd/lifeholder")
		cmd.Dir = root
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("go list (tags %q): %v", tags, err)
		}
		var missing []string
		seen := map[string]bool{}
		for _, p := range strings.Fields(string(out)) {
			rest, ok := strings.CutPrefix(p, modulePath(t, root)+"/")
			if !ok {
				continue // a dependency outside the module
			}
			top, _, _ := strings.Cut(rest, "/")
			if !copied[top] && !seen[top] {
				seen[top] = true
				missing = append(missing, top)
			}
		}
		sort.Strings(missing)
		if len(missing) > 0 {
			t.Errorf("tags %q: the binary (cmd/lifeholder) imports packages under %v, which the Dockerfile does not COPY", tags, missing)
		}
	}
}

func modulePath(t *testing.T, root string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(b), "\n") {
		if p, ok := strings.CutPrefix(strings.TrimSpace(line), "module "); ok {
			return strings.TrimSpace(p)
		}
	}
	t.Fatal("go.mod has no module line")
	return ""
}
