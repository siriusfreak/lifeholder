package tax

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	investport "github.com/siriusfreak/lifeholder/internal/invest/port"
	taxport "github.com/siriusfreak/lifeholder/internal/tax/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
	"github.com/siriusfreak/lifeholder/sdk/taxsys"
)

// Consumer-side ports (ARCHITECTURE.md §3, §9.7): tax declares what it reads from other modules,
// the composition root adapts each provider's port to these. Every call runs in the caller's
// scope, so a source returns exactly what the caller may see; records carry their visibility so
// tax never turns a private fact into a household finding. A source that is not connected is
// simply nil: Sources then answers empty and the UI says "not connected".

// WageSummary is one employment's annual Lohnsteuerbescheinigung (or the summed payslips while
// the certificate is missing) for one person.
type WageSummary struct {
	UserID     uuid.UUID
	Employer   string
	Gross      decimal.Decimal // line 3 Bruttoarbeitslohn
	Lohnsteuer decimal.Decimal // line 4
	Soli       decimal.Decimal // line 5
	KiSt       decimal.Decimal // lines 6/7
	RVEmployee decimal.Decimal // line 23a
	RVEmployer decimal.Decimal // line 22a
	// RVEmployerEstimate is the employer's GRV share of payslip-summed months (equal to the
	// employee's, §168 Abs. 1 Nr. 1 SGB VI): a payslip does not print it, line 22a covers only the
	// certificate months. RVByMonth is the employee's GRV of each payslip month (1..12).
	RVEmployerEstimate decimal.Decimal
	RVByMonth          [13]decimal.Decimal
	KVEmployee         decimal.Decimal // line 25
	PVEmployee         decimal.Decimal // line 26
	AVEmployee         decimal.Decimal // line 27
	BAV                decimal.Decimal // Entgeltumwandlung into bAV (tax-free, §3 Nr. 63)
	// KVSubsidy is lines 24a–c: the tax-free employer subsidy to KV/PV the person pays directly
	// (PKV or voluntary GKV); it reduces those premiums' Basis, and what they leave a Firmenzahler's
	// lines 25/26 (PersonInput.ownKVPV). PVSubsidy is its line 24c part. PKVReported is line 28.
	KVSubsidy   decimal.Decimal
	PVSubsidy   decimal.Decimal
	PKVReported decimal.Decimal
	// TaxFreeCommute is line 17: tax-free employer commuting payments (Deutschlandticket); they
	// reduce the Entfernungspauschale.
	TaxFreeCommute decimal.Decimal
	TaxClass       string // "I".."VI" as on the payslip; "" unknown
	Faktor         bool   // Faktorverfahren (§39f)
	// Certificate is true for a Lohnsteuerbescheinigung, false for summed payslips.
	Certificate bool
	Evidence    []EvidenceKey // payslips / certificate document
	Visibility  scope.Visibility

	// Where the figures come from (payroll resolves duplicates and corrections; every month counts
	// once): CertificateSpans are the months the counting Lohnsteuerbescheinigungen cover,
	// PayslipMonths the months summed from payslips because no certificate covers them yet.
	CertificateSpans []MonthSpan
	PayslipMonths    []int
	// SlipMonths are every month with a canonical payslip, in month order (R131, R132).
	SlipMonths []SlipMonth
	// Mismatch is the payslips' Steuer-Brutto minus line 3 where every certificate month has a
	// payslip (zero = equal or not checkable).
	Mismatch decimal.Decimal
	// Restated is that difference when the payslips' year-to-date totals match line 3 (Mismatch is
	// zero then): later payslips restated earlier months. Information only.
	Restated decimal.Decimal
	// Uncovered is wage the payslips' year-to-date total shows that no source counts (zero = none);
	// UncoveredBefore is the month it shows before, UncoveredMonth the payslip month showing it.
	Uncovered       decimal.Decimal
	UncoveredBefore int
	UncoveredMonth  int
	// NeedsReview counts sources left out for implausible values until the owner fixes them.
	NeedsReview int

	// FlatTaxedCommute is line 18: commuting payments taxed at a flat 15 % (§40 Abs. 2 S. 2 Nr. 1);
	// they reduce the Entfernungspauschale as well. A Jobticket taxed at 25 % (§40 Abs. 2 S. 2 Nr. 2)
	// is not on the certificate and reduces nothing.
	FlatTaxedCommute decimal.Decimal

	// BAVEmployer is the employer's bAV contribution the payslips print as a wage line (AG-Zuschuss,
	// §1a Abs. 1a BetrAVG); BAVMonths the payslip months with an Entgeltumwandlung the layout parser
	// read (§9.64).
	BAVEmployer decimal.Decimal
	BAVMonths   int
	// BAVChecked is the Entgeltumwandlung of those payslip months (the layout parser's only; LLM-read
	// and manual payslips cannot tell the employer's line apart). BAVInGross is the part of BAV still
	// inside Gross (Gesamt-Brutto months), so Gross + BAV - BAVInGross is the wage before conversion.
	BAVChecked decimal.Decimal
	BAVInGross decimal.Decimal

	// VacationTaken is the vacation counter of the latest payslip that prints one (days of leave
	// taken so far in the year, «Url.Tg.gen.»), VacationMonth its month (0 = none prints one): R134
	// compares it with the calendar's vacation days.
	VacationTaken decimal.Decimal
	VacationMonth int
	// VacationCounters are every payslip month's counter (1..12; nil: only the latest is known):
	// R134's risk counts the leave taken in the Tagespauschale months only (§9.80).
	VacationCounters map[int]decimal.Decimal
	// RSUVests are the RSU vests the payslips of this employment taxed in the year (payroll's
	// equity lines; the value is inside Gross). PriorYearVests counts the same employer's RSU vests
	// of the year before: vests every year look like regular pay, not a multi-year one (R137, §34).
	// PriorVests are the months of the employer's RSU vests in the two years before (R137: a
	// tranche after earlier ones is a recurring one, not a cliff).
	// EmployedSince is the first month a payslip or certificate of this employer shows for the
	// person, in the year and the two before (zero = unknown): no grant of the employer lies
	// before it, so a tranche vesting within twelve months of it cannot be multi-year pay (R137).
	RSUVests       []EquityVest
	PriorYearVests int
	PriorVests     []time.Time
	EmployedSince  time.Time
}

