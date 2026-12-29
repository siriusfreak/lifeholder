package payrollsys

import (
	"encoding/json"
	"time"

	"github.com/shopspring/decimal"
)

// Kind of payroll document a parser detects.
type Kind string

const (
	KindNone        Kind = ""
	KindPayslip     Kind = "payslip"
	KindCertificate Kind = "certificate"
)

// Payslip kinds (Payslip.Kind).
const (
	SlipRegular    = "regular"
	SlipCorrection = "correction" // replaces the month's payslip
	SlipSupplement = "supplement" // a separate payroll run of one-off pay that adds to the month
)

// Parser reads the prints of one payroll engine.
type Parser interface {
	// ID is the vocabulary key stored in payslips.parser and wage_certificates.parser: a pack's
	// namespaced key ("nl:nmbrs") or a legacy bare key stored before the namespaces ("datev",
	// LegacyParserIDs). The core keeps ParserLLM and ParserManual.
	ID() string
	// Version is the parser's reading version: rows an older version wrote are read again.
	Version() int
	// Detect says which payroll document text is, the documents extraction's doc_type a hint.
	Detect(text, docType string) Kind
	ParsePayslip(text string) (Payslip, error)
	ParseCertificate(text string) (Certificate, error)
}

// Pack is one country's payroll (ADR 0007 §1).
type Pack interface {
	// Jurisdiction is the ISO 3166-1 alpha-2 code ("DE"); its lower case is the namespace of the
	// pack's figures, attributes and parser ids ("de").
	Jurisdiction() string
	// Parsers are the layout parsers, tried in order.
	Parsers() []Parser
	// LLMSchemas are the structured-output schemas of the LLM fallback for a payslip and a wage
	// certificate. locale is the language of the person reading the result (a BCP 47 tag; the
	// registry type of ADR 0009 replaces the string when it lands).
	LLMSchemas(locale string) (payslip, certificate json.RawMessage)
	// Plausible lists the review codes of a payslip's values; none = plausible. A payslip with
	// codes is kept and shown but counts for nothing until its owner fixes or confirms it.
	Plausible(p Payslip) []string
	// Summarize sums a year's sources of one person at one employer, as the resolver chose them:
	// the counting certificates for the months they cover and the payslips of the months no
	// certificate covers (a payslip's TaxableGross may be one the resolver derived from its
	// neighbours' year-to-date totals).
	Summarize(year int, slips []Payslip, certs []Certificate) Figures
	// FigureSpecs describe every figure key the pack writes or sums.
	FigureSpecs() []FigureSpec
}

// Benefit is one non-cash benefit line of a payslip (company car, transit pass).
type Benefit struct {
	Code   string
	Label  string
	Amount decimal.Decimal
}

// Payslip is what one month's payslip says. Optional amounts are nil when not printed. Amounts
// are in Currency.
type Payslip struct {
	Employer string
	Period   time.Time // the first day of the month the payslip is for, UTC
	Currency string    // ISO 4217
	Kind     string    // SlipRegular | SlipCorrection | SlipSupplement
	IssuedOn *time.Time
	Gross    decimal.Decimal // the month's gross pay, non-cash benefits included
	Net      decimal.Decimal
	// TaxableGross is the gross the wage tax is computed on.
	TaxableGross *decimal.Decimal
	// WithheldTax is every tax the employer withheld (DE: Lohnsteuer + Solidaritätszuschlag +
	// Kirchensteuer; NL: loonheffing); nil when the payslip prints none of them.
	WithheldTax *decimal.Decimal
	// SocialContrib are the employee's social insurance contributions (DE: KV + PV + RV + AV);
	// nil when the payslip prints none.
	SocialContrib *decimal.Decimal
	Payout        *decimal.Decimal // the amount transferred
	OneOff        *decimal.Decimal // one-off pay inside Gross (bonus, holiday pay)
	// Equity is the taxable benefit of equity compensation inside Gross (RSU vesting, ESPP);
	// EquityKind classifies it ("rsu", "purchase", "" unknown), EquitySold is what shares sold at
	// vest to cover the tax brought, EquityFree the part of Equity that is tax-free.
	Equity     *decimal.Decimal
	EquityKind string
	EquitySold *decimal.Decimal
	EquityFree *decimal.Decimal
	// YTDTaxableGross is the year-to-date TaxableGross the payslip prints.
	YTDTaxableGross *decimal.Decimal
	// VacationTaken is the vacation days taken so far in the year, as printed.
	VacationTaken *decimal.Decimal
	Benefits      []Benefit
	// Figures are the pack's amounts by namespaced key ("de:lohnsteuer", "de:kv"); a key not
	// printed is absent.
	Figures map[string]decimal.Decimal
	// Attrs are the pack's other values by namespaced key ("de:tax_class": "3").
	Attrs map[string]string
}

// Certificate is what an annual wage-tax certificate says (DE: Lohnsteuerbescheinigung, NL:
// jaaropgaaf).
type Certificate struct {
	Employer string
	// EmployerTaxNo is the employer's tax number as printed: the employer's identity across
	// spellings of its name.
	EmployerTaxNo string
	Year          int
	// PeriodFrom and PeriodTo are the employment period the certificate covers; nil when not
	// printed (the whole year).
	PeriodFrom, PeriodTo *time.Time
	Currency             string
	IssuedOn             *time.Time
	Corrected            bool            // a corrected certificate replaces the one it corrects
	Gross                decimal.Decimal // the year's taxable gross pay
	WithheldTax          *decimal.Decimal
	SocialContrib        *decimal.Decimal
	// Figures are the pack's amounts by namespaced key (DE: the certificate's lines, "de:lstb.4").
	Figures map[string]decimal.Decimal
	Attrs   map[string]string
}

// Figures is the year's wages of one person at one employer as the pack summed them.
type Figures struct {
	// Gross sums the payslips' gross and the certificates' gross; TaxableGross the payslips'
	// TaxableGross (else their gross) and the certificates' gross.
	Gross, TaxableGross decimal.Decimal
	WithheldTax         decimal.Decimal
	SocialContrib       decimal.Decimal
	Payout              decimal.Decimal // payslips only
	// Values are the pack's totals by namespaced key (FigureSpecs with InSummary).
	Values map[string]decimal.Decimal
}

// Value is the total under key, zero when the pack summed nothing under it.
func (f Figures) Value(key string) decimal.Decimal { return f.Values[key] }

// FigureSpec describes one figure key.
type FigureSpec struct {
	Key   string // namespaced: "de:lohnsteuer"
	Label string // English; the text catalogue (ADR 0009) translates it
	Unit  string // "EUR" (the document's currency), "days"
	Group string // GroupTax, GroupSocial, GroupPension, GroupOther
	// In says where the key appears: InPayslip, InCertificate, InSummary.
	In []string
}

// Figure groups.
const (
	GroupTax     = "tax"
	GroupSocial  = "social"
	GroupPension = "pension"
	GroupOther   = "other"
)

// Where a figure appears (FigureSpec.In).
const (
	InPayslip     = "payslip"
	InCertificate = "certificate"
	InSummary     = "summary"
)
