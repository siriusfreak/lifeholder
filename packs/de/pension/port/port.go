// Package port is what other modules may import from pension (§9.7). Pension data is private, so a
// reader always gets the caller's own figures: e.g. a residence-permit check counting the months of
// compulsory contributions (§9 Abs. 2 Nr. 3, §18c AufenthG).
package port

import (
	"context"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// ContributionMonths are the caller's distinct months of contributions to the statutory pension
// insurance that lifeholder knows of (Versicherungsverlauf ∪ payslips with an RV contribution).
type ContributionMonths struct {
	Contribution int // compulsory or voluntary contributions
	Waiting      int // plus child-raising periods (allgemeine Wartezeit, §50/§51 SGB VI)
	HasVerlauf   bool
}

// Contributions reads them in the caller's scope.
type Contributions interface {
	PensionContributionMonths(ctx context.Context, s scope.Scope) (ContributionMonths, error)
}