// EquityVest is one RSU vest a payslip taxed as wage (payroll port.EquityVest, kind rsu).
type EquityVest struct {
	Period    time.Time // first day of the payslip's month
	Amount    decimal.Decimal
	Label     string
	Inferred  bool // read from an unusual month, not from a share line: the owner checks it
	PayslipID uuid.UUID
	// VestingFrom is the start of the tranche's vesting period (grant or vesting commencement
	// date) when a record names it; nil = unknown (R137 then assumes from the vest pattern).
	VestingFrom *time.Time
}

// MonthSpan is a range of months of the tax year (1..12); FromDay and ToDay are the days within
// them when known (0 = the first / last day of the month). For a certificate's span Gross and
// Lohnsteuer are its lines 3 and 4.
type MonthSpan struct {
	From, To, FromDay, ToDay int
	Gross, Lohnsteuer        decimal.Decimal
}

// SlipMonth is one month with a canonical payslip (payroll/port.SlipMonth): whether it is summed
// (no certificate covers it), covered by a certificate or waiting for review, its Steuer-Brutto
// (else Gesamt-Brutto), Lohnsteuer and employee SV contributions, and the contributions it does not
// print ("kv", "pv", "rv", "av").
type SlipMonth struct {
	Month                   int
	Summed, Covered, Review bool
	Gross, Lohnsteuer       decimal.Decimal
	OneOff                  decimal.Decimal // the sonstige Bezüge within Gross (zero when none)
	KV, PV, RV, AV          decimal.Decimal
	Unprinted               []string
}

// WorkdaySummary is one person's classified working days of a year (calendar module).
type WorkdaySummary struct {
	UserID         uuid.UUID
	OfficeDays     int
	HomeofficeDays int
	CommuteKm      decimal.Decimal // one-way; zero = unknown (persons settings win)
	Visibility     scope.Visibility
	// BusinessTripDays, Trips and ConflictDays come from the classified workday log; Trips are
	// runs of consecutive days away (Verpflegungsmehraufwand).
	BusinessTripDays int
	Trips            []TripSpan
	ConflictDays     int
	NoOtherWorkplace bool
	// Months are the per-month office, home-office and trip days (index 0 = January; §9.74).
	Months [12]WorkMonth
	// VacationDays and SickDays are the days marked as vacation and sick in the calendar up to
	// Through, the last counted day (zero time: unknown).
	VacationDays, SickDays int
	Through                time.Time
}

