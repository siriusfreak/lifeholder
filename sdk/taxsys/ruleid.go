package taxsys

import (
	"regexp"
	"strings"
)

// Rule ids are namespaced in three releases (ADR 0006 §3): "<namespace>:<local id>" ("de:R010",
// "nl:ALLOC01", "core:PARAMS_FINAL"), the namespace being the system's (Namespace) or "core" for the
// engine's own rules. A bare id ("R010") is a German rule id stored before namespaces existed
// (LegacyNamespace).
//
//  1. Expand (T2): the database accepts both forms; the engine reads both and normalises them to
//     the local id (NormalizeRuleID), matches both when it writes (RuleIDForms) and writes bare ids.
//  2. Rewrite (T7): the stored ids became qualified (migration
//     20270204120000_tax_rule_ids_rewrite.sql) and new rows are written qualified (QualifyRuleID,
//     QualifyOrigin); the engine still read and matched both.
//  3. Contract (T10, this release): only the qualified form is accepted (migration
//     20270204230000_tax_rule_ids_contract.sql, ValidRuleID), the engine matches only it, and every
//     rule id outside the engine (API, tools, events, decision cites) is shown qualified.
//
// A reader of a rule id outside the tax tables (proposed_actions.cites, event payloads, entity
// history) that knows the id's system compares it with NormalizeRuleID; one that does not (the
// decision queue's cites) reads it in its stored form, CanonicalRuleID.

// CoreNamespace is the namespace of the engine's own, country-neutral rules.
const CoreNamespace = "core"

// LegacyNamespace is the namespace of the rule ids stored bare before namespaces existed: every
// bare id ("R010") is a German rule's.
const LegacyNamespace = "de"

// ruleIDShape is tax_findings.rule_id's CHECK since the contract release: a namespaced id.
var ruleIDShape = regexp.MustCompile(`^[a-z]{2,8}:[A-Za-z0-9][A-Za-z0-9_.-]{0,39}$`)

// bareRuleID is the bare form alone.
var bareRuleID = regexp.MustCompile(`^R[0-9]{3}$`)

// ValidRuleID reports whether id has a shape tax_findings.rule_id accepts.
func ValidRuleID(id string) bool { return ruleIDShape.MatchString(id) }

// NormalizeRuleID is id as the system of namespace ns compares it: its local id ("de:R010" → "R010"
// for ns "de"). A bare id stays as it is; an id of another namespace ("core:PARAMS_FINAL") keeps
// its namespace, since it is not one of ns's own rules.
func NormalizeRuleID(ns, id string) string {
	if rest, ok := strings.CutPrefix(id, ns+":"); ok && ns != "" {
		return rest
	}
	return id
}

// QualifyRuleID is the namespaced form of a rule id of namespace ns ("R010" → "de:R010"); an id
// that already has a namespace stays as it is.
func QualifyRuleID(ns, id string) string {
	if ns == "" || id == "" || strings.Contains(id, ":") {
		return id
	}
	return ns + ":" + id
}

// CanonicalRuleID is a rule id in the form the tax tables store from the rewrite on, for a reader
// that has no tax system to normalise it with: a bare id, a German rule's, gets LegacyNamespace
// ("R010" → "de:R010"); a qualified id, and any value that is no bare rule id (an instruction cite
// "tax_purchase_class.v1@3"), stays as it is.
func CanonicalRuleID(id string) string {
	if bareRuleID.MatchString(id) {
		return LegacyNamespace + ":" + id
	}
	return id
}

// CanonicalOrigin is an item origin in the stored form, for a reader without a tax system: a rule
// origin's id as CanonicalRuleID gives it ("rule:R013" → "rule:de:R013"), "manual" and every other
// value as it is. Entity history compares and restores recorded origins with it (T10).
func CanonicalOrigin(origin string) string {
	if id, ok := strings.CutPrefix(origin, originRule); ok {
		return originRule + CanonicalRuleID(id)
	}
	return origin
}

// RuleIDForms are the forms a rule id of namespace ns was stored in while both were accepted (before
// the contract release; kept for readers of old records, such as entity history):
// the qualified one this release writes and the bare one of the expand release, which a rollback
// runs, and of the rows from before ("R010" → ["R010", "de:R010"]). Lookups and updates by rule id
// match all of them, so a row is found whichever release wrote it. ids may be local or qualified;
// the result has no duplicates.
func RuleIDForms(ns string, ids ...string) []string {
	out := make([]string, 0, 2*len(ids))
	add := func(s string) {
		for _, o := range out {
			if o == s {
				return
			}
		}
		out = append(out, s)
	}
	for _, id := range ids {
		local := NormalizeRuleID(ns, id)
		add(local)
		add(QualifyRuleID(ns, local))
	}
	return out
}

// originRule is the prefix of an item origin a rule suggested ("rule:R013"); the other origin is
// "manual".
const originRule = "rule:"

// NormalizeOrigin is an item origin with its rule id normalised ("rule:de:R013" → "rule:R013" for
// ns "de"); "manual" and the origins of other namespaces stay.
func NormalizeOrigin(ns, origin string) string {
	if id, ok := strings.CutPrefix(origin, originRule); ok {
		return originRule + NormalizeRuleID(ns, id)
	}
	return origin
}

// QualifyOrigin is an item origin with its rule id qualified, the form new rows are written in
// ("rule:R013" → "rule:de:R013" for ns "de"); "manual" and an origin with a namespace stay.
func QualifyOrigin(ns, origin string) string {
	if id, ok := strings.CutPrefix(origin, originRule); ok {
		return originRule + QualifyRuleID(ns, id)
	}
	return origin
}

// OriginForms are the forms item origins were stored in (RuleIDForms for the rule part; "manual"
// has one).
func OriginForms(ns string, origins ...string) []string {
	out := make([]string, 0, 2*len(origins))
	for _, o := range origins {
		id, ok := strings.CutPrefix(o, originRule)
		if !ok {
			out = append(out, o)
			continue
		}
		for _, f := range RuleIDForms(ns, id) {
			out = append(out, originRule+f)
		}
	}
	return out
}
