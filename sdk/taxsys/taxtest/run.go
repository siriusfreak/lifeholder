package taxtest

import (
	"context"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"testing"

	"github.com/shopspring/decimal"
)

// System is a tax system behind the case runner. Its adapter turns a case into the system's own
// snapshot (the unit's attributes, items, facts and settings are the pack's vocabulary, decoded
// strictly from the Raw parts) and evaluates it the way the engine does.
type System interface {
	// Namespace is the system's rule namespace ("de"): rule ids compare without it.
	Namespace() string
	// Years are the tax years the system has parameters for.
	Years() []int
	// EvaluateCase evaluates one case. A case the adapter cannot read is an error.
	EvaluateCase(ctx context.Context, c *Case) (Outcome, error)
}

// Outcome is what a system made of a case.
type Outcome struct {
	Chosen   string
	Variants []Variant
	Findings []Finding
}

// Variant is one variant's figures.
type Variant struct {
	Key      string
	Total    decimal.Decimal
	Withheld decimal.Decimal
	Refund   decimal.Decimal
	Lines    map[string]decimal.Decimal
}

// Finding is one finding, its person as a member ID and its key with member IDs for the persons
// it names.
type Finding struct {
	RuleID   string
	Key      string
	Variant  string
	Severity string
	Person   string
	Effect   *decimal.Decimal
	Private  bool
}

// Options tune the runner.
type Options struct {
	// OwnOnly lists the years that may, for now, have only own cases, each with the reason (the
	// task that adds a published example). ADR 0006 §10 asks for one official or published case per
	// supported year; a waiver for a year that has one is reported as stale.
	OwnOnly map[int]string
}

// Run loads the cases of fsys, checks their coverage of the system's years and evaluates each as
// a subtest named after its path. It returns the cases.
func Run(t *testing.T, sys System, fsys fs.FS, opts Options) []*Case {
	t.Helper()
	cases, err := Load(fsys)
	if err != nil {
		t.Fatalf("taxtest: %v", err)
	}
	for _, err := range Coverage(sys.Years(), cases, opts) {
		t.Errorf("taxtest coverage: %v", err)
	}
	for _, c := range cases {
		t.Run(strings.TrimSuffix(c.Path, ".yaml"), func(t *testing.T) {
			o, err := sys.EvaluateCase(t.Context(), c)
			if err != nil {
				t.Fatalf("%s: %v", c.Path, err)
			}
			if diffs := Compare(c, o, sys.Namespace()); len(diffs) > 0 {
				t.Errorf("%s:\n  %s\nthe system gives:\n%s", c.Path, strings.Join(diffs, "\n  "), FormatOutcome(o, sys.Namespace()))
			}
		})
	}
	return cases
}

// Coverage reports supported years without cases, years with only own cases (unless waived),
// stale waivers and cases of unsupported years.
func Coverage(years []int, cases []*Case, opts Options) []error {
	var errs []error
	byYear := map[int][]*Case{}
	for _, c := range cases {
		byYear[c.Year] = append(byYear[c.Year], c)
		if !slices.Contains(years, c.Year) {
			errs = append(errs, fmt.Errorf("%s: %d is not a supported year", c.Path, c.Year))
		}
	}
	for _, y := range years {
		cs := byYear[y]
		sourced := slices.ContainsFunc(cs, func(c *Case) bool { return c.Source.Kind != SourceOwn })
		_, waived := opts.OwnOnly[y]
		switch {
		case len(cs) == 0:
			errs = append(errs, fmt.Errorf("%d: no case file", y))
		case !sourced && !waived:
			errs = append(errs, fmt.Errorf("%d: only own cases; add one with an official or published source", y))
		case sourced && waived:
			errs = append(errs, fmt.Errorf("%d: has a sourced case, drop its own-only waiver", y))
		}
	}
	for y := range opts.OwnOnly {
		if !slices.Contains(years, y) {
			errs = append(errs, fmt.Errorf("%d: waiver for an unsupported year", y))
		}
	}
	return errs
}

// Compare lists how the outcome differs from the case's expectations (nil = it matches). ns is
// the system's rule namespace.
func Compare(c *Case, o Outcome, ns string) []string {
	var diffs []string
	tol := decimal.Zero
	if c.Expect.Tolerance != nil {
		tol = c.Expect.Tolerance.Decimal
	}
	differ := func(want *Amount, got decimal.Decimal) bool {
		return want != nil && want.Sub(got).Abs().GreaterThan(tol)
	}
	if e := c.Expect.Chosen; e != "" && e != o.Chosen {
		diffs = append(diffs, fmt.Sprintf("chosen variant %q, want %q", o.Chosen, e))
	}
	got := map[string]Variant{}
	for _, v := range o.Variants {
		if _, twice := got[v.Key]; twice {
			diffs = append(diffs, fmt.Sprintf("variant %s twice in the outcome", v.Key))
		}
		got[v.Key] = v
	}
	for _, w := range c.Expect.Variants {
		v, ok := got[w.Key]
		if !ok {
			diffs = append(diffs, fmt.Sprintf("variant %s missing", w.Key))
			continue
		}
		for _, f := range []struct {
			name string
			want *Amount
			got  decimal.Decimal
		}{{"total", w.Total, v.Total}, {"withheld", w.Withheld, v.Withheld}, {"refund", w.Refund, v.Refund}} {
			if differ(f.want, f.got) {
				diffs = append(diffs, fmt.Sprintf("%s %s = %s, want %s", w.Key, f.name, f.got, f.want.Decimal))
			}
		}
		for _, k := range sortedKeys(w.Lines) {
			want := w.Lines[k]
			g, ok := v.Lines[k]
			switch {
			case !ok:
				diffs = append(diffs, fmt.Sprintf("%s line %s missing", w.Key, k))
			case differ(&want, g):
				diffs = append(diffs, fmt.Sprintf("%s line %s = %s, want %s", w.Key, k, g, want.Decimal))
			}
		}
	}
	for _, v := range o.Variants {
		if !slices.ContainsFunc(c.Expect.Variants, func(w ExpectVariant) bool { return w.Key == v.Key }) {
			diffs = append(diffs, fmt.Sprintf("variant %s not expected (expect.variants lists every variant)", v.Key))
		}
	}
	matched, used := matchFindings(c.Expect.Findings, o.Findings, ns, tol)
	for i, w := range c.Expect.Findings {
		if !matched[i] {
			diffs = append(diffs, "finding missing: "+describe(w))
		}
	}
	for _, r := range c.Expect.Absent {
		for _, f := range o.Findings {
			if LocalRuleID(ns, f.RuleID) == LocalRuleID(ns, r) {
				diffs = append(diffs, fmt.Sprintf("finding %s must not fire: %s", r, formatFinding(f, ns)))
			}
		}
	}
	if c.Expect.AllFindings {
		for j, f := range o.Findings {
			if !used[j] {
				diffs = append(diffs, "finding not expected (all_findings): "+formatFinding(f, ns))
			}
		}
	}
	return diffs
}

