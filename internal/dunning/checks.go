package dunning

import (
	"time"

	"github.com/siriusfreak/lifeholder/internal/platform/regimes/dunninglaw"
	"github.com/siriusfreak/lifeholder/sdk/region"
)

// The checks of a letter (computed on read) are the law's (dunninglaw.Law Evaluate; the German
// checks — paid already, Verjährung, Inkasso costs, Mahngebühren, interest, § 13a RDG, the court
// deadlines — are packs/de/regimes/dunning). The register hands the law the letter, its case, the
// invoice, contract and payment it linked and the household's deadline rules, and keeps its own
// rule: a settled letter asks nothing of the owner.

// Severities, the most urgent first (dunninglaw).
const (
	SevCritical = dunninglaw.SevCritical
	SevWarn     = dunninglaw.SevWarn
	SevInfo     = dunninglaw.SevInfo
)

// Finding codes (dunninglaw).
const (
	FCourtDeadline     = dunninglaw.FCourtDeadline
	FPaidBefore        = dunninglaw.FPaidBefore
	FPaidAfter         = dunninglaw.FPaidAfter
	FTimeBarred        = dunninglaw.FTimeBarred
	FTimeBarredSoon    = dunninglaw.FTimeBarredSoon
	FClaimDateUnknown  = dunninglaw.FClaimDateUnknown
	FCollectionOverMax = dunninglaw.FCollectionOverMax
	FCollectionHigh    = dunninglaw.FCollectionHigh
	FCollectionSimple  = dunninglaw.FCollectionSimple
	FDoubleCosts       = dunninglaw.FDoubleCosts
	FDunningFeeFirst   = dunninglaw.FDunningFeeFirst
	FDunningFeeHigh    = dunninglaw.FDunningFeeHigh
	FFlatFee40         = dunninglaw.FFlatFee40
	FInterestHigh      = dunninglaw.FInterestHigh
	FRDGMissing        = dunninglaw.FRDGMissing
	FUnknownClaim      = dunninglaw.FUnknownClaim
	FNoDefaultShown    = dunninglaw.FNoDefaultShown
	FPublicLaw         = dunninglaw.FPublicLaw
)

// The law's types (dunninglaw).
type (
	Finding    = dunninglaw.Finding
	Evaluation = dunninglaw.Evaluation
)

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
	// Law is the household's dunning law; nil: the register without legal checks (neutralLaw).
	Law dunninglaw.Law
}

// Reply kinds (dunninglaw).
const (
	ReplyPaid       = dunninglaw.ReplyPaid
	ReplyTimeBarred = dunninglaw.ReplyTimeBarred
	ReplyDisputed   = dunninglaw.ReplyDisputed
	ReplyFees       = dunninglaw.ReplyFees
)

// ReplyKinds lists the reply kinds.
var ReplyKinds = dunninglaw.ReplyKinds

func date(t time.Time) string { return t.Format(time.DateOnly) }

// lawOr is law, the neutral law when nil.
func lawOr(law dunninglaw.Law) dunninglaw.Law {
	if law == nil {
		return neutralLaw{}
	}
	return law
}

// Evaluate runs the law's checks.
func Evaluate(in CheckInput) Evaluation {
	l := in.Letter
	earlier := make([]dunninglaw.Letter, 0, len(in.Earlier))
	for _, e := range in.Earlier {
		earlier = append(earlier, lawLetter(e))
	}
	var inv *dunninglaw.Invoice
	if in.Invoice != nil {
		inv = &dunninglaw.Invoice{Title: in.Invoice.Title, Date: in.Invoice.Date, Total: in.Invoice.Total}
	}
	ev := lawOr(in.Law).Evaluate(dunninglaw.CheckInput{Letter: lawLetter(l), Earlier: earlier, Invoice: inv,
		HasContract: in.HasContract, Payment: lawPayment(in.Payment), Today: in.Today, Rules: in.Rules})
	// A settled letter (paid, resolved, archived, not a dunning letter) asks nothing of the owner:
	// its findings stay as a record, but none of them is a call to act any more.
	if settledStatus(l.Status) {
		for i := range ev.Findings {
			ev.Findings[i].Severity = SevInfo
		}
	}
	return ev
}

// settledStatus reports whether a letter in this status is closed for good. A disputed letter is
// not: the creditor may answer it, and a court deadline still runs.
func settledStatus(status string) bool {
	switch status {
	case StatusPaid, StatusResolved, StatusStale, StatusDismissed:
		return true
	}
	return false
}

// lawLetter is what the law reads of l.
func lawLetter(l Letter) dunninglaw.Letter {
	return dunninglaw.Letter{Stage: l.Stage, Level: l.Level, Creditor: l.Creditor, Collector: l.Collector,
		Reference: l.Reference, InvoiceRefs: l.InvoiceRefs, CustomerRefs: l.CustomerRefs, LetterDate: l.LetterDate,
		ReceivedOn: l.ReceivedOn, ReceivedManual: l.ReceivedManual, ClaimDate: l.ClaimDate, DueDate: l.DueDate,
		PayBy: l.PayBy, Principal: l.Principal, Interest: l.Interest, InterestRate: l.InterestRate,
		DunningFees: l.DunningFees, CollectionFees: l.CollectionFees, OtherFees: l.OtherFees, Total: l.Total,
		FlatFee40: l.FlatFee40, PublicLaw: l.PublicLaw, Day: l.day()}
}

// lawPayment is what the law reads of p (nil: none).
func lawPayment(p *Payment) *dunninglaw.Payment {
	if p == nil {
		return nil
	}
	return &dunninglaw.Payment{Date: p.Date, Amount: p.Amount, Name: p.Name, Account: p.Account}
}
