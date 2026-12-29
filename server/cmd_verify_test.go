package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/siriusfreak/lifeholder/internal/platform/verify"
	"github.com/siriusfreak/lifeholder/internal/tax"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
)

// runVerify runs `lifeholder verify args...` and returns the exit code, standard output and error.
func runVerify(t *testing.T, getenv func(string) string, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code, ok := runVerifyCommand(context.Background(), append([]string{"verify"}, args...), getenv, &out, &errOut)
	if !ok {
		t.Fatalf("verify %v was not recognised", args)
	}
	return code, out.String(), errOut.String()
}

// TestVerifyDemo takes two snapshots of a seeded demo database: they are byte-identical, every
// section of every member is there without an error (on read-only pools, so nothing wrote), the
// enabled units are the server's modules, and --diff finds nothing between them.
func TestVerifyDemo(t *testing.T) {
	d := dbtest.New(t)
	env := demoEnv(t, d, "LIFEHOLDER_DEMO_MEMBERS", "2")
	getenv := func(k string) string { return env[k] }
	ctx := context.Background()
	var seedOut bytes.Buffer
	if err := seedDemo(ctx, nil, getenv, &seedOut); err != nil {
		t.Fatalf("seed: %v\n%s", err, seedOut.String())
	}
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.json"), filepath.Join(dir, "b.json")
	at := time.Now().Format(time.DateOnly)
	for _, path := range []string{a, b} {
		code, _, stderr := runVerify(t, getenv, "--at", at, "--out", path)
		if code != 0 {
			t.Fatalf("verify: exit %d\n%s", code, stderr)
		}
		// A read path that tried to write and swallowed the refusal, or read as the system role,
		// shows in the warnings (LOG_LEVEL=warn).
		for _, bad := range []string{"read-only transaction", "25006", "outside the fan-out"} {
			if strings.Contains(stderr, bad) {
				t.Errorf("verify logged %q:\n%s", bad, stderr)
			}
		}
	}
	first, err := os.ReadFile(a)
	if err != nil {
		t.Fatal(err)
	}
	second, err := os.ReadFile(b)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, second) {
		t.Fatalf("two snapshots of the same data differ: %v", verify.Diff(mustTree(t, first), mustTree(t, second)))
	}
	if fi, err := os.Stat(a); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("snapshot file mode: %v %v", fi.Mode(), err)
	}
	if strings.Contains(string(first), `"error"`) || strings.Contains(string(first), "example.com") {
		t.Errorf("an error or an e-mail address in the snapshot:\n%.4000s", first)
	}

	var snap struct {
		Format     int `json:"format"`
		Households map[string]struct {
			Units struct {
				Modules map[string]string `json:"modules"`
			} `json:"units"`
			Members map[string]map[string]json.RawMessage `json:"members"`
		} `json:"households"`
		Ledgers map[string]json.RawMessage `json:"ledgers"`
	}
	if err := json.Unmarshal(first, &snap); err != nil {
		t.Fatal(err)
	}
	if snap.Format != verify.Format || len(snap.Households) != 1 || snap.Ledgers["goose_db_version"] == nil {
		t.Fatalf("snapshot: format %d, %d household(s), ledgers %v", snap.Format, len(snap.Households), len(snap.Ledgers))
	}
	sections := []string{"identity", "invest", "networth", "payroll", "retention", "settle", "tasks", "tax"}
	for _, h := range snap.Households {
		if len(h.Members) != 2 {
			t.Errorf("members: %d", len(h.Members))
		}
		for id, m := range h.Members {
			var got []string
			for s := range m {
				got = append(got, s)
			}
			slices.Sort(got)
			if !slices.Equal(got, sections) {
				t.Errorf("member %s: sections %v, want %v", id, got, sections)
			}
			var years map[string]struct {
				Estimate struct {
					Separate struct {
						Total string `json:"total"`
					} `json:"separate"`
				} `json:"estimate"`
				Sheet struct {
					Lines []json.RawMessage `json:"lines"`
				} `json:"sheet"`
				Sources map[string]struct {
					State string `json:"state"`
				} `json:"sources"`
			}
			if err := json.Unmarshal(m["tax"], &years); err != nil {
				t.Fatal(err)
			}
			for _, y := range tax.SupportedYears() {
				ty, ok := years[strconv.Itoa(y)]
				if !ok || ty.Estimate.Separate.Total == "" || len(ty.Sheet.Lines) == 0 || ty.Sources["wages"].State == "" {
					t.Errorf("member %s, tax %d: %+v", id, y, ty)
				}
			}
			if string(m["payroll"]) == "{}" || string(m["invest"]) == "" {
				t.Errorf("member %s: payroll %s", id, m["payroll"])
			}
		}
		// The units are the modules the server builds.
		srv, err := newApp(ctx, getenv, io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		names := srv.modules.Names()
		srv.close(ctx)
		var units []string
		for n := range h.Units.Modules {
			units = append(units, n)
		}
		slices.Sort(units)
		slices.Sort(names)
		if !slices.Equal(units, names) {
			t.Errorf("units %v,\nserver modules %v: verify's module set is not the server's", units, names)
		}
	}

	code, out, stderr := runVerify(t, getenv, "--diff", a, b)
	if code != 0 || !strings.Contains(out, "0 difference(s)") {
		t.Errorf("--diff of equal snapshots: exit %d\n%s%s", code, out, stderr)
	}
	// --only narrows the snapshot to the named sections.
	code, out, stderr = runVerify(t, getenv, "--at", at, "--only", "ledgers, units")
	if code != 0 {
		t.Fatalf("--only ledgers,units: exit %d\n%s", code, stderr)
	}
	snap.Households, snap.Ledgers = nil, nil
	if err := json.Unmarshal([]byte(out), &snap); err != nil || snap.Ledgers["goose_db_version"] == nil {
		t.Fatalf("--only ledgers,units: %v\n%.2000s", err, out)
	}
	for _, h := range snap.Households {
		for id, m := range h.Members {
			if len(m) != 0 || len(h.Units.Modules) == 0 {
				t.Errorf("--only ledgers,units: member %s has %d sections, %d units", id, len(m), len(h.Units.Modules))
			}
		}
	}
}

