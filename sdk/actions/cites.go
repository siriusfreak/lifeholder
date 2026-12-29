package actions

import "github.com/siriusfreak/lifeholder/sdk/taxsys"

// canonicalCites are a plan's cites in the form they are stored and shown: an instruction
// ("<id>@<version>") as it is, a tax rule id with its namespace (ADR 0006 §3 step 2). From the
// rule-id rewrite on the tax tables hold qualified ids, and a cite names no tax year to tell its
// system by, so a bare id ("R010", a German rule's, the form before namespaces) reads as "de:R010":
// on the way in, and on the way out for a plan stored before or by the previous release after a
// rollback. The result is never nil.
func canonicalCites(cites []string) []string {
	out := make([]string, len(cites))
	for i, c := range cites {
		out[i] = taxsys.CanonicalRuleID(c)
	}
	return out
}
