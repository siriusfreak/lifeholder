package tax

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	taxport "github.com/siriusfreak/lifeholder/internal/tax/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Subject kinds of this module's records (events, citations, evidence links).
const (
	SubjectYear    = "tax_year"
	SubjectItem    = "tax_item"
	SubjectFinding = "tax_finding"
)

// Errors returned by the use cases.
var (
	ErrNotFound    = taxport.ErrNotFound
	ErrInvalid     = taxport.ErrInvalid
	ErrUnsupported = taxport.ErrUnsupported
	ErrForbidden   = taxport.ErrForbidden
	ErrNotAMember  = taxport.ErrNotAMember
	// ErrNoUnit: the household's logins have no persons yet, so a new year has no tax unit to be
	// written with (identity fills them at its start, before tax; ADR 0006 §4).
	ErrNoUnit = fmt.Errorf("%w: the household's persons are not filled yet, so a tax year has no unit", ErrUnsupported)
)

// YearStatus is where a return stands.
type YearStatus string

const (
	StatusOpen     YearStatus = "open"
	StatusFiled    YearStatus = "filed"
	StatusAssessed YearStatus = "assessed"
	StatusFinal    YearStatus = "final"
)

// Valid reports whether s is known.
func (s YearStatus) Valid() bool {
	return s == StatusOpen || s == StatusFiled || s == StatusAssessed || s == StatusFinal
}

// AssessmentChoice is what the household intends to file ("auto" = whichever is cheaper).
type AssessmentChoice string

const (
	ChoiceAuto     AssessmentChoice = "auto"
	ChoiceJoint    AssessmentChoice = "joint"
	ChoiceSeparate AssessmentChoice = "separate"
)

// Valid reports whether c is known.
func (c AssessmentChoice) Valid() bool {
	return c == ChoiceAuto || c == ChoiceJoint || c == ChoiceSeparate
}

// Year is a household tax year (tax_years row; shared with the household).
type Year struct {
	ID          uuid.UUID
	OwnerID     uuid.UUID
	HouseholdID uuid.UUID
	Visibility  scope.Visibility
	Year        int
	Status      YearStatus
	Assessment  AssessmentChoice
	WithAdvisor bool
	EvaluatedAt *time.Time
	Announced   []string // deadline kinds already published as tax.deadline_upcoming
	CreatedAt   time.Time
	UpdatedAt   time.Time
	// Jurisdiction is the tax system of the year ("DE"; "" = not stored yet). Settings are the
	// system's settings besides the assessment and advisor columns (a JSON object, deSettings).
	// ParamsVersion and ParamsState are what its last evaluation used ("" = none since they exist).
	Jurisdiction  string
	Settings      json.RawMessage
	ParamsVersion string
	ParamsState   string
}

// Role of a person in the household return.
type Role string

const (
	RoleOwner  Role = "owner"
	RoleSpouse Role = "spouse"
)

// TaxClasses are the Steuerklassen (IV_F = IV with Faktor).
var TaxClasses = []string{"I", "II", "III", "IV", "IV_F", "V", "VI"}

// States are the Bundesland codes (they set the church-tax rate).
var States = []string{"BW", "BY", "BE", "BB", "HB", "HH", "HE", "MV", "NI", "NW", "RP", "SL", "SN", "ST", "SH", "TH"}

// Church is a church-tax membership.
type Church string

const (
	ChurchNone  Church = "none"
	ChurchEv    Church = "ev"
	ChurchRk    Church = "rk"
	ChurchOther Church = "other"
)

// Valid reports whether c is known.
func (c Church) Valid() bool {
	return c == ChurchNone || c == ChurchEv || c == ChurchRk || c == ChurchOther
}

// Person is one spouse's settings for a year. Stored settings win; without a row the person is
// derived from the household member list with defaults.
type Person struct {
	ID          uuid.UUID // uuid.Nil = not stored yet
	UserID      uuid.UUID
	Role        Role
	DisplayName string
	TaxClass    string // "" unknown
	Church      Church
	State       string // "" unknown
	CommuteKm   decimal.Decimal
	// CommuteMode is how the commute is claimed (R010): CommuteAuto or CommutePauschale.
	CommuteMode CommuteMode
	Employed    bool
	UpdatedAt   *time.Time
}

// CommuteMode is a person's choice for the commute of a year (R010).
type CommuteMode string

const (
	// CommuteAuto: the year's actual public-transport pass costs replace the Entfernungspauschale
	// when higher (§9 Abs. 2 S. 2 EStG).
	CommuteAuto CommuteMode = "auto"
	// CommutePauschale: only the Entfernungspauschale (office days × km); pass costs are never
	// claimed (the person declines them, e.g. a pass bought for private use).
	CommutePauschale CommuteMode = "pauschale"
)

