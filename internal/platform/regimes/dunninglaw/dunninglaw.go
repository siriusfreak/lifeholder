// Package dunninglaw is the dunning regime of the dunning register (ADR 0004 §5, dunning.Law): the
// reading of a payment reminder, a Mahnung, a debt-collection or lawyer's letter or a court order
// (whether a text is one, at which stage, and what it claims), the checks of the claim
// (limitation, default interest, the caps on dunning, collection and lawyer's fees, the court
// deadlines) and the reply letters in the country's legal language. The German law (§§ 195 ff.,
// 286, 288 BGB, §§ 13a ff. RDG, the RVG, §§ 688 ff. ZPO) is packs/de/regimes/dunning.
//
// The register's values below are the stored vocabulary: the stages are the legacy keys of
// dunning_letters.stage, the finding codes, severities and reply kinds those of both APIs (ADR 0002
// §3); another country's law adds namespaced keys. Without a law the register keeps the letters
// entered by hand, cases, links, payments and statuses, and reminds of a letter's pay-by day (or
// answers it within two weeks); it reads no letter from documents or mail and reports no legal
// finding, no statutory deadline and no reply letter.
package dunninglaw

import (
	"errors"
	"slices"
	"time"

	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/region"
)

// ErrInvalid is a reply asked for what the facts do not allow (the register answers invalid input).
var ErrInvalid = errors.New("dunning: invalid input")

// Law is a country's dunning law.
type Law interface {
	// Language is the language of the reply letters (the creditor's, the court's).
	Language() string
	// Classify says whether a text is a dunning letter, at which stage and level.
	Classify(subject, text string) (stage string, level int, ok bool)
	// Parse reads the facts of a dunning letter (Classify said it is one).
	Parse(in ReadInput) Facts
	// Evaluate runs the checks of a letter: findings, the limitation's end, the deadline, the fee
	// caps, the reply letters that fit.
	Evaluate(in CheckInput) Evaluation
	// Reply writes the reply of in.Kind to the letter l (ev its evaluation, p the payment found) on
	// today, in Language.
	Reply(l Letter, ev Evaluation, p *Payment, in ReplyInput, today time.Time) (Reply, error)
}

// Stages of a letter, from the mildest to the court (the German law's legacy keys).
const (
	StageReminder         = "reminder"          // Zahlungserinnerung
	StageMahnung          = "mahnung"           // 1./2./3. Mahnung of the creditor
	StageInkasso          = "inkasso"           // a debt-collection agency
	StageLawyer           = "lawyer"            // a lawyer collecting for the creditor
	StageCourtOrder       = "court_order"       // gerichtlicher Mahnbescheid (§§ 688 ff. ZPO)
	StageEnforcementOrder = "enforcement_order" // Vollstreckungsbescheid (§ 699 ZPO)
)

// Stages lists the stages in order.
var Stages = []string{StageReminder, StageMahnung, StageInkasso, StageLawyer, StageCourtOrder, StageEnforcementOrder}

// ValidStage reports whether s is a stage the register stores.
func ValidStage(s string) bool { return slices.Contains(Stages, s) }

// Court reports whether the stage is a court's order (a hard deadline).
func Court(stage string) bool { return stage == StageCourtOrder || stage == StageEnforcementOrder }

// Collecting reports whether a third party collects (Inkasso or lawyer).
func Collecting(stage string) bool { return stage == StageInkasso || stage == StageLawyer }

// Severities, the most urgent first.
const (
	SevCritical = "critical" // act now (court deadline, paid already, time-barred)
	SevWarn     = "warn"     // probably not owed
	SevInfo     = "info"     // good to know
)

// Finding codes.
const (
	FCourtDeadline     = "court_deadline"      // Mahnbescheid: Widerspruch / Vollstreckungsbescheid: Einspruch in two weeks
	FPaidBefore        = "paid_before"         // a payment of the claim before the letter
	FPaidAfter         = "paid_after"          // paid after the letter
	FTimeBarred        = "time_barred"         // Verjährung passed before the letter
	FTimeBarredSoon    = "time_barred_soon"    // ends within 6 months: do not acknowledge
	FClaimDateUnknown  = "claim_date_unknown"  // no invoice/contract date: Verjährung not computable
	FCollectionOverMax = "collection_over_max" // Inkassokosten above 1.3 + Pauschale + VAT
	FCollectionHigh    = "collection_high"     // above the 0.9 cap for an undisputed claim
	FCollectionSimple  = "collection_simple"   // paid on the first request: only 0.5
	FDoubleCosts       = "double_costs"        // lawyer and Inkasso for one claim (§ 13f RDG)
	FDunningFeeFirst   = "dunning_fee_first"   // a fee on the first reminder
	FDunningFeeHigh    = "dunning_fee_high"    // more than a letter's actual costs
	FFlatFee40         = "flat_fee_40"         // § 288 Abs. 5 BGB is not for consumers
	FInterestHigh      = "interest_high"       // above Basiszinssatz + 5
	FRDGMissing        = "rdg_missing"         // creditor or ground of the claim missing (§ 13a RDG)
	FUnknownClaim      = "unknown_claim"       // no invoice, contract or payment found
	FNoDefaultShown    = "no_default_shown"    // collection costs without an earlier Mahnung on file
	FPublicLaw         = "public_law"          // a public creditor: AO / Verwaltungsvollstreckung
)

// Deadline kinds of an evaluation.
const (
	DeadlineWiderspruch = "widerspruch" // against a Mahnbescheid
	DeadlineEinspruch   = "einspruch"   // against a Vollstreckungsbescheid
	DeadlinePayBy       = "pay_by"      // the day the letter names
	DeadlineReply       = "reply"       // ReplyDays after the letter
)

