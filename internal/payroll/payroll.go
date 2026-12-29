package payroll

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Subject kinds of this module's records.
const (
	SubjectPayslip     = "payslip"
	SubjectCertificate = "wage_certificate"
	SubjectNotice      = "payslip_notice"
)

// SourceDocument is what payroll needs to know about a document: its owner and visibility (the
// payslip inherits them) and the text the documents extraction transcribed (full_text).
type SourceDocument struct {
	ID         uuid.UUID
	OwnerID    uuid.UUID
	Visibility scope.Visibility
	Title      string
	// DocType is the documents extraction's doc_type ("payslip", ...); "" before extraction.
	DocType string
	// Text is the transcribed text; "" when the document has no extraction yet.
	Text string
}

// DocumentReader reads one document in the caller's scope (documents.Service.Get adapted in main:
// doc_type and full_text come from the extraction JSON). A missing or invisible document is
// ErrDocumentNotFound.
type DocumentReader interface {
	Document(ctx context.Context, s scope.Scope, id uuid.UUID) (SourceDocument, error)
}

// Benefit is one non-cash benefit line of a payslip (geldwerter Vorteil).
type Benefit struct {
	Code   string          `json:"code,omitempty"`
	Label  string          `json:"label"`
	Amount decimal.Decimal `json:"amount"`
}

// PayslipData is what a Brutto/Netto-Abrechnung says. Optional amounts are nil when not printed.
type PayslipData struct {
	Employer      string
	Period        time.Time // first day of the month
	Currency      string
	Gross         decimal.Decimal // Gesamt-Brutto
	TaxGross      *decimal.Decimal
	Lohnsteuer    *decimal.Decimal
	Soli          *decimal.Decimal
	Kirchensteuer *decimal.Decimal
	KV            *decimal.Decimal
	PV            *decimal.Decimal
	RV            *decimal.Decimal
	AV            *decimal.Decimal
	Net           decimal.Decimal // Netto-Verdienst
	Payout        *decimal.Decimal
	TaxClass      int // 1..6, 0 = unknown
	Faktor        *decimal.Decimal
	BAV           *decimal.Decimal // Entgeltumwandlung, positive
	// BAVEmployer is the employer's own bAV contribution printed as a wage line («AG-Zuschuss bAV»,
	// «AG-Anteil Direktversicherung»; §1a Abs. 1a BetrAVG), positive; nil when none is printed.
	BAVEmployer *decimal.Decimal
	// OneOff is the month's sonstige Bezüge: the S row of the Steuer block when printed (bonus, RSU
	// vesting), else the sum of the Einmalbezug wage lines (Urlaubsgeld, Weihnachtsgeld, Bonus, Prämie).
	OneOff   *decimal.Decimal
	Benefits []Benefit
	// Kind says whether the payslip is the month's regular one, a correction replacing it, or a
	// separate Abrechnung of sonstige Bezüge adding to it.
	Kind PayslipKind
	// IssuedOn is the print date, nil when not printed.
	IssuedOn *time.Time
	// Equity is the geldwerter Vorteil of equity compensation (RSU vesting, ESPP) inside Gross: wages
	// that never reach the bank account, so the payout is far below the gross.
	Equity *decimal.Decimal
	// EquityKind classifies Equity (port.EquityRSU, port.EquityPurchase, "" unknown): an RSU vest is
	// taxed on the shares' full value, an ESPP purchase on the discount only.
	EquityKind string
	// EquitySold is the «Sell to Cover» credit of the Netto-Bezüge: what the shares
	// sold at vest to pay the tax brought. Only with Equity; nil when not printed.
	EquitySold *decimal.Decimal
	// EquityFree is the tax-free part of Equity (§3 Nr. 39 EStG, «Aktienfreibetrag», up to 2 000 € a
	// year): DATEV prints it as its own F line next to the taxed share benefit, and Equity holds both,
	// i.e. the full value at vest that is the shares' cost basis. Only with Equity; nil when not printed.
	EquityFree *decimal.Decimal
	// The cumulative (year-to-date) Steuer-Brutto and Lohnsteuer of the Verdienstbescheinigung block.
	YTDTaxGross   *decimal.Decimal
	YTDLohnsteuer *decimal.Decimal
	// VacationTaken is the vacation counter: days of leave taken so far in the year as printed
	// («Url.Tg.gen.», «Urlaub genommen»), nil when not printed. The tax module compares it with the
	// vacation days marked in the calendar (R134).
	VacationTaken *decimal.Decimal
}

// PayslipKind is the Abrechnungsart.
type PayslipKind string

const (
	PayslipRegular    PayslipKind = "regular"
	PayslipCorrection PayslipKind = "correction" // Korrektur-/Rückrechnung of a past month: replaces it
	PayslipSupplement PayslipKind = "supplement" // Sonderabrechnung of sonstige Bezüge: adds to the month
)

// Valid reports whether k is known.
func (k PayslipKind) Valid() bool {
	return k == PayslipRegular || k == PayslipCorrection || k == PayslipSupplement
}