// WorkMonth is one month's classified days.
type WorkMonth struct {
	Office, Home, Trip int
	Vacation, Sick     int
}

// TripSpan is one business trip, first and last day inclusive.
type TripSpan struct {
	From, To time.Time
	Days     int
	// Title and Location of the calendar event marking the trip (trips register, §9.38).
	Title, Location string
	// Continues: the trip goes on into the next year (the calendar cuts at 31.12).
	Continues bool
}

// BrokerYear is one person's capital income at one bank or broker in a year (invest module).
type BrokerYear struct {
	UserID  uuid.UUID
	Broker  string
	Foreign bool // no German withholding: KAP lines without Steuerabzug + KAP-INV
	// Income is the net capital income after loss offsetting at this broker (may be negative).
	Income decimal.Decimal
	// StockNet is the year's realised share result at this broker (gains minus losses, Aktientopf,
	// may be negative); OpenStocks the shares still held there, valued today (running year only).
	StockNet   decimal.Decimal
	OpenStocks []OpenStock
	// StockLosses are share-sale losses left at this broker (Aktienverlusttopf, §20 Abs. 6 S. 4).
	StockLosses decimal.Decimal
	// StockGains are the share-sale gains: at a domestic broker the Steuerbescheinigung's «davon:
	// Gewinne aus der Veräußerung von Aktien» (Anlage KAP Zeile 8), the positive difference of share
	// gains and losses (BMF 16.05.2025, Rn. 32); at a foreign broker the gross gains (Zeile 20).
	StockGains decimal.Decimal
	// StockLossesGross are the year's gross share-sale losses (foreign broker: Zeile 23, contained
	// in Zeile 19); zero where only a certificate's figures are known.
	StockLossesGross decimal.Decimal
	// KapESt, Soli and KiSt withheld here (Anlage KAP Zeilen 37–39). WithheldCombined is withheld
	// tax the source gave only as one total (a CSV «tax» column): SplitWithheld spreads it over the
	// three by the statutory rates and sets WithheldDerived.
	KapESt           decimal.Decimal
	Soli             decimal.Decimal
	KiSt             decimal.Decimal
	WithheldCombined decimal.Decimal
	WithheldDerived  bool
	ForeignTax       decimal.Decimal
	// AllowanceUsed is the Sparer-Pauschbetrag used by the Freistellungsauftrag at this broker.
	AllowanceUsed decimal.Decimal
	// FundIncome is investment-fund income (distributions, Vorabpauschale, sale gains) before
	// partial exemption; at a foreign broker it goes to Anlage KAP-INV.
	FundIncome decimal.Decimal
	// FundTaxable is the fund income after the Teilfreistellung that Income does not hold yet:
	// what the tax computation adds. It is zero where Income is a Jahressteuerbescheinigung's
	// figure, which already includes the funds (after the exemption).
	FundTaxable decimal.Decimal
	// Warnings are invest's stable codes for figures left out ("missing_cost:<ISIN>",
	// "altbestand:<ISIN>", "oversold:<ISIN>", …): R025 turns them into findings.
	Warnings   []string
	Evidence   []EvidenceKey
	Visibility scope.Visibility
}

// OpenStock is a share position still held at a broker: what selling all of it today realises
// (invest's FIFO lots against the latest price). Only positions of known cost with a price come.
type OpenStock struct {
	ISIN       string
	Name       string
	Quantity   decimal.Decimal
	Cost       decimal.Decimal
	Value      decimal.Decimal
	Unrealised decimal.Decimal // Value − Cost; negative = a loss a sale would realise
	PriceAsOf  *time.Time
}

// TaxDocument is a document the documents module marked tax-relevant for a year.
type TaxDocument struct {
	ID         uuid.UUID
	UserID     uuid.UUID
	DocType    string // lstb, kap_jstb, kap_loss, spende, nk_abrechnung, invoice_service, ...
	Title      string
	IssuedOn   *time.Time
	Amount     *decimal.Decimal
	Visibility scope.Visibility
}

