// Package port is what other modules may import from payroll (§9.7): the tax module reads annual
// wage figures per person and employer (Anlage N, Anlage Vorsorgeaufwand) without depending on
// payroll's internals, and the mail module reports payslip notices.
//
// The types carry generic amounts that every country's payroll has (gross, taxable gross, withheld
// tax, social contributions, payout, one-off and equity pay) and the country's own values as
// namespaced Figures ("de:lohnsteuer"), filled by its payroll pack (ADR 0007 §4). A reader that
// knows no country (reports, forecast, budget, invest) reads only the generic amounts; German pack
// code (health, pension, the permits readiness check, the German tax system) reads the German
// values through the accessors of package port/de, never by literal key. The German fields under
// their old names stay until the contract step (ADR 0007 §2): until then they equal the figures.
// The port is published in the SDK only once no consumer reads them (ADR 0001 §8).
package port

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// WageSummary is one person's wages from one employer in a year. Every month counts once: the
// annual wage-tax certificates (DE: Lohnsteuerbescheinigungen) for the months they cover (several
// per year: distinct periods add up, a corrected certificate replaces the one it corrects), and for
// months no certificate covers yet the month's canonical payslip (duplicates and replaced payslips
// never count, implausible ones only after the owner fixed them). Amounts are EUR; a value not
// printed on any source is zero.
type WageSummary struct {
	PersonID uuid.UUID
	Employer string
	Year     int
	// Certificate is true when at least one Lohnsteuerbescheinigung counts; PayslipMonths > 0 says
	// some months still come from payslips.
	Certificate bool
	// Months is the number of canonical payslips, summed or backing a certificate.
	Months int
	// PayslipMonths is the number of months summed from payslips (no certificate covers them).
	PayslipMonths int
	// Basis says where each part comes from, in month order.
	Basis []WageBasis
	// NeedsReview counts payslips (of uncovered months) and certificates left out for implausible values.
	NeedsReview int
	// Duplicates counts payslips not summed because another one is canonical for their month.
	Duplicates int
	// Mismatch is the payslips' Steuer-Brutto minus line 3, over the certificates whose every month has
	// a payslip (MismatchChecked); zero within one euro.
	Mismatch        decimal.Decimal
	MismatchChecked bool
	// Restated is the payslips' Steuer-Brutto minus line 3 when it is not zero although the payslips'
	// own year-to-date totals match line 3 (Mismatch is zero then): later payslips restated earlier
	// months (Nachberechnung), which the months' columns do not show. Information only.
	Restated decimal.Decimal
	// Uncovered is Steuer-Brutto the latest payslip's year-to-date total shows that no counting
	// certificate or payslip holds (wages before the first payslip, a previous employer's months, a
	// month without any source); zero below max(1 €, 10 % of a month). UncoveredBefore is the month
	// (1..12) before which it first shows, UncoveredMonth the payslip month whose total shows it.
	Uncovered       decimal.Decimal
	UncoveredBefore int
	UncoveredMonth  int
	// DerivedMonths are payslip months without a printed Steuer-Brutto whose value was derived from
	// the neighbouring payslips' year-to-date totals (YTD(next) − YTD(prev) − next month).
	DerivedMonths []int

	// The generic amounts (ADR 0007 §4), filled by the pack from its Figures: the year from gross to
	// net, GrossPay = WithheldTax + SocialContrib + PensionDeferral + the net pay.
	//
	// TaxableGross is the gross the wage tax was computed on (DE: line 3 for certificate months, the
	// Steuer-Brutto, else the Gesamt-Brutto, for payslip months).
	TaxableGross decimal.Decimal
	// GrossPay is the gross pay before the pension deferral: TaxableGross plus the deferral it leaves
	// out (a payslip month summed with a gross that still contains the deferral adds nothing).
	GrossPay decimal.Decimal
	// WithheldTax is every tax the employer withheld (DE: Lohnsteuer, Solidaritätszuschlag and
	// Kirchensteuer, the church tax of lines 13 and 14 included).
	WithheldTax decimal.Decimal
	// SocialContrib is the social insurance the employee bore (DE: the employee's KV, PV, RV and AV;
	// of a Firmenzahler's certificate lines 25 and 26 only what the tax-free employer subsidy of lines
	// 24a and 24c did not pay).
	SocialContrib decimal.Decimal
	// PensionDeferral is pay converted into an occupational pension before tax, of every canonical
	// payslip, certificate months included (DE: Entgeltumwandlung, which line 3 leaves out).
	PensionDeferral decimal.Decimal
	// Payout is what the payslips summed for months without a certificate paid out (a certificate
	// prints no payout).
	Payout decimal.Decimal
	// Figures are the pack's own totals by namespaced key ("de:lohnsteuer", "de:lstb.22a"; specs in
	// payrollsys.Pack.FigureSpecs, InSummary). Code of one country reads them through that country's
	// accessors (port/de); a generic reader never does.
	Figures map[string]decimal.Decimal

	// The German totals under their old names: the German pack's Figures (Gross is TaxableGross).
	// New readers use the generic amounts above or port/de; the fields go at the contract step
	// (ADR 0007 §2).
	Gross         decimal.Decimal // line 3
	Lohnsteuer    decimal.Decimal // line 4
	Soli          decimal.Decimal // line 5
	Kirchensteuer decimal.Decimal // lines 6 + 7
	RVEmployer    decimal.Decimal // line 22a (certificate only)
	RVEmployee    decimal.Decimal // line 23a
	KVEmployee    decimal.Decimal // line 25
	PVEmployee    decimal.Decimal // line 26
	AVEmployee    decimal.Decimal // line 27
	BAV           decimal.Decimal // Entgeltumwandlung (payslips)
	// RVEmployerEstimate is the employer's GRV share of the months summed from payslips (a payslip
	// prints the employee's share only): equal to the employee's share, as the contribution is borne
	// half each (§168 Abs. 1 Nr. 1 SGB VI; the Übergangsbereich of a Midijob shifts it towards the
	// employer, so this errs on the low side there). Zero for certificate months (line 22a says it).
	RVEmployerEstimate decimal.Decimal
	// RVByMonth is the employee's GRV contribution of each payslip-summed month (index 1..12; zero
	// for certificate months and months without a payslip): a month with a one-off payment (RSU,
	// bonus) shows its spike, a month past the annual BBG shows nothing.
	RVByMonth [13]decimal.Decimal
	// BAVEmployer is the employer's bAV contribution the canonical payslips print as a wage line
	// (AG-Zuschuss, §1a Abs. 1a BetrAVG), BAVChecked the Entgeltumwandlung of the same payslips and
	// BAVMonths their count: only payslips the layout parser read, which tells the two lines apart
	// (LLM-read and manual payslips are left out of the subsidy check).
	BAVEmployer decimal.Decimal
	BAVChecked  decimal.Decimal
	BAVMonths   int
	// BAVInGross is the part of BAV whose month's Gross still contains it: payslip months summed with
	// their Gesamt-Brutto because no Steuer-Brutto was printed. Line 3 and the Steuer-Brutto already
	// leave the tax-free Entgeltumwandlung out, so Gross + BAV - BAVInGross is the gross pay before it.
	BAVInGross     decimal.Decimal
	TaxFreeCommute decimal.Decimal // line 17 (certificate only): steuerfrei, §3 Nr. 15 (Jobticket)
	// FlatTaxedCommute is line 18 (certificate only): Fahrtkostenzuschuss pauschal mit 15 % besteuert
	// (§40 Abs. 2 S. 2 Nr. 1 EStG). Like line 17 it reduces the Entfernungspauschale; a Jobticket taxed
	// at 25 % (§40 Abs. 2 S. 2 Nr. 2) is not on the certificate and reduces nothing.
	FlatTaxedCommute decimal.Decimal
	// The remaining certificate lines (zero for summed payslips).
	KirchensteuerOneOff decimal.Decimal // lines 13 + 14 (KiSt on line 9/10 wages)
	RVEmployerProf      decimal.Decimal // line 22b (berufsständische Versorgung)
	RVEmployeeProf      decimal.Decimal // line 23b
	KVEmployerFree      decimal.Decimal // line 24a: tax-free employer subsidy to statutory KV
	PKVEmployerFree     decimal.Decimal // line 24b: … to private KV
	PVEmployerFree      decimal.Decimal // line 24c: … to statutory PV
	PKVReported         decimal.Decimal // line 28: private Kranken- und Pflege-Pflichtversicherung
	// TaxClass is the latest payslip's Steuerklasse (1..6), 0 when unknown; Faktor is set when the
	// Faktorverfahren applies.
	TaxClass int
	Faktor   bool
	// VacationTaken is the vacation counter of the latest canonical payslip of the year that prints
	// one (days of leave taken so far, «Url.Tg.gen.»), VacationMonth that payslip's month (1..12; 0 =
	// no payslip prints a counter). The tax module compares it with the calendar's vacation days.
	VacationTaken decimal.Decimal
	VacationMonth int
	// VacationCounters are the counters of every canonical payslip that prints one, by month
	// (1..12): tax compares the calendar month by month (R134's risk counts only the months
	// earning the Homeoffice-Tagespauschale), list_workdays shows them (§9.80). Nil: none prints one.
	VacationCounters map[int]decimal.Decimal
	// Evidence: the certificate and payslip record ids and their documents.
	CertificateID uuid.UUID // uuid.Nil for summed payslips
	PayslipIDs    []uuid.UUID
	// SourcePayslipIDs are every payslip of the group, copies and replaced ones included (the UI's
	// months grid; the employer identity is resolved here, not by name in the client).
	SourcePayslipIDs []uuid.UUID
	DocumentIDs      []uuid.UUID
	// Visibility is private when any source is private.
	Visibility scope.Visibility
	// SlipMonths are the months with a canonical payslip, in month order: summed, backing a
	// certificate or waiting for review (the social insurance plausibility check, §9.78).
	SlipMonths []SlipMonth
}

