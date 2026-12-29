package taxtest

import "github.com/siriusfreak/lifeholder/sdk/taxsys"

// LocalRuleID is a rule id without the namespace ns: "de:R010" → "R010". A bare id and an id of
// another namespace ("core:PRIV01") stay as they are. Rule ids become namespaced in three steps
// (ADR 0006 §3): the German golden and the case runner compare through this, so neither changes
// when the stored form does (T2 expand, T7 rewrite). It is taxsys.NormalizeRuleID, the engine's
// own normalisation.
func LocalRuleID(ns, id string) string { return taxsys.NormalizeRuleID(ns, id) }

// LocalOrigin is an item origin with its rule id local: "rule:de:R013" → "rule:R013"; "manual"
// and the origins of other namespaces stay (taxsys.NormalizeOrigin).
func LocalOrigin(ns, origin string) string { return taxsys.NormalizeOrigin(ns, origin) }
