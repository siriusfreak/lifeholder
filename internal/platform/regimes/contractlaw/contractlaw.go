// Package contractlaw is the consumer-contract regime of the contracts register and the purchases
// list (ADR 0004 §5, subscriptions.ContractLaw): what a country's law makes of a contract's stated
// notice and renewal (caps for consumer and telecom contracts), the cancellation letter in the
// country's legal language, the extraordinary cancellation right a price increase gives, and the
// statutory terms after a purchase (withdrawal, the presumption of a defect, the warranty). The
// German law (§309 Nr. 9 BGB, §56 TKG, §§355, 438, 477 BGB, the Kündigung letter) is
// packs/de/regimes/contracts.
//
// Without a law the register computes a contract's cancellation deadline from its own terms as
// stated (no consumer cap), writes no letter and names no price right; a purchase gets the EU
// minimum terms (Directive 2011/83/EU: 14 days to withdraw; Directive (EU) 2019/771: two years of
// warranty, one year of presumption), which EU returns.
package contractlaw

import (
	"time"

	"github.com/siriusfreak/lifeholder/sdk/region"
)

// Notice units.
const (
	Days   = "days"
	Weeks  = "weeks"
	Months = "months"
)

// Notice is a notice period.
type Notice struct {
	Value int
	Unit  string // Days | Weeks | Months
}

// LongerThan reports whether n exceeds months (weeks and days by their length).
func (n Notice) LongerThan(months int) bool {
	switch n.Unit {
	case Months:
		return n.Value > months
	case Weeks:
		return n.Value*7 > months*31
	}
	return n.Value > months*31
}

// Contract is what the law reads of a contract to apply its rules.
type Contract struct {
	// Start is the day the contract was concluded or began (nil: not stated).
	Start *time.Time
	// Consumer: a consumer contract for regular goods or services.
	Consumer bool
	// Telecom: a telecommunications contract (from its category).
	Telecom bool
	// Category is the register's category ("telecom", "insurance", "rent", ...).
	Category string
}

// Rules are what applies to a contract: before the end of a term, how a term renews, and whether
// (and with which notice) it runs on indefinitely after its first term.
type Rules struct {
	Notice Notice
	// RenewalMonths: a term renews by this many months; 0: the contract continues indefinitely.
	RenewalMonths int
	// Indefinite: after its first term the contract can be cancelled any time with AfterNotice.
	Indefinite  bool
	AfterNotice Notice
}

// Stated are the rules of a contract as its terms state them: no law changes them.
func Stated(notice Notice, renewalMonths int) Rules {
	return Rules{Notice: notice, RenewalMonths: renewalMonths, AfterNotice: notice}
}

// SaleTerms are the statutory terms after a purchase of goods, from the day of delivery.
type SaleTerms struct {
	Withdrawal        region.Term
	PresumptionMonths int
	Warranty          region.Term
	// Sources name the provisions, for the UI.
	Sources []string
}

// EU are the EU minimum terms: the 14-day withdrawal (Directive 2011/83/EU, art. 9), the two-year
// legal guarantee and the one-year presumption (Directive (EU) 2019/771, art. 10, 11).
func EU() SaleTerms {
	return SaleTerms{
		Withdrawal:        region.Term{Kind: region.Statutory, Length: region.Duration{Days: 14}},
		PresumptionMonths: 12,
		Warranty:          region.Term{Kind: region.Statutory, Length: region.Duration{Months: 24}},
		Sources:           []string{"Directive 2011/83/EU, art. 9", "Directive (EU) 2019/771, art. 10, 11"},
	}
}

// LetterContract is what a cancellation letter reads of a contract.
type LetterContract struct {
	Name, Merchant  string
	NameManual      bool // the person named it: the name, not the merchant, is the company
	ProviderAddress string
	Category        string
	ContractNumber  string
	CustomerNumber  string
	MandateRef      string
	CreditorID      string
	Contract        Contract
	// Energy: a utilities contract of an energy supply (not water or waste).
	Energy bool
	// TermEnd, CancelBy and AnyTime are the contract's computed deadline.
	TermEnd  *time.Time
	CancelBy *time.Time
	AnyTime  bool
}

// Cancellation reasons.
const (
	ReasonOrdinary      = "ordinary"       // to the next possible end
	ReasonPriceIncrease = "price_increase" // after a price increase
	ReasonMove          = "move"           // moving house
)

// LetterInput is what the person adds to the letter.
type LetterInput struct {
	SenderName    string
	SenderAddress string // lines separated by \n
	Place         string
	Reason        string
	// Effective overrides the end the letter names (a price increase's day, the moving day).
	Effective *time.Time
}

// Letter is a cancellation letter ready to print, in the law's legal language.
type Letter struct {
	Sender    string // name and address, lines separated by \n
	Recipient string
	PlaceDate string
	Subject   string
	Body      string
	// End is the end the letter names (nil: the next possible end only).
	End *time.Time
	// Law names the provisions the letter relies on, for the UI's hint.
	Law []string
	// Lang is the letter's language (the pack's legal language).
	Lang string
}

// Law is a country's consumer-contract law.
type Law interface {
	// Rules applies the law to a contract's stated notice and renewal.
	Rules(c Contract, stated Rules) Rules
	// CancellationLetter writes the letter for c on today.
	CancellationLetter(c LetterContract, in LetterInput, today time.Time) Letter
	// PriceRight is the extraordinary cancellation right a price increase gives a contract of the
	// category, in locale ("" when the law gives none or names no particular one).
	PriceRight(category string, energy bool, locale string) string
	// Sale are the statutory terms after a purchase of goods.
	Sale() SaleTerms
}
