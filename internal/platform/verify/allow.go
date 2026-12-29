package verify

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"regexp"
	"strings"

	yaml "go.yaml.in/yaml/v3"
)

// Allowlist is the set of differences a release expects between snapshot A (the current image)
// and snapshot B (the new image on the migrated copy), ADR 0011 §3. A file is YAML:
//
//	# docs/operations/allowlists/<wp>.yaml
//	allow:
//	  - path: /households/*/members/*/tax/*/findings/*/rule_id
//	    kind: changed                   # added | removed | changed | any (the default)
//	    replace: {regexp: '^', with: 'de:'}
//	    reason: rule ids carry their pack prefix (ADR 0002)
//	  - path: /households/*/members/*/identity/household/country
//	    kind: added
//	    to: '^DE$'
//	    reason: every existing household gets DE (ADR 0004 §4)
//	  - path: /ledgers/goose_db_version/**
//	    reason: the release's migrations
//
// path is a JSON Pointer whose segments may be patterns: "*" (or any path.Match pattern) matches
// one segment, "**" any number of segments, so /a/** is everything under /a. from and to are
// regular expressions (unanchored: write ^ and $) the old and the new value must match, a string as
// itself and anything else as compact JSON; replace says the new value is exactly the old one with
// regexp replaced by with (Go's regexp.ReplaceAllString, $1 for groups), for a changed string.
// reason is required: an allowlist is reviewed with the release. The first rule that matches a
// difference explains it.
type Allowlist struct {
	Rules []Rule
}

// Rule is one expected difference.
type Rule struct {
	Path    string   `yaml:"path" json:"path"`
	Kind    string   `yaml:"kind,omitempty" json:"kind,omitempty"`
	From    string   `yaml:"from,omitempty" json:"from,omitempty"`
	To      string   `yaml:"to,omitempty" json:"to,omitempty"`
	Replace *Replace `yaml:"replace,omitempty" json:"replace,omitempty"`
	Reason  string   `yaml:"reason" json:"reason"`
	// Source is where the rule was read ("<file>:<n>", n from 1).
	Source string `yaml:"-" json:"source"`

	segs        []string
	from, to    *regexp.Regexp
	replaceExpr *regexp.Regexp
}

// Replace is a rule's exact rewrite of the old value.
type Replace struct {
	Regexp string `yaml:"regexp" json:"regexp"`
	With   string `yaml:"with" json:"with"`
}

type allowFile struct {
	Allow []Rule `yaml:"allow"`
}

// LoadAllowlists reads allowlist files into one list, in order.
func LoadAllowlists(paths ...string) (*Allowlist, error) {
	out := &Allowlist{}
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		a, err := ParseAllowlist(p, b)
		if err != nil {
			return nil, err
		}
		out.Rules = append(out.Rules, a.Rules...)
	}
	return out, nil
}

// ParseAllowlist parses one allowlist file; name labels its rules and errors.
func ParseAllowlist(name string, data []byte) (*Allowlist, error) {
	var f allowFile
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&f); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	for i := range f.Allow {
		r := &f.Allow[i]
		r.Source = fmt.Sprintf("%s:%d", name, i+1)
		if err := r.compile(); err != nil {
			return nil, fmt.Errorf("%s: rule %d: %w", name, i+1, err)
		}
	}
	return &Allowlist{Rules: f.Allow}, nil
}

func (r *Rule) compile() error {
	if strings.TrimSpace(r.Reason) == "" {
		return errors.New("reason is required")
	}
	switch Kind(r.Kind) {
	case "", "any":
		r.Kind = "any"
	case Added, Removed, Changed:
	default:
		return fmt.Errorf("kind %q: added, removed, changed or any", r.Kind)
	}
	segs, err := Segments(r.Path)
	if err != nil {
		return err
	}
	if r.Path == "" {
		return errors.New("path is required")
	}
	for _, s := range segs {
		if s == "**" {
			continue
		}
		if _, err := path.Match(s, ""); err != nil {
			return fmt.Errorf("path segment %q: %w", s, err)
		}
	}
	r.segs = segs
	if r.From != "" {
		if r.from, err = regexp.Compile(r.From); err != nil {
			return fmt.Errorf("from: %w", err)
		}
	}
	if r.To != "" {
		if r.to, err = regexp.Compile(r.To); err != nil {
			return fmt.Errorf("to: %w", err)
		}
	}
	if r.Replace != nil {
		if Kind(r.Kind) != Changed {
			return errors.New("replace needs kind: changed")
		}
		if r.replaceExpr, err = regexp.Compile(r.Replace.Regexp); err != nil {
			return fmt.Errorf("replace: %w", err)
		}
	}
	return nil
}

