package taxtest

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/shopspring/decimal"
)

const goodCase = `
description: A single employee with the lump sum.
source: {kind: own, date: 2026-12-25}
today: 2026-03-01
unit:
  kind: xx:single
  members:
    - id: anna
      role: xx:taxpayer
      attrs: {class: I}
items:
  - {category: work.tools, person: anna, amount: 1299.00, qualifying: 649.50, evidence: [document]}
facts:
  wages:
    - {person: anna, gross: 52000}
expect:
  chosen: xx:alone
  variants:
    - key: xx:alone
      total: 7311.00
      lines: {xx:tax: 7311.00}
  findings:
    - {rule: R012, person: anna, effect: 12.50}
  absent: [R070]
`

func mapFS(files map[string]string) fstest.MapFS {
	fs := fstest.MapFS{}
	for k, v := range files {
		fs[k] = &fstest.MapFile{Data: []byte(v)}
	}
	return fs
}

func TestLoadReadsExactlyAndStrictly(t *testing.T) {
	cases, err := Load(mapFS(map[string]string{"2025/single.yaml": goodCase, "2026/a-single.yaml": goodCase}))
	if err != nil {
		t.Fatal(err)
	}
	if len(cases) != 2 || cases[0].Path != "2025/single.yaml" || cases[1].Year != 2026 || cases[1].Name != "a-single" {
		t.Fatalf("cases = %+v", cases)
	}
	c := cases[0]
	if c.Items[0].Amount.String() != "1299" || !c.Items[0].Qualifying.Equal(decimal.RequireFromString("649.5")) ||
		c.Today.String() != "2026-03-01" || c.ViewerID() != "anna" {
		t.Errorf("decoded %+v", c)
	}
	var attrs struct{ Class string }
	if err := c.Unit.Members[0].Attrs.Decode(&attrs); err != nil || attrs.Class != "I" {
		t.Errorf("attrs = %+v, %v", attrs, err)
	}
	var strict struct{ Other string }
	if err := c.Unit.Members[0].Attrs.Decode(&strict); err == nil || !strings.Contains(err.Error(), "class") {
		t.Errorf("an unknown attribute decodes: %v", err)
	}
	var wages []struct {
		Person string
		Gross  Amount
	}
	if err := c.Facts["wages"].Decode(&wages); err != nil || wages[0].Gross.String() != "52000" {
		t.Errorf("wages = %+v, %v", wages, err)
	}
	var none struct{ X int }
	if err := c.Settings.Decode(&none); err != nil || !c.Settings.IsZero() {
		t.Errorf("absent settings: %v", err)
	}

	_, err = Load(mapFS(map[string]string{
		"2025/single.yaml":     goodCase + "unknown: 1\n",
		"2025/Upper.yaml":      goodCase,
		"2025/notes.txt":       "x",
		"draft/single.yaml":    goodCase,
		"2025/empty.yaml":      "",
		"2025/two-docs.yaml":   goodCase + "---\n" + goodCase,
		"2025/bad-amount.yaml": strings.Replace(goodCase, "1299.00", "12.99x", 1),
	}))
	for _, want := range []string{"2025/single.yaml", "field unknown not found", "2025/Upper.yaml", "2025/notes.txt",
		"draft: not a year directory", "empty case file", "one document per case file", `amount "12.99x"`} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Load error %v, want %q in it", err, want)
		}
	}
}

