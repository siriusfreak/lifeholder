package invest

import (
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/invest/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Subject kinds of this module's events and citations.
const (
	SubjectAccount  = "broker_account"
	SubjectEvent    = "broker_event"
	SubjectPosition = "position"
	SubjectImport   = "broker_import"
	SubjectIBKR     = "ibkr_connection"
)

// Errors the HTTP layer maps to problems.
var (
	ErrNotFound   = errors.New("invest: not found")
	ErrForbidden  = errors.New("invest: only the owner may change this")
	ErrNoIBKR     = errors.New("invest: no IBKR connection")
	ErrBadCursor  = errors.New("invest: bad cursor")
	ErrNoSealer   = errors.New("invest: secret sealing is not configured")
	ErrNoDocument = errors.New("invest: document storage is not configured")
)

// FundCategory is the InvStG §2 category; it lives in the port because tax reads it.
type FundCategory = port.FundCategory

// Sources (broker_events.source, broker_imports.source).
const (
	SourcePDF    Source = "broker_pdf"
	SourceManual Source = "manual"
)

// Account is a depot / brokerage account of one person.
type Account struct {
	ID           uuid.UUID
	OwnerID      uuid.UUID
	HouseholdID  uuid.UUID
	Visibility   scope.Visibility
	Broker       Broker
	AccountRef   string
	Label        string
	Domestic     bool
	BaseCurrency string
	LastImportAt *time.Time
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// Instrument is a security as one owner classified it.
type Instrument struct {
	ID           uuid.UUID
	OwnerID      uuid.UUID
	Visibility   scope.Visibility
	ISIN         string
	Symbol       string
	Name         string
	Currency     string
	Kind         InstrumentKind
	FundCategory FundCategory // "" for non-funds
	Confirmed    bool
}

// Teilfreistellung is the partial exemption rate of the instrument (0 for non-funds).
func (i Instrument) Teilfreistellung() decimal.Decimal {
	if !i.Kind.IsFund() {
		return decimal.Zero
	}
	return i.FundCategory.Teilfreistellung()
}

// Event is one stored broker event.
type Event struct {
	ID          uuid.UUID
	OwnerID     uuid.UUID
	Visibility  scope.Visibility
	AccountID   uuid.UUID
	Instrument  *Instrument
	Kind        EventKind
	TradeDate   time.Time
	Quantity    decimal.Decimal
	Price       decimal.Decimal
	Currency    string
	Amount      decimal.Decimal
	Fee         decimal.Decimal
	FXRate      decimal.Decimal
	AmountEUR   decimal.Decimal
	FeeEUR      decimal.Decimal
	TaxEUR      decimal.Decimal
	KapEStEUR   *decimal.Decimal
	SoliEUR     *decimal.Decimal
	KiStEUR     *decimal.Decimal
	Description string
	Source      Source
	SourceID    string
	CreatedAt   time.Time
	// Lots are the original acquisitions behind a transfer_in, entered by its owner (nil: none),
	// or inherited from the sending account of an internal transfer.
	Lots []TransferLot
	// Linked is the other side of an internal transfer between two IBKR accounts of the owner
	// (nil: not one). LinkedAccount and LinkedLabel name the other account when the caller sees it.
	Linked        *uuid.UUID
	LinkedAccount *uuid.UUID
	LinkedLabel   string
	// FromPlan marks the receiving side of a transfer out of a share plan (set by transferEvent):
	// the owner may still enter or remove lots of their own, which win over the inherited ones.
	FromPlan bool
	seq      int64 // insertion order, for the list cursor
}

// Internal reports whether e is one side of an internal transfer between the owner's accounts.
func (e Event) Internal() bool { return e.Linked != nil }

// HasUserLots reports whether e carries acquisition lots the owner entered.
func (e Event) HasUserLots() bool {
	for _, l := range e.Lots {
		if !l.Inherited() {
			return true
		}
	}
	return false
}

// TransferLot is one original acquisition of units that later arrived by a depot transfer: the
// ledger treats its units as bought on AcquiredOn for CostEUR (incl. fees).
type TransferLot struct {
	ID         uuid.UUID
	EventID    uuid.UUID
	Position   int
	AcquiredOn time.Time
	Quantity   decimal.Decimal
	// CostKnown is false for an explicit "unknown cost" remainder: no price, no gain on its sale.
	CostKnown bool
	Currency  string
	Price     *decimal.Decimal // per unit in Currency, excl. fees (as entered)
	Total     *decimal.Decimal // in Currency, excl. fees (as entered)
	Fees      decimal.Decimal  // in Currency
	FXRate    decimal.Decimal  // EUR per unit of Currency
	CostEUR   decimal.Decimal  // Anschaffungskosten incl. fees; zero when unknown
	Note      string
	// InheritedFrom is the sending transfer_out of an internal transfer whose FIFO lots this lot
	// copies (nil: the owner entered it). OriginEvent/OriginKind/OriginSource say where the units
	// were first acquired (a buy or transfer_in, possibly in the other account) and how its cost is
	// known; VPPerUnit carries the Vorabpauschalen already taxed per unit.
	InheritedFrom *uuid.UUID
	OriginEvent   *uuid.UUID
	OriginKind    EventKind
	OriginSource  string
	VPPerUnit     decimal.Decimal
	// SourcePayslipID is the payslip whose RSU/ESPP geldwerter Vorteil the owner took as this lot's
	// cost (nil: entered otherwise).
	SourcePayslipID *uuid.UUID
}

// Inherited reports whether the lot was copied from the sending account of an internal transfer.
func (l TransferLot) Inherited() bool { return l.InheritedFrom != nil }

// IsManualTransfer reports whether e is a transfer the user entered by hand (deleting its lots
// deletes it).
func (e Event) IsManualTransfer() bool {
	return e.Kind == KindTransferIn && e.Source == SourceManual && strings.HasPrefix(e.SourceID, manualTransferPrefix)
}

// manualTransferPrefix marks transfer_in events entered by hand.
const manualTransferPrefix = "transfer:"

// OpenLot is a part of a holding still held, in FIFO order (oldest acquisition first).
type OpenLot struct {
	EventID  uuid.UUID
	Kind     EventKind  // buy or transfer_in
	Acquired time.Time  // original acquisition date
	Received *time.Time // the transfer date, for units that arrived by transfer
	Quantity decimal.Decimal
	CostEUR  decimal.Decimal // zero when unknown
	// CostSource: trade (a buy), user (acquisition lots the owner entered), broker (the cost the
	// broker reported with the transfer), vest (a plan's vest or ESPP purchase), unknown.
	CostSource string
	Note       string
	// Internal marks units that came over from another of the owner's IBKR accounts; SourceEvent is
	// then the event that first acquired them (a buy or transfer_in in the sending account), whose
	// lots the owner edits there. Via is the receiving transfer_in.
	Internal    bool
	SourceEvent *uuid.UUID
	Via         *uuid.UUID
}

// Lot cost sources.
const (
	CostTrade  = "trade"
	CostUser   = "user"
	CostBroker = "broker"
	// CostVest: a plan's vest or ESPP purchase booked as a transfer_in (EquatePlus, §9.75): its
	// amount is the value taxed as wage, the Anschaffungskosten — known, not a broker's guess.
	CostVest    = "vest"
	CostUnknown = "unknown"
)

// Position is the derived holding of one instrument in one account.
type Position struct {
	ID          uuid.UUID
	OwnerID     uuid.UUID
	Visibility  scope.Visibility
	AccountID   uuid.UUID
	Broker      Broker
	AccountName string
	Instrument  Instrument
	Quantity    decimal.Decimal
	CostEUR     decimal.Decimal // Anschaffungskosten of the units of known cost
	// UnknownCostQty counts the units whose cost the owner marked unknown: CostEUR leaves them
	// out, so a gain against CostEUR (or a value at cost) is not meaningful while it is positive.
	UnknownCostQty decimal.Decimal
	PriceEUR       *decimal.Decimal
	PriceAsOf      *time.Time
	PriceSource    string // "mark" | "trade" | ""
	// Lots are the open FIFO lots (filled by Service.Positions; nil from the stored row alone).
	Lots []OpenLot
	// LotNotices are transfers from the share plan whose lots the owner entered differ from the
	// vests' (filled by Service.Positions).
	LotNotices []LotNotice
}

// ValueEUR is the market value, or the cost basis when no price is known.
func (p Position) ValueEUR() decimal.Decimal {
	if p.PriceEUR == nil {
		return p.CostEUR
	}
	return p.PriceEUR.Mul(p.Quantity).Round(2)
}

// ImportStatus is the state of an import run.
type ImportStatus string

// Import states.
const (
	ImportQueued  ImportStatus = "queued"
	ImportRunning ImportStatus = "running"
	ImportDone    ImportStatus = "done"
	ImportFailed  ImportStatus = "failed"
)

// Import is one import run.
type Import struct {
	ID         uuid.UUID
	OwnerID    uuid.UUID
	Visibility scope.Visibility
	AccountID  *uuid.UUID
	Source     Source
	Status     ImportStatus
	Filename   string
	DocumentID *uuid.UUID
	Added      int
	Duplicates int
	Skipped    int
	ErrorCode  string
	Details    ImportDetails
	FinishedAt *time.Time
	CreatedAt  time.Time
}

// ImportDetails is what an IBKR run learnt from the Flex Web Service (stored as JSON; counts,
// dates and codes only).
// FlexIssue is one error answer of the Flex Web Service: never the token or a reference code.
type FlexIssue struct {
	Op      string `json:"op,omitempty"`
	Code    string `json:"code"`
	Message string `json:"message,omitempty"`
	At      string `json:"at"` // RFC 3339
	Window  string `json:"window,omitempty"`
	Attempt int    `json:"attempt,omitempty"`
}

type ImportDetails struct {
	// Windows is the number of date ranges requested; Unavailable how many IBKR answered with
	// "statement not available" (days before the account existed).
	Windows     int          `json:"windows,omitempty"`
	Unavailable int          `json:"unavailable,omitempty"`
	Statements  int          `json:"statements,omitempty"`
	From        string       `json:"from,omitempty"` // YYYY-MM-DD, first day covered by a statement
	To          string       `json:"to,omitempty"`
	Trades      SectionCount `json:"trades"`
	Cash        SectionCount `json:"cash"`
	Corporate   SectionCount `json:"corporate"`
	Positions   int          `json:"positions,omitempty"`
	Prices      int          `json:"prices,omitempty"`
	// Reconciled counts transfer events booked (or replaced) to match IBKR's open positions.
	Reconciled int `json:"reconciled,omitempty"`
	// Notice is a code for the UI: no_activity (statements without rows), statement_unavailable
	// (IBKR had no statement for the most recent range), positions_unchecked (holdings were not
	// compared with IBKR: no current, complete Open Positions list), new_account (the query returned an
	// account it had not returned before: the run starts over from history_start for it).
	Notice string `json:"notice,omitempty"`
	// FlexError is IBKR's latest error answer in this run (a retry may still succeed): which call,
	// its numeric code and IBKR's fixed message, for the person and for diagnosis.
	FlexError *FlexIssue `json:"flex_error,omitempty"`
	// Accounts breaks the run down per IBKR account (one Flex query may return several), sorted by
	// account number.
	Accounts []AccountDetails `json:"accounts,omitempty"`
	// EquatePlus allocations and transfers (§9.75): the vest or transfer booked, how many transfers
	// of the plan were linked to the receiving broker, and note codes (vest_value_differs,
	// tax_differs, tax_from_payroll, tax_paid_overridden, transfer_already_booked,
	// transfer_not_received).
	Vest     *VestDetails     `json:"vest,omitempty"`
	Transfer *TransferDetails `json:"transfer,omitempty"`
	Linked   int              `json:"linked,omitempty"`
	Notes    []string         `json:"notes,omitempty"`
	// Vests and Transfers are what a completed-transactions export booked, one per order.
	Vests     []VestDetails     `json:"vests,omitempty"`
	Transfers []TransferDetails `json:"transfers,omitempty"`
}

// VestDetails is the vest an allocations download booked: the payslip month it matched (YYYY-MM,
// "" none), its day and where the day came from, the gross shares, the shares sold to cover and how
// the tax was paid.
//
// Basis says where the cost basis came from (BasisPayslip, BasisPlan) and BasisEUR what it is;
// SaleEUR is the sell-to-cover's proceeds. MovedFrom is the day a vest booked from another file
// had before the plan's own record moved it; Reference the plan's order reference; Notes per-order
// codes of a completed-transactions export (vest_booked_elsewhere, basis_plan_price, …).
type VestDetails struct {
	Month      string   `json:"month,omitempty"`
	Date       string   `json:"date"`
	DateSource string   `json:"date_source"`
	Shares     string   `json:"shares"`
	SoldShares string   `json:"sold_shares"`
	TaxPaid    string   `json:"tax_paid"`
	Basis      string   `json:"basis,omitempty"`
	BasisEUR   string   `json:"basis_eur,omitempty"`
	SaleEUR    string   `json:"sale_eur,omitempty"`
	MovedFrom  string   `json:"moved_from,omitempty"`
	Reference  string   `json:"reference,omitempty"`
	Notes      []string `json:"notes,omitempty"`
}

// TransferDetails is a transfer out of the plan booked: day, its source, shares, the destination the
// confirmation names and the receiving account's label when found.
type TransferDetails struct {
	Date              string `json:"date"`
	DateSource        string `json:"date_source"`
	Shares            string `json:"shares"`
	Destination       string `json:"destination,omitempty"`
	DestinationBroker string `json:"destination_broker,omitempty"`
	Receiving         string `json:"receiving,omitempty"`
	Reference         string `json:"reference,omitempty"`
	Duplicate         bool   `json:"duplicate,omitempty"`
}

// AccountDetails is one IBKR account's share of a run.
type AccountDetails struct {
	Ref        string       `json:"ref"`
	Statements int          `json:"statements,omitempty"`
	From       string       `json:"from,omitempty"`
	To         string       `json:"to,omitempty"`
	Trades     SectionCount `json:"trades"`
	Cash       SectionCount `json:"cash"`
	Corporate  SectionCount `json:"corporate"`
	Positions  int          `json:"positions,omitempty"`
	Prices     int          `json:"prices,omitempty"`
	Reconciled int          `json:"reconciled,omitempty"`
}

func (d *ImportDetails) account(ref string) *AccountDetails {
	for i := range d.Accounts {
		if d.Accounts[i].Ref == ref {
			return &d.Accounts[i]
		}
	}
	d.Accounts = append(d.Accounts, AccountDetails{Ref: ref})
	slices.SortFunc(d.Accounts, func(a, b AccountDetails) int { return strings.Compare(a.Ref, b.Ref) })
	for i := range d.Accounts {
		if d.Accounts[i].Ref == ref {
			return &d.Accounts[i]
		}
	}
	return nil
}

func mergeDay(cur *string, t time.Time, earlier bool) {
	if t.IsZero() {
		return
	}
	s := t.Format(time.DateOnly)
	if *cur == "" || (earlier && s < *cur) || (!earlier && s > *cur) {
		*cur = s
	}
}

// addStats merges one response's statistics.
func (d *ImportDetails) addStats(s FlexStats) {
	d.Statements += s.Statements
	mergeDay(&d.From, s.From, true)
	mergeDay(&d.To, s.To, false)
	for ref, as := range s.Accounts {
		a := d.account(ref)
		a.Statements += as.Statements
		mergeDay(&a.From, as.From, true)
		mergeDay(&a.To, as.To, false)
		a.Trades.Read += as.Trades.Read
		a.Trades.Skipped += as.Trades.Skipped
		a.Cash.Read += as.Cash.Read
		a.Cash.Skipped += as.Cash.Skipped
		a.Corporate.Read += as.Corporate.Read
		a.Corporate.Skipped += as.Corporate.Skipped
		a.Positions += as.Positions
		a.Prices += as.Prices
	}
	d.Trades.Read += s.Trades.Read
	d.Trades.Skipped += s.Trades.Skipped
	d.Cash.Read += s.Cash.Read
	d.Cash.Skipped += s.Cash.Skipped
	d.Corporate.Read += s.Corporate.Read
	d.Corporate.Skipped += s.Corporate.Skipped
	d.Positions += s.Positions
	d.Prices += s.Prices
}

// IBKRStatus is the state of an IBKR connection.
type IBKRStatus string

// Connection states.
const (
	IBKRActive     IBKRStatus = "active"
	IBKRNeedsToken IBKRStatus = "needs_token"
	IBKRError      IBKRStatus = "error"
)

// IBKRConnection is one of the caller's Flex connections (one IBKR login: token + query) without
// its token.
type IBKRConnection struct {
	ID         uuid.UUID
	OwnerID    uuid.UUID
	Label      string
	QueryID    string
	Status     IBKRStatus
	ErrorCode  string
	LastSyncAt *time.Time
	// CoveredFrom..CoveredTo is the range of days imported so far (nil before the first sync).
	CoveredFrom *time.Time
	CoveredTo   *time.Time
	// AccountRefs are the IBKR accounts the query returned so far; Accounts the matching broker
	// accounts (filled by Service.IBKRConnections).
	AccountRefs []string
	Accounts    []Account
	// LastRun is the newest import run of this connection (nil when none).
	LastRun   *Import
	CreatedAt time.Time
}

// IBKRPatch changes a connection; nil fields stay. A new token or query id re-activates it and
// queues a sync.
type IBKRPatch struct {
	Label   *string
	Token   *string
	QueryID *string
}

// MaxIBKRConnections bounds a person's IBKR logins.
const MaxIBKRConnections = 10

// ISINCountry is the ISIN's country prefix.
func ISINCountry(isin string) string {
	if len(isin) < 2 {
		return ""
	}
	return isin[:2]
}