// Figure is the pack's total under key, zero when the pack summed nothing under it (port/de's
// accessors read the German ones).
func (w WageSummary) Figure(key string) decimal.Decimal { return w.Figures[key] }

// MonthsCovered is the number of months of the year the summary's amounts cover: the months of its
// counting certificates and the months it summed from payslips, each once.
func (w WageSummary) MonthsCovered() int {
	var seen [13]bool
	n := 0
	mark := func(m int) {
		if m >= 1 && m <= 12 && !seen[m] {
			seen[m] = true
			n++
		}
	}
	for _, b := range w.Basis {
		switch b.Kind {
		case BasisCertificate:
			for m := b.From; m <= b.To; m++ {
				mark(m)
			}
		case BasisPayslips:
			for _, m := range b.Months {
				mark(m)
			}
		}
	}
	return n
}

// SlipMonth is one month's canonical payslip as the summary saw it.
type SlipMonth struct {
	Month int // 1..12
	// Summed: the month counts from this payslip (no certificate covers it, plausible values).
	// Covered: a counting certificate covers it. Review: left out for implausible values.
	Summed, Covered, Review bool
	// Gross is the Steuer-Brutto (else Gesamt-Brutto) as summed; KV, PV, RV and AV the employee
	// contributions (zero when not printed).
	Gross, KV, PV, RV, AV decimal.Decimal
	Lohnsteuer            decimal.Decimal // the month's Lohnsteuer (zero when not printed)
	// OneOff is the part of Gross that is sonstige Bezüge (bonus, RSU vest): the larger of the
	// payslip's one-off and equity amounts, which may overlap (zero when none).
	OneOff decimal.Decimal
	// Unprinted lists the contributions the payslip does not print (or prints as zero): "kv", "pv",
	// "rv", "av".
	Unprinted []string
}

