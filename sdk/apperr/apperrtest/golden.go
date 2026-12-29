// Package apperrtest freezes a unit's error reasons (ADR 0002 §4): the core catalogue is frozen by
// sdk/apperr's own golden, a pack or plugin pins the reasons it answers with
// (apperr.Reason, code APP_ERROR_EXTENSION) in a golden file of its own, so a released reason keeps
// its Connect code and retryable and is never removed. A unit's own test calls it; sdk/plugintest
// (F7, not built yet) is to run it for every unit.
//
//	var update = flag.Bool("update", false, "rewrite testdata/errors.golden")
//
//	func TestErrorReasons(t *testing.T) {
//		apperrtest.Golden(t, "testdata/errors.golden", "nltoeslagen", (&Module{}).ErrorReasons(), *update)
//	}
//
// Stability: experimental
package apperrtest

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/apperr"
)

// Golden checks reasons against the golden file at path: they must be valid reasons of unit,
// declared once (apperr.CheckReasons), every frozen line must still be there unchanged, and a new
// one is added deliberately, by running the test with update (which rewrites the file). A missing
// file is an empty golden.
func Golden(t testing.TB, path, unit string, reasons []apperr.Reason, update bool) {
	t.Helper()
	if err := apperr.CheckReasons(unit, reasons); err != nil {
		t.Fatal(err)
	}
	if update {
		if err := Write(path, reasons); err != nil {
			t.Fatal(err)
		}
		return
	}
	problems, err := Diff(path, reasons)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range problems {
		t.Error(p)
	}
}

// Lines are the golden lines of reasons, sorted by reason (apperr.ReasonLine).
func Lines(reasons []apperr.Reason) []string {
	out := make([]string, 0, len(reasons))
	for _, r := range apperr.SortReasons(reasons) {
		out = append(out, apperr.ReasonLine(r))
	}
	return out
}

// Diff compares reasons with the golden file at path and returns what breaks the rule "reasons are
// only added": a frozen line that changed or went, and a new line not in the file yet.
func Diff(path string, reasons []apperr.Reason) ([]string, error) {
	frozen, err := read(path)
	if err != nil {
		return nil, err
	}
	lines := Lines(reasons)
	var out []string
	for _, l := range frozen {
		if !slices.Contains(lines, l) {
			out = append(out, fmt.Sprintf("frozen reason %q changed or was removed: a unit's reasons are only ever added", l))
		}
	}
	for _, l := range lines {
		if !slices.Contains(frozen, l) {
			out = append(out, fmt.Sprintf("new reason %q: add it to %s with go test -update", l, path))
		}
	}
	return out, nil
}

// Write rewrites the golden file at path from reasons.
func Write(path string, reasons []apperr.Reason) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	body := strings.Join(Lines(reasons), "\n")
	if body != "" {
		body += "\n"
	}
	return os.WriteFile(path, []byte(body), 0o644)
}

func read(path string) ([]string, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for l := range strings.SplitSeq(strings.TrimSpace(string(b)), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out, nil
}