// Payslip is a stored payslip.
type Payslip struct {
	PayslipData
	ID          uuid.UUID
	OwnerID     uuid.UUID
	HouseholdID uuid.UUID
	Visibility  scope.Visibility
	DocumentID  uuid.UUID
	Parser      Parser
	Provider    string
	Model       string
	CreatedAt   time.Time
	// Review lists why the values look implausible (codes, see checkPayslip); "" = plausible. A
	// payslip under review feeds no tax until the owner fixes or confirms it.
	Review string

	// Resolution against the other payslips the caller sees (resolvePayslips; not stored).
	Status      SlipStatus
	CanonicalID uuid.UUID // the payslip that counts for this month (itself when Status is canonical)
	Copies      int       // canonical only: duplicates and replaced payslips collapsed into it
	// Covered says a Lohnsteuerbescheinigung covers the month: the payslip backs it up but is not summed.
	Covered bool
}

// SlipStatus is a payslip's place among the payslips of its month.
type SlipStatus string

const (
	SlipCanonical SlipStatus = "canonical" // counts for its month
	SlipDuplicate SlipStatus = "duplicate" // same values as the canonical one (re-upload, English twin, mail import)
	SlipReplaced  SlipStatus = "replaced"  // a correction or a later payslip of the month replaces it
)

// CertificateData is what a Lohnsteuerbescheinigung says (line numbers in comments).
type CertificateData struct {
	Employer            string
	Year                int
	PeriodFrom          *time.Time      // 1. Dauer des Dienstverhältnisses
	PeriodTo            *time.Time      //
	Gross               decimal.Decimal // 3.
	Lohnsteuer          decimal.Decimal // 4.
	Soli                *decimal.Decimal
	Kirchensteuer       *decimal.Decimal // 6.
	KirchensteuerSpouse *decimal.Decimal // 7.
	WageReplacement     *decimal.Decimal // 15.
	KirchensteuerOneOff *decimal.Decimal // 13. KiSt von 9. und 10.
	// 14. KiSt des Ehegatten von 9. und 10.
	KirchensteuerOneOffSpouse *decimal.Decimal
	CommuteTaxFree            *decimal.Decimal // 17. steuerfrei (§3 Nr. 15, Jobticket)
	CommuteFlatTaxed          *decimal.Decimal // 18. pauschal 15 % (§40 Abs. 2 S. 2 Nr. 1)
	RVEmployer                *decimal.Decimal // 22a
	RVEmployerProf            *decimal.Decimal // 22b berufsständische Versorgung
	RVEmployee                *decimal.Decimal // 23a
	RVEmployeeProf            *decimal.Decimal // 23b
	KVEmployerFree            *decimal.Decimal // 24a steuerfreier AG-Zuschuss zur gesetzlichen KV
	PKVEmployerFree           *decimal.Decimal // 24b zur privaten KV
	PVEmployerFree            *decimal.Decimal // 24c zur gesetzlichen PV
	KVEmployee                *decimal.Decimal // 25.
	PVEmployee                *decimal.Decimal // 26.
	AVEmployee                *decimal.Decimal // 27.
	PKVReported               *decimal.Decimal // 28. private Kranken- und Pflege-Pflichtversicherung
	// EmployerTaxNo is the employer's Steuernummer from the address block ("" when not printed).
	EmployerTaxNo string
	// UnpaidPeriods is line 2 (Zeiträume ohne Anspruch auf Arbeitslohn) as printed, "" when none.
	UnpaidPeriods string
	// IssuedOn is the print date; Corrected marks a corrected (berichtigte) certificate.
	IssuedOn  *time.Time
	Corrected bool
}

// Certificate is a stored Lohnsteuerbescheinigung.
type Certificate struct {
	CertificateData
	ID          uuid.UUID
	OwnerID     uuid.UUID
	HouseholdID uuid.UUID
	Visibility  scope.Visibility
	DocumentID  uuid.UUID
	Parser      Parser
	Provider    string
	Model       string
	CreatedAt   time.Time
	Review      string // see Payslip.Review

	// Resolution against the caller's other certificates of the year (not stored).
	Status      SlipStatus // canonical, duplicate (same values) or replaced (a corrected one overlaps it)
	CanonicalID uuid.UUID
}

// Parser says how values were read.
type Parser string

const (
	// ParserDATEV is the German pack's layout parser (datevParser). The bare key predates the
	// namespaces and is never rewritten: the previous release branches on it (ADR 0007 §1).
	ParserDATEV Parser = "datev"
	ParserLLM   Parser = "llm" // Extractor fallback
	// ParserManual: the owner fixed or confirmed the values; parsers never overwrite them.
	ParserManual Parser = "manual"
)

// Notice is a "new payslip in DATEV Arbeitnehmer online" mail waiting for its PDF.
type Notice struct {
	ID         uuid.UUID
	EmailID    uuid.UUID
	ReceivedAt time.Time
	Status     string // open | done | dismissed
}

// ListScope narrows lists to own, shared or all visible rows.
type ListScope string

const (
	ListMine      ListScope = "mine"
	ListHousehold ListScope = "household"
	ListAll       ListScope = "all"
)

// Valid reports whether s is known.
func (s ListScope) Valid() bool { return s == ListMine || s == ListHousehold || s == ListAll }

// Errors.
var (
	ErrDocumentNotFound = errors.New("payroll: document not found")
	ErrNotOwner         = errors.New("payroll: only the document's owner can read it as a payslip")
	ErrNotPayroll       = errors.New("payroll: not a payslip or Lohnsteuerbescheinigung")
	ErrUnparsed         = errors.New("payroll: required values not found")
	ErrNotFound         = errors.New("payroll: not found")
	ErrInvalid          = errors.New("payroll: invalid input")
)
