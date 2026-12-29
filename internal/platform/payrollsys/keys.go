package payrollsys

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Parser ids the core keeps (payslips.parser): the LLM fallback and the owner's own values.
const (
	ParserLLM    = "llm"
	ParserManual = "manual"
)

// LegacyParserIDs are bare parser ids stored before the namespaces; they are never rewritten,
// because the previous release branches on them (ADR 0007 §1, ADR 0011 §1). Every other pack
// parser id carries its pack's namespace.
var LegacyParserIDs = []string{"datev"}

// parserID is the shape of payslips.parser and wage_certificates.parser (their CHECK).
var parserID = regexp.MustCompile(`^([a-z]{2}:)?[a-z][a-z0-9_]{0,39}$`)

// ValidParserID reports whether id has the shape the parser columns accept.
func ValidParserID(id string) bool { return parserID.MatchString(id) }

// key is the shape of a figure or attribute key: a two-letter namespace, a colon, then dot-joined
// segments ("de:lohnsteuer", "de:lstb.22a").
var key = regexp.MustCompile(`^[a-z]{2}:[a-z0-9_]+(\.[a-z0-9_]+)*$`)

// MaxKeyLen bounds a figure or attribute key.
const MaxKeyLen = 64

// ValidKey reports whether k has the shape of a figure or attribute key.
func ValidKey(k string) bool { return len(k) <= MaxKeyLen && key.MatchString(k) }

// Namespace is the namespace of a key or a namespaced parser id ("de:lohnsteuer" → "de"); "" for
// a bare id.
func Namespace(k string) string {
	ns, _, ok := strings.Cut(k, ":")
	if !ok {
		return ""
	}
	return ns
}

// JurisdictionNamespace is the namespace of a jurisdiction's keys ("DE" → "de").
func JurisdictionNamespace(jurisdiction string) string { return strings.ToLower(jurisdiction) }

var jurisdiction = regexp.MustCompile(`^[A-Z]{2}$`)

// Validate checks a pack's declarations: its jurisdiction, parser ids (valid, unique, namespaced
// by the pack or legacy, never a core id) and figure specs (valid keys in the pack's namespace,
// each once, with a known group and place).
func Validate(p Pack) error {
	var errs []error
	j := p.Jurisdiction()
	if !jurisdiction.MatchString(j) {
		return fmt.Errorf("payrollsys: jurisdiction %q is not an ISO 3166-1 alpha-2 code", j)
	}
	ns := JurisdictionNamespace(j)
	seen := map[string]bool{}
	for _, pr := range p.Parsers() {
		id := pr.ID()
		switch {
		case !ValidParserID(id):
			errs = append(errs, fmt.Errorf("parser id %q has not the stored shape", id))
		case id == ParserLLM || id == ParserManual:
			errs = append(errs, fmt.Errorf("parser id %q is the core's", id))
		case Namespace(id) == "" && !slices.Contains(LegacyParserIDs, id):
			errs = append(errs, fmt.Errorf("parser id %q needs the namespace %q", id, ns))
		case Namespace(id) != "" && Namespace(id) != ns:
			errs = append(errs, fmt.Errorf("parser id %q is outside the namespace %q", id, ns))
		case seen[id]:
			errs = append(errs, fmt.Errorf("parser id %q twice", id))
		}
		seen[id] = true
		if pr.Version() < 1 {
			errs = append(errs, fmt.Errorf("parser %q: version %d", id, pr.Version()))
		}
	}
	specs := map[string]bool{}
	for _, s := range p.FigureSpecs() {
		switch {
		case !ValidKey(s.Key):
			errs = append(errs, fmt.Errorf("figure key %q has not the key shape", s.Key))
		case Namespace(s.Key) != ns:
			errs = append(errs, fmt.Errorf("figure key %q is outside the namespace %q", s.Key, ns))
		case specs[s.Key]:
			errs = append(errs, fmt.Errorf("figure key %q twice", s.Key))
		}
		specs[s.Key] = true
		if !slices.Contains([]string{GroupTax, GroupSocial, GroupPension, GroupOther}, s.Group) {
			errs = append(errs, fmt.Errorf("figure %q: group %q", s.Key, s.Group))
		}
		if s.Label == "" || s.Unit == "" {
			errs = append(errs, fmt.Errorf("figure %q: label and unit are required", s.Key))
		}
		if len(s.In) == 0 {
			errs = append(errs, fmt.Errorf("figure %q: appears nowhere", s.Key))
		}
		for _, in := range s.In {
			if in != InPayslip && in != InCertificate && in != InSummary {
				errs = append(errs, fmt.Errorf("figure %q: place %q", s.Key, in))
			}
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("payrollsys: pack %s: %w", j, errors.Join(errs...))
	}
	return nil
}

// Spec returns the spec of key in specs.
func Spec(specs []FigureSpec, key string) (FigureSpec, bool) {
	for _, s := range specs {
		if s.Key == key {
			return s, true
		}
	}
	return FigureSpec{}, false
}
