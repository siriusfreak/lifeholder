// Package de reads the German values of payroll's port (ADR 0007 §2, §4): the wage summary's and a
// payslip month's figures under the German pack's keys. Health, pension, the permits readiness
// check and the German tax system are German pack code; they read Lohnsteuer, the employee's social
// insurance shares or a certificate line through these accessors (de.RV(w), de.KV(c)), so they
// never name a German field of the port (those go at the contract step) and never branch per
// country. A value of another country's pack has none of these keys: every accessor is zero there.
//
// Generic readers do not import this package: they read the port's generic amounts (TaxableGross,
// WithheldTax, SocialContrib, ...).
package de

import (
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/payroll/port"
)

// The German figure keys (the German pack's FigureSpecs, internal/payroll/pack_de.go).
const (
	// A payslip's and the year's: the taxes withheld and the employee's social insurance shares
	// (the year's sums the certificate lines 4, 5, 6 + 7, 23a, 25, 26 and 27 with the payslips).
	KeyLohnsteuer    = "de:lohnsteuer"
	KeySoli          = "de:soli"
	KeyKirchensteuer = "de:kirchensteuer"
	KeyKV            = "de:kv"
	KeyPV            = "de:pv"
	KeyRV            = "de:rv"
	KeyAV            = "de:av"
	// A payslip's only: the Entgeltumwandlung, the employer's bAV contribution and the
	// year-to-date Lohnsteuer.
	KeyBAV           = "de:bav"
	KeyBAVEmployer   = "de:bav_employer"
	KeyYTDLohnsteuer = "de:ytd_lohnsteuer"
	// The year's only: the church tax of lines 13 and 14, the employer's RV share estimated from
	// the payslip months, and the Entgeltumwandlung still inside the summed gross.
	KeyKirchensteuerOneOff = "de:kirchensteuer_oneoff"
	KeyRVEmployerEstimate  = "de:rv_employer_estimate"
	KeyBAVInGross          = "de:bav_in_gross"
)

// Line is the key of a Lohnsteuerbescheinigung line ("22a" → "de:lstb.22a").
func Line(line string) string { return "de:lstb." + line }

// Figured is a port value with German figures: a port.WageSummary (the year's totals at one
// employer) or a port.KVContribution (one payslip month).
type Figured interface {
	Figure(key string) decimal.Decimal
}

// Lohnsteuer is the wage tax withheld (the year's: line 4 and the summed payslips).
func Lohnsteuer(f Figured) decimal.Decimal { return f.Figure(KeyLohnsteuer) }

// Soli is the solidarity surcharge withheld (the year's: line 5 and the summed payslips).
func Soli(f Figured) decimal.Decimal { return f.Figure(KeySoli) }

// Kirchensteuer is the church tax withheld (the year's: lines 6 + 7 and the summed payslips, without
// lines 13 and 14).
func Kirchensteuer(f Figured) decimal.Decimal { return f.Figure(KeyKirchensteuer) }

// KV is the employee's statutory health insurance contribution (the year's: line 25 and the summed
// payslips; a Firmenzahler's line 25 holds the employer's tax-free subsidy of line 24a too).
func KV(f Figured) decimal.Decimal { return f.Figure(KeyKV) }

// PV is the employee's long-term care insurance contribution (the year's: line 26 and the summed
// payslips).
func PV(f Figured) decimal.Decimal { return f.Figure(KeyPV) }

// RV is the employee's statutory pension insurance contribution (the year's: line 23a and the summed
// payslips).
func RV(f Figured) decimal.Decimal { return f.Figure(KeyRV) }

// AV is the employee's unemployment insurance contribution (the year's: line 27 and the summed
// payslips).
func AV(f Figured) decimal.Decimal { return f.Figure(KeyAV) }

// BAV is a payslip month's Entgeltumwandlung (salary converted into a company pension); the year's
// is the summary's PensionDeferral.
func BAV(c port.KVContribution) decimal.Decimal { return c.Figure(KeyBAV) }

// BAVEmployer is the employer's company pension contribution a payslip month prints as a wage line.
func BAVEmployer(c port.KVContribution) decimal.Decimal { return c.Figure(KeyBAVEmployer) }

// KirchensteuerOneOff is the year's church tax on line 9 and 10 wages, both spouses (lines 13 + 14).
func KirchensteuerOneOff(w port.WageSummary) decimal.Decimal { return w.Figure(KeyKirchensteuerOneOff) }

// RVEmployerEstimate is the employer's statutory pension share of the months summed from payslips,
// estimated as equal to the employee's (a payslip prints the employee's share only).
func RVEmployerEstimate(w port.WageSummary) decimal.Decimal { return w.Figure(KeyRVEmployerEstimate) }

// BAVInGross is the Entgeltumwandlung of the payslip months summed with their Gesamt-Brutto (no
// Steuer-Brutto printed), which still contains it.
func BAVInGross(w port.WageSummary) decimal.Decimal { return w.Figure(KeyBAVInGross) }

// RVEmployer is the employer's statutory pension share, line 22a (certificates only).
func RVEmployer(w port.WageSummary) decimal.Decimal { return w.Figure(Line("22a")) }

// RVEmployerProf is the employer's share to a professional pension scheme, line 22b.
func RVEmployerProf(w port.WageSummary) decimal.Decimal { return w.Figure(Line("22b")) }

// RVEmployeeProf is the employee's share to a professional pension scheme, line 23b.
func RVEmployeeProf(w port.WageSummary) decimal.Decimal { return w.Figure(Line("23b")) }

// KVEmployerFree is the employer's tax-free subsidy to statutory health insurance, line 24a.
func KVEmployerFree(w port.WageSummary) decimal.Decimal { return w.Figure(Line("24a")) }

// PKVEmployerFree is the employer's tax-free subsidy to private health insurance, line 24b.
func PKVEmployerFree(w port.WageSummary) decimal.Decimal { return w.Figure(Line("24b")) }

// PVEmployerFree is the employer's tax-free subsidy to statutory care insurance, line 24c.
func PVEmployerFree(w port.WageSummary) decimal.Decimal { return w.Figure(Line("24c")) }

// PKVReported is the private health and care insurance contributions the employer reported, line 28.
func PKVReported(w port.WageSummary) decimal.Decimal { return w.Figure(Line("28")) }

// TaxFreeCommute is the tax-free commuting allowance (Jobticket, §3 Nr. 15 EStG), line 17.
func TaxFreeCommute(w port.WageSummary) decimal.Decimal { return w.Figure(Line("17")) }

// FlatTaxedCommute is the commuting allowance taxed at the flat 15 % (§40 Abs. 2 S. 2 Nr. 1 EStG),
// line 18.
func FlatTaxedCommute(w port.WageSummary) decimal.Decimal { return w.Figure(Line("18")) }
