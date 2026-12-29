package finance

import (
	"testing"

	"github.com/shopspring/decimal"
)

func TestUnionRule(t *testing.T) {
	tests := []struct {
		counterparty, purpose string
		amount                string
		want                  bool
	}{
		{"ver.di Bundesverwaltung", "Mitgliedsbeitrag 11/2026", "-25.50", true},
		{"VERDI", "Beitrag", "-25.50", true},
		{"Vereinte Dienstleistungsgewerkschaft", "", "-25.50", true},
		{"IG Metall", "Lastschrift", "-31", true},
		{"IGBCE Hannover", "", "-20", true},
		{"IG BAU", "Mitgliedsbeitrag 2026", "-22", true},
		{"GEW Berlin", "Mitgliedsbeitrag", "-18", true},
		{"Gewerkschaft der Polizei", "", "-15", true},
		{"Eisenbahn- und Verkehrsgewerkschaft", "", "-15", true},
		{"Marburger Bund", "", "-30", true},
		{"GEW Berlin", "Mitgliedsbeitrag Erstattung", "18", false}, // a credit is not a fee
		{"GEW Energie GmbH", "Abschlag Strom", "-60", false},       // acronym without membership word
		{"Gewerbeamt Mitte", "Gebühr", "-26", false},
		{"REWE", "Einkauf", "-12", false},
		// Review: "Verdi" and "IG Bau" alone are restaurants, the opera, a DIY store.
		{"PIZZERIA VERDI", "SumUp Berlin", "-23.40", false},
		{"Ristorante Verdi GmbH", "", "-41", false},
		{"Hotel Verdi", "", "-120", false},
		{"Deutsche Oper", "Giuseppe Verdi Oper Ticket", "-80", false},
		{"IG Bau Fachmarkt", "Kartenzahlung", "-23.40", false},
		{"Gewerkschaftshaus Café", "", "-9", false},
	}
	for _, tc := range tests {
		c := candidate{Counterparty: tc.counterparty, Purpose: tc.purpose, Amount: decimal.RequireFromString(tc.amount)}
		d, ok := deterministic(c, nil, nil, nil)
		if got := ok && d.Category == "work.union"; got != tc.want {
			t.Errorf("%s / %s: %+v %v, want union %v", tc.counterparty, tc.purpose, d, ok, tc.want)
		}
	}
}

// The person's own rule wins over the union rule (review: a hard rule could not be corrected).
func TestUnionRuleUserOverride(t *testing.T) {
	c := candidate{Counterparty: "Gewerkschaft der Polizei Shop", Purpose: "Kalender", Amount: decimal.RequireFromString("-19")}
	if d, ok := deterministic(c, nil, nil, nil); !ok || d.Category != "work.union" {
		t.Fatalf("without a rule = %+v %v", d, ok)
	}
	rules := []Rule{{Field: FieldCounterparty, Op: OpContains, Value: "polizei shop", CategoryKey: "shopping.other", Status: RuleActive}}
	if d, ok := deterministic(c, nil, rules, nil); !ok || d.Category != "shopping.other" || d.Source != SourceUserRule {
		t.Errorf("with a rule = %+v %v", d, ok)
	}
}
