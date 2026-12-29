package finance

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// AccountCash is the Outflow.AccountKind of a booking on a cash wallet (§9.48): paid in cash, so
// never a §35a payment (§35a Abs. 5 Satz 3 EStG asks for a payment to the provider's account).
const AccountCash = "cash"

// Cash entry kinds.
const (
	CashKindSpend      = "spend"      // a spending (or, with a positive amount, money received in cash)
	CashKindWithdrawal = "withdrawal" // an ATM withdrawal feeding the wallet
	CashKindAdjustment = "adjustment" // the difference a count booked
	CashKindOpening    = "opening"    // what was in the wallet when it was created
)

// CashWallet is a cash wallet visible to the caller with its balance (every booking on it).
type CashWallet struct {
	ID       uuid.UUID
	OwnerID  uuid.UUID
	Shared   bool
	Name     string
	Currency string
	Balance  decimal.Decimal
	// MonthIn / MonthOut are this month's withdrawals and spending (positive numbers).
	MonthIn, MonthOut decimal.Decimal
	Entries           int
	// Feeds: the caller's own ATM withdrawals feed this wallet (since FeedSince).
	Feeds     bool
	FeedSince *time.Time
	// LastCount is the latest count of the wallet («сверить наличные»), nil = never counted.
	LastCount *CashCount
	// OtherEntries: the other member booked in it (a household wallet then cannot be unshared or
	// deleted).
	OtherEntries bool
}

// CashCount is one count of a wallet.
type CashCount struct {
	ID         uuid.UUID
	OwnerID    uuid.UUID
	CountedOn  time.Time
	Counted    decimal.Decimal
	Expected   decimal.Decimal
	Difference decimal.Decimal // counted − expected
	Adjustment *uuid.UUID
}

// CashEntry is one booking on a cash wallet. Amount is signed: spending is negative.
type CashEntry struct {
	ID          uuid.UUID
	WalletID    uuid.UUID
	WalletName  string
	OwnerID     uuid.UUID
	Shared      bool
	Kind        string // Cash* kinds
	Date        time.Time
	Amount      decimal.Decimal
	Currency    string
	CategoryKey string
	TaxTag      string
	Note        string
	CreatedAt   time.Time
	// BankTxID is the bank debit of a withdrawal (visible to the caller), BankAccount its account.
	BankTxID    *uuid.UUID
	BankAccount string
	// ReceiptDocs are the receipt documents linked to the entry (photo taken with it, or matched).
	ReceiptDocs []uuid.UUID
	// ReceiptPending: a photo was taken with the entry and its extraction is not done yet.
	ReceiptPending bool
	// Cash35a: the category or tag claims §35a, which a cash payment never gets (warning only).
	Cash35a bool
}

// CashEntryInput is a new entry from the quick form (or its offline queue).
type CashEntryInput struct {
	WalletID uuid.UUID
	// ClientID makes a retried POST idempotent (the offline queue's id).
	ClientID    string
	Date        time.Time
	Amount      decimal.Decimal // positive
	Inflow      bool            // money received in cash instead of spent
	CategoryKey string
	Note        string
	// ReceiptDocID is a document the caller uploaded (the photo) or one of their receipt documents;
	// checked by the caller of the port. ReceiptMailID is one of the caller's mail receipts the
	// entry pays (from UnrecordedCashReceipts): matched by hand once the entry is stored.
	ReceiptDocID  *uuid.UUID
	ReceiptMailID *uuid.UUID
}

// CashReceipt is one of the caller's receipts the matcher left unmatched because it says it was
// paid in cash (reason cash): a cash entry is missing for it.
type CashReceipt struct {
	ID       uuid.UUID
	Source   string // mail | document
	Merchant string
	Total    decimal.Decimal
	Currency string
	Date     time.Time
}

// CashEntryPatch changes an own spending entry; nil fields stay.
type CashEntryPatch struct {
	Date        *time.Time
	Amount      *decimal.Decimal // positive
	Inflow      *bool
	CategoryKey *string
	Note        *string
}

// CashEntryFilter narrows the entries.
type CashEntryFilter struct {
	WalletID uuid.UUID // uuid.Nil = every visible wallet
	From, To time.Time // inclusive; zero = open
	Limit    int
}

