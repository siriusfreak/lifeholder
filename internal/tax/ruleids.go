package tax

import "github.com/siriusfreak/lifeholder/sdk/taxsys"

// Rule ids in the store, contract step (ADR 0006 §3 step 3, taxsys/ruleid.go): the German rules'
// ids are local in this package ("R010") and qualified in the database ("de:R010", origin
// "rule:de:R013"), the only form the CHECKs accept since the contract release (migration
// 20270204230000_tax_rule_ids_contract.sql). Every row is written qualified (storedRule,
// storedOrigin), every lookup, update and delete by rule id or origin names the qualified form
// (storedRules, storedOrigins), and a row is read back local (scanFinding, scanItem). Outside the
// tax engine (the API, the tools, the events, the decision cites) a rule id is always shown
// qualified (PublicRuleID).

// ruleNS is the namespace of the German rule ids.
var ruleNS = taxsys.Namespace(deJurisdiction)

// localRuleSQL is a rule id column of a German year without its namespace, for ordering by the
// local id (the column name is the caller's constant).
func localRuleSQL(col string) string { return "regexp_replace(" + col + ", '^" + ruleNS + ":', '')" }

// localRule is a stored rule id as this package compares it ("de:R010" → "R010").
func localRule(id string) string { return taxsys.NormalizeRuleID(ruleNS, id) }

// localOrigin is a stored item origin as this package compares it ("rule:de:R013" → "rule:R013").
func localOrigin(origin string) string { return taxsys.NormalizeOrigin(ruleNS, origin) }

// storedRule is the form a finding's rule id is stored in ("R010" → "de:R010").
func storedRule(id string) string { return taxsys.QualifyRuleID(ruleNS, localRule(id)) }

// storedOrigin is the form an item's origin is stored in ("rule:R013" → "rule:de:R013";
// "manual" stays).
func storedOrigin(origin string) string { return taxsys.QualifyOrigin(ruleNS, localOrigin(origin)) }

// storedRules are rule ids in their stored form, for a lookup by rule (= ANY).
func storedRules(ids ...string) []string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = storedRule(id)
	}
	return out
}

// storedOrigins are item origins in their stored form, for a lookup by origin (= ANY).
func storedOrigins(origins ...string) []string {
	out := make([]string, len(origins))
	for i, o := range origins {
		out[i] = storedOrigin(o)
	}
	return out
}

// PublicRuleID is a rule id of this package as the API, the tools, the events and the decision
// cites show it: qualified ("R010" → "de:R010"; "core:PRIV01" stays), the one convention outside
// the engine (ADR 0006 §3, T10).
func PublicRuleID(id string) string { return storedRule(id) }

// PublicOrigin is an item origin as the API and the tools show it ("rule:R013" → "rule:de:R013").
func PublicOrigin(origin string) string { return storedOrigin(origin) }
