package apperrtest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"

	"github.com/siriusfreak/lifeholder/sdk/apperr"
)

var (
	noPartner = apperr.Reason{Unit: "nltoeslagen", Code: "no_partner", RPC: connect.CodeFailedPrecondition}
	busy      = apperr.Reason{Unit: "nltoeslagen", Code: "portal_busy", RPC: connect.CodeUnavailable, Retryable: true}
)

func TestGoldenRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "testdata", "errors.golden")
	// Nothing frozen yet: a unit without reasons needs no file, one with reasons must write it.
	if p, err := Diff(path, nil); err != nil || len(p) != 0 {
		t.Fatalf("empty: %v %v", p, err)
	}
	if p, _ := Diff(path, []apperr.Reason{noPartner}); len(p) != 1 || !strings.Contains(p[0], "new reason") {
		t.Fatalf("unwritten reason: %v", p)
	}

	Golden(t, path, "nltoeslagen", []apperr.Reason{busy, noPartner}, true)
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if want := "nltoeslagen.no_partner failed_precondition retryable=false\nnltoeslagen.portal_busy unavailable retryable=true\n"; string(b) != want {
		t.Fatalf("golden file:\n%s", b)
	}
	Golden(t, path, "nltoeslagen", []apperr.Reason{noPartner, busy}, false)

	// A released reason keeps its code and retryable and is never removed; a new one is added with
	// -update.
	changed := noPartner
	changed.RPC = connect.CodeInvalidArgument
	extra := apperr.Reason{Unit: "nltoeslagen", Code: "too_late", RPC: connect.CodeFailedPrecondition}
	for name, c := range map[string]struct {
		reasons []apperr.Reason
		want    []string
	}{
		"changed": {[]apperr.Reason{changed, busy}, []string{"frozen reason \"nltoeslagen.no_partner failed_precondition", "new reason \"nltoeslagen.no_partner invalid_argument"}},
		"removed": {[]apperr.Reason{busy}, []string{"frozen reason \"nltoeslagen.no_partner"}},
		"added":   {[]apperr.Reason{noPartner, busy, extra}, []string{"new reason \"nltoeslagen.too_late"}},
	} {
		p, err := Diff(path, c.reasons)
		if err != nil {
			t.Fatal(err)
		}
		if len(p) != len(c.want) {
			t.Errorf("%s: %v", name, p)
			continue
		}
		for i, w := range c.want {
			if !strings.Contains(p[i], w) {
				t.Errorf("%s: %q, want %q", name, p[i], w)
			}
		}
	}
}

func TestGoldenEmptyWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "errors.golden")
	if err := Write(path, nil); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); len(b) != 0 {
		t.Errorf("empty golden = %q", b)
	}
	if p, err := Diff(path, nil); err != nil || len(p) != 0 {
		t.Errorf("empty golden: %v %v", p, err)
	}
}