// CashWalletInput creates a wallet.
type CashWalletInput struct {
	Name    string
	Shared  bool
	Opening decimal.Decimal // ≥ 0
	// Feed makes the caller's own ATM withdrawals since FeedSince (today when nil) feed it.
	Feed      bool
	FeedSince *time.Time
}

// CashWalletPatch changes a wallet; nil fields stay. Name and Shared are the owner's; Feed and
// FeedSince are the caller's own preference.
type CashWalletPatch struct {
	Name      *string
	Shared    *bool
	Feed      *bool
	FeedSince *time.Time
}

// CashWithdrawal is a bank debit categorised as a cash withdrawal, visible to the caller.
type CashWithdrawal struct {
	TxID        uuid.UUID
	OwnerID     uuid.UUID
	AccountID   uuid.UUID
	AccountName string
	Shared      bool
	Date        time.Time
	Amount      decimal.Decimal // positive
	Currency    string
	Name        string
	// WalletID is the wallet it feeds (nil: none); Skipped = the owner said it is not wallet cash.
	WalletID   *uuid.UUID
	WalletName string
	Skipped    bool
	// Linkable: the caller may feed it into a wallet or take it out.
	Linkable bool
}

// CashBook is what finance offers the cash module (§9.48), always in the caller's scope.
type CashBook interface {
	CashWallets(ctx context.Context, s scope.Scope) ([]CashWallet, error)
	CreateCashWallet(ctx context.Context, s scope.Scope, in CashWalletInput) (CashWallet, error)
	UpdateCashWallet(ctx context.Context, s scope.Scope, id uuid.UUID, p CashWalletPatch) (CashWallet, error)
	DeleteCashWallet(ctx context.Context, s scope.Scope, id uuid.UUID) error
	CashEntries(ctx context.Context, s scope.Scope, f CashEntryFilter) ([]CashEntry, error)
	AddCashEntry(ctx context.Context, s scope.Scope, in CashEntryInput) (CashEntry, bool, error)
	UpdateCashEntry(ctx context.Context, s scope.Scope, id uuid.UUID, p CashEntryPatch) (CashEntry, error)
	DeleteCashEntry(ctx context.Context, s scope.Scope, id uuid.UUID) error
	// RecentCashCategories are the caller's most used categories of recent cash entries, best first.
	RecentCashCategories(ctx context.Context, s scope.Scope, n int) ([]string, error)
	CashWithdrawals(ctx context.Context, s scope.Scope, since time.Time) ([]CashWithdrawal, error)
	LinkCashWithdrawal(ctx context.Context, s scope.Scope, txID, walletID uuid.UUID) error
	UnlinkCashWithdrawal(ctx context.Context, s scope.Scope, txID uuid.UUID) error
	// CountCash records a count of the wallet and books the difference to the balance as an
	// adjustment entry of the caller (none when it matches).
	CountCash(ctx context.Context, s scope.Scope, walletID uuid.UUID, counted decimal.Decimal) (CashCount, error)
	CashCounts(ctx context.Context, s scope.Scope, walletID uuid.UUID, limit int) ([]CashCount, error)
	// UnrecordedCashReceipts are the caller's own receipts paid in cash that no entry matches yet.
	UnrecordedCashReceipts(ctx context.Context, s scope.Scope) ([]CashReceipt, error)
}

// Errors of the cash book the cash module maps to HTTP problems (errors.Is).
var (
	ErrCashNotFound  = errors.New("cash: not found")
	ErrCashInvalid   = errors.New("cash: invalid input")
	ErrCashForbidden = errors.New("cash: only the owner may do this")
	// ErrCashOtherMembersEntries: another member booked or counted in the household wallet.
	ErrCashOtherMembersEntries = errors.New("cash: another household member has entries in this wallet")
	// ErrCashSpouseEntries is ErrCashOtherMembersEntries under its name of the two-member releases
	// (ADR 0008 §7): the same error, so errors.Is matches either. The APIs still answer it with the
	// reason spouse_entries; the catalogue's other_members_entries means the same and replaces it.
	ErrCashSpouseEntries = ErrCashOtherMembersEntries
)
