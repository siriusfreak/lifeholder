package finance

import (
	"regexp"
	"strings"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
)

// Union fees (roadmap T05): direct debits of the unions are categorised work.union by the
// creditor's name, so the tax module deducts them on top of the Arbeitnehmer-Pauschbetrag (2026).
// The rule runs after the person's own rules, so a rule of theirs overrides it. The names are the
// country pack's (its booking rules, finance/port.BookingRulesKind): distinctive names match alone
// ("ver.di" with its dot, "IG Metall", "Gewerkschaft"); names that are also ordinary words or other
// businesses' names ("Verdi" as in a restaurant or the opera, "IG Bau" as in a DIY store) need a
// membership word next to them. No union rule without a pack.

// unionPattern is one union rule.
type unionPattern struct {
	names, ambiguous, membership *regexp.Regexp // ambiguous and membership nil: names alone
	category                     string
	sign                         int // as keywordRule's
	conf                         float64
}

// unionPatternOf compiles a union rule's patterns, case-insensitively.
func unionPatternOf(u *finport.UnionPatterns, category string, sign int, conf float64) (unionPattern, error) {
	p := unionPattern{category: category, sign: sign, conf: conf}
	var err error
	if p.names, err = regexp.Compile("(?i)" + u.Names); err != nil {
		return p, err
	}
	if u.Ambiguous != "" {
		if p.ambiguous, err = regexp.Compile("(?i)" + u.Ambiguous); err != nil {
			return p, err
		}
		if p.membership, err = regexp.Compile("(?i)" + u.Membership); err != nil {
			return p, err
		}
	}
	return p, nil
}

// unionRule reports whether a booking is a union membership fee.
func unionRule(c candidate) (decision, bool) {
	sign := c.Amount.Sign()
	text := " " + strings.ToLower(c.Counterparty+" "+c.Purpose) + " "
	for _, u := range installedCatalog().unionRules {
		if u.sign != 0 && u.sign != sign {
			continue
		}
		if u.names.MatchString(text) || (u.ambiguous != nil && u.ambiguous.MatchString(text) && u.membership.MatchString(text)) {
			return decision{Category: u.category, Source: SourceHardRule, Confidence: u.conf}, true
		}
	}
	return decision{}, false
}