// Wage basis kinds.
const (
	BasisCertificate = "certificate"
	BasisPayslips    = "payslips"
)

// WageBasis is one part of a WageSummary: a certificate's period, or the months summed from payslips.
type WageBasis struct {
	Kind string // BasisCertificate | BasisPayslips
	// From and To are months of the year (1..12); Months lists the payslip months (payslips only).
	From, To int
	Months   []int
	Gross    decimal.Decimal
	// Lohnsteuer is line 4 (certificate only).
	Lohnsteuer decimal.Decimal
	// CertificateID, Corrected and the period by day (line 1): the certificate (certificate only).
	CertificateID        uuid.UUID
	Corrected            bool
	PeriodFrom, PeriodTo time.Time
}

// Wages is the read API for tax: every summary visible to the caller (their own, and the spouse's
// that the spouse shared), in the caller's scope.
type Wages interface {
	AnnualWageSummary(ctx context.Context, s scope.Scope, year int) ([]WageSummary, error)
}

// PayslipNotices is how the mail module reports a "new document in DATEV Arbeitnehmer online" mail
// (classification payslip_notice) when it calls payroll directly instead of through the
// mail.email_classified event. Calling it twice for one mail is a no-op.
type PayslipNotices interface {
	NotePayslipNotice(ctx context.Context, s scope.Scope, emailID uuid.UUID, receivedAt time.Time) error
}

