package tax

import (
	"strconv"
	"strings"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// --- R025: capital figures invest left out (warning codes of the CapitalIncome port) ---

// capitalWarningKinds are the invest warning codes R025 explains; anything else is "other".
var capitalWarningKinds = map[string]Severity{
	"missing_cost":      SevWarn,
	"incomplete_cost":   SevWarn,
	"altbestand":        SevInfo,
	"fund_pre2018":      SevWarn,
	"lots_reduced":      SevHint,
	"oversold":          SevWarn,
	"missing_price":     SevWarn,
	"unclassified_fund": SevWarn,
	"corporate_action":  SevWarn,
	"fx_missing":        SevWarn,
	// The KAP checks of invest: foreign tax to reclaim abroad, a domestic broker's
	// Vorabpauschale that differs from the recomputation or is missing, a share loss stuck at a
	// broker (when R021 does not already ask for its Verlustbescheinigung) and Freistellungsaufträge
	// above the Sparer-Pauschbetrag.
	"wht_reclaim":          SevHint,
	"vp_mismatch":          SevWarn,
	"vp_not_reported":      SevWarn,
	"verlustbescheinigung": SevAction,
	"fsa_over_allowance":   SevWarn,
}

// perPersonWarnings are codes about the person, not one broker: one finding per person.
var perPersonWarnings = map[string]bool{"fsa_over_allowance": true}

// yearKeyedWarnings are the codes whose finding key carries the year: one finding per year. The
// older codes (missing_price:<ISIN>:<year> among them) keep their per-ISIN key, so the findings
// already stored (and their dismissals) stay put.
var yearKeyedWarnings = map[string]bool{"vp_mismatch": true, "vp_not_reported": true, "verlustbescheinigung": true}

// investCite links the finding to the Investments view.
var investCite = Citation{Kind: "source", Label: "Инвестиции / Investments", URL: "/invest"}

// parseCapitalWarning splits "kind:ISIN[:year]" into its parts; "verlustbescheinigung:<year>"
// has the year in the second place.
func parseCapitalWarning(w string) (kind, isin, year string) {
	parts := strings.SplitN(w, ":", 3)
	kind = parts[0]
	if len(parts) > 1 {
		isin = parts[1]
	}
	if len(parts) > 2 {
		year = parts[2]
	}
	if kind == "verlustbescheinigung" {
		isin, year = "", isin
	}
	return kind, isin, year
}

// lossCertificateAsked reports that R021 already asks for b's Verlustbescheinigung (a share loss
// at b and taxed share gains at another broker of the same person, in the running year).
func lossCertificateAsked(c *RuleContext, b BrokerYear) bool {
	if c.Today.Year() != c.Year.Year || !b.StockLosses.IsPositive() {
		return false
	}
	for _, g := range c.Facts.Capital {
		if g.UserID == b.UserID && g.Broker != b.Broker && g.StockGains.IsPositive() && g.KapESt.IsPositive() {
			return true
		}
	}
	return false
}

func ruleCapitalWarnings(c *RuleContext) []Draft {
	var out []Draft
	seen := map[string]bool{}
	for _, b := range c.Facts.Capital {
		p, ok := c.Person(b.UserID)
		if !ok {
			continue
		}
		for _, w := range b.Warnings {
			kind, isin, year := parseCapitalWarning(w)
			sev, known := capitalWarningKinds[kind]
			variant := kind
			if !known {
				sev, variant = SevWarn, "other"
			}
			if kind == "verlustbescheinigung" && lossCertificateAsked(c, b) {
				continue
			}
			key := b.UserID.String() + ":" + b.Broker + ":" + kind + ":" + isin
			if year != "" && yearKeyedWarnings[kind] {
				key += ":" + year
			}
			if perPersonWarnings[kind] {
				key = b.UserID.String() + ":" + kind
			}
			if seen[key] {
				continue
			}
			seen[key] = true
			cites := []Citation{investCite}
			if len(b.Evidence) > 0 {
				ev := b.Evidence[0]
				cites = append(cites, evidenceCite(ev.Kind, ev.ID, b.Broker))
			}
			params := map[string]string{"person": p.DisplayName, "broker": b.Broker, "isin": isin, "code": truncate(w, 80)}
			if isin == "" {
				params["isin"] = "—"
			}
			if year == "" {
				year = strconv.Itoa(c.Year.Year)
			}
			params["year"] = year
			d := Draft{Key: truncate(key, 300), Variant: variant, Severity: sev, Form: FormKAP,
				Person: uid(b.UserID), Private: b.Visibility != scope.Household, Params: params, Cites: cites}
			if kind == "verlustbescheinigung" {
				if y, err := strconv.Atoi(year); err == nil {
					d.Deadline = ptr(time.Date(y, time.December, 15, 0, 0, 0, 0, time.UTC))
					params["deadline"] = date(*d.Deadline)
				}
			}
			out = append(out, d)
		}
	}
	return out
}
