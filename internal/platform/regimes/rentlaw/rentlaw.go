// Package rentlaw is the rent regime of the rent register (ADR 0004 §5, rent.Law): the checks of a
// landlord's increase request and of the start rent, the outlook of the next increase, the reading
// and the check of a service-charge statement, the letters to the landlord in the country's legal
// language, the household to-dos' texts and when a deposit is due back. The German law (§§556d ff.,
// 557a, 557b, 558 ff. BGB, the Berlin Verordnungen, BetrKV, HeizkostenV, §548 BGB) is
// packs/de/regimes/rent.
//
// The register's values below are the stored vocabulary: the rent, step and request kinds are the
// German law's legacy keys ('558', '557a', 'staffel', ...; ADR 0002 §3), the cost categories the
// BetrKV's; another country's law adds namespaced keys. Without a law the register keeps
// tenancies, the rent history, requests and statements, matches the rent series and proposes
// tenancies and steps; it reports no issue, no statutory deadline and no letter.
package rentlaw

import (
	"errors"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// ErrInvalid is a letter or a check asked for what the facts do not allow (the register answers
// invalid input).
var ErrInvalid = errors.New("rent: invalid input")

// Law is a country's rent law.
type Law interface {
	// Language is the language of the letters to the landlord.
	Language() string
	// DefaultCity is the city attribute a new tenancy gets in a household of region (the German
	// law: CityBerlin in DE-BE, where the Berlin Verordnungen apply; CityOther elsewhere).
	DefaultCity(region string) string
	// ClassifyLine returns the category of a statement's cost line (CatUnknown when none).
	ClassifyLine(label string) string
	// ParseCostLines reads the cost lines of a statement's text.
	ParseCostLines(text string) []CostLine
	// DetectHeating reads how heating was billed (HeatConsumption, HeatFlat, HeatUnknown) and
	// whether the meters are remotely readable (Yes, No, Unknown).
	DetectHeating(text string) (mode, remote string)
	// CheckRequest checks a request against the tenancy l (its history in l.Steps).
	CheckRequest(l Lease, r Request) RequestCheck
	// ReplyDeadline is the last day to answer a request received on received; false: none.
	ReplyDeadline(received time.Time) (time.Time, bool)
	// CheckStart checks the start rent of l (a rent cap at the start of a tenancy).
	CheckStart(l Lease, today time.Time) MPBCheck
	// Outlook is what the history says about the next increase.
	Outlook(l Lease, today time.Time) Outlook
	// CheckStatement checks st for a flat in city with area (the statement's own area wins).
	CheckStatement(st Statement, city string, area *decimal.Decimal) StatementCheck
	// RequestLetter, RuegeLetter and ObjectionLetter are the letters to the landlord: an answer to
	// a request, the complaint about the start rent, the objection to a statement.
	RequestLetter(kind string, l Lease, r Request, c RequestCheck, today time.Time, locale string) (Letter, error)
	RuegeLetter(l Lease, c MPBCheck, today time.Time, locale string) (Letter, error)
	ObjectionLetter(l Lease, st Statement, c StatementCheck, today time.Time, locale string) (Letter, error)
	// ReplyTask, StartRentTask, HeatTask and StepTask are the to-dos' title and notes in locale:
	// answer a request, complain about the start rent, deduct from a statement, name why the rent
	// the bank shows went up from old.
	ReplyTask(l Lease, r Request, c RequestCheck, locale string) (title, notes string)
	StartRentTask(l Lease, c MPBCheck, locale string) (title, notes string)
	HeatTask(st Statement, c StatementCheck, locale string) (title, notes string)
	StepTask(l Lease, s Step, old decimal.Decimal, locale string) (title, notes string)
	// DepositDue is when a deposit should be back after the flat was handed back on moveOut, by
	// the household's deadline rules.
	DepositDue(rules region.DeadlineRules, moveOut time.Time) time.Time
}

// Lease statuses.
const (
	LeaseProposed  = "proposed"
	LeaseActive    = "active"
	LeaseEnded     = "ended"
	LeaseDismissed = "dismissed"
)

// Cities (the Verordnungen of §§556d, 558 Abs. 3 are Berlin's here; elsewhere the federal default).
const (
	CityBerlin = "berlin"
	CityOther  = "other"
)

// Rent kinds of a tenancy.
const (
	KindStandard = "standard" // increases by §558 (Mietspiegel)
	KindIndex    = "index"    // Indexmiete §557b
	KindStaffel  = "staffel"  // Staffelmiete §557a
)

// Step kinds: why the net rent changed.
const (
	StepStart     = "start"
	Step558       = "558"  // agreed to a Mieterhöhungsverlangen
	Step557a      = "557a" // a Staffel
	Step557b      = "557b" // an index adjustment
	Step559       = "559"  // Modernisierungsumlage (outside the Kappungsgrenze)
	Step560       = "560"  // Betriebskosten advance changed (the net rent stays)
	StepAgreement = "agreement"
	StepOther     = "other"
	StepUnknown   = "unknown"
)

// StepKinds are the step kinds the register stores.
var StepKinds = []string{StepStart, Step558, Step557a, Step557b, Step559, Step560, StepAgreement, StepOther, StepUnknown}

// Step statuses.
const (
	StepProposed  = "proposed"
	StepConfirmed = "confirmed"
	StepDismissed = "dismissed"
)

// Request kinds and decisions.
const (
	Req558  = "558"
	Req557b = "557b"

	DecisionOpen     = "open"
	DecisionAgreed   = "agreed"
	DecisionPartial  = "partial"
	DecisionRejected = "rejected"
)

// Heating modes and tri-state facts of a statement.
const (
	HeatUnknown     = "unknown"
	HeatConsumption = "consumption"
	HeatFlat        = "flat"

	Unknown = "unknown"
	Yes     = "yes"
	No      = "no"
)

// Sources.
const (
	SourceManual   = "manual"
	SourceContract = "contract"
	SourceBookings = "bookings"
	SourceBank     = "bank"
	SourceRequest  = "request"
	SourceDocument = "document"
)

// Mietspiegel holds the values the person read from the Mietspiegel (€/m² net cold per month).
type Mietspiegel struct {
	Edition, Field         string
	Lower, Mid, Upper, Own *decimal.Decimal
}

// Ref is the local comparative rent per m² the checks use: the person's own placement, else the
// field's mean. src says which ("own", "mid", "").
func (m Mietspiegel) Ref() (*decimal.Decimal, string) {
	switch {
	case m.Own != nil:
		return m.Own, "own"
	case m.Mid != nil:
		return m.Mid, "mid"
	}
	return nil, ""
}

// Lease is one tenancy.
type Lease struct {
	ID              uuid.UUID
	OwnerID         uuid.UUID
	Visibility      scope.Visibility
	Status          string
	Title           string
	Landlord        string
	LandlordAddress string
	LandlordIBAN    string
	TenantNames     string
	PropertyAddress string
	ContractID      *uuid.UUID
	DocumentID      *uuid.UUID
	City            string
	StartOn, EndOn  *time.Time
	AreaM2          *decimal.Decimal
	RentKind        string
	PrepayOperating *decimal.Decimal
	PrepayHeating   *decimal.Decimal
	MS              Mietspiegel
	StartRef        *decimal.Decimal
	PrevRent        *decimal.Decimal
	NewBuild        bool
	Modernised      bool
	IndexBaseMonth  *time.Time
	IndexBaseValue  *decimal.Decimal
	Source          string
	SourceKey       string
	Note            string
	CreatedAt       time.Time
	UpdatedAt       time.Time
	// Edited: a person changed the tenancy's fields (UpdateLease), not only its status.
	Edited bool

	Steps    []Step
	Requests []Request
}

// Step is one entry of the rent history.
type Step struct {
	ID         uuid.UUID
	OwnerID    uuid.UUID
	Visibility scope.Visibility
	LeaseID    uuid.UUID
	From       time.Time
	Net        *decimal.Decimal
	Gross      *decimal.Decimal
	Kind       string
	Status     string
	Source     string
	SourceKey  string
	Note       string
}

// Request is a landlord's Mieterhöhungsverlangen (§558) or index declaration (§557b).
type Request struct {
	ID            uuid.UUID
	OwnerID       uuid.UUID
	Visibility    scope.Visibility
	LeaseID       uuid.UUID
	Kind          string
	ReceivedOn    time.Time
	LetterDate    *time.Time
	RequestedRent decimal.Decimal
	RequestedFrom *time.Time
	Basis         string
	LandlordRef   *decimal.Decimal
	IndexOld      *decimal.Decimal
	IndexNew      *decimal.Decimal
	Decision      string
	DecidedOn     *time.Time
	AgreedRent    *decimal.Decimal
	Note          string
	CreatedAt     time.Time
}

// CostLine is one cost of a statement: the tenant's share in EUR.
type CostLine struct {
	Cat    string          `json:"cat"`
	Label  string          `json:"label"`
	Amount decimal.Decimal `json:"amount"`
}

// Statement is a Betriebs-/Heizkostenabrechnung.
type Statement struct {
	ID             uuid.UUID
	OwnerID        uuid.UUID
	Visibility     scope.Visibility
	LeaseID        *uuid.UUID
	DocumentID     *uuid.UUID
	Source         string
	Title          string
	PeriodFrom     *time.Time
	PeriodTo       *time.Time
	ReceivedOn     *time.Time
	AreaM2         *decimal.Decimal
	Lines          []CostLine
	LinesManual    bool
	HeatingMode    string
	HeatingManual  bool
	RemoteReadable string
	MonthlyInfo    string
	Balance        *decimal.Decimal
	Advances       *decimal.Decimal
	Dismissed      bool
	CreatedAt      time.Time
}

// Issue codes of a check (the UI and the letters explain them).
const (
	IssueExcludedIndex   = "excluded_index"    // §557b Abs. 2 Satz 3: no §558 increase on an index rent
	IssueExcludedStaffel = "excluded_staffel"  // §557a Abs. 2 Satz 2: no §558 increase during a Staffel
	IssueSperrfrist      = "sperrfrist"        // asked within a year of the last increase: void
	IssueEarlyAfterStart = "early_after_start" // asked within the tenancy's first year: void as well
	IssueWait15          = "wait_15"           // the rent was not unchanged 15 months on the asked day
	IssueEarlyEffective  = "early_effective"   // asked for a day before the third month after the Zugang
	IssueOverCap         = "over_cap"          // Kappungsgrenze
	IssueOverRef         = "over_ref"          // above the comparative rent the person placed / the mean
	IssueOverUpper       = "over_upper"        // above the Mietspiegel field's upper value
	IssueNoArea          = "no_area"           // the comparison needs the flat's size
	IssueNoRef           = "no_ref"            // no Mietspiegel values entered
	IssueNoHistory       = "no_history"        // the current net rent is unknown
	IssueNotIndex        = "not_index"         // an index declaration on a tenancy without Indexmiete
	IssueIndexTooSoon    = "index_too_soon"    // §557b Abs. 2: less than a year since the last change
	IssueOverIndex       = "over_index"        // more than the index change allows
	IssueNoIndex         = "no_index"          // the index values are missing
	IssueStaffelGap      = "staffel_gap"       // §557a Abs. 2 Satz 1: a Staffel shorter than a year
	IssueMPBOver         = "mpb_over"          // §556d: the start rent exceeds the cap
	IssueRuegeLate       = "ruege_late"        // more than 30 months since the start
)

// RequestCheck is the verdict on one request.
type RequestCheck struct {
	Kind      string
	Current   *decimal.Decimal
	Requested decimal.Decimal
	// Increase and IncreasePct compare with the current rent (nil without one).
	Increase    *decimal.Decimal
	IncreasePct *decimal.Decimal
	// ReplyBy is the end of the Zustimmungsfrist (§558b Abs. 2: end of the second calendar month
	// after the Zugang), also the last day of the §561 notice; SueBy the end of the landlord's
	// three further months. For an index declaration there is nothing to agree to.
	ReplyBy *time.Time
	SueBy   *time.Time
	// OwedFrom is the first day the new rent may be owed.
	OwedFrom   time.Time
	LastChange *time.Time
	// The Kappungsgrenze: the rate, the rent three years before OwedFrom and the cap.
	CapPct      decimal.Decimal
	CapReduced  bool
	CapBase     *decimal.Decimal
	CapBaseDate time.Time
	CapLimit    *decimal.Decimal
	// The comparison with the Mietspiegel values.
	RequestedPerM2 *decimal.Decimal
	RefPerM2       *decimal.Decimal
	RefSource      string
	RefLimit       *decimal.Decimal
	UpperLimit     *decimal.Decimal
	// IndexLimit is the rent the index change allows (§557b).
	IndexLimit *decimal.Decimal
	// Allowed is the most the tenant has to accept on these figures; Void says the request is
	// ineffective as a whole (excluded or within the Sperrfrist).
	Allowed decimal.Decimal
	Void    bool
	Issues  []string
}

// Has reports whether the check found issue.
func (c RequestCheck) Has(issue string) bool { return slices.Contains(c.Issues, issue) }

// MPBCheck is the §556d hint at the start of the tenancy.
type MPBCheck struct {
	// Applies: a Verordnung covered the start and no §556f exception was entered.
	Applies bool
	// Reason when it does not apply: not_berlin, outside, new_build, modernised, no_start; empty
	// with Applies false: the household's country has no rent law (no check at all).
	Reason    string
	StartRent *decimal.Decimal
	// Limit = max(comparative rent × m² × 1.10, the previous tenant's rent); nil without figures.
	Limit    *decimal.Decimal
	RefLimit *decimal.Decimal
	Over     bool
	Excess   *decimal.Decimal
	RuegeBy  *time.Time // the last day of the 30 months after the start: a Rüge reaching the landlord by then recovers from the start
	Issues   []string
}

// Outlook is what the history says about the next increase.
type Outlook struct {
	Current *decimal.Decimal
	// Standard tenancies: the earliest day a §558 request may arrive and the earliest day a new
	// rent can be owed (a request arriving today), and the most it could then be (Kappungsgrenze).
	EarliestRequest   *time.Time
	EarliestEffective *time.Time
	CapLimit          *decimal.Decimal
	CapPct            decimal.Decimal
	RefLimit          *decimal.Decimal
	// Staffel tenancies: the next Staffel and any gap below a year.
	NextStaffel *Step
	Issues      []string
	// PerM2 is the current net rent per m².
	PerM2 *decimal.Decimal
}

// Plausibility flags of a category.
const (
	FlagHigh       = "high"        // above the upper value of the range (or 1.5 × the mean)
	FlagAboveAvg   = "above_avg"   // above the mean
	FlagNotAllowed = "not_allowed" // §1 Abs. 2 BetrKV
	FlagCableAfter = "cable_after" // cable TV fees for a period after 30.06.2024
)

// CatCheck is one category of a statement against the benchmark.
type CatCheck struct {
	Cat    string
	Amount decimal.Decimal
	// PerM2Month is the amount per m² and month (nil without the area).
	PerM2Month *decimal.Decimal
	Mean       *decimal.Decimal
	Upper      *decimal.Decimal
	Flag       string
}

// StatementCheck is the verdict on one statement.
type StatementCheck struct {
	Months       int
	Area         *decimal.Decimal
	Benchmark    string
	Cats         []CatCheck
	Total        decimal.Decimal
	ColdPerM2    *decimal.Decimal
	WarmPerM2    *decimal.Decimal
	HeatingTotal decimal.Decimal
	// HeatCutPct and HeatCut: what §12 Abs. 1 HeizkostenV lets the tenant deduct (0 = nothing).
	HeatCutPct decimal.Decimal
	HeatCut    decimal.Decimal
	// HeatCutMaybe: the 3 % cut applies only when the meters were installed from 01.12.2021 on.
	HeatCutMaybe bool
	// NotAllowed sums the costs that are never Betriebskosten.
	NotAllowed decimal.Decimal
	// ObjectionBy is the end of the §556 Abs. 3 Satz 5 window (Zugang + 12 months).
	ObjectionBy *time.Time
	Flags       []string
}

// HasFlag reports whether any category carries flag.
func (c StatementCheck) HasFlag(flag string) bool { return slices.Contains(c.Flags, flag) }

// Cost categories of a statement (the BetrKV's and the HeizkostenV's, the stored vocabulary).
const (
	CatGrundsteuer    = "grundsteuer"
	CatWasser         = "wasser"
	CatEntwaesserung  = "entwaesserung"
	CatAufzug         = "aufzug"
	CatStrasse        = "strassenreinigung"
	CatMuell          = "muell"
	CatHauswart       = "hauswart"
	CatReinigung      = "reinigung"
	CatWinterdienst   = "winterdienst"
	CatGarten         = "garten"
	CatBeleuchtung    = "beleuchtung"
	CatSchornstein    = "schornstein"
	CatVersicherung   = "versicherung"
	CatAntenne        = "antenne"
	CatWaesche        = "waesche"
	CatSonstige       = "sonstige"
	CatHeizung        = "heizung"
	CatWarmwasser     = "warmwasser"
	CatHeizSonstige   = "heiz_sonstige"
	CatVerwaltung     = "verwaltung"
	CatInstandhaltung = "instandhaltung"
	CatUnknown        = "unknown"
)

// Categories lists every category in display order.
var Categories = []string{CatGrundsteuer, CatWasser, CatEntwaesserung, CatAufzug, CatStrasse, CatMuell, CatHauswart,
	CatReinigung, CatWinterdienst, CatGarten, CatBeleuchtung, CatSchornstein, CatVersicherung, CatAntenne, CatWaesche,
	CatSonstige, CatHeizung, CatWarmwasser, CatHeizSonstige, CatVerwaltung, CatInstandhaltung, CatUnknown}

// Letter kinds.
const (
	LetterReject    = "reject"    // Zustimmung verweigert (§558)
	LetterPartial   = "partial"   // Zustimmung teilweise
	LetterAgree     = "agree"     // Zustimmung
	LetterIndex     = "index"     // Widerspruch gegen eine Indexmieterhöhung
	LetterRuege     = "ruege"     // §556g Abs. 2 Rüge + Auskunft
	LetterObjection = "objection" // Einwendungen gegen die Betriebskostenabrechnung
)

// Letter is the text to copy.
type Letter struct {
	Kind        string
	Subject     string
	Body        string
	Explanation string
	// Lang is the letter's language (the law's legal language; the explanation is in the reader's).
	Lang string
}
