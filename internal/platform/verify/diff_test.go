package verify

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func tree(t *testing.T, s string) any {
	t.Helper()
	v, err := Read(strings.NewReader(s))
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestDiff(t *testing.T) {
	a := tree(t, `{"same": 1, "num": 1.50, "s": "x", "gone": {"deep": [1, 2]}, "list": [1, 2, 3],
		"type": {"k": 1}, "emptyA": {}, "a/b~c": true, "nil": null}`)
	b := tree(t, `{"same": 1, "num": 1.5, "s": "y", "new": {"x": {}, "y": [true]}, "list": [1, 5],
		"type": "flat", "emptyA": {}, "a/b~c": false, "nil": 0}`)
	got := Diff(a, b)
	want := []Difference{
		{Path: "/a~1b~0c", Kind: Changed, From: true, To: false},
		{Path: "/gone/deep/0", Kind: Removed, From: json.Number("1")},
		{Path: "/gone/deep/1", Kind: Removed, From: json.Number("2")},
		{Path: "/list/1", Kind: Changed, From: json.Number("2"), To: json.Number("5")},
		{Path: "/list/2", Kind: Removed, From: json.Number("3")},
		{Path: "/new/x", Kind: Added, To: map[string]any{}},
		{Path: "/new/y/0", Kind: Added, To: true},
		{Path: "/nil", Kind: Changed, From: nil, To: json.Number("0")},
		{Path: "/s", Kind: Changed, From: "x", To: "y"},
		{Path: "/type", Kind: Changed, From: map[string]any{"k": json.Number("1")}, To: "flat"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Diff =\n%s\nwant\n%s", dump(got), dump(want))
	}
	if d := Diff(a, a); len(d) != 0 {
		t.Errorf("a snapshot differs from itself: %v", d)
	}
}

func dump(ds []Difference) string {
	var b strings.Builder
	for _, d := range ds {
		b.WriteString(d.Path + " " + string(d.Kind) + " " + shown(d.From) + " -> " + shown(d.To) + "\n")
	}
	return b.String()
}

// Paths sort numerically within an array, so lines/10 comes after lines/2.
func TestDiffOrder(t *testing.T) {
	var as, bs []any
	for i := range 12 {
		as = append(as, json.Number("1"))
		bs = append(bs, json.Number(string(rune('2'+i%5))))
	}
	got := Diff(map[string]any{"l": as}, map[string]any{"l": bs})
	var paths []string
	for _, d := range got {
		paths = append(paths, d.Path)
	}
	want := []string{"/l/0", "/l/1", "/l/2", "/l/3", "/l/4", "/l/5", "/l/6", "/l/7", "/l/8", "/l/9", "/l/10", "/l/11"}
	if !reflect.DeepEqual(paths, want) {
		t.Errorf("paths = %v", paths)
	}
	// Keys that are the same number written differently still order one way round.
	if a, b := comparePaths("/k/07", "/k/7"), comparePaths("/k/7", "/k/07"); a == 0 || a != -b {
		t.Errorf("comparePaths(07, 7) = %d, (7, 07) = %d", a, b)
	}
}

func TestSegments(t *testing.T) {
	for _, p := range []string{"", "/a", "/a~1b/c~0d/", "/households/x/members/y"} {
		segs, err := Segments(p)
		if err != nil {
			t.Fatal(err)
		}
		if got := Pointer(segs); got != p {
			t.Errorf("Pointer(Segments(%q)) = %q", p, got)
		}
	}
	if _, err := Segments("a/b"); err == nil {
		t.Error("a path without the leading slash is accepted")
	}
}

const allowYAML = `
# expected differences
allow:
  - path: /households/*/members/*/tax/*/findings/*/rule_id
    kind: changed
    replace: {regexp: '^', with: 'de:'}
    reason: rule ids carry their pack prefix
  - path: /households/*/settings/country
    kind: added
    to: '^DE$'
    reason: every household gets DE
  - path: /ledgers/goose_*_version/**
    reason: the release's migrations
  - path: /households/*/never
    kind: removed
    reason: not in this data
`

func TestAllowlist(t *testing.T) {
	al, err := ParseAllowlist("k2.yaml", []byte(allowYAML))
	if err != nil {
		t.Fatal(err)
	}
	a := tree(t, `{"households": {"h1": {"settings": {}, "members": {"m1": {"tax": {"2025": {"findings": {
		"f1": {"rule_id": "R030"}, "f2": {"rule_id": "R031"}}}}}}}},
		"ledgers": {"goose_db_version": {"latest": "1"}, "goose_pack_de_version": {"latest": "5"}}}`)
	b := tree(t, `{"households": {"h1": {"settings": {"country": "DE", "region": "DE-BE"}, "members": {"m1": {"tax": {"2025": {"findings": {
		"f1": {"rule_id": "de:R030"}, "f2": {"rule_id": "xx:R031"}}}}}}}},
		"ledgers": {"goose_db_version": {"latest": "1"}, "goose_pack_de_version": {"latest": "6", "versions": {"6": "applied"}}}}`)
	rep := al.Explain(Diff(a, b))
	if rep.Differences != 6 {
		t.Errorf("differences = %d, want 6", rep.Differences)
	}
	var unexplained []string
	for _, d := range rep.Unexplained {
		unexplained = append(unexplained, d.Path)
	}
	want := []string{"/households/h1/members/m1/tax/2025/findings/f2/rule_id", "/households/h1/settings/region"}
	if !reflect.DeepEqual(unexplained, want) {
		t.Errorf("unexplained = %v, want %v", unexplained, want)
	}
	counts := []int{}
	for _, r := range rep.Rules {
		counts = append(counts, r.Count)
	}
	if !reflect.DeepEqual(counts, []int{1, 1, 2, 0}) {
		t.Errorf("rule counts = %v", counts)
	}
	if u := rep.Unused(); len(u) != 1 || u[0].Source != "k2.yaml:4" {
		t.Errorf("unused = %+v", u)
	}
	var text bytes.Buffer
	if err := rep.WriteText(&text); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"6 difference(s), 4 explained by the allowlist, 2 unexplained",
		`changed /households/h1/members/m1/tax/2025/findings/f2/rule_id: "R031" -> "xx:R031"`,
		`added   /households/h1/settings/region = "DE-BE"`, "k2.yaml:3", "1 rule(s) explained nothing"} {
		if !strings.Contains(text.String(), s) {
			t.Errorf("text report lacks %q:\n%s", s, text.String())
		}
	}
	var js bytes.Buffer
	if err := rep.WriteJSON(&js); err != nil {
		t.Fatal(err)
	}
	var back struct {
		Differences int
		Unexplained []Difference
		Rules       []struct {
			Source string
			Count  int
		}
	}
	if err := json.Unmarshal(js.Bytes(), &back); err != nil || back.Differences != 6 || len(back.Unexplained) != 2 ||
		len(back.Rules) != 4 || back.Rules[2].Count != 2 {
		t.Errorf("JSON report = %s (%v)", js.String(), err)
	}
}

func TestAllowlistRejects(t *testing.T) {
	for name, y := range map[string]string{
		"no reason":       "allow:\n  - path: /a\n",
		"no path":         "allow:\n  - reason: x\n",
		"relative path":   "allow:\n  - path: a/b\n    reason: x\n",
		"bad kind":        "allow:\n  - path: /a\n    kind: moved\n    reason: x\n",
		"bad regexp":      "allow:\n  - path: /a\n    to: '('\n    reason: x\n",
		"bad glob":        "allow:\n  - path: /a[\n    reason: x\n",
		"unknown field":   "allow:\n  - path: /a\n    reasn: x\n",
		"replace kind":    "allow:\n  - path: /a\n    replace: {regexp: a, with: b}\n    reason: x\n",
		"not a list":      "allow: {path: /a}\n",
		"unknown section": "rules:\n  - path: /a\n    reason: x\n",
	} {
		if _, err := ParseAllowlist(name, []byte(y)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if al, err := ParseAllowlist("empty", nil); err != nil || len(al.Rules) != 0 {
		t.Errorf("an empty file: %v %v", al, err)
	}
}

func TestMatchSegs(t *testing.T) {
	for _, c := range []struct {
		pat, path string
		ok        bool
	}{
		{"/a/**", "/a", true},
		{"/a/**", "/a/b/c", true},
		{"/a/**/z", "/a/z", true},
		{"/a/**/z", "/a/b/c/z", true},
		{"/a/**/z", "/a/b/c", false},
		{"/a/*", "/a", false},
		{"/a/*", "/a/b", true},
		{"/a/*", "/a/b/c", false},
		{"/a/b?", "/a/bc", true},
		{"/a~1b", "/a~1b", true},
	} {
		pat, _ := Segments(c.pat)
		segs, _ := Segments(c.path)
		if got := matchSegs(pat, segs); got != c.ok {
			t.Errorf("%s ~ %s = %v, want %v", c.pat, c.path, got, c.ok)
		}
	}
}
