package settle

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/crypto"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Split modes (settle_settings.mode).
const (
	ModeEqual  = "equal"
	ModeFixed  = "fixed"
	ModeIncome = "income"
)

// Shared-account modes (settle_accounts.mode); no row = joint.
const (
	AccountJoint = "joint"
	AccountPayer = "payer"
)

// Contribution kinds.
const (
	KindCost    = "cost"
	KindDeposit = "deposit"
)

// Entry kinds and sources.
const (
	EntryTransfer   = "transfer"
	EntryAdjustment = "adjustment"
	SourceBank      = "bank"
	SourceManual    = "manual"
)

// Booking roles: how one of the caller's own bookings counts (the «my bookings» list).
const (
	RoleCost          = "cost"           // a household cost the caller paid
	RoleDeposit       = "deposit"        // money the caller moved into a joint account
	RoleSettlementOut = "settlement_out" // a transfer to the other member
	RoleSettlementIn  = "settlement_in"  // a transfer from the other member
	RoleJoint         = "joint"          // booked on a joint account: paid from the deposits
	RoleTransfer      = "transfer"       // between own accounts (or another transfer): counts nowhere
	RoleNotCounted    = "not_counted"    // a category the household does not count
	RoleExcluded      = "excluded"       // the caller said «never count»
)

// Override modes of a booking.
const (
	OverrideAuto    = "auto"
	OverrideInclude = "include"
	OverrideExclude = "exclude"
)

// Share reasons (Overview.ShareReason).
const (
	ReasonEqual         = "equal"
	ReasonFixed         = "fixed"
	ReasonIncome        = "income"
	ReasonIncomeMissing = "income_missing"
	ReasonSingle        = "single"
)

// DefaultCategories are the categories a new household counts (the migration's column default).
var DefaultCategories = []string{"housing", "groceries", "children", "insurance.household", "insurance.liability",
	"shopping.home"}

// SubjectSettle is the subject kind of the module's event (subject id = the household).
const SubjectSettle = "settle"

// KindUpdated is the module's event (ids only, household): a member's run, a setting or an entry
// changed what the page shows.
const KindUpdated = "settle.updated"

// KindSpecs declares the module's events.
func KindSpecs() []events.KindSpec {
	return []events.KindSpec{{Kind: KindUpdated, SubjectKind: SubjectSettle,
		Description: "the household's settle-up changed: a run, the split or an entry (ids only, household)"}}
}

// Errors the HTTP layer maps.
var (
	ErrNotFound  = errors.New("settle: not found")
	ErrInvalid   = errors.New("settle: invalid input")
	ErrForbidden = errors.New("settle: not allowed")
)

// Settings is the household's split as one member sees it.
type Settings struct {
	Mode        string
	FixedUserID uuid.UUID // uuid.Nil unless fixed
	FixedPct    decimal.Decimal
	// FixedShares are the members' shares in per cent (summing to 100) of the fixed split of a
	// household of three or more (N-way, ADR 0008 §5); empty in a household of two, which keeps
	// FixedUserID and FixedPct.
	FixedShares map[uuid.UUID]decimal.Decimal
	// Categories are the caller's own choice (DefaultCategories until they saved the split);
	// CountedCategories what every member chose — only those count, for everyone.
	Categories        []string
	CountedCategories []string
	// StartMonth is the household's (either member may move it); EffectiveStart the latest of it and
	// every member's own share_from — no run reads, and the ledger counts nothing, before it.
	StartMonth     time.Time
	EffectiveStart time.Time
	// createdMonth is the start a member who never saved the split agreed to.
	createdMonth time.Time
	Threshold    decimal.Decimal
	// Configured: a member saved the split; before that no to-do is opened.
	Configured bool
}

// Member is a household member as the page sees them.
type Member struct {
	ID          uuid.UUID
	Name        string
	SharePct    decimal.Decimal
	IncomeKnown bool
	CheckedAt   *time.Time
	// Net is the member's balance: positive, the others owe them; negative, they owe the others.
	Net decimal.Decimal
}

// Contribution is one member's monthly total of a kind and category.
type Contribution struct {
	OwnerID  uuid.UUID
	Month    time.Time
	Kind     string
	Category string
	Amount   decimal.Decimal
	Count    int
}

// Entry is a settlement or an adjustment.
type Entry struct {
	ID      uuid.UUID
	OwnerID uuid.UUID
	Kind    string
	Source  string
	PayerID uuid.UUID
	PayeeID uuid.UUID
	Amount  decimal.Decimal
	Day     time.Time
	Note    string
	TxID    uuid.UUID // uuid.Nil for a manual entry
	Counted bool      // false: a duplicate of the other member's record of the same transfer, or voided
	// Voided: a member said this bank transfer is not a settlement (this record, or the other
	// member's record of the same transfer); it counts nowhere.
	Voided   bool
	Recorded time.Time
}

