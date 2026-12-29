package reports

import (
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// Errors of the use cases.
var (
	ErrInvalid = errors.New("reports: invalid input")
)

// ListScope narrows the review like the other lists: the caller's own bookings, the shared ones
// only, or everything the caller sees.
type ListScope string

// List scopes.
const (
	ListMine      ListScope = "mine"
	ListHousehold ListScope = "household"
	ListAll       ListScope = "all"
)

// Valid reports whether s is known.
func (s ListScope) Valid() bool { return s == ListMine || s == ListHousehold || s == ListAll }

// Period kinds.
const (
	PeriodMonth = "month"
	PeriodYear  = "year"
)

// Period is a calendar month or year; From and To are its first and last day (UTC dates).
type Period struct {
	Kind     string
	From, To time.Time
}

// ParsePeriod reads "2026-10" (a month) or "2026" (a year).
func ParsePeriod(s string) (Period, error) {
	if len(s) == 4 {
		y, err := strconv.Atoi(s)
		if err != nil || y < 2000 || y > 2100 {
			return Period{}, fmt.Errorf("%w: period", ErrInvalid)
		}
		return YearPeriod(y), nil
	}
	t, err := time.Parse("2006-01", s)
	if err != nil || t.Year() < 2000 || t.Year() > 2100 {
		return Period{}, fmt.Errorf("%w: period", ErrInvalid)
	}
	return MonthPeriod(t.Year(), t.Month()), nil
}

// MonthPeriod is one calendar month.
func MonthPeriod(y int, m time.Month) Period {
	from := time.Date(y, m, 1, 0, 0, 0, 0, time.UTC)
	return Period{Kind: PeriodMonth, From: from, To: from.AddDate(0, 1, -1)}
}

// YearPeriod is one calendar year.
func YearPeriod(y int) Period {
	return Period{Kind: PeriodYear, From: time.Date(y, 1, 1, 0, 0, 0, 0, time.UTC), To: time.Date(y, 12, 31, 0, 0, 0, 0, time.UTC)}
}

// String is the period as the API names it.
func (p Period) String() string {
	if p.Kind == PeriodYear {
		return p.From.Format("2006")
	}
	return p.From.Format("2006-01")
}

// Previous is the period before p (the previous month or year).
func (p Period) Previous() Period {
	if p.Kind == PeriodYear {
		return YearPeriod(p.From.Year() - 1)
	}
	prev := p.From.AddDate(0, -1, 0)
	return MonthPeriod(prev.Year(), prev.Month())
}

// LastYear is the same period one year earlier.
func (p Period) LastYear() Period {
	if p.Kind == PeriodYear {
		return YearPeriod(p.From.Year() - 1)
	}
	return MonthPeriod(p.From.Year()-1, p.From.Month())
}

func (p Period) contains(d time.Time) bool { return !d.Before(p.From) && !d.After(p.To) }

// Totals are one period's sums. Income and Spending follow the Money page's summary (stories
// net, transfers between own accounts excluded); Spending leaves out savings.* (Invested), so
// Saved = Income − Spending is what the period kept or invested.
type Totals struct {
	Income   decimal.Decimal
	Spending decimal.Decimal
	Invested decimal.Decimal
	Saved    decimal.Decimal
	// Rate is Saved / Income in percent (one decimal); nil without income.
	Rate *float64
	// Covered is false when the bank data does not reach back to the period (no comparison).
	Covered bool
}

// CategoryLine is one top-level spending category ("uncategorized" for bookings without one).
type CategoryLine struct {
	Key      string
	Amount   decimal.Decimal // spending, positive (a net refund makes it negative)
	Count    int
	Previous *decimal.Decimal
	LastYear *decimal.Decimal
}

// IncomeLine is one income source (an income.* category, else income.other).
type IncomeLine struct {
	Key    string
	Amount decimal.Decimal
	Count  int
}

// Change is a category whose spending moved the most against a comparison period.
type Change struct {
	Key     string
	Against string // previous | last_year
	Amount  decimal.Decimal
	Base    decimal.Decimal
	Delta   decimal.Decimal
}

// Unusual kinds.
const (
	UnusualCategory = "category"
	UnusualBooking  = "booking"
)

// Unusual is spending well above the usual: a category above its median month, or one booking far
// above the category's usual ticket (the year review lists its largest bookings).
type Unusual struct {
	Kind     string
	Key      string // top-level category
	Amount   decimal.Decimal
	Baseline decimal.Decimal
	// Booking only.
	TxID uuid.UUID
	Date time.Time
	Name string
}

// Merchant is spending per merchant (refunds netted into the purchase's merchant).
type Merchant struct {
	Name   string
	Amount decimal.Decimal
	Count  int
}

// SubItem is a subscription in the review.
type SubItem struct {
	ID        uuid.UUID
	Name      string
	Category  string
	Cadence   string
	Status    string
	Amount    decimal.Decimal
	OldAmount *decimal.Decimal // price changes only
	On        *time.Time
	OwnerID   uuid.UUID
	Shared    bool
}

// Subscriptions is what changed among the subscriptions in the period.
type Subscriptions struct {
	New       []SubItem
	Changed   []SubItem // price changes (OldAmount → Amount)
	Cancelled []SubItem
	// Monthly is what the active subscriptions cost per month (yearly ones / 12), EUR only.
	Monthly decimal.Decimal
	Active  int
}

// MonthTotals is one month of a year review.
type MonthTotals struct {
	Month    time.Time
	Income   decimal.Decimal
	Spending decimal.Decimal
	Invested decimal.Decimal
}

// PayrollLine is one person's year from gross to net (the annual wage-tax certificate or the
// payslips), from the wage summaries' generic amounts (payroll/port, ADR 0007 §4).
type PayrollLine struct {
	PersonID uuid.UUID
	Gross    decimal.Decimal // before the pension deferral (GrossPay)
	Taxes    decimal.Decimal // every tax withheld (DE: Lohnsteuer + Soli + Kirchensteuer)
	Social   decimal.Decimal // the social insurance the employee bore (DE: RV + KV + PV + AV employee shares)
	BAV      decimal.Decimal // the pension deferral (DE: Entgeltumwandlung)
	Net      decimal.Decimal
	// Shares is the part of Net delivered as shares (RSU vests, ESPP benefit) instead of money; Plan
	// is the plan's broker (e.g. equateplus) when its records confirm the vests, else "".
	Shares decimal.Decimal
	Plan   string
}

// Sankey node kinds.
const (
	NodeGross      = "gross"       // a person's gross wage (year, payroll)
	NodeDeduction  = "deduction"   // Key: taxes | social | bav | unbooked
	NodeIncome     = "income"      // Key: the income category
	NodeExtra      = "extra"       // salary credits no payslip explains
	NodeRefunds    = "refunds"     // categories that got more back than they spent
	NodeReserves   = "reserves"    // spending above income, from what was there before
	NodeHub        = "hub"         // all money in the period
	NodeCategory   = "category"    // Key: top-level spending category
	NodeIncomeBack = "income_back" // Key: an income category more went back out of than came in
	NodeInvested   = "invested"    // savings.* (Depot, Sparplan, Tagesgeld)
	NodeKept       = "kept"        // left on the accounts
	NodeShares     = "shares"      // net pay delivered as shares to the equity plan (Key: its broker or "")
	deductionTaxes = "taxes"
	deductionSoc   = "social"
	deductionBAV   = "bav"
	deductionOut   = "unbooked" // net pay not credited to an account in view
)

// Node is a Sankey node; Column 0 is the leftmost.
type Node struct {
	ID       string
	Kind     string
	Key      string
	PersonID uuid.UUID
	Column   int
	Value    decimal.Decimal
}

// Link is a Sankey band.
type Link struct {
	Source, Target string
	Value          decimal.Decimal
}

// Sankey is the flow of the period: income (and gross pay in a year review) → all money →
// categories, invested and kept.
type Sankey struct {
	Nodes []Node
	Links []Link
}

// Review is the month or year in review.
type Review struct {
	Period   Period
	Scope    ListScope
	Partial  bool // the period is still running
	Totals   Totals
	Previous Totals
	LastYear *Totals // month reviews only
	Income   []IncomeLine
	Spending []CategoryLine
	Changes  []Change
	Unusual  []Unusual
	Merchant []Merchant
	Subs     Subscriptions
	Months   []MonthTotals // year reviews only
	Payroll  []PayrollLine // year reviews only
	Sankey   Sankey
}
