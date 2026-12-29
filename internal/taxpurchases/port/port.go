// Package port is what other modules may import from taxpurchases (§9.7, ARCH §4.3): the purchase
// register (ARCHITECTURE.md §9.70–9.72) — purchases grouped from the caller's mail, documents and
// bookings, their lines with the classification and the person's decision, the merchant
// preferences and the assets of depreciated lines — and the Store the tax core reads and writes
// them through. RLS decides what the caller sees. The core keeps the grouping, the classification,
// the deductible amounts, the rules and the items.
package port

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	taxport "github.com/siriusfreak/lifeholder/internal/tax/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// FXSourceECB marks an amount converted at the ECB fixing of its day (§9.72).
const FXSourceECB = "ecb"

// ClassVersion is the classification version a reset line waits for.
const ClassVersion = 1

// Store is the SQL of the register; every statement runs in the caller's scope. A missing row is
// taxport.ErrNotFound.
type Store interface {
	// LockOwnerPurchases serialises the register refreshes of one owner (neighbouring year windows
	// overlap, so two year jobs could merge the same purchase).
	LockOwnerPurchases(ctx context.Context, tx pgx.Tx, owner uuid.UUID) error
	// InsertPurchase stores a new purchase owned by the caller.
	InsertPurchase(ctx context.Context, tx pgx.Tx, s scope.Scope, p Purchase) (uuid.UUID, error)
	// UpdatePurchase rewrites what the refresh derives for one of the caller's purchases.
	UpdatePurchase(ctx context.Context, tx pgx.Tx, p Purchase) error
	// SetPurchaseFX stores a manual or looked-up EUR amount of the caller's purchase.
	SetPurchaseFX(ctx context.Context, tx pgx.Tx, id uuid.UUID, eur decimal.Decimal, source string) error
	// DeletePurchase removes one of the caller's purchases with its members and lines (cascade); an
	// item made from a line keeps standing (purchase_line_id is set NULL).
	DeletePurchase(ctx context.Context, tx pgx.Tx, id uuid.UUID) error
	GetPurchase(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (Purchase, error)
	// ListPurchases returns visible purchases, newest payment first.
	ListPurchases(ctx context.Context, tx pgx.Tx, q PurchaseQuery) ([]Purchase, error)
	ListPurchaseMembers(ctx context.Context, tx pgx.Tx, purchaseIDs []uuid.UUID) ([]PurchaseMember, error)
	// PurchasesBySubject maps the caller's own member records to their purchase ("<kind>:<uuid>" →
	// purchase id): the refresh merges a new group into the purchase a member already belongs to.
	PurchasesBySubject(ctx context.Context, tx pgx.Tx, keys []taxport.EvidenceKey) (map[taxport.EvidenceKey]uuid.UUID, error)
	// ReplacePurchaseMembers makes the caller's purchase have exactly these members. A record that
	// belonged to another purchase of the caller moves here.
	ReplacePurchaseMembers(ctx context.Context, tx pgx.Tx, s scope.Scope, purchaseID uuid.UUID, ms []PurchaseMember) error
	// SetPurchaseVisibility moves the caller's purchase, its members and lines to v (derived rows,
	// §9.1/§9.11). Items made from the lines keep theirs: an accepted household item stays (I2).
	SetPurchaseVisibility(ctx context.Context, tx pgx.Tx, id uuid.UUID, v scope.Visibility) error
	ListPurchaseLines(ctx context.Context, tx pgx.Tx, purchaseIDs []uuid.UUID) ([]PurchaseLine, error)
	GetPurchaseLine(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (PurchaseLine, error)
	// UnclassifiedLines returns up to limit of the caller's own lines waiting for classification
	// (below version, or still unclassified), of purchases in years (nil = every year).
	UnclassifiedLines(ctx context.Context, tx pgx.Tx, version, limit int, years []int) ([]PurchaseLine, error)
	// UpsertPurchaseLine writes what the refresh derives for a line of the caller's purchase; the
	// classification and decision of an existing line stay. A changed text (text_hash) resets the
	// classification of an undecided line, which then waits for the classifier again.
	UpsertPurchaseLine(ctx context.Context, tx pgx.Tx, s scope.Scope, l PurchaseLine) (uuid.UUID, error)
	// DeletePurchaseLinesFrom removes the caller's lines of a purchase whose number is not in keep
	// (the source now has fewer items). An accepted line stays with its item: the decision is never
	// dropped by a refresh.
	DeletePurchaseLinesFrom(ctx context.Context, tx pgx.Tx, purchaseID uuid.UUID, keep []int) error
	// SetLineClass stores a classification. A machine classifier never overwrites a user's.
	SetLineClass(ctx context.Context, tx pgx.Tx, id uuid.UUID, c LineClass) (bool, error)
	// SetLineVerdict stores a person's decision on a visible line (the owner's, or a household one).
	SetLineVerdict(ctx context.Context, tx pgx.Tx, id uuid.UUID, by uuid.UUID, at time.Time, v LineVerdict) error
	// LinesByTextHash returns the caller's classified lines with these text hashes (classification
	// reuse); the newest classification per hash.
	LinesByTextHash(ctx context.Context, tx pgx.Tx, hashes []string) (map[string]LineClass, error)
	// UpsertPurchasePref stores the caller's preference for a merchant (always private).
	UpsertPurchasePref(ctx context.Context, tx pgx.Tx, s scope.Scope, p PurchasePref) (uuid.UUID, error)
	// ListPurchasePrefs returns the caller's merchant preferences by merchant_norm.
	ListPurchasePrefs(ctx context.Context, tx pgx.Tx) (map[string]PurchasePref, error)
	DeletePurchasePref(ctx context.Context, tx pgx.Tx, merchantNorm string) error
	// UpsertAsset stores the caller's asset; one per purchase line (a line's asset is updated in place).
	UpsertAsset(ctx context.Context, tx pgx.Tx, s scope.Scope, a Asset) (uuid.UUID, error)
	GetAsset(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Asset, error)
	// ListAssets returns the visible assets still depreciating in year (acquired by its end, not
	// disposed before it); year 0 = all.
	ListAssets(ctx context.Context, tx pgx.Tx, year int) ([]Asset, error)
	DeleteAsset(ctx context.Context, tx pgx.Tx, id uuid.UUID) error
	// SetLineAmount stores the EUR amount the owner entered on one of their lines (needs_fx or an
	// estimated split); the refresh keeps it from now on.
	SetLineAmount(ctx context.Context, tx pgx.Tx, id uuid.UUID, eur decimal.Decimal) error
	// ResetLineClass sends one of the caller's undecided lines back to the classifier (a user's
	// class included: the user asked for it).
	ResetLineClass(ctx context.Context, tx pgx.Tx, id uuid.UUID) error
	// ListPurchasePrefList returns the caller's merchant preferences, newest first.
	ListPurchasePrefList(ctx context.Context, tx pgx.Tx) ([]PurchasePref, error)
	// DeletePurchasePrefByID removes one of the caller's merchant preferences.
	DeletePurchasePrefByID(ctx context.Context, tx pgx.Tx, id uuid.UUID) error
	// AssetByLine returns the asset of a purchase line visible to the caller.
	AssetByLine(ctx context.Context, tx pgx.Tx, lineID uuid.UUID) (Asset, error)
	// VisibleLineIDs are the lines among ids the caller sees.
	VisibleLineIDs(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) ([]uuid.UUID, error)
	// MerchantRecurring reports a merchant the caller sees purchases from in two or more months.
	MerchantRecurring(ctx context.Context, tx pgx.Tx, merchantNorm string) (bool, error)
	// RecurringMerchants are the merchants the caller sees purchases from in two or more months.
	RecurringMerchants(ctx context.Context, tx pgx.Tx) (map[string]bool, error)
	// CountOwnPurchases counts the caller's own purchases of a year.
	CountOwnPurchases(ctx context.Context, tx pgx.Tx, year int) (int, error)
	// MoveAssetLine moves the caller's asset of a line to another line (unless that one has an asset).
	MoveAssetLine(ctx context.Context, tx pgx.Tx, from, to uuid.UUID) error
	// CountUnclassified counts the caller's undecided lines waiting for the classifier (unclassified,
	// or classified by the LLM before version), of purchases in years (nil = every year).
	CountUnclassified(ctx context.Context, tx pgx.Tx, version int, years []int) (int, error)
	// SetLabourIfMissing stores the labour part the classifier read, unless the line has one.
	SetLabourIfMissing(ctx context.Context, tx pgx.Tx, id uuid.UUID, labour decimal.Decimal) error
	// LLMLinesSince counts the caller's lines the LLM classified (or failed on: failed) since t.
	LLMLinesSince(ctx context.Context, tx pgx.Tx, t time.Time, failed string) (int, error)
	// NeedsFX are the caller's purchases of years still waiting for an EUR amount.
	NeedsFX(ctx context.Context, tx pgx.Tx, years []int) ([]FXCandidate, error)
	// ItemsInOtherCurrency are the caller's itemised purchases of years whose item lines and
	// difference line (line_no differenceLine) add up to the total while the items alone do not: their
	// items were taken in the total's currency although they are in another one. Items is the items'
	// sum.
	ItemsInOtherCurrency(ctx context.Context, tx pgx.Tx, years []int, differenceLine int) ([]FXCandidate, error)
	// RestoreLineAmount writes a line's EUR amount and its source flags back (nil: no amount).
	RestoreLineAmount(ctx context.Context, tx pgx.Tx, id uuid.UUID, amount *decimal.Decimal, user, estimated bool) error
	// DeleteDocumentMembers removes the caller's member rows of a document and returns their purchases.
	DeleteDocumentMembers(ctx context.Context, tx pgx.Tx, doc uuid.UUID) ([]uuid.UUID, error)
	// DropEmptyPurchases handles the caller's purchases among ids left without members: kept as
	// orphaned when a line was accepted (R019), deleted otherwise.
	DropEmptyPurchases(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) error
	// SetMemberVisibility moves the caller's member rows of a subject to v and returns their purchases.
	SetMemberVisibility(ctx context.Context, tx pgx.Tx, kind string, id uuid.UUID, v scope.Visibility) ([]uuid.UUID, error)
	// RecomputeVisibility sets each of the caller's purchases and its lines to household exactly when
	// every member is household (members keep their own visibility). The fingerprint is reset so the
	// next refresh rewrites the purchase whatever it finds.
	RecomputeVisibility(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) error
	// SetLineDecision mirrors an item decision onto its purchase line (the Items view confirms or
	// rejects an item made from a line).
	SetLineDecision(ctx context.Context, tx pgx.Tx, id uuid.UUID, d LineDecision, by uuid.UUID, at time.Time) error
}

// Store layer of the purchase register (tax_purchases, tax_purchase_members, tax_purchase_lines,
// tax_purchase_prefs, tax_assets). SQL over a scoped transaction: RLS decides what the caller sees;
// writes of derived rows are limited to the caller's own rows (owner_id = lh_user_id()).

// Subject kinds of the register's records (evidence links, citations).
const (
	SubjectPurchase     = "tax_purchase"
	SubjectPurchaseLine = "tax_purchase_line"
	SubjectAsset        = "tax_asset"
)

// PurchaseStatus is the payment state of a purchase.
type PurchaseStatus string

const (
	PurchasePaid              PurchaseStatus = "paid"
	PurchaseUnpaid            PurchaseStatus = "unpaid"
	PurchaseCancelled         PurchaseStatus = "cancelled"
	PurchaseRefunded          PurchaseStatus = "refunded"
	PurchaseOrphaned          PurchaseStatus = "orphaned"
	PurchasePossibleDuplicate PurchaseStatus = "possible_duplicate"
)

// Purchase flags.
const (
	FlagNoPaymentProof  = "no_payment_proof"
	FlagPaymentMismatch = "payment_mismatch"
	FlagYearBoundary    = "year_boundary"
	FlagNeedsFX         = "needs_fx"
)

// Purchase is one economic purchase (tax_purchases row) with its members and lines when loaded.
type Purchase struct {
	ID           uuid.UUID
	OwnerID      uuid.UUID
	HouseholdID  uuid.UUID
	Visibility   scope.Visibility
	Year         int // year of PaidOn (§11 EStG)
	Merchant     string
	MerchantNorm string
	PurchasedOn  *time.Time
	AcquiredOn   *time.Time // delivery/order date: GWG, 1-year rule and AfA year
	PaidOn       time.Time
	AmountOrig   decimal.Decimal
	Currency     string
	AmountEUR    *decimal.Decimal // nil = needs_fx
	FXSource     string           // "" | booking | ecb | user
	// FXRate and FXRateDay are the ECB fixing (units per euro) and its day of an "ecb" conversion
	// (§9.72); zero and nil otherwise.
	FXRate         decimal.Decimal
	FXRateDay      *time.Time
	RefundedEUR    decimal.Decimal
	PaymentChannel string
	Status         PurchaseStatus
	Flags          []string
	LineSource     string // document | order | receipt | invoice | transaction | whole
	Fingerprint    string
	Members        []PurchaseMember
	Lines          []PurchaseLine
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// PurchaseMember is one source record of a purchase.
type PurchaseMember struct {
	ID          uuid.UUID
	PurchaseID  uuid.UUID
	OwnerID     uuid.UUID
	Visibility  scope.Visibility
	SubjectKind string // mail_extraction | document | transaction
	SubjectID   uuid.UUID
	Role        string // receipt | order | invoice | document | payment | refund
}

// LineCategory is a purchase line's tax classification.
type LineCategory string

const (
	LineUnclassified  LineCategory = "unclassified"
	LineNone          LineCategory = "none"
	LineArbeitsmittel LineCategory = "wk.arbeitsmittel"
	LineFortbildung   LineCategory = "wk.fortbildung"
	LineGewerkschaft  LineCategory = "wk.gewerkschaft"
	LineWKOther       LineCategory = "wk.other"
	LineSpende        LineCategory = "sa.spende"
	LineHaushaltsnah  LineCategory = "35a.haushaltsnah"
	LineHandwerker    LineCategory = "35a.handwerker"
	LineKrankheit     LineCategory = "agb.krankheit"
	LineInsurance     LineCategory = "insurance"
)

// LineCategories lists every known line category.
var LineCategories = []LineCategory{LineUnclassified, LineNone, LineArbeitsmittel, LineFortbildung, LineGewerkschaft,
	LineWKOther, LineSpende, LineHaushaltsnah, LineHandwerker, LineKrankheit, LineInsurance}

// Valid reports whether c is known.
func (c LineCategory) Valid() bool {
	for _, k := range LineCategories {
		if k == c {
			return true
		}
	}
	return false
}

// LineDecision is the user's verdict on a line.
type LineDecision string

const (
	DecisionPending    LineDecision = "pending"
	DecisionAccepted   LineDecision = "accepted"
	DecisionRejected   LineDecision = "rejected"
	DecisionPrivate    LineDecision = "private"    // private use: works as reject
	DecisionReimbursed LineDecision = "reimbursed" // employer paid it back tax-free (§3c): works as reject
)

// Valid reports whether d is known.
func (d LineDecision) Valid() bool {
	switch d {
	case DecisionPending, DecisionAccepted, DecisionRejected, DecisionPrivate, DecisionReimbursed:
		return true
	}
	return false
}

// Depreciation methods of an accepted line.
const (
	DeprImmediate = "immediate"
	DeprGWG       = "gwg"
	DeprOneYear   = "one_year"
	DeprLinear    = "linear"
)

// PurchaseLine is one line item of a purchase (tax_purchase_lines row).
type PurchaseLine struct {
	ID              uuid.UUID
	OwnerID         uuid.UUID
	Visibility      scope.Visibility
	PurchaseID      uuid.UUID
	LineNo          int // 0 = the whole purchase
	Description     string
	Qty             *decimal.Decimal
	AmountOrig      *decimal.Decimal
	AmountEUR       *decimal.Decimal
	AmountEstimated bool
	// AmountUser: the owner entered AmountEUR (the refresh keeps it).
	AmountUser      bool
	VATRate         *decimal.Decimal
	RefundedEUR     decimal.Decimal
	TextHash        string
	LabourEUR       *decimal.Decimal
	Class           LineClass
	Decision        LineDecision
	PersonUserID    *uuid.UUID
	WorkShare       *decimal.Decimal
	Depreciation    string // "" | immediate | gwg | one_year | linear
	UsefulLifeMonth *int
	DecidedBy       *uuid.UUID
	DecidedAt       *time.Time
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

// LineClass is a line's classification.
type LineClass struct {
	Category    LineCategory
	Subcategory string           // "" = none
	Confidence  *decimal.Decimal // nil = none
	Classifier  string           // "" | rule:<id> | pref | llm:<model> | user
	Version     int
	Reason      string // the classifier's reason code ("" = none)
}

// LineVerdict is what a person decides on a line.
type LineVerdict struct {
	Decision         LineDecision
	PersonUserID     *uuid.UUID
	WorkShare        *decimal.Decimal
	Depreciation     string
	UsefulLifeMonths *int
	LabourEUR        *decimal.Decimal
}

// PurchasePref is a remembered per-merchant decision (always private).
type PurchasePref struct {
	ID           uuid.UUID
	MerchantNorm string
	Action       string // classify | ignore
	Category     LineCategory
	Subcategory  string
	WorkShare    *decimal.Decimal
	AutoAccept   bool
	UpdatedAt    time.Time
}

// Asset is an AfA register entry (tax_assets row).
type Asset struct {
	ID               uuid.UUID
	OwnerID          uuid.UUID
	Visibility       scope.Visibility
	LineID           *uuid.UUID // nil = manual asset
	PersonUserID     uuid.UUID
	Description      string
	AcquiredOn       time.Time
	CostEUR          decimal.Decimal
	WorkShare        decimal.Decimal
	UsefulLifeMonths int
	DisposedOn       *time.Time
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

// PurchaseQuery selects purchases visible to the caller.
type PurchaseQuery struct {
	Year int // 0 = any
	// FromYear..ToYear limits the years (0 = no limit); the tax view of a year reads its neighbours
	// (a line's tax year is its acquisition year, a refund lands a year later).
	FromYear, ToYear int
	OwnOnly          bool // only the caller's own purchases (the refresh)
	IDs              []uuid.UUID
	// WithDetail loads members and lines.
	WithDetail bool
}

// FXCandidate is a purchase the FX refresh converts (Items nil) or repairs (Items: the sum of its
// item lines in the purchase's currency).
type FXCandidate struct {
	Year     int
	Currency string
	PaidOn   time.Time
	Amount   decimal.Decimal
	Items    *decimal.Decimal
}
