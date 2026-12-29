package archtest

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// River refuses a unique insert whose ByState leaves out a required state (available, pending,
// running, retryable, scheduled) with a plain error; on 2026-11-22 a fan-out job failed on every run
// because its per-member job listed all but «running». Every hand-written ByState list must carry
// them all.
func TestRiverUniqueByStateHasRequiredStates(t *testing.T) {
	root := filepath.Join("..", "..")
	list := regexp.MustCompile(`(?s)\[\]rivertype\.JobState\{(.*?)\}`)
	required := []string{"JobStateAvailable", "JobStatePending", "JobStateRunning", "JobStateRetryable", "JobStateScheduled"}
	// The core, the packs' modules (pension and health live in packs/de since K12) and the SDK (the
	// platform's code since F10).
	for _, tree := range []string{"internal", "packs", "sdk"} {
		err := filepath.WalkDir(filepath.Join(root, tree), func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			src, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			for _, m := range list.FindAllSubmatch(src, -1) {
				body := string(m[1])
				if !strings.Contains(body, "JobStateAvailable") { // a list of finished states, not a unique set
					continue
				}
				for _, want := range required {
					if !strings.Contains(body, want) {
						t.Errorf("%s: ByState list without %s: %s", path, want, strings.Join(strings.Fields(body), " "))
					}
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}
