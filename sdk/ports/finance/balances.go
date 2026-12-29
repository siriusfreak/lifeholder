package finance

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Balances on a date (ADR 0006 §5): what an account held at the end of a day, with where the value
// comes from. Net worth, the tax systems (NL box 3 on 1 January) and allowance asset tests read
// them, always in the caller's scope.

// Balance origins.
const (
	// OriginProvider: the bank reported this balance for the day (a bank feed, a statement file).
	OriginProvider = "provider"
	// OriginComputed: the bank's balance of another day (the anchor), walked to the day with the
	// bookings in between, as net worth walks it.
	OriginComputed = "computed"
	// OriginEntered: a person entered the value (balance_statements).
	OriginEntered = "entered"
	// OriginStatement: a person took the value from the institution's annual statement.
	OriginStatement = "statement"
	// OriginUnknown: no balance is known (a file-imported account without one): never a guess.
	OriginUnknown = "unknown"
)

// Unknown reasons.
const (
	ReasonNoBalance = "no_balance" // the account has no reported balance and no entered value
)

// Balance is an account's balance at the end of On, in the account's currency.
type Balance struct {
	AccountID uuid.UUID
	OwnerID   uuid.UUID
	Name      string
	Kind      string // checking, savings, card, wallet, bnpl, other
	Currency  string
	// Shared marks a household account.
	Shared bool
	On     time.Time
	// Amount is nil when the balance is unknown (Origin OriginUnknown).
	Amount *decimal.Decimal
	Origin string
	// AnchorOn is the day of the value a computed balance starts from; nil otherwise.
	AnchorOn *time.Time
	// StatementID is the balance_statements row of an entered or statement value.
	StatementID *uuid.UUID
	// Reason says why the balance is unknown ("" when known).
	Reason string
}

// BalanceReader is what finance offers readers of balances on a date. A value a person entered or
// took from an annual statement for the day overrides the computed one.
type BalanceReader interface {
	// BalanceAt is one account's balance (ErrNotFound-like error when the caller cannot see it).
	BalanceAt(ctx context.Context, s scope.Scope, account uuid.UUID, on time.Time) (Balance, error)
	// BalancesAt is every account visible in s, ordered by name.
	BalancesAt(ctx context.Context, s scope.Scope, on time.Time) ([]Balance, error)
}

// Statement subject kinds: the refs kinds of the accounts a value is about. Finance keeps the
// values of both (balance_statements is a core table); invest's accounts are only referenced.
const (
	SubjectBankAccount   = "account"
	SubjectBrokerAccount = "broker_account"
)

// Statement is a value a person entered or took from an institution's annual statement for an
// account on a day. It has the visibility of the account it is about.
type Statement struct {
	ID          uuid.UUID
	OwnerID     uuid.UUID
	Shared      bool
	SubjectKind string
	SubjectID   uuid.UUID
	On          time.Time
	Amount      decimal.Decimal
	Currency    string
	Origin      string // OriginEntered | OriginStatement
	// DocumentID is the statement's document, when the person attached it.
	DocumentID *uuid.UUID
	Note       string
}

// Statements is what finance offers the readers that combine entered values with their own
// computed ones (the tax engine for broker accounts).
type Statements interface {
	// StatementsAt are the values of day on the caller sees, of every subject kind.
	StatementsAt(ctx context.Context, s scope.Scope, on time.Time) ([]Statement, error)
}

// Override is b with st put in: an entered or statement value of b's day replaces whatever b
// computed. st of another account or another day leaves b as it is.
func Override(b Balance, st *Statement) Balance {
	if st == nil || st.SubjectKind != SubjectBankAccount || st.SubjectID != b.AccountID || !sameDay(st.On, b.On) {
		return b
	}
	amount, id := st.Amount, st.ID
	b.Amount, b.Origin, b.StatementID, b.AnchorOn, b.Reason = &amount, st.Origin, &id, nil, ""
	if st.Currency != "" {
		b.Currency = st.Currency
	}
	return b
}

func sameDay(a, b time.Time) bool {
	return a.Year() == b.Year() && a.Month() == b.Month() && a.Day() == b.Day()
}
