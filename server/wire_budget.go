package server

import (
	"github.com/siriusfreak/lifeholder/internal/budget"
	"github.com/siriusfreak/lifeholder/internal/finance"
	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	payport "github.com/siriusfreak/lifeholder/internal/payroll/port"
)

// wireBudget builds the budget module (backlog item 11, §9.32) from read ports, all called in the
// caller's scope: finance's bookings with the stories' netting (spending), finance's accounts with
// balances (linked pots, allowance accounts), payroll's salary matches (the pay day) and the tasks
// port (80 / 100 % alerts, which notify and the ICS feeds pick up). Alert titles name categories
// from finance's tree. Module.Service() is budget/port.Planner for the forecast.
func wireBudget(d wireDeps, spending finport.TaxPurchases, accounts finport.ForecastReader, salary payport.Salary,
	tasks budget.Tasks) (*budget.Module, error) {
	return budget.New(budget.Deps{DB: d.Pools.ForModule(), Publisher: d.Publisher, Jobs: d.Jobs, Spending: spending,
		Accounts: accounts, Salary: salary, Tasks: tasks, CategoryName: categoryName, Clock: clockFunc(d.Now),
		Location: d.Loc, Logger: d.Logger, Planner: d.Planner, Regions: d.Regions})
}

// categoryNames are finance's category names per key.
var categoryNames = func() map[string]finance.Category {
	m := make(map[string]finance.Category, len(finance.Categories))
	for _, c := range finance.Categories {
		m[c.Key] = c
	}
	return m
}()

// categoryName is budget.CategoryNamer over finance's tree (the key when unknown).
func categoryName(key, locale string) string {
	c, ok := categoryNames[key]
	if !ok {
		return key
	}
	if locale != "ru" {
		return c.EN
	}
	return c.RU
}

var _ budget.CategoryNamer = categoryName