// SharedAccount is a household account and how it counts.
type SharedAccount struct {
	ID      uuid.UUID
	Name    string
	OwnerID uuid.UUID
	Mode    string
}

// Balance is what the debtor owes the creditor.
type Balance struct {
	Amount     decimal.Decimal
	DebtorID   uuid.UUID
	CreditorID uuid.UUID
}

// Settled reports a balance below a cent.
func (b Balance) Settled() bool { return b.Amount.IsZero() }

// Transfer is one payment of the settle-up plan (N-way, ADR 0008 §5): the payer sends the payee
// the amount. The transfers of a plan settle every member's balance, at most N−1 of them.
type Transfer struct {
	PayerID uuid.UUID
	PayeeID uuid.UUID
	Amount  decimal.Decimal
	// Due: the payer owes at least the threshold in total, so the page proposes it and the payer's
	// to-do opens.
	Due bool
}

// Proposal is the settle-up the page suggests.
type Proposal struct {
	Amount           decimal.Decimal
	DebtorID         uuid.UUID
	CreditorID       uuid.UUID
	JointAccountID   uuid.UUID
	JointAccountName string
	JointAmount      decimal.Decimal
}

// MemberMonth is one member's figures of a month.
type MemberMonth struct {
	MemberID uuid.UUID
	Costs    decimal.Decimal
	Deposits decimal.Decimal
	Paid     decimal.Decimal
	Share    decimal.Decimal
	Delta    decimal.Decimal
}

// Month is the household's figures of a month (newest first in Overview).
type Month struct {
	Month      time.Time
	Total      decimal.Decimal
	Members    []MemberMonth
	Categories []Contribution
}

// Overview is the page.
type Overview struct {
	Settings    Settings
	Members     []Member
	ShareReason string
	// Balance and Proposal are the two-member figures: filled for a household of two, empty for any
	// other size (Members[].Net and Transfers are the N-way ones, filled for every size).
	Balance  Balance
	Proposal *Proposal
	// Settled: every member's balance is below a cent.
	Settled bool
	// Transfers settle every balance (greedy matching, at most N−1).
	Transfers []Transfer
	Months    []Month
	Entries   []Entry
	Accounts  []SharedAccount
}

// OwnBooking is one of the caller's own bookings and how it counts.
type OwnBooking struct {
	ID          uuid.UUID
	Day         time.Time
	Name        string
	AccountName string
	Amount      decimal.Decimal
	Category    string
	Role        string
	Counted     decimal.Decimal // positive for a cost or deposit
	Override    string
}

// RunResult counts what a run did.
type RunResult struct {
	Contributions, Entries int
	Changed                bool
	Task                   string // "created", "closed" or ""
}

// ---- ports ----

// DB runs fn in the caller's scope.
type DB interface {
	InScope(ctx context.Context, s scope.Scope, fn func(pgx.Tx) error) error
}

// ModuleDB adds the system path for the daily fan-out.
type ModuleDB interface {
	DB
	AsSystem(ctx context.Context, reason string, fn func(pgx.Tx) error) error
}

// Inserter enqueues jobs inside a transaction.
type Inserter interface {
	InsertTx(ctx context.Context, tx pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error)
}

// JobClient is Inserter plus batch inserts (the fan-out).
type JobClient interface {
	Inserter
	InsertManyTx(ctx context.Context, tx pgx.Tx, params []river.InsertManyParams) ([]*rivertype.JobInsertResult, error)
}

// Account is a bank account (or cash wallet) the caller sees, with its full IBAN (cmd adapter over
// finance). Only the run reads IBANs; they never leave the module unhashed.
type Account struct {
	ID      uuid.UUID
	OwnerID uuid.UUID
	Name    string
	IBAN    string
	Shared  bool
}

// Accounts lists the accounts visible in the caller's scope.
type Accounts interface {
	SettleAccounts(ctx context.Context, s scope.Scope) ([]Account, error)
}

// Bookings are finance's bookings with categories, splits and story netting (finance/port).
type Bookings interface {
	Outflows(ctx context.Context, s scope.Scope, f finport.OutflowFilter) ([]finport.Outflow, error)
}

// Income gives the caller's average net pay (Auszahlungsbetrag) over their last payslips, and how
// many it averaged (0: none). Read in the caller's scope only (cmd adapter over payroll/port.Salary).
type Income interface {
	NetIncome(ctx context.Context, s scope.Scope) (decimal.Decimal, int, error)
}

// Tasks creates and closes to-dos (tasks/port).
type Tasks interface {
	tasksport.Creator
	tasksport.Closer
}

// Sealer seals the net income (platform/crypto).
type Sealer interface {
	Seal(plaintext []byte, ad crypto.AD) (string, error)
	Open(sealed string, ad crypto.AD) ([]byte, error)
}