func mustTree(t *testing.T, b []byte) any {
	t.Helper()
	v, err := verify.Read(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// TestVerifyDiffCommand: the exit codes and reports of `verify --diff`, flags before or after the
// files.
func TestVerifyDiffCommand(t *testing.T) {
	dir := t.TempDir()
	write := func(name, s string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	a := write("a.json", `{"format": 1, "households": {"h": {"members": {"m": {"tax": {"2025": {"total": "100", "rate": 0.420}}}}}}}`)
	b := write("b.json", `{"format": 1, "households": {"h": {"settings": {"country": "DE"}, "members": {"m": {"tax": {"2025": {"total": "100", "rate": 0.42}}}}}}}`)
	other := write("c.json", `{"format": 2}`)
	later := write("d.json", `{"format": 1, "as_of": "2026-12-26T11:00:00Z"}`)
	allow := write("k2.yaml", "allow:\n  - path: /households/*/settings/country\n    kind: added\n    to: '^DE$'\n    reason: K2 fills DE\n")
	unused := write("x.yaml", "allow:\n  - path: /nothing\n    reason: never happens\n")
	bad := write("bad.yaml", "allow:\n  - path: /x\n")
	noenv := func(string) string { return "" }

	code, out, _ := runVerify(t, noenv, "--diff", a, b)
	if code != 1 || !strings.Contains(out, `added   /households/h/settings/country = "DE"`) || !strings.Contains(out, "1 unexplained") {
		t.Errorf("without an allowlist: exit %d\n%s", code, out)
	}
	code, out, _ = runVerify(t, noenv, "--diff", a, b, "--allow", allow)
	if code != 0 || !strings.Contains(out, "1 explained by the allowlist, 0 unexplained") {
		t.Errorf("allowlist after the files: exit %d\n%s", code, out)
	}
	code, out, _ = runVerify(t, noenv, "--allow", allow, "--allow", unused, "--diff", a, b)
	if code != 0 || !strings.Contains(out, "1 rule(s) explained nothing") {
		t.Errorf("an unused rule: exit %d\n%s", code, out)
	}
	if code, _, _ = runVerify(t, noenv, "--strict", "--allow", allow, "--allow", unused, "--diff", a, b); code != 1 {
		t.Errorf("--strict with an unused rule: exit %d", code)
	}
	code, out, _ = runVerify(t, noenv, "--diff", "--format", "json", a, b)
	var rep verify.Report
	if err := json.Unmarshal([]byte(out), &rep); err != nil || code != 1 || rep.Differences != 1 || len(rep.Unexplained) != 1 {
		t.Errorf("--format json: exit %d, %v\n%s", code, err, out)
	}
	for name, args := range map[string][]string{
		"one file":        {"--diff", a},
		"bad allowlist":   {"--diff", a, b, "--allow", bad},
		"missing file":    {"--diff", a, filepath.Join(dir, "none.json")},
		"other format":    {"--diff", a, other},
		"other as_of":     {"--diff", a, later},
		"bad --format":    {"--diff", "--format", "xml", a, b},
		"unknown flag":    {"--diff", "--nope", a, b},
		"files, no diff":  {a},
		"allow, no diff":  {"--allow", allow},
		"strict, no diff": {"--strict"},
		"--out with diff": {"--diff", a, b, "--out", filepath.Join(dir, "x.json")},
		"--at with diff":  {"--at", "2026-12-25", "--diff", a, b},
		"bad --household": {"--household", "x"},
	} {
		code, _, _ := runVerify(t, noenv, args...)
		want := 2
		if name == "bad --household" {
			want = 1 // config.Load fails first without an environment
		}
		if code != want {
			t.Errorf("%s: exit %d, want %d", name, code, want)
		}
	}
	if code, _, stderr := runVerify(t, noenv, "-h"); code != 0 || !strings.Contains(stderr, "lifeholder verify --diff") {
		t.Errorf("-h: exit %d\n%s", code, stderr)
	}
	if _, ok := runVerifyCommand(context.Background(), []string{"seed-demo"}, noenv, io.Discard, io.Discard); ok {
		t.Error("verify claims seed-demo")
	}
}
