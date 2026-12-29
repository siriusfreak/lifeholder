package server

import (
	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	investport "github.com/siriusfreak/lifeholder/internal/invest/port"
	payport "github.com/siriusfreak/lifeholder/internal/payroll/port"
	"github.com/siriusfreak/lifeholder/internal/reports"
	subport "github.com/siriusfreak/lifeholder/internal/subscriptions/port"
)

// payrollReports is what the review reads from payroll: wage summaries and share benefits.
type payrollReports interface {
	payport.Wages
	payport.EquityCompensation
}

// wireReports builds the month and year review (backlog item 10, §9.31) from read ports, all
// called in the caller's scope: finance (bookings with story netting), payroll (wage summaries,
// share benefits), invest (the equity plan's vest records) and subscriptions (news and price
// changes). tasks opens the monthly review to-do.
func wireReports(d wireDeps, bookings finport.TaxPurchases, pay payrollReports, basis investport.EquityBasisReader,
	subs subport.Reviewer, tasksSvc reports.Tasks) (*reports.Module, error) {
	return reports.New(reports.Deps{DB: d.Pools.ForModule(), Jobs: d.Jobs, Tasks: tasksSvc, Location: d.Loc,
		Clock: clockFunc(d.Now), Logger: d.Logger,
		Sources: reports.Sources{Bookings: bookings, Wages: pay, Equity: pay, EquityBasis: basis, Subscriptions: subs}})
}
