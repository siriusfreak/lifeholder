package finance

import (
	"regexp"
	"strings"
)

// CategoryReimbursement is the category of money paid back for the caller's expenses: a person's
// share of a bill, or the employer's reimbursement of what the caller paid for work (finance
// stories, ARCHITECTURE.md §9.17). It is no salary.
const CategoryReimbursement = "income.reimbursement"

// The wordings, case-insensitive, in a syntax both Go's regexp and PostgreSQL's (after \b → \y) read.
const (
	expensePattern = `(\bexpenses?\b|\bauslage|erstattung|reisekosten|\bspesen|reimburs)`
	// payPattern is the wording of pay itself: tax settled on equity vests, Lohnsteuer, salary. An
	// employer's booking saying so is payroll even when it says «reimbursement».
	payPattern = `(\brsu\b|\bespp\b|vesting|\btax\b|steuer|\blohn|gehalt|salary|payroll|bonus|pr(ae|ä)mie)`
)

var (
	expenseWords = regexp.MustCompile(`(?i)` + expensePattern)
	payWords     = regexp.MustCompile(`(?i)` + payPattern)
)

// EmployerExpenseWorded reports whether an employer's credit with this purpose says it pays back
// expenses («Expenses Nov 25», «Reisekostenerstattung», «Auslagen»), and not pay.
func EmployerExpenseWorded(purpose string) bool {
	return expenseWords.MatchString(purpose) && !payWords.MatchString(purpose)
}

// PayWorded reports whether the purpose names pay (salary, Lohnsteuer, an equity vest's tax).
func PayWorded(purpose string) bool { return payWords.MatchString(purpose) }

// PayWordedSQL is PayWorded as a PostgreSQL condition on the text expression expr (NULL: false).
func PayWordedSQL(expr string) string {
	return "COALESCE(" + expr + ", '') ~* '" + strings.ReplaceAll(payPattern, `\b`, `\y`) + "'"
}

// CategoryEquityWageTax is the category of a debit that pays the employer back a payslip's
// negative payout: an RSU vest whose wage tax («deduct from payroll») exceeded the month's cash
// pay, so the owner transferred the difference. It is no spending of its own but the part of the
// payslip's Lohnsteuer the cash salary did not cover (ARCHITECTURE.md §9.17, payroll's salary match).
const CategoryEquityWageTax = "taxes.equity_wage_tax"

// RoleRepaysPayout is the evidence_links role payslip → transaction of that debit (payroll's
// salary matcher writes it; finance's stories run categorises the debit by it).
const RoleRepaysPayout = "repays_payout"

// equityWords and repayWords: a booking that says it pays the tax on shares back («RSU vesting
// September 2026 tax reimbursement», «Rückzahlung Lohnsteuer Aktien») matches both. Whole words only:
// an employer's «… Aktiengesellschaft», «Investing», «Stockholm», «Taxi» or «Steuerberater» says
// nothing about a vest's tax (else a salary advance paid back to an AG would turn into wage tax).
var (
	equityWords = regexp.MustCompile(`(?i)\b(rsus?|vest(s|ed|ing)?|stocks?|aktien?|shares?|espp)\b`)
	repayWords  = regexp.MustCompile(`(?i)(\btax(es)?\b|steuern?\b|reimburs|erstattung|r(ü|ue)ckzahlung|\brepa(y|id))`)
)

// EquityTaxWorded reports whether a booking's text (its name and purpose) says it pays back the tax
// on an equity vest.
func EquityTaxWorded(text string) bool {
	return equityWords.MatchString(text) && repayWords.MatchString(text)
}