// Valid reports whether m is a known mode.
func (m CommuteMode) Valid() bool { return m == CommuteAuto || m == CommutePauschale }

// PersonPatch changes a person's settings; nil fields stay.
type PersonPatch struct {
	TaxClass    *string
	Church      *Church
	State       *string
	CommuteKm   *decimal.Decimal
	CommuteMode *CommuteMode
	Employed    *bool
}

// Category is a tax item category; its Anlage follows from it.
type Category string

const (
	CatArbeitsmittel Category = "wk.arbeitsmittel"
	CatFortbildung   Category = "wk.fortbildung"
	CatGewerkschaft  Category = "wk.gewerkschaft"
	CatWKOther       Category = "wk.other"
	CatSpende        Category = "sa.spende"
	CatRuerup        Category = "vors.ruerup"
	CatVersicherung  Category = "vors.versicherung" // Kz 502: Haftpflicht, Unfall, Kfz-HP part, Risiko-LV
	CatPKVBasis      Category = "vors.pkv_basis"
	CatPPVBasis      Category = "vors.ppv_basis"
	CatGKVBasisSelf  Category = "vors.gkv_basis_self" // voluntary GKV/PV paid directly, not on the LStB
	CatKVRefund      Category = "vors.kv_refund"      // Beitragsrückerstattung: reduces Basis in the year received
	CatKVZusatz      Category = "vors.kv_zusatz"
	CatPflegeZusatz  Category = "vors.pflege_zusatz"
	CatBU            Category = "vors.bu"
	CatKapitalLVAlt  Category = "vors.kapital_lv_alt" // pre-2005 capital policies: 88 % counts
	CatRenteAlt      Category = "vors.rente_alt"
	CatHaushaltsnah  Category = "35a.haushaltsnah"
	CatHandwerker    Category = "35a.handwerker"
	CatMinijob       Category = "35a.minijob"
)

// Categories in display order.
var Categories = []Category{CatArbeitsmittel, CatFortbildung, CatGewerkschaft, CatWKOther, CatSpende,
	CatRuerup, CatVersicherung, CatPKVBasis, CatPPVBasis, CatGKVBasisSelf, CatKVRefund, CatKVZusatz, CatPflegeZusatz,
	CatBU, CatKapitalLVAlt, CatRenteAlt, CatHaushaltsnah, CatHandwerker, CatMinijob}

// Valid reports whether c is known.
func (c Category) Valid() bool {
	for _, k := range Categories {
		if k == c {
			return true
		}
	}
	return false
}

// Is35a reports whether the category is a §35a credit (labour share counts).
func (c Category) Is35a() bool {
	return c == CatHaushaltsnah || c == CatHandwerker || c == CatMinijob
}

// PerPerson reports whether the category belongs to one person (Anlage N, Vorsorge) rather than
// the household.
func (c Category) PerPerson() bool {
	switch c {
	case CatArbeitsmittel, CatFortbildung, CatGewerkschaft, CatWKOther:
		return true
	}
	return c.IsVorsorge()
}

// IsVorsorge reports a Vorsorgeaufwand category (Anlage Vorsorgeaufwand).
func (c Category) IsVorsorge() bool { return strings.HasPrefix(string(c), "vors.") }

// ItemStatus is the review state of an item: rules suggest, people confirm.
type ItemStatus string

const (
	ItemSuggested ItemStatus = "suggested"
	ItemConfirmed ItemStatus = "confirmed"
	ItemRejected  ItemStatus = "rejected"
)

// Valid reports whether s is known.
func (s ItemStatus) Valid() bool {
	return s == ItemSuggested || s == ItemConfirmed || s == ItemRejected
}

// Item is a deductible position (tax_items row) with its evidence.
type Item struct {
	ID              uuid.UUID
	OwnerID         uuid.UUID
	HouseholdID     uuid.UUID
	Visibility      scope.Visibility
	YearID          uuid.UUID
	PersonUserID    *uuid.UUID
	Category        Category
	Description     string
	Amount          decimal.Decimal
	DeductibleShare decimal.Decimal
	LabourAmount    *decimal.Decimal
	PaidOn          *time.Time
	Status          ItemStatus
	Origin          string // "manual" or "rule:R013"
	OriginKey       string
	// Register links: the purchase line, AfA asset or insurance the item came from (nil = none).
	PurchaseLineID *uuid.UUID
	AssetID        *uuid.UUID
	InsuranceID    *uuid.UUID
	Kz             string // Kennzahl, read with the form of the category ("" = none)
	Adjustment     bool   // a correction that may be negative
	// DedupeKey is the payment behind the item ("transaction:<uuid>[#<line>]"): one payment counts
	// once per category family (I7).
	DedupeKey string
	Evidence  []EvidenceLink
	CreatedAt time.Time
	UpdatedAt time.Time
}

