package tax

import (
	"github.com/google/uuid"

	purport "github.com/siriusfreak/lifeholder/internal/taxpurchases/port"
)

// The purchase register's records are taxpurchases's (taxpurchases/port): the core reads and
// writes them through port.Store and keeps the grouping, the classification and the calculation.
type (
	PurchaseStatus = purport.PurchaseStatus
	Purchase       = purport.Purchase
	PurchaseMember = purport.PurchaseMember
	LineCategory   = purport.LineCategory
	LineDecision   = purport.LineDecision
	PurchaseLine   = purport.PurchaseLine
	LineClass      = purport.LineClass
	LineVerdict    = purport.LineVerdict
	PurchasePref   = purport.PurchasePref
	Asset          = purport.Asset
	PurchaseQuery  = purport.PurchaseQuery
)

const (
	SubjectPurchase           = purport.SubjectPurchase
	SubjectPurchaseLine       = purport.SubjectPurchaseLine
	SubjectAsset              = purport.SubjectAsset
	PurchasePaid              = purport.PurchasePaid
	PurchaseUnpaid            = purport.PurchaseUnpaid
	PurchaseCancelled         = purport.PurchaseCancelled
	PurchaseRefunded          = purport.PurchaseRefunded
	PurchaseOrphaned          = purport.PurchaseOrphaned
	PurchasePossibleDuplicate = purport.PurchasePossibleDuplicate
	FlagNoPaymentProof        = purport.FlagNoPaymentProof
	FlagPaymentMismatch       = purport.FlagPaymentMismatch
	FlagYearBoundary          = purport.FlagYearBoundary
	FlagNeedsFX               = purport.FlagNeedsFX
	LineUnclassified          = purport.LineUnclassified
	LineNone                  = purport.LineNone
	LineArbeitsmittel         = purport.LineArbeitsmittel
	LineFortbildung           = purport.LineFortbildung
	LineGewerkschaft          = purport.LineGewerkschaft
	LineWKOther               = purport.LineWKOther
	LineSpende                = purport.LineSpende
	LineHaushaltsnah          = purport.LineHaushaltsnah
	LineHandwerker            = purport.LineHandwerker
	LineKrankheit             = purport.LineKrankheit
	LineInsurance             = purport.LineInsurance
	DecisionPending           = purport.DecisionPending
	DecisionAccepted          = purport.DecisionAccepted
	DecisionRejected          = purport.DecisionRejected
	DecisionPrivate           = purport.DecisionPrivate
	DecisionReimbursed        = purport.DecisionReimbursed
	DeprImmediate             = purport.DeprImmediate
	DeprGWG                   = purport.DeprGWG
	DeprOneYear               = purport.DeprOneYear
	DeprLinear                = purport.DeprLinear
)

var (
	LineCategories = purport.LineCategories
)

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func strOr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func nonNilStrings(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func nonNilIDs(ids []uuid.UUID) []uuid.UUID {
	if ids == nil {
		return []uuid.UUID{}
	}
	return ids
}