// SubscriptionTax is a subscription a person marked for the tax return (subscriptions module):
// an insurance for the Vorsorgeaufwand or phone/internet with a work-use share for the
// Werbungskosten, with what its charges of the year add up to.
type SubscriptionTax struct {
	ID     uuid.UUID
	UserID uuid.UUID // owner
	Name   string
	Kind   string // "vorsorge" | "werbungskosten"
	// Category is the subscription's category key (telecom, software, insurance, ...).
	Category string
	// Share is the work-use share (1 for Vorsorge); Deductible = Paid × Share.
	Share      decimal.Decimal
	Paid       decimal.Decimal
	Deductible decimal.Decimal
	// Estimated: no charges were found; Paid is the amount × the months it ran.
	Estimated bool
	Charges   int
	// PeriodMonths is the months one charge covers (0 weekly), Monthly the amount per month and
	// ChargeList the year's charges: the telecom cap is per billing month (R 9.1 Abs. 5 LStR).
	PeriodMonths int
	Monthly      decimal.Decimal
	ChargeList   []SubscriptionCharge
	LastPaid     *time.Time
	Evidence     []EvidenceKey // the subscription and its bookings
	// ExtractionIDs are the year's mail-only charges (a receipt or invoice without a booking).
	ExtractionIDs []uuid.UUID
	Visibility    scope.Visibility
}

// SubscriptionCharge is one charge of a SubscriptionTax.
type SubscriptionCharge struct {
	On     time.Time
	Amount decimal.Decimal
}

// EvidenceKey points at a record of another module ("payslip", "document", "transaction",
// "broker_event", "receipt").
type EvidenceKey = taxport.EvidenceKey

// WageSource reads annual wage summaries (payroll port).
type WageSource interface {
	AnnualWages(ctx context.Context, s scope.Scope, year int) ([]WageSummary, error)
}

// WorkdaySource reads office/home-office day counts (calendar port).
type WorkdaySource interface {
	Workdays(ctx context.Context, s scope.Scope, year int) ([]WorkdaySummary, error)
}

// CapitalSource reads KAP/KAP-INV aggregates per person and broker (invest port).
type CapitalSource interface {
	CapitalIncome(ctx context.Context, s scope.Scope, year int) ([]BrokerYear, error)
}

// DocumentSource lists documents tagged tax-relevant for a year (documents port).
type DocumentSource interface {
	TaxDocuments(ctx context.Context, s scope.Scope, year int) ([]TaxDocument, error)
}

// SubscriptionSource reads subscriptions marked for tax (subscriptions port).
type SubscriptionSource interface {
	TaxSubscriptions(ctx context.Context, s scope.Scope, year int) ([]SubscriptionTax, error)
}

// Sources bundles the optional providers. The first five are the legacy fact providers (facts.go):
// each serves its fact kind (wages, workdays, de:capital_kap, documents, subscriptions) until a
// contributed taxsys.FactSource or, for the capital facts, the German capital-tax ledger replaces it.
type Sources struct {
	Wages         WageSource
	Workdays      WorkdaySource
	Capital       CapitalSource
	Documents     DocumentSource
	Subscriptions SubscriptionSource
	// The purchase register's providers (read by the refresh jobs, not by Gather).
	MailPurchases  MailPurchaseSource
	DocPurchases   DocumentPurchaseSource
	Outflows       BankOutflowSource
	ReceiptMatches ReceiptMatchSource
	// OrderRefunds: refunded returns of order mails (shipments), joined as refund links.
	OrderRefunds OrderRefundSource
	FX           FXSource
	// InsuranceSubs feeds the insurance register (subscriptions that are insurances).
	InsuranceSubs InsuranceSubscriptionSource
	// InsuranceContracts adds the contracts register's facts (policy number, start) to the
	// policies its subscriptions made.
	InsuranceContracts InsuranceContractSource
	// Nebenkosten: the owner's Neben-/Betriebskostenabrechnungen and documents' payment methods (§9.34).
	Nebenkosten NebenkostenSource
	// Applications (mail) and Rents (contracts register) feed the trips register (§9.38).
	Applications ApplicationSource
	Rents        RentSource
	// Reimbursements: the employer's travel expense statements in the owner's mail (§9.85).
	Reimbursements ReimbursementSource
}

// SourceState says whether a source answered (taxsys.SourceState).
type SourceState = taxsys.SourceState