// Deductible is the amount that counts: the labour share for §35a, otherwise amount × share.
func (it Item) Deductible() decimal.Decimal {
	if it.Category.Is35a() {
		if it.LabourAmount == nil {
			return decimal.Zero
		}
		return *it.LabourAmount
	}
	return it.Amount.Mul(it.DeductibleShare).Round(2)
}

// EvidenceLink is one evidence_links row from a tax item.
type EvidenceLink struct {
	ID      uuid.UUID
	OwnerID uuid.UUID // who linked it (the record's owner for register evidence)
	Kind    string
	ToID    uuid.UUID
	Role    string
	// Resolved by the refs registry for the API: Title/URL when the caller may see the record;
	// Hidden when a resolver exists and the record is not visible (a spouse's private receipt).
	Title     string
	URL       string
	Hidden    bool
	OwnerName string
}

// NewItem is a manual item.
type NewItem struct {
	PersonUserID    *uuid.UUID
	Category        Category
	Description     string
	Amount          decimal.Decimal
	DeductibleShare *decimal.Decimal
	LabourAmount    *decimal.Decimal
	PaidOn          *time.Time
	Visibility      scope.Visibility
}

// ItemPatch changes an item; nil fields stay.
type ItemPatch struct {
	Status          *ItemStatus
	Description     *string
	Amount          *decimal.Decimal
	DeductibleShare *decimal.Decimal
	LabourAmount    *decimal.Decimal
	Visibility      *scope.Visibility
}

// Severity of a finding, shown as the chip colour.
type Severity string

const (
	SevInfo   Severity = "info"
	SevHint   Severity = "hint"   // optimisation
	SevWarn   Severity = "warn"   // missing evidence, likely mistake
	SevAction Severity = "action" // deadline or obligation
)

// FindingStatus is the user's view of a finding.
type FindingStatus string

const (
	FindingOpen      FindingStatus = "open"
	FindingDismissed FindingStatus = "dismissed"
	FindingResolved  FindingStatus = "resolved" // the rule no longer produces it
)

// Citation backs a finding: a law, a year parameter, or an evidence record.
type Citation struct {
	Kind  string `json:"kind"` // law | param | evidence
	Label string `json:"label"`
	URL   string `json:"url,omitempty"`
	Ref   string `json:"ref,omitempty"` // evidence: "<kind>:<uuid>"
	// Verified is false for parameters still marked "to verify".
	Verified *bool `json:"verified,omitempty"`
}

// Finding is a rule result (tax_findings row).
type Finding struct {
	ID           uuid.UUID
	OwnerID      uuid.UUID
	Visibility   scope.Visibility
	YearID       uuid.UUID
	RuleID       string
	RuleVersion  string
	Key          string
	Variant      string
	Severity     Severity
	Form         Form
	PersonUserID *uuid.UUID
	Effect       *decimal.Decimal
	Deadline     *time.Time
	Params       map[string]string
	Citations    []Citation
	Status       FindingStatus
	FirstSeenAt  time.Time
	LastSeenAt   time.Time
}

// Mine reports whether f is the viewer's own finding (is_mine): a private finding is its owner's
// (RLS shows it to no one else); a household finding is about the viewer (person_user_id) or about
// the household as a whole (no person: the household's, not the partner's, as the tax deadlines).
// The stored owner of a household finding is only whichever spouse's evaluation inserted it first,
// so it does not decide.
func (f Finding) Mine(viewer uuid.UUID) bool {
	if f.Visibility != scope.Household {
		return f.OwnerID == viewer
	}
	return f.PersonUserID == nil || *f.PersonUserID == viewer
}

// Form is an Anlage of the income tax return.
type Form string

const (
	FormMain         Form = "main" // Hauptvordruck / Mantelbogen ESt 1 A
	FormN            Form = "N"
	FormKAP          Form = "KAP"
	FormKAPINV       Form = "KAP-INV"
	FormVorsorge     Form = "Vorsorgeaufwand"
	FormSonder       Form = "Sonderausgaben"
	FormHaushaltsnah Form = "Haushaltsnahe"
	FormAV           Form = "AV" // Anlage AV (Riester): info findings only
)

// Forms in display order.
var Forms = []Form{FormMain, FormN, FormKAP, FormKAPINV, FormVorsorge, FormSonder, FormHaushaltsnah, FormAV}