// ReplyDays is how long the owner gets to answer a letter that names no day.
const ReplyDays = 14

// Reply kinds.
const (
	ReplyPaid       = "paid"        // bereits bezahlt
	ReplyTimeBarred = "time_barred" // Einrede der Verjährung
	ReplyDisputed   = "disputed"    // Forderung bestritten
	ReplyFees       = "fees"        // Hauptforderung anerkannt/bezahlt, überhöhte Kosten bestritten
)

// ReplyKinds lists the reply kinds.
var ReplyKinds = []string{ReplyPaid, ReplyTimeBarred, ReplyDisputed, ReplyFees}

// Source is a citation the UI links.
type Source struct {
	Label string
	URL   string
}

// Finding is one check's result: a code the UI words in the reader's locale, its figures, and the
// sources it relies on.
type Finding struct {
	Code     string
	Severity string
	Params   map[string]string
	Sources  []Source
}

// Letter is what the law reads of a letter of the register.
type Letter struct {
	Stage        string
	Level        int
	Creditor     string
	Collector    string
	Reference    string
	InvoiceRefs  []string
	CustomerRefs []string
	LetterDate   *time.Time
	ReceivedOn   *time.Time
	// ReceivedManual: the owner typed ReceivedOn (the service day of a court order).
	ReceivedManual bool
	ClaimDate      *time.Time
	DueDate        *time.Time
	PayBy          *time.Time

	Principal      *decimal.Decimal
	Interest       *decimal.Decimal
	InterestRate   *decimal.Decimal
	DunningFees    *decimal.Decimal
	CollectionFees *decimal.Decimal
	OtherFees      *decimal.Decimal
	Total          *decimal.Decimal
	FlatFee40      bool
	PublicLaw      bool

	// Day is when the letter counts: its date, else the day it arrived, else the day it was recorded.
	Day time.Time
}

// Payment is the payment of the claim the register found (or the owner picked).
type Payment struct {
	Date    time.Time
	Amount  decimal.Decimal
	Name    string
	Account string
}

// Invoice is the original invoice of the claim the register linked.
type Invoice struct {
	Title string
	Date  *time.Time
	Total decimal.Decimal
}

// CheckInput is what the checks need beyond the letter.
type CheckInput struct {
	Letter Letter
	// Earlier are the earlier letters of the same case (oldest first).
	Earlier []Letter
	Invoice *Invoice
	// HasContract: a contract of the register is linked.
	HasContract bool
	Payment     *Payment
	Today       time.Time
	// Rules are the deadline rules of the owner's household (ADR 0005): the court deadlines. nil:
	// the installation default (region.Default).
	Rules region.DeadlineRules
}

// DeadlineRules are in's deadline rules, the installation default when it has none.
func (in CheckInput) DeadlineRules() region.DeadlineRules {
	if in.Rules == nil {
		return region.Default().Rules
	}
	return in.Rules
}

// FeeCheck is what a collector may charge for the claim under the law: a simple, the usual and the
// maximum rate, net and gross, from the fee table named.
type FeeCheck struct {
	Value   decimal.Decimal
	BaseFee decimal.Decimal
	Simple  decimal.Decimal
	Usual   decimal.Decimal
	Max     decimal.Decimal
	// Gross: with VAT.
	SimpleGross decimal.Decimal
	UsualGross  decimal.Decimal
	MaxGross    decimal.Decimal
	Table       string
}

// Evaluation is a letter's computed state.
type Evaluation struct {
	Findings []Finding
	// LimitationEnd is the last day of the regular limitation (nil: claim day unknown, or no law).
	LimitationEnd *time.Time
	// Deadline is the day to act by and DeadlineKind what it is (Deadline* kinds).
	Deadline     *time.Time
	DeadlineKind string
	Fees         *FeeCheck
	// Replies are the reply letters that fit, the best first.
	Replies []string
}

// ReadInput is one text to read.
type ReadInput struct {
	Subject string
	Text    string
	// Issuer is who wrote it as the extraction or the sender names it (document issuer, mail
	// sender's name or domain).
	Issuer string
	// Date is the letter's date when known (the extraction's date); Received the day it arrived.
	Date     *time.Time
	Received *time.Time
	// Total is the extraction's total (documents), Deadline its deadline.
	Total    *decimal.Decimal
	Deadline *time.Time
	// People are the household members' names: a creditor capture that runs on into "… und
	// <member>" (a practice billing the patient's family) loses that part.
	People []string
}

// Facts is what a letter says.
type Facts struct {
	Stage     string
	Level     int
	Title     string
	Creditor  string
	Collector string
	Reference string
	// InvoiceRefs are invoice/order numbers (one purchase), CustomerRefs customer/contract numbers.
	InvoiceRefs  []string
	CustomerRefs []string
	IBAN         string
	LetterDate   *time.Time
	ClaimDate    *time.Time
	DueDate      *time.Time
	PayBy        *time.Time

	Principal      *decimal.Decimal
	Interest       *decimal.Decimal
	InterestRate   *decimal.Decimal
	DunningFees    *decimal.Decimal
	CollectionFees *decimal.Decimal
	OtherFees      *decimal.Decimal
	Total          *decimal.Decimal
	FlatFee40      bool
	PublicLaw      bool
}

// ReplyInput is what the owner adds to a reply.
type ReplyInput struct {
	Kind          string
	SenderName    string
	SenderAddress string
	Place         string
}

// Reply is a letter ready to print: nothing is stored, nothing is sent.
type Reply struct {
	Kind      string
	Sender    string
	Recipient string
	PlaceDate string
	Subject   string
	Body      string
	Law       []string
	Sources   []Source
	// Lang is the letter's language (the law's legal language; the page around it is the reader's).
	Lang string
}
