package pension

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

// Finding kinds of the gap check (each one is a reason for a Kontenklärung, §149 Abs. 4 SGB VI:
// the insured person checks the Versicherungsverlauf for completeness and correctness).
const (
	// FindingVerlaufGap: months inside the Versicherungsverlauf that no row covers (or a row the DRV
	// marks as a Lücke / ungeklärt).
	FindingVerlaufGap = "verlauf_gap"
	// FindingPayrollMissing: payslips show RV contributions for months the Verlauf does not cover
	// with a contribution period.
	FindingPayrollMissing = "payroll_missing"
	// FindingContribution: a year's employee contribution in the statement differs from the
	// Lohnsteuerbescheinigung (line 23a).
	FindingContribution = "contribution_mismatch"
	// FindingForeign: the person worked in a country whose periods count (EU/EEA/CH, UK, agreement
	// state) and has not reported them yet.
	FindingForeign = "foreign_unreported"
)

// Finding is one result of the gap check.
type Finding struct {
	Kind     string
	From, To *time.Time // months (first days), for gaps
	Months   int
	Year     int
	DRV      *decimal.Decimal
	Payroll  *decimal.Decimal
	Country  string
	Regime   Regime
}

func (f Finding) key() string {
	switch f.Kind {
	case FindingContribution:
		return fmt.Sprintf("%s:%d", f.Kind, f.Year)
	case FindingForeign:
		return f.Kind + ":" + f.Country
	}
	return fmt.Sprintf("%s:%s:%s", f.Kind, f.From.Format("2006-01"), f.To.Format("2006-01"))
}

// GapInput is what the check compares.
type GapInput struct {
	// Verlauf rows of the newest statement that has them (nil: no Versicherungsverlauf known).
	Verlauf []Period
	// Cutoff is the last month the DRV can know (the employer's yearly report is due by 15 February,
	// §28a SGB IV); later months are never a gap.
	Cutoff time.Time
	// PayrollMonths: months (first days) whose own canonical payslip shows an RV contribution.
	PayrollMonths map[time.Time]decimal.Decimal
	// Statement contributions and the certificates' employee RV per year (line 23a).
	Contributions []Contribution
	CertificateRV map[int]decimal.Decimal
	Countries     []string
	Reported      bool
}

// GapResult is the check's outcome.
type GapResult struct {
	Findings []Finding
	// WaitingMonths are the distinct months of contributions or child raising (Verlauf ∪ payroll):
	// the allgemeine Wartezeit needs 60 (§50 Abs. 1, §51 Abs. 1 SGB VI).
	WaitingMonths int
	// ContributionMonths are the distinct months with a compulsory or voluntary contribution only.
	ContributionMonths int
	HasVerlauf         bool
}

// Signature identifies the set of findings (a new Kontenklärung to-do when it changes).
func (r GapResult) Signature() string {
	if len(r.Findings) == 0 {
		return ""
	}
	keys := make([]string, 0, len(r.Findings))
	for _, f := range r.Findings {
		keys = append(keys, f.key())
	}
	slices.Sort(keys)
	h := sha256.Sum256([]byte(strings.Join(keys, "|")))
	return hex.EncodeToString(h[:8])
}

// CheckGaps runs the gap check.
func CheckGaps(in GapInput) GapResult {
	cutoff := monthOf(in.Cutoff)
	res := GapResult{HasVerlauf: len(in.Verlauf) > 0}
	covered := map[time.Time]bool{}
	contrib := map[time.Time]bool{}
	waiting := map[time.Time]bool{}
	var first, last time.Time
	for _, p := range in.Verlauf {
		if p.Kind == PeriodGap {
			f, t := monthOf(p.From), monthOf(p.To)
			res.Findings = append(res.Findings, Finding{Kind: FindingVerlaufGap, From: &f, To: &t, Months: monthsBetween(f, t)})
			continue
		}
		for m := monthOf(p.From); !m.After(p.To); m = m.AddDate(0, 1, 0) {
			covered[m] = true
			if p.Kind == PeriodContribution {
				contrib[m] = true
			}
			if p.Kind == PeriodContribution || p.Kind == PeriodChild {
				waiting[m] = true
			}
			if first.IsZero() || m.Before(first) {
				first = m
			}
			if m.After(last) {
				last = m
			}
		}
	}
	if res.HasVerlauf {
		end := last
		if cutoff.Before(end) {
			end = cutoff
		}
		var gap []time.Time
		for m := first; !m.After(end); m = m.AddDate(0, 1, 0) {
			if !covered[m] {
				gap = append(gap, m)
			}
		}
		res.Findings = append(res.Findings, ranges(FindingVerlaufGap, gap)...)
		var missing []time.Time
		for m := range in.PayrollMonths {
			if !m.After(cutoff) && !contrib[m] {
				missing = append(missing, m)
			}
		}
		slices.SortFunc(missing, func(a, b time.Time) int { return a.Compare(b) })
		res.Findings = append(res.Findings, ranges(FindingPayrollMissing, missing)...)
	}
	for m := range in.PayrollMonths {
		contrib[m], waiting[m] = true, true
	}
	res.ContributionMonths, res.WaitingMonths = len(contrib), len(waiting)

	for _, c := range in.Contributions {
		pay, ok := in.CertificateRV[c.Year]
		if !ok || c.Year > cutoff.Year() || !pay.IsPositive() {
			continue
		}
		tol := decimal.Max(d("10"), pay.Mul(d("0.02")))
		if c.Employee.Sub(pay).Abs().GreaterThan(tol) {
			drv, p := c.Employee, pay
			res.Findings = append(res.Findings, Finding{Kind: FindingContribution, Year: c.Year, DRV: &drv, Payroll: &p})
		}
	}
	if !in.Reported {
		for _, c := range in.Countries {
			if r := RegimeOf(c); r.counts() && !foreignRecorded(in.Verlauf, c) {
				res.Findings = append(res.Findings, Finding{Kind: FindingForeign, Country: c, Regime: r})
			}
		}
	}
	return res
}

func foreignRecorded(ps []Period, code string) bool {
	return slices.ContainsFunc(ps, func(p Period) bool { return p.Kind == PeriodForeign && (p.Country == code || p.Country == "") })
}

// ranges groups sorted months into runs of consecutive months.
func ranges(kind string, ms []time.Time) []Finding {
	var out []Finding
	for i := 0; i < len(ms); {
		j := i
		for j+1 < len(ms) && ms[j+1].Equal(ms[j].AddDate(0, 1, 0)) {
			j++
		}
		f, t := ms[i], ms[j]
		out = append(out, Finding{Kind: kind, From: &f, To: &t, Months: j - i + 1})
		i = j + 1
	}
	return out
}

func monthsBetween(from, to time.Time) int {
	return (to.Year()-from.Year())*12 + int(to.Month()-from.Month()) + 1
}

// reportedUntil is the last month a statement issued on a day can contain: the year before the
// issue year once the yearly reports are in (from March), else the year before that.
func reportedUntil(issued time.Time) time.Time {
	y := issued.Year() - 1
	if issued.Month() < time.March {
		y--
	}
	return day(y, time.December, 1)
}