func TestParseChecksTheFormat(t *testing.T) {
	for _, tc := range []struct{ name, from, to, want string }{
		{"no description", "description: A single employee with the lump sum.", "description: ' '", "description"},
		{"unknown source", "kind: own,", "kind: guess,", "source.kind"},
		{"official without url", "kind: own,", "kind: official,", "needs its url and date"},
		{"calculator without inputs", "{kind: own, date: 2026-12-25}", "{kind: calculator, url: https://example.test, date: 2026-12-25}", "source.inputs"},
		{"bad member id", "id: anna", "id: Anna", "unit.members[0].id"},
		{"no role", "role: xx:taxpayer", "role: ''", "role is required"},
		{"unknown person", "person: anna, amount", "person: boris, amount", `items[0].person: "boris"`},
		{"bad status", "evidence: [document]}", "evidence: [document], status: maybe}", "items[0].status"},
		{"no variants", "  variants:\n    - key: xx:alone\n      total: 7311.00\n      lines: {xx:tax: 7311.00}\n", "  variants: []\n", "at least one"},
		{"chosen unknown", "chosen: xx:alone", "chosen: xx:joint", "expect.chosen"},
		{"absent and expected", "absent: [R070]", "absent: [R012]", "R012 is also expected"},
		{"bad date", "today: 2026-03-01", "today: 01.03.2026", "a date is YYYY-MM-DD"},
		{"viewer unknown", "today: 2026-03-01", "today: 2026-03-01\nviewer: clara", `viewer: "clara"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := strings.Replace(goodCase, tc.from, tc.to, 1)
			if src == goodCase {
				t.Fatalf("%q not in the case", tc.from)
			}
			if _, err := Parse([]byte(src)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Parse = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestCoverage(t *testing.T) {
	own := func(path string, y int) *Case { return &Case{Path: path, Year: y, Source: Source{Kind: SourceOwn}} }
	sourced := &Case{Path: "2026/bmf.yaml", Year: 2026, Source: Source{Kind: SourceOfficial}}
	errs := Coverage([]int{2025, 2026, 2027}, []*Case{own("2024/old.yaml", 2024), own("2025/a.yaml", 2025), sourced},
		Options{OwnOnly: map[int]string{2026: "x", 2030: "y"}})
	got := errors.Join(errs...).Error()
	for _, want := range []string{"2024/old.yaml: 2024 is not a supported year", "2025: only own cases", "2026: has a sourced case",
		"2027: no case file", "2030: waiver for an unsupported year"} {
		if !strings.Contains(got, want) {
			t.Errorf("coverage %q, want %q", got, want)
		}
	}
	if errs := Coverage([]int{2025}, []*Case{own("2025/a.yaml", 2025)}, Options{OwnOnly: map[int]string{2025: "first year roll"}}); errs != nil {
		t.Errorf("waived year: %v", errs)
	}
}

func TestCompare(t *testing.T) {
	c, err := Parse([]byte(goodCase))
	if err != nil {
		t.Fatal(err)
	}
	d := decimal.RequireFromString
	effect := d("12.5")
	ok := Outcome{Chosen: "xx:alone",
		Variants: []Variant{{Key: "xx:alone", Total: d("7311"), Lines: map[string]decimal.Decimal{"xx:tax": d("7311"), "xx:other": d("1")}}},
		Findings: []Finding{{RuleID: "xx:R012", Person: "anna", Effect: &effect}, {RuleID: "R001"}}}
	if diffs := Compare(c, ok, "xx"); diffs != nil {
		t.Errorf("a matching outcome: %v", diffs)
	}

	bad := ok
	bad.Chosen = "xx:other"
	bad.Variants = []Variant{{Key: "xx:alone", Total: d("7311.01")}, {Key: "xx:extra"}}
	bad.Findings = []Finding{{RuleID: "R012", Person: "anna"}, {RuleID: "xx:R070", Key: "household"}}
	got := strings.Join(Compare(c, bad, "xx"), "\n")
	for _, want := range []string{`chosen variant "xx:other"`, "xx:alone total = 7311.01, want 7311", "xx:alone line xx:tax missing",
		"variant xx:extra not expected", "finding missing: rule R012 person anna effect 12.5", "finding R070 must not fire"} {
		if !strings.Contains(got, want) {
			t.Errorf("diffs:\n%s\nwant %q", got, want)
		}
	}

	c.Expect.Tolerance = &Amount{d("0.01")}
	c.Expect.AllFindings = true
	near := ok
	near.Variants = []Variant{{Key: "xx:alone", Total: d("7311.01"), Lines: map[string]decimal.Decimal{"xx:tax": d("7310.99")}}}
	got = strings.Join(Compare(c, near, "xx"), "\n")
	if strings.Contains(got, "total") || strings.Contains(got, "xx:tax") || !strings.Contains(got, "not expected (all_findings): {rule: R001}") {
		t.Errorf("with a tolerance and all_findings: %s", got)
	}

	// Two expected findings of one rule need two distinct findings.
	c.Expect.AllFindings, c.Expect.Absent = false, nil
	c.Expect.Findings = []ExpectFinding{{Rule: "R001"}, {Rule: "R001"}}
	if got := Compare(c, ok, "xx"); len(got) != 1 || !strings.Contains(got[0], "finding missing: rule R001") {
		t.Errorf("one finding matched twice: %v", got)
	}

	// A loose expectation listed first must not take the finding a stricter one needs.
	c.Expect.AllFindings = true
	c.Expect.Findings = []ExpectFinding{{Rule: "R010"}, {Rule: "R010", Person: "anna"}}
	two := ok
	two.Findings = []Finding{{RuleID: "xx:R010", Person: "anna"}, {RuleID: "R010", Person: "boris"}}
	if got := Compare(c, two, "xx"); got != nil {
		t.Errorf("both expectations have a finding of their own: %v", got)
	}

	// An outcome with one variant twice is a broken adapter.
	twice := ok
	twice.Variants = []Variant{ok.Variants[0], ok.Variants[0]}
	c.Expect.Findings, c.Expect.AllFindings = nil, false
	if got := strings.Join(Compare(c, twice, "xx"), "\n"); !strings.Contains(got, "variant xx:alone twice") {
		t.Errorf("a variant twice: %s", got)
	}
}

func TestLocalRuleID(t *testing.T) {
	for in, want := range map[string]string{"de:R010": "R010", "R010": "R010", "core:PRIV01": "core:PRIV01",
		"nl:ALLOC01": "nl:ALLOC01", "de:UNIT_CONFIRM": "UNIT_CONFIRM", "dex:R010": "dex:R010"} {
		if got := LocalRuleID("de", in); got != want {
			t.Errorf("LocalRuleID(%q) = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string]string{"rule:de:R013": "rule:R013", "rule:R013": "rule:R013", "manual": "manual",
		"rule:core:PRIV01": "rule:core:PRIV01"} {
		if got := LocalOrigin("de", in); got != want {
			t.Errorf("LocalOrigin(%q) = %q, want %q", in, got, want)
		}
	}
	if LocalRuleID("", "de:R010") != "de:R010" {
		t.Error("an empty namespace strips")
	}
}

// fakeSystem answers every case with the figures of its first expected variant.
type fakeSystem struct{ calls int }

func (*fakeSystem) Namespace() string { return "xx" }
func (*fakeSystem) Years() []int      { return []int{2025} }
func (f *fakeSystem) EvaluateCase(_ context.Context, c *Case) (Outcome, error) {
	f.calls++
	w := c.Expect.Variants[0]
	lines := map[string]decimal.Decimal{}
	for k, v := range w.Lines {
		lines[k] = v.Decimal
	}
	effect := c.Expect.Findings[0].Effect.Decimal
	return Outcome{Chosen: c.Expect.Chosen, Variants: []Variant{{Key: w.Key, Total: w.Total.Decimal, Lines: lines}},
		Findings: []Finding{{RuleID: "xx:R012", Person: "anna", Effect: &effect}}}, nil
}

func TestRunEvaluatesEveryCase(t *testing.T) {
	sys := &fakeSystem{}
	cases := Run(t, sys, mapFS(map[string]string{"2025/a.yaml": goodCase, "2025/b.yaml": goodCase}),
		Options{OwnOnly: map[int]string{2025: "test"}})
	if len(cases) != 2 || sys.calls != 2 {
		t.Errorf("%d cases, %d evaluations", len(cases), sys.calls)
	}
}

func TestFormatOutcome(t *testing.T) {
	e := decimal.RequireFromString("-3")
	got := FormatOutcome(Outcome{Chosen: "de:joint", Variants: []Variant{{Key: "de:joint", Total: decimal.NewFromInt(10),
		Lines: map[string]decimal.Decimal{"de:est": decimal.NewFromInt(10)}}},
		Findings: []Finding{{RuleID: "de:R070", Key: "a b", Severity: "hint", Effect: &e}}}, "de")
	want := "expect:\n  chosen: de:joint\n  variants:\n    - key: de:joint\n      total: 10.00\n      withheld: 0.00\n" +
		"      refund: 0.00\n      lines:\n        de:est: 10.00\n  findings:\n    - {rule: R070, key: \"a b\", severity: hint, effect: -3.00}\n"
	if got != want {
		t.Errorf("FormatOutcome =\n%s\nwant\n%s", got, want)
	}
	if _, err := Parse([]byte("description: x\nsource: {kind: own}\nunit: {kind: de:single, members: [{id: a, role: de:taxpayer}]}\n" + got)); err != nil {
		t.Errorf("the rendered block does not parse: %v", err)
	}
}
