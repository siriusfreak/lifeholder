package invest

import (
	"regexp"
	"testing"
)

func TestInstrumentName(t *testing.T) {
	for in, want := range map[string]string{
		"Dez. 2026":                      "",
		"  dez 26 ":                      "",
		"15. Dez. 2026":                  "",
		"December 2026":                  "",
		"März 2027":                      "",
		"Mai 2025":                       "",
		"12/2026":                        "",
		"31.12.2026":                     "",
		"":                               "",
		"Mars Inc":                       "Mars Inc",
		"Nov Holding":                    "Nov Holding",
		"Example World UCITS ETF":        "Example World UCITS ETF",
		"Example Bond Dez. 2026":         "Example Bond Dez. 2026",
		" Example Corp ":                 "Example Corp",
		"Example 2026 Target Maturity A": "Example 2026 Target Maturity A",
	} {
		if got := instrumentName(in); got != want {
			t.Errorf("instrumentName(%q) = %q, want %q", in, got, want)
		}
	}
}

// The pattern goes to PostgreSQL as well (upsertInstrument): it must stay in the syntax both
// engines read alike (no Perl classes, no flags inside).
func TestNotANamePatternPortable(t *testing.T) {
	if regexp.MustCompile(`\\[dswDSW]|\(\?`).MatchString(notANamePattern) {
		t.Fatalf("pattern uses syntax PostgreSQL reads differently: %s", notANamePattern)
	}
}

func TestBatchDropsDateFragmentNames(t *testing.T) {
	var b Batch
	b.AddInstrument(InstrumentInfo{ISIN: "IE0000000001", Name: "Dez. 2026"})
	b.AddInstrument(InstrumentInfo{ISIN: "IE0000000001", Name: "Example Fund"})
	if got := b.Instruments["IE0000000001"].Name; got != "Example Fund" {
		t.Fatalf("name = %q, want the real name over the date fragment", got)
	}
}