// Matches reports whether r explains d.
func (r *Rule) Matches(d Difference) bool {
	if r.Kind != "any" && Kind(r.Kind) != d.Kind {
		return false
	}
	segs, err := Segments(d.Path)
	if err != nil || !matchSegs(r.segs, segs) {
		return false
	}
	if r.from != nil && (d.Kind == Added || !r.from.MatchString(text(d.From))) {
		return false
	}
	if r.to != nil && (d.Kind == Removed || !r.to.MatchString(text(d.To))) {
		return false
	}
	if r.replaceExpr != nil {
		from, okA := d.From.(string)
		to, okB := d.To.(string)
		if !okA || !okB || r.replaceExpr.ReplaceAllString(from, r.Replace.With) != to {
			return false
		}
	}
	return true
}

func matchSegs(pat, segs []string) bool {
	for len(pat) > 0 {
		if pat[0] == "**" {
			rest := pat[1:]
			for i := 0; i <= len(segs); i++ {
				if matchSegs(rest, segs[i:]) {
					return true
				}
			}
			return false
		}
		if len(segs) == 0 {
			return false
		}
		if ok, _ := path.Match(pat[0], segs[0]); !ok {
			return false
		}
		pat, segs = pat[1:], segs[1:]
	}
	return len(segs) == 0
}

// Report is a diff explained by an allowlist.
type Report struct {
	// Differences counts every difference, explained or not.
	Differences int `json:"differences"`
	// Unexplained are the differences no rule explains.
	Unexplained []Difference `json:"unexplained"`
	// Rules are the allowlist's rules with the number of differences each explained.
	Rules []RuleUse `json:"rules"`
}

// RuleUse is a rule and how many differences it explained.
type RuleUse struct {
	Rule
	Count int `json:"count"`
}

// Unused are the rules that explained nothing: an expected change that did not happen, or a rule
// that does not apply to this data.
func (r Report) Unused() []RuleUse {
	var out []RuleUse
	for _, u := range r.Rules {
		if u.Count == 0 {
			out = append(out, u)
		}
	}
	return out
}

// Explain sorts diffs into explained (counted per rule) and unexplained ones. A nil allowlist
// explains nothing.
func (a *Allowlist) Explain(diffs []Difference) Report {
	rep := Report{Differences: len(diffs), Unexplained: []Difference{}, Rules: []RuleUse{}}
	if a != nil {
		for _, r := range a.Rules {
			rep.Rules = append(rep.Rules, RuleUse{Rule: r})
		}
	}
	for _, d := range diffs {
		explained := false
		for i := range rep.Rules {
			if rep.Rules[i].Matches(d) {
				rep.Rules[i].Count++
				explained = true
				break
			}
		}
		if !explained {
			rep.Unexplained = append(rep.Unexplained, d)
		}
	}
	return rep
}

// maxListed bounds the unexplained differences the text report lists (the JSON report has all).
const maxListed = 200

// WriteText writes the report for a person: the counts, the unexplained differences, the rules
// with their counts and the unused rules.
func (r Report) WriteText(w io.Writer) error {
	var b strings.Builder
	explained := r.Differences - len(r.Unexplained)
	fmt.Fprintf(&b, "verify: %d difference(s), %d explained by the allowlist, %d unexplained\n", r.Differences, explained,
		len(r.Unexplained))
	if len(r.Unexplained) > 0 {
		b.WriteString("\nunexplained:\n")
		for i, d := range r.Unexplained {
			if i == maxListed {
				fmt.Fprintf(&b, "  ... and %d more (--format json lists all)\n", len(r.Unexplained)-maxListed)
				break
			}
			switch d.Kind {
			case Added:
				fmt.Fprintf(&b, "  added   %s = %s\n", d.Path, shown(d.To))
			case Removed:
				fmt.Fprintf(&b, "  removed %s = %s\n", d.Path, shown(d.From))
			default:
				fmt.Fprintf(&b, "  changed %s: %s -> %s\n", d.Path, shown(d.From), shown(d.To))
			}
		}
	}
	if len(r.Rules) > 0 {
		b.WriteString("\nallowlist:\n")
		for _, u := range r.Rules {
			fmt.Fprintf(&b, "  %6d  %s  %s %s: %s\n", u.Count, u.Source, u.Kind, u.Path, u.Reason)
		}
	}
	if unused := r.Unused(); len(unused) > 0 {
		fmt.Fprintf(&b, "\n%d rule(s) explained nothing:\n", len(unused))
		for _, u := range unused {
			fmt.Fprintf(&b, "  %s  %s %s\n", u.Source, u.Kind, u.Path)
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// WriteJSON writes the report as indented JSON.
func (r Report) WriteJSON(w io.Writer) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(r)
}

// shown is a value for one line of the text report: JSON, cut at 120 characters.
func shown(v any) string {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return fmt.Sprint(v)
	}
	s := strings.TrimSuffix(b.String(), "\n")
	if r := []rune(s); len(r) > 120 {
		s = string(r[:117]) + "..."
	}
	return s
}
