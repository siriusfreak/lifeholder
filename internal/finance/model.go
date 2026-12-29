package finance

import (
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Subject kinds of the finance records (events, citations, chunks).
const (
	SubjectTransaction = "transaction"
	SubjectAccount     = "account"
	SubjectConnection  = "bank_connection"
	SubjectLinkAttempt = "bank_link_attempt"
	// SubjectExtraction is mail's subject kind of a receipt, order, offer or invoice (the matcher's
	// verdict and links are about it).
	SubjectExtraction = "mail_extraction"
)

// Errors of the use cases; the HTTP layer maps them to problem codes.
var (
	ErrNotFound       = errors.New("finance: not found")
	ErrForbidden      = errors.New("finance: only the owner may do this")
	ErrBadCursor      = errors.New("finance: bad cursor")
	ErrNotConfigured  = errors.New("finance: Enable Banking is not configured")
	ErrNotLinked      = errors.New("finance: the account is not linked to a bank")
	ErrNeedAccount    = errors.New("finance: the file does not name its account")
	ErrConsentExpired = errors.New("finance: bank consent expired or revoked")
	ErrSharedBySpouse = errors.New("finance: the account is already shared by the other household member")
	// ErrNotWhitelisted: the Enable Banking application runs in restricted mode and the bank's
	// accounts are not linked in its Control Panel yet.
	ErrNotWhitelisted   = errors.New("finance: link this bank in the Enable Banking Control Panel first")
	ErrWrongCredentials = errors.New("finance: the bank rejected the login data")
	ErrUnknownBank      = errors.New("finance: the bank is not offered in this country")
)

// AccountSource is where an account's transactions come from.
type AccountSource string

// Account sources.
const (
	AccountEnableBanking AccountSource = "enablebanking"
	AccountFile          AccountSource = "file"
)

// Transaction sources.
const (
	TxEnableBanking TxSource = "enablebanking"
	TxCSV           TxSource = "csv"
)

// CategorySource is the pipeline step (or person) that set a category.
type CategorySource string

// Category sources, in pipeline order; user is a correction by hand.
const (
	SourceHardRule CategorySource = "rule"
	SourceMerchant CategorySource = "merchant"
	SourceUserRule CategorySource = "user_rule"
	SourceKNN      CategorySource = "knn"
	SourceLLM      CategorySource = "llm"
	SourceUser     CategorySource = "user"
	// SourcePair: the booking is one side of a movement between own accounts (pairs.go).
	SourcePair CategorySource = "pair"
)

// ConnectionStatus of a bank connection.
type ConnectionStatus string

// Connection statuses.
const (
	ConnActive  ConnectionStatus = "active"
	ConnExpired ConnectionStatus = "expired"
	ConnRevoked ConnectionStatus = "revoked"
	ConnError   ConnectionStatus = "error"
	// ConnReplaced: a later login at the same bank took over all its accounts; its session was
	// ended. It is not listed, synced or reminded about.
	ConnReplaced ConnectionStatus = "replaced"
)

// Account is a bank account.
type Account struct {
	ID            uuid.UUID
	OwnerID       uuid.UUID
	HouseholdID   uuid.UUID
	Visibility    scope.Visibility
	Source        AccountSource
	ConnectionID  *uuid.UUID
	ProviderUID   string
	IBAN          string
	Name          string
	BankName      string
	Currency      string
	Balance       *decimal.Decimal
	BalanceAt     *time.Time
	LastSyncedAt  *time.Time
	LastSyncError string
	SyncedThrough *time.Time
	Kind          AccountKind
	KindManual    bool
	ProviderType  string
	CreatedAt     time.Time
	UpdatedAt     time.Time

	// From the connection, when there is one the viewer may see (the owner).
	ConnectionStatus ConnectionStatus
	ConsentUntil     *time.Time
	TxCount          int64
	// LinkedCount is how many of its bookings the viewer sees paired with another account's.
	LinkedCount int64
}

// Transaction is one booked bank transaction.
type Transaction struct {
	ID          uuid.UUID
	OwnerID     uuid.UUID
	HouseholdID uuid.UUID
	// Visibility is private for every hidden booking, also one hidden from only some members whose
	// row the others still read (hide.go): whatever is derived from it stays private.
	Visibility         scope.Visibility
	AccountID          uuid.UUID
	AccountName        string
	BookingDate        time.Time
	ValueDate          *time.Time
	Amount             decimal.Decimal
	Currency           string
	Counterparty       string
	CounterpartyIBAN   string
	CreditorID         string
	MandateRef         string
	Purpose            string
	BankTxCode         string
	Source             TxSource
	MerchantKey        string
	MerchantName       string
	CategoryKey        string
	CategorySource     CategorySource
	CategoryConfidence *float64
	SuggestedCategory  string
	TaxTag             TaxTag
	NeedsReview        bool
	IsTransfer         bool
	CreatedAt          time.Time
	// DisplayName is the counterparty, or a name derived for a nameless booking (see names.go).
	DisplayName string
	NameSource  NameSource
	// ReceiptCount is how many mail receipts/invoices/orders the viewer sees linked to it (paid or
	// refunded by it).
	ReceiptCount int
	// Pair is the booking on another own account this one is paired with (nil: none visible).
	Pair *TxPair
	// PairOverride is the owner's decision (internal, spending) or "".
	PairOverride PairOverride
	// PairHint says why a booking that looks like a card settlement or a PayPal/Klarna payment has
	// no counterpart ("" when it has one or does not look like one). Set by GetTransaction.
	PairHint string
	// BrokerLink is the broker deposit or withdrawal this booking is paired with (nil: none visible).
	BrokerLink *TxBrokerLink
	// HiddenBy is set when the owner hid this booking of a shared account from other members
	// (hide.go): by hand or by one of their hiding rules (HiddenRuleID). HiddenFrom names the members
	// when it is hidden from only some of them (empty: from everyone else). Only the owner reads the
	// mark: a member who still sees a booking hidden from others reads it as a private one without it.
	HiddenBy     HiddenBy
	HiddenRuleID *uuid.UUID
	HiddenFrom   []uuid.UUID
}

// PairKind is what a pair of bookings is.
type PairKind string

// Pair kinds (pairs.go).
const (
	PairTransfer       PairKind = "transfer"
	PairCardSettlement PairKind = "card_settlement"
	PairWalletFunding  PairKind = "wallet_funding"
	PairWalletPurchase PairKind = "wallet_purchase"
	// PairDuplicate: the owner confirmed that a is b imported twice (review.go); a counts nowhere.
	PairDuplicate PairKind = "duplicate"
)

// PairOverride is the owner's decision about a booking.
type PairOverride string

// Pair overrides; "" = automatic.
const (
	OverrideInternal PairOverride = "internal"
	OverrideSpending PairOverride = "spending"
)

// TxPair is the counterpart of a paired booking.
type TxPair struct {
	ID   uuid.UUID
	Kind PairKind
	// Role is "a" (the side that leaves: the bank debit) or "b".
	Role             string
	OtherID          uuid.UUID
	OtherAccountID   uuid.UUID
	OtherAccountName string
	OtherAccountKind AccountKind
	OtherBankName    string
	OtherDate        time.Time
	OtherAmount      decimal.Decimal
	OtherCurrency    string
	OtherName        string
	// Manual: confirmed by hand in the review queue (the pairing run keeps it).
	Manual bool
}

// TxBrokerLink is the broker's record of a bank transfer to or from a broker account (an
// evidence_links row transaction → broker_event, role transfer_pair).
type TxBrokerLink struct {
	ID      uuid.UUID // the link
	EventID uuid.UUID // the invest broker_event (deposit or withdrawal)
	Manual  bool
	// The event, filled by GetTransaction when invest is wired (zero otherwise).
	Broker       string
	AccountLabel string
	Date         *time.Time
	Amount       decimal.Decimal
	Currency     string
}

// Pair hints.
const (
	HintCardNotConnected   = "card_not_connected"
	HintWalletNotConnected = "wallet_not_connected"
	HintNoCounterpart      = "no_counterpart"
)

// Import is one uploaded statement file.
type Import struct {
	ID          uuid.UUID
	AccountID   uuid.UUID
	AccountName string
	Format      string
	Filename    string
	Imported    int
	Duplicates  int
	// SkippedOld counts rows booked before the household's "load data since" date.
	SkippedOld int
	// SkippedRows are the file's rows the person left out after the preview (§9.66).
	SkippedRows []int
	CreatedAt   time.Time
}

// Connection is a bank connection (Enable Banking session) of the caller.
type Connection struct {
	ID         uuid.UUID
	OwnerID    uuid.UUID
	BankName   string
	Country    string
	Status     ConnectionStatus
	ValidUntil time.Time
	Accounts   []string
	// LastSyncedAt is the latest sync of its accounts; nil before the first one.
	LastSyncedAt *time.Time
	CreatedAt    time.Time
}

// LinkStatus of a link attempt.
type LinkStatus string

// Link attempt statuses.
const (
	LinkPending    LinkStatus = "pending"
	LinkAuthorized LinkStatus = "authorized"
	LinkCompleted  LinkStatus = "completed"
	LinkFailed     LinkStatus = "failed"
)

// LinkAttempt is one "connect bank" attempt.
type LinkAttempt struct {
	ID           uuid.UUID
	OwnerID      uuid.UUID
	BankName     string
	Country      string
	Status       LinkStatus
	Error        string
	Tries        int
	ValidUntil   time.Time
	ConnectionID *uuid.UUID
	CreatedAt    time.Time
}

// ListScope narrows lists to my rows, shared rows or everything visible.
type ListScope string

// List scopes.
const (
	ListMine      ListScope = "mine"
	ListHousehold ListScope = "household"
	ListAll       ListScope = "all"
)

// Valid reports whether s is a known scope ("" counts as all).
func (s ListScope) Valid() bool {
	return s == "" || s == ListMine || s == ListHousehold || s == ListAll
}

func (s ListScope) orAll() ListScope {
	if s == "" {
		return ListAll
	}
	return s
}