// Salary match statuses (SalaryMatch.Status).
const (
	SalaryMatched    = "matched"    // the credit equals the payslip's payout (or is within cents)
	SalaryDiffers    = "differs"    // a credit from the employer arrived, with another amount
	SalaryMissing    = "missing"    // nothing arrived although the bank data covers the month
	SalaryPending    = "pending"    // the payment window is still open
	SalaryNoData     = "no_data"    // no bank data for the month
	SalaryNoPayout   = "no_payout"  // the payslip prints no payout
	SalarySuperseded = "superseded" // a newer payslip for the same month and employer replaces it
	SalaryDismissed  = "dismissed"  // the owner said the difference is fine
	SalaryExtra      = "extra"      // an employer credit no payslip explains (bonus, Nachzahlung)
)

// SalaryMatch is a payslip's salary credit as the payroll matcher sees it (evidence_links payslip →
// transaction, role salary), or an employer credit no payslip explains (Status extra, PayslipID nil).
// Visibility is household only when the payslip and the booking are both shared; an extra credit is
// always private (an inference about the owner's employer). Every field is generic: forecast, budget,
// settle and pension read the same for any country's payslips.
type SalaryMatch struct {
	PayslipID     uuid.UUID // uuid.Nil for an extra credit
	DocumentID    uuid.UUID // the payslip's document; uuid.Nil for an extra credit
	PersonID      uuid.UUID
	Employer      string
	Period        time.Time // first day of the payslip's month; the booking's month for an extra credit
	Status        string
	TransactionID uuid.UUID // uuid.Nil when no credit is linked
	BookingDate   *time.Time
	Expected      *decimal.Decimal // the payslip's payout (payrollsys.Payslip.Payout; DE: Auszahlungsbetrag)
	Received      *decimal.Decimal // the credit's amount
	// Bonus marks a month with one-off or equity pay (DE: Einmalbezüge, an RSU vest) or a payout well
	// above the usual one, and every extra credit.
	Bonus      bool
	Manual     bool
	Confidence float64
	Visibility scope.Visibility
}

// Salary is the read API for other modules (finance's transaction view, the overview, tax): what
// the caller may see, in the caller's scope.
type Salary interface {
	// SalaryMatches lists the year's matches of the caller's payslips and the shared ones.
	SalaryMatches(ctx context.Context, s scope.Scope, year int) ([]SalaryMatch, error)
	// SalaryForTransactions lists the matches pointing at the given transactions.
	SalaryForTransactions(ctx context.Context, s scope.Scope, transactionIDs []uuid.UUID) ([]SalaryMatch, error)
}

// KVContribution is one month of the caller's own canonical payslip that prints a statutory health
// insurance (GKV) employee contribution, with the wage figures the contribution base may have come
// from. German pack code reads it: health derives the insurer's Zusatzbeitrag from it (employee rate
// = 7.3 % + half the Zusatzbeitrag, base capped at the KV Beitragsbemessungsgrenze), pension and the
// permits readiness check the months with a pension contribution and the Entgeltumwandlung. They read
// the German amounts through port/de (de.KV(c), de.RV(c)). Amounts are EUR.
type KVContribution struct {
	PayslipID  uuid.UUID
	DocumentID uuid.UUID
	Employer   string
	Period     time.Time       // first day of the month
	Gross      decimal.Decimal // the month's gross pay, non-cash benefits included (DE: Gesamt-Brutto)
	// TaxableGross is the gross the wage tax was computed on (DE: Steuer-Brutto); zero when not printed.
	TaxableGross decimal.Decimal
	OneOff       decimal.Decimal // one-off pay inside Gross (DE: Einmalbezüge); zero when none
	// Figures are the payslip's figures by namespaced key, as printed ("de:kv", "de:rv", "de:av",
	// "de:bav"; a key not printed is absent).
	Figures map[string]decimal.Decimal

	// The German amounts under their old names (zero when not printed), equal to the figures; read
	// them through port/de. They go at the contract step (ADR 0007 §2).
	KV       decimal.Decimal
	TaxGross decimal.Decimal // TaxableGross
	BAV      decimal.Decimal // Entgeltumwandlung; zero when none
	// RV and AV are the pension and unemployment insurance employee contributions (zero when not
	// printed): their fixed rates give the social insurance base the KV contribution was computed on.
	RV decimal.Decimal
	AV decimal.Decimal
}