// matchFindings pairs the expected findings with distinct findings of the outcome, as many as can
// be paired (a maximum matching): a first-fit pass would let a loose expectation ({rule: R010})
// take the one finding a stricter one ({rule: R010, person: anna}) needs, and report a finding
// missing that is there. matched[i] says expectation i found its finding, used[j] that finding j
// was taken.
func matchFindings(want []ExpectFinding, got []Finding, ns string, tol decimal.Decimal) (matched, used []bool) {
	owner := make([]int, len(got)) // finding → the expectation holding it, -1 = free
	for j := range owner {
		owner[j] = -1
	}
	var assign func(i int, seen []bool) bool
	assign = func(i int, seen []bool) bool {
		for j := range got {
			if seen[j] || !matches(want[i], got[j], ns, tol) {
				continue
			}
			seen[j] = true
			if owner[j] < 0 || assign(owner[j], seen) {
				owner[j] = i
				return true
			}
		}
		return false
	}
	matched = make([]bool, len(want))
	for i := range want {
		matched[i] = assign(i, make([]bool, len(got)))
	}
	used = make([]bool, len(got))
	for j, i := range owner {
		used[j] = i >= 0
	}
	return matched, used
}

func matches(w ExpectFinding, f Finding, ns string, tol decimal.Decimal) bool {
	switch {
	case LocalRuleID(ns, w.Rule) != LocalRuleID(ns, f.RuleID):
		return false
	case w.Key != "" && w.Key != f.Key, w.Variant != "" && w.Variant != f.Variant:
		return false
	case w.Severity != "" && w.Severity != f.Severity, w.Person != "" && w.Person != f.Person:
		return false
	case w.Effect != nil && (f.Effect == nil || w.Effect.Sub(*f.Effect).Abs().GreaterThan(tol)):
		return false
	case w.Private != nil && *w.Private != f.Private:
		return false
	}
	return true
}

func describe(w ExpectFinding) string {
	s := "rule " + w.Rule
	for _, kv := range [][2]string{{"key", w.Key}, {"variant", w.Variant}, {"severity", w.Severity}, {"person", w.Person}} {
		if kv[1] != "" {
			s += " " + kv[0] + " " + kv[1]
		}
	}
	if w.Effect != nil {
		s += " effect " + w.Effect.String()
	}
	if w.Private != nil {
		s += fmt.Sprintf(" private %v", *w.Private)
	}
	return s
}

// FormatOutcome renders an outcome as the expect block of a case file, to review or copy from
// when a case is written (its figures still have to be checked against the source).
func FormatOutcome(o Outcome, ns string) string {
	var b strings.Builder
	b.WriteString("expect:\n")
	if o.Chosen != "" {
		fmt.Fprintf(&b, "  chosen: %s\n", o.Chosen)
	}
	b.WriteString("  variants:\n")
	for _, v := range o.Variants {
		fmt.Fprintf(&b, "    - key: %s\n      total: %s\n      withheld: %s\n      refund: %s\n", v.Key,
			v.Total.StringFixed(2), v.Withheld.StringFixed(2), v.Refund.StringFixed(2))
		if len(v.Lines) > 0 {
			b.WriteString("      lines:\n")
			for _, k := range sortedKeys(v.Lines) {
				fmt.Fprintf(&b, "        %s: %s\n", k, v.Lines[k].StringFixed(2))
			}
		}
	}
	if len(o.Findings) > 0 {
		b.WriteString("  findings:\n")
		for _, f := range o.Findings {
			fmt.Fprintf(&b, "    - %s\n", formatFinding(f, ns))
		}
	}
	return b.String()
}

func formatFinding(f Finding, ns string) string {
	parts := []string{"rule: " + LocalRuleID(ns, f.RuleID)}
	for _, kv := range [][2]string{{"key", f.Key}, {"variant", f.Variant}, {"severity", f.Severity}, {"person", f.Person}} {
		if kv[1] != "" {
			parts = append(parts, kv[0]+": "+quoteIfNeeded(kv[1]))
		}
	}
	if f.Effect != nil {
		parts = append(parts, "effect: "+f.Effect.StringFixed(2))
	}
	if f.Private {
		parts = append(parts, "private: true")
	}
	return "{" + strings.Join(parts, ", ") + "}"
}

func quoteIfNeeded(s string) string {
	if strings.ContainsAny(s, ":{}[],#&*!|>'\"%@` ") || s == "" {
		return fmt.Sprintf("%q", s)
	}
	return s
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
