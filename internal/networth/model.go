package networth

import (
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// ItemKind is what an item of the net worth is.
type ItemKind string

// Item kinds.
const (
	ItemBank       ItemKind = "bank"       // a finance account (checking, savings, card, wallet, BNPL)
	ItemBroker     ItemKind = "broker"     // an invest broker account
	ItemAsset      ItemKind = "asset"      // a manual asset
	ItemLiability  ItemKind = "liability"  // a manual liability
	ItemReceivable ItemKind = "receivable" // a claim from the receivables port (Kaution)
)

// Valid reports whether k is a kind shares may be set for.
func (k ItemKind) shareable() bool {
	return k == ItemBank || k == ItemBroker || k == ItemAsset || k == ItemLiability
}

// Class is the line of the breakdown an item's value falls on (on a given day).
type Class string

// Classes.
const (
	ClassCash        Class = "cash"
	ClassSavings     Class = "savings"
	ClassBroker      Class = "broker"
	ClassAssets      Class = "assets"
	ClassReceivables Class = "receivables"
	ClassLiabilities Class = "liabilities"
)

// View is whose net worth is shown.
type View string

// Views.
const (
	ViewMine      View = "mine"
	ViewHousehold View = "household"
)

// Totals is a net worth broken down by class. Liabilities is positive (what is owed).
type Totals struct {
	Cash, Savings, Broker, Assets, Receivables, Liabilities decimal.Decimal
}

// AssetsTotal is everything owned.
func (t Totals) AssetsTotal() decimal.Decimal {
	return t.Cash.Add(t.Savings).Add(t.Broker).Add(t.Assets).Add(t.Receivables)
}

// Net is owned minus owed.
func (t Totals) Net() decimal.Decimal { return t.AssetsTotal().Sub(t.Liabilities) }

// add puts a signed value on its class (a liability's value is negative).
func (t *Totals) add(c Class, v decimal.Decimal) {
	switch c {
	case ClassCash:
		t.Cash = t.Cash.Add(v)
	case ClassSavings:
		t.Savings = t.Savings.Add(v)
	case ClassBroker:
		t.Broker = t.Broker.Add(v)
	case ClassAssets:
		t.Assets = t.Assets.Add(v)
	case ClassReceivables:
		t.Receivables = t.Receivables.Add(v)
	case ClassLiabilities:
		t.Liabilities = t.Liabilities.Sub(v)
	}
}

// Plus adds two totals.
func (t Totals) Plus(o Totals) Totals {
	return Totals{Cash: t.Cash.Add(o.Cash), Savings: t.Savings.Add(o.Savings), Broker: t.Broker.Add(o.Broker),
		Assets: t.Assets.Add(o.Assets), Receivables: t.Receivables.Add(o.Receivables), Liabilities: t.Liabilities.Add(o.Liabilities)}
}

// Share is one member's part of a household item, in percent.
type Share struct {
	UserID uuid.UUID
	Pct    decimal.Decimal
}

// Member is a household member as the views name them.
type Member struct {
	ID   uuid.UUID
	Name string
	Me   bool
}

// AssetKind is what a manual asset is.
type AssetKind string

// Asset kinds.
const (
	AssetCar       AssetKind = "car"
	AssetDeposit   AssetKind = "deposit" // the rent deposit (Kaution)
	AssetBauspar   AssetKind = "bauspar"
	AssetProperty  AssetKind = "property"
	AssetValuables AssetKind = "valuables"
	AssetOther     AssetKind = "other"
)

func (k AssetKind) valid() bool {
	switch k {
	case AssetCar, AssetDeposit, AssetBauspar, AssetProperty, AssetValuables, AssetOther:
		return true
	}
	return false
}

// Asset is a manual asset.
type Asset struct {
	ID               uuid.UUID
	OwnerID          uuid.UUID
	Shared           bool
	Kind             AssetKind
	Name             string
	Value            decimal.Decimal
	AcquiredOn       *time.Time
	DisposedOn       *time.Time
	Linear           bool
	PurchasePrice    *decimal.Decimal
	DepreciationYrs  int
	ResidualValue    decimal.Decimal
	IncludeHousehold bool
	Note             string
	UpdatedAt        time.Time
}

// LiabilityKind is what a liability is.
type LiabilityKind string

// Liability kinds.
const (
	LiabilityInstallment LiabilityKind = "installment"
	LiabilityLoan        LiabilityKind = "loan"
	LiabilityCard        LiabilityKind = "card"
	LiabilityOther       LiabilityKind = "other"
)

func (k LiabilityKind) valid() bool {
	switch k {
	case LiabilityInstallment, LiabilityLoan, LiabilityCard, LiabilityOther:
		return true
	}
	return false
}

// Liability is a debt with a schedule: n instalments, monthly from FirstDue.
type Liability struct {
	ID        uuid.UUID
	OwnerID   uuid.UUID
	Shared    bool
	Kind      LiabilityKind
	Name      string
	Creditor  string
	MatchText string
	Principal decimal.Decimal
	// AnnualRate is the nominal yearly rate in percent; nil = implied by InstallmentAmount.
	AnnualRate        *decimal.Decimal
	Installments      int
	InstallmentAmount *decimal.Decimal
	FirstDue          time.Time
	OpenedOn          *time.Time
	ClosedOn          *time.Time
	// AccountID: an own account (Klarna, a card) already carries this debt; the plan is shown but
	// not counted.
	AccountID        *uuid.UUID
	IncludeHousehold bool
	Note             string
	CreatedAt        time.Time
}

// SavingsTerm is the rate and dates of an own savings account.
type SavingsTerm struct {
	ID         uuid.UUID
	OwnerID    uuid.UUID
	Shared     bool
	AccountID  uuid.UUID
	Rate       decimal.Decimal
	PromoUntil *time.Time
	FollowRate *decimal.Decimal
	MaturesOn  *time.Time
	Note       string
}

// Claim is an open receivable (the Kaution, money lent) as the receivables port reports it.
type Claim struct {
	ID      uuid.UUID
	OwnerID uuid.UUID
	Shared  bool
	Kind    string
	Name    string
	Amount  decimal.Decimal
	// Since: the claim exists from this day (nil: always); SettledOn: paid back or written off.
	Since     *time.Time
	SettledOn *time.Time
}

// Snapshot is one stored month.
type Snapshot struct {
	OwnerID    uuid.UUID
	View       string // personal | household
	Month      time.Time
	AsOf       time.Time
	Totals     Totals
	OptIn      Totals // household rows only: the member's opted-in private items
	Estimated  bool
	ComputedAt time.Time
}