const (
	SourceOK           = taxsys.SourceOK
	SourceEmpty        = taxsys.SourceEmpty
	SourceNotConnected = taxsys.SourceNotConnected
	SourceFailed       = taxsys.SourceFailed
)

// SourceName identifies a source in the status list (the API's SourceStatusName).
type SourceName string

const (
	SrcWages     SourceName = "wages"
	SrcWorkdays  SourceName = "workdays"
	SrcCapital   SourceName = "capital"
	SrcDocuments SourceName = "documents"
	// SrcPurchases: the purchase register (tax's own tables, refreshed from mail, documents and
	// bank bookings).
	SrcPurchases SourceName = "purchases"
	// SrcSubscriptions: subscriptions marked for tax.
	SrcSubscriptions SourceName = "subscriptions"
	// SrcInsurances: the insurance register (tax's own tables).
	SrcInsurances SourceName = "insurances"
)

// SourceStatus is one source's state for the overview. Key is the fact kind behind it
// ("wages", "de:capital_kap", "purchases"): the string key that stands next to Name for kinds the
// API's enum does not list.
type SourceStatus struct {
	Name  SourceName
	Key   string
	State SourceState
	Count int
}

// Facts is everything the sources returned for one year in one scope.
type Facts struct {
	Wages     []WageSummary
	Workdays  []WorkdaySummary
	Capital   []BrokerYear
	Documents []TaxDocument
	// Subscriptions marked for tax (insurances, phone and internet).
	Subscriptions []SubscriptionTax
	// Purchases is the purchase register as the caller sees it (the year and its neighbours, with
	// members and lines), read from tax's own tables; Assets the AfA register of the year.
	Purchases []Purchase
	Assets    []Asset
	// Insurances is the insurance register of the year as the caller sees it.
	Insurances []InsuranceView
	Status     []SourceStatus
	// Nebenkosten are the parsed statements the caller sees (tax's own table, §9.34); PaymentHints
	// how the visible §35a evidence documents say they were paid (documents port).
	Nebenkosten  []NKStatement
	PaymentHints map[uuid.UUID]string
	// Unterhalt is the viewer's own Unterhalt register and donation candidates (§9.35, private).
	Unterhalt UnterhaltFacts
	// Medical: care entries, insurer credits and bonus payouts of the caller (medical.go).
	Medical MedicalFacts
	// Trips is the caller's own trips register of the year (always private, §9.38).
	Trips TripFacts
	// Arbeitszimmer is the viewer's own setup of the year (nil: none; always private, §9.74);
	// AZ its evaluation (nil without parameters for the year).
	Arbeitszimmer *AZSetup
	AZ            *AZEvaluation
	// RSU is the year's RSU tranches with the depot records matched to them (invest, R133); nil
	// when not loaded (only Evaluate reads it) or not connected.
	RSU *investport.EquityBasis
	// Commute is the viewer's public-transport pass charges and moves of the year (nil: not read,
	// e.g. no office days; commute.go).
	Commute *CommuteFacts
	// Moves are the viewer's moving days around the year: accepted or suggested move claims of the
	// trips register and rent switches in the contracts register (R135 §35a window).
	Moves []MoveEvent
	// SharedPrepayment: a household-visible Vorauszahlungsbescheid sets prepayments for the year,
	// so its prepayment dates are announced (read by the evaluation of an open year only).
	SharedPrepayment bool
}

// MoveEvent is one moving day and where it was seen.
type MoveEvent struct {
	On     time.Time
	Source string // MoveFromClaim | MoveFromRent
}

// Move event sources.
const (
	MoveFromClaim = "claim"
	MoveFromRent  = "rent"
)

// Gather asks every connected source for what the German system needs (deSystem.FactNeeds), as
// the engine does without contributed providers (facts.go). A failing source is logged and
// reported, never fatal: the tax view shows what it can, with the failure visible in the source
// list. The sources are asked at once (each reads in its own scoped transaction); the list keeps
// the needs' order.
func (src Sources) Gather(ctx context.Context, s scope.Scope, year int, logger *slog.Logger) Facts {
	fs, err := taxsys.NewFactSources(src.legacyFacts()...)
	if err != nil { // the legacy fields have one kind each: unreachable
		logger.ErrorContext(ctx, "tax: fact sources", "error", err)
	}
	return gatherFacts(ctx, fs, s, year, deSystem{}.FactNeeds(year), logger)
}