// Figure is the payslip's figure under key, zero when not printed (port/de's accessors read the
// German ones).
func (c KVContribution) Figure(key string) decimal.Decimal { return c.Figures[key] }

// KVContributions is the read API for the health module: the caller's own payslips only (never the
// spouse's shared ones), one per month (the canonical regular or corrected payslip; supplements and
// payslips waiting for review are left out), in month order.
type KVContributions interface {
	KVContributions(ctx context.Context, s scope.Scope, year int) ([]KVContribution, error)
}

// EquityVest is employer shares (RSU vest, ESPP purchase, employee shares) whose value a payslip
// taxed as wage: the payslip's equity pay (payrollsys.Payslip.Equity, EquityKind, EquitySold,
// EquityFree; DE: the geldwerter Vorteil, §19 EStG, §3 Nr. 39 / §19a where they apply). That value
// is the shares' cost basis for a later sale (DE: Anschaffungskosten, §20 (4) EStG), so invest offers
// it as the acquisition lot of a depot transfer that brought the shares to a broker. Every field is
// generic.
type EquityVest struct {
	PersonID   uuid.UUID
	PayslipID  uuid.UUID
	DocumentID uuid.UUID
	Employer   string
	// Period is the first day of the payslip's month; the vest itself happened in that month.
	Period time.Time
	// Label is the payslip line («GWV RSU», «Aktien ESPP» …); "" when the vest was inferred.
	Label string
	// Amount is the taxed value in EUR (the FMV at vest).
	Amount decimal.Decimal
	// Inferred is true when no payslip of the month names the shares and the value was read from
	// a month whose gross wage is far above the usual one while little was paid out: the owner
	// must check it against the vest confirmation.
	Inferred bool
	// Kind is EquityRSU (the benefit is the market value of every vested share, the shares sold to
	// cover the tax included), EquityPurchase (ESPP / Mitarbeiteraktien: the benefit is only the
	// discount; the cost basis is the market value at purchase, i.e. price paid + benefit) or ""
	// when the line does not say.
	Kind string
	// SoldToCover is the payslip's «Sell to Cover» credit (payrollsys.Payslip.EquitySold):
	// the shares sold at vest for the tax. Amount − SoldToCover is the value of the shares that reached the broker (an estimate:
	// fees and refunded fractions aside). Nil when the payslip prints none.
	SoldToCover *decimal.Decimal
	// TaxFree is the tax-free part of Amount (payrollsys.Payslip.EquityFree; DE: §3 Nr. 39 EStG,
	// «Aktienfreibetrag», up to 2 000 € a year): Amount is the full value at vest, this part included, and so is the cost basis. Nil
	// when the payslip prints none (or the month has several vests).
	TaxFree *decimal.Decimal
	// Net is the payslip's net pay (DE: Netto-Verdienst), Payout its payout (DE: Auszahlungsbetrag;
	// nil when not printed) and Withheld the taxes it withheld (the payslip's withheld tax, DE:
	// Lohnsteuer + Soli + Kirchensteuer): a positive payout next to the tax on a large share benefit
	// means the tax was paid from somewhere else, usually a sell-to-cover sale.
	Net      decimal.Decimal
	Payout   *decimal.Decimal
	Withheld decimal.Decimal
	// Gross is the payslip's gross pay (DE: Gesamtbrutto, the share benefit included on DATEV
	// prints): Gross − Amount is the cash wage the month's tax could have come from.
	Gross decimal.Decimal
	// PayslipIDs are all stored copies of this person's payslip for the month (PayslipID among
	// them): a lot taken from any of them refers to the same vest.
	PayslipIDs []uuid.UUID
	Visibility scope.Visibility
}

// EquityVest kinds.
const (
	EquityRSU      = "rsu"
	EquityPurchase = "purchase"
)

// EquityCompensation is the read API invest uses to suggest cost bases from payslips: the vests
// on payslips visible to the caller whose month lies in [from, to].
type EquityCompensation interface {
	EquityVests(ctx context.Context, s scope.Scope, from, to time.Time) ([]EquityVest, error)
}
