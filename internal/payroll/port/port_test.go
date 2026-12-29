package port

import (
	"testing"

	"github.com/shopspring/decimal"
)

// The months a summary covers: its certificates' spans and its payslip months, each month once.
func TestMonthsCovered(t *testing.T) {
	for _, tc := range []struct {
		name  string
		basis []WageBasis
		want  int
	}{
		{"none", nil, 0},
		{"a certificate for the year", []WageBasis{{Kind: BasisCertificate, From: 1, To: 12}}, 12},
		{"a certificate and payslips after it", []WageBasis{{Kind: BasisCertificate, From: 1, To: 6},
			{Kind: BasisPayslips, From: 9, To: 10, Months: []int{9, 10}}}, 8},
		{"two certificates sharing a month", []WageBasis{{Kind: BasisCertificate, From: 1, To: 6},
			{Kind: BasisCertificate, From: 6, To: 12}}, 12},
		{"payslip months with a gap", []WageBasis{{Kind: BasisPayslips, From: 2, To: 7, Months: []int{2, 3, 7}}}, 3},
	} {
		if got := (WageSummary{Basis: tc.basis}).MonthsCovered(); got != tc.want {
			t.Errorf("%s: %d months, want %d", tc.name, got, tc.want)
		}
	}
}

// Figure reads a pack total; an unknown key or a summary without figures is zero.
func TestFigure(t *testing.T) {
	w := WageSummary{Figures: map[string]decimal.Decimal{"de:rv": decimal.RequireFromString("12.5")}}
	if !w.Figure("de:rv").Equal(decimal.RequireFromString("12.5")) || !w.Figure("de:kv").IsZero() ||
		!(WageSummary{}).Figure("de:rv").IsZero() || !(KVContribution{}).Figure("de:kv").IsZero() {
		t.Error("Figure")
	}
}
