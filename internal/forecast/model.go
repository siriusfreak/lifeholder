package forecast

import (
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// Item kinds (Item.Kind).
const (
	KindSalary       = "salary"
	KindSubscription = "subscription"
	KindInvoice      = "invoice"
	KindTaxPrepay    = "tax_prepayment"
	KindKlarna       = "klarna"
	KindReceivable   = "receivable"
	// KindBudget is spending a budget envelope or the allowance still allows (budget/port).
	KindBudget = "budget"
	// KindPot is a planned saving pot contribution (budget/port): it leaves the paying account and
	// arrives on the pot's account.
	KindPot = "pot"
)

// ListScope narrows the forecast like the other lists: the caller's own accounts, the shared ones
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

// Item is one expected money movement.
type Item struct {
	Date time.Time
	// AccountID is where it will be booked (nil: no account known; it counts in the total only).
	AccountID *uuid.UUID
	// Amount is signed: money coming in is positive.
	Amount decimal.Decimal
	Kind   string
	Label  string
	// SourceKind/SourceID name the record behind it (subscription, payslip, mail_extraction,
	// document, transaction); empty when there is none.
	SourceKind string
	SourceID   uuid.UUID
	OwnerID    uuid.UUID
	// Shared: the item is household-visible (its source and its account are shared).
	Shared bool
	// Estimated: the amount is a guess (variable subscription, learnt instalment, unknown amount).
	Estimated bool
	// AmountUnknown: only the date is known (a Vorauszahlung without an earlier payment).
	AmountUnknown bool
	// Overdue: it should have happened already (an invoice past its due day, a late salary or
	// charge); it is shown today.
	Overdue bool
	// TotalEffect is what it moves the euro total by (Forecast.Total), nil when the total leaves
	// it out: booked on the other member's private account, on an account without a balance or
	// with an unreliable feed, or in a currency without a fixing. A Klarna instalment that pays
	// down a BNPL debt in view moves the total by nothing (0).
	TotalEffect *decimal.Decimal
	// offView: its account exists but is hidden from the viewer; it moves no balance in this view.
	offView bool
	// planned: the budget's planned spend, never dropped as a repeat (and never dropping one).
	planned bool
	// Currency and Native: an expected payment in another currency (§9.53); Amount is then its
	// euros at the latest ECB fixing (Estimated), Native the signed amount in Currency.
	Currency string
	Native   decimal.Decimal
}

// Point is a balance at the end of a day.
type Point struct {
	Date    time.Time
	Balance decimal.Decimal
}

// AccountForecast is one account's projected balance.
type AccountForecast struct {
	ID       uuid.UUID
	OwnerID  uuid.UUID
	Name     string
	BankName string
	IBANTail string
	Kind     string
	Currency string
	Shared   bool
	// Balance is the start (the bank's last balance); nil: the bank reported none, no projection.
	Balance   *decimal.Decimal
	BalanceAt *time.Time
	// FeedHealth is the bank feed's status (finance/port.HealthStale or HealthDrift) when the
	// balance is not reliable: no projection then; "" otherwise.
	FeedHealth string
	// Threshold is the warning level in effect (nil: no warning); ThresholdSet: the caller set it.
	Threshold    *decimal.Decimal
	ThresholdSet bool
	// Now is the money on the account before any expected item: the bank's balance carried to today
	// by the bookings after it (nil when it is not projected). Points[0] is the end of today.
	Now    *decimal.Decimal
	End    decimal.Decimal
	Min    decimal.Decimal
	MinOn  time.Time
	Points []Point
}

// Warning says an account's projected balance falls below its threshold.
type Warning struct {
	AccountID uuid.UUID
	Name      string
	// Date is the first day below the threshold, Balance the balance that day.
	Date      time.Time
	Balance   decimal.Decimal
	Threshold decimal.Decimal
	// Min is the lowest projected balance, on MinOn.
	Min   decimal.Decimal
	MinOn time.Time
}

// YearlyPayment is a yearly or half-yearly subscription spread over the months.
type YearlyPayment struct {
	SubscriptionID uuid.UUID
	OwnerID        uuid.UUID
	Name           string
	Category       string
	Cadence        string
	AccountID      *uuid.UUID
	Shared         bool
	Amount         decimal.Decimal
	PerYear        decimal.Decimal
	// Monthly is PerYear / 12: what to put aside every month.
	Monthly decimal.Decimal
	// NextCharge and MonthsLeft (whole months until it, at least 1); Needed is Amount / MonthsLeft —
	// what it takes per month to have the next charge ready when nothing is put aside yet.
	NextCharge *time.Time
	MonthsLeft int
	Needed     decimal.Decimal
}

// Yearly is the set-aside plan.
type Yearly struct {
	Items   []YearlyPayment
	Monthly decimal.Decimal
	Needed  decimal.Decimal
}

// Forecast is the whole answer of one request.
type Forecast struct {
	Today    time.Time
	Until    time.Time
	Accounts []AccountForecast
	// Total sums every projected account per day, plus the items without an account; each point is
	// the end of its day, so Total[0] already has today's expected items (and the overdue ones).
	Total []Point
	// Now is the money on the projected accounts before any expected item: the sum of their bank
	// balances (carried to today by later bookings), what Деньги → Счета shows. Total[0] is
	// Now + DueIn + DueOut.
	Now decimal.Decimal
	// DueIn and DueOut sum what the items dated today or overdue (expected, not booked yet) move
	// the total by, money in and money out (signed: DueOut is not positive).
	DueIn    decimal.Decimal
	DueOut   decimal.Decimal
	Items    []Item
	Warnings []Warning
	Yearly   Yearly
	// In and Out sum the items in the horizon that move a balance in this view.
	In  decimal.Decimal
	Out decimal.Decimal
}

// NetWorthPoint is the household's wealth at the end of a month (the last one: today).
type NetWorthPoint struct {
	Date   time.Time
	Bank   decimal.Decimal
	Broker decimal.Decimal
	Total  decimal.Decimal
}

// NetWorth is the monthly timeline plus the accounts it covers.
type NetWorth struct {
	Points []NetWorthPoint
	// BankAccounts and BrokerAccounts count what went into the figures.
	BankAccounts   int
	BrokerAccounts int
	// Excluded counts the viewer's bank accounts left out: no balance reported, or a currency
	// without an ECB rate.
	Excluded int
	// Estimated: broker cash or some prices were estimated.
	Estimated bool
}
