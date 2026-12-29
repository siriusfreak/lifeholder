package port

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// EquityBasisReader is what tax's RSU cost basis check (R133) reads: every vesting tranche a
// payslip of the year taxed, next to what the depots hold of it. The figures are matched here (the
// employer's security, the lots acquired at vest, sales around the vest); the verdicts are tax's.
type EquityBasisReader interface {
	EquityBasis(ctx context.Context, s scope.Scope, year int) (EquityBasis, error)
}

// EquityBasis is one tax year of RSU tranches. Available is false when payroll is not wired.
type EquityBasis struct {
	Year      int
	Available bool
	Tranches  []VestTranche
	// Transfers are depot transfers of the employer's shares received in the year whose cost is the
	// one the receiving broker reported (no acquisition lots entered).
	Transfers []EquityTransfer
}

// VestTranche is one payslip's share benefit (RSU vest) and the depot records of it. Amounts EUR.
type VestTranche struct {
	PersonID   uuid.UUID
	PayslipID  uuid.UUID
	DocumentID uuid.UUID
	Employer   string
	Label      string
	// Period is the payslip's month (first day). Kind is payroll's «rsu», «purchase» or "".
	Period   time.Time
	Kind     string
	Inferred bool
	// Value is the taxed geldwerter Vorteil incl. the tax-free §3 Nr. 39 part (TaxFree, nil when not
	// printed): the cost basis of every vested share. SoldToCover is the payslip's sell-to-cover
	// credit; Net, Payout, Withheld and Gross are the payslip's (see payroll/port.EquityVest).
	Value       decimal.Decimal
	TaxFree     *decimal.Decimal
	SoldToCover *decimal.Decimal
	Net         decimal.Decimal
	Payout      *decimal.Decimal
	Withheld    decimal.Decimal
	Gross       decimal.Decimal
	// ISIN and Name are the employer's security ("" when no depot holds one).
	ISIN string
	Name string
	// Record is the plan's own vest confirmation (an EquatePlus vest lot), nil when none was imported.
	Record *VestRecord
	// MarketPrice is a price mark of the security near the vest (nil: none).
	MarketPrice *decimal.Decimal
	// Lots are the acquisitions of the security around the vest in any of the person's depots: the
	// plan's vest lot, acquisition lots of a depot transfer, and transfers without lots.
	Lots []BasisLot
	// Sales are sales of the security around the vest (sell-to-cover or not).
	Sales []BasisSale
	// NetSettled is the shares the plan withheld at vest for the tax instead of selling them (net
	// settlement / share withholding): no sale, the employee never received them.
	NetSettled decimal.Decimal
	// Visibility is private when the payslip or any depot record behind the tranche is.
	Visibility scope.Visibility
}

// VestRecord is a vest as the plan confirmed it.
type VestRecord struct {
	EventID   uuid.UUID
	Date      time.Time
	Shares    decimal.Decimal
	PriceEUR  decimal.Decimal // market value per share at vest, EUR
	Price     decimal.Decimal // in Currency
	Currency  string
	ValueEUR  decimal.Decimal
	AccountID uuid.UUID
}

// Basis lot kinds.
const (
	LotVest     = "vest"     // the plan's vest lot (cost = value at vest it confirmed)
	LotTransfer = "transfer" // acquisition lot the owner entered for a depot transfer
	LotBroker   = "broker"   // transfer without lots: the cost the receiving broker reported
	LotBuy      = "buy"
)

// BasisLot is one acquisition of the employer's shares.
type BasisLot struct {
	EventID   uuid.UUID
	AccountID uuid.UUID
	Broker    string
	Account   string
	Kind      string
	Acquired  time.Time
	Quantity  decimal.Decimal
	// CostEUR is nil when the owner marked it unknown.
	CostEUR *decimal.Decimal
	// FromPayslip: the owner took this lot's cost from the payslip (a lot suggestion).
	FromPayslip bool
}

// BasisSale is one sale of the employer's shares.
type BasisSale struct {
	EventID     uuid.UUID
	AccountID   uuid.UUID
	Broker      string
	Date        time.Time
	Quantity    decimal.Decimal
	ProceedsEUR decimal.Decimal
	SellToCover bool
	// Domestic: a German broker withheld Abgeltungsteuer on it.
	Domestic bool
}

// EquityTransfer is a depot transfer of the employer's shares booked at the cost the receiving
// broker reported, with the vests it may hold.
type EquityTransfer struct {
	EventID   uuid.UUID
	PersonID  uuid.UUID
	AccountID uuid.UUID
	Broker    string
	Account   string
	ISIN      string
	Name      string
	Date      time.Time
	Quantity  decimal.Decimal
	CostEUR   decimal.Decimal
	// MarketPrice is a price mark near the transfer date (nil: none).
	MarketPrice *decimal.Decimal
	// Vests are the person's vests of the security before the transfer (lookback 36 months) with
	// their value per share at vest where it is known.
	Vests      []VestRef
	Visibility scope.Visibility
}

// VestRef is one vest a transfer may hold.
type VestRef struct {
	PayslipID uuid.UUID
	Period    time.Time
	// PriceEUR is the value per share at vest: the payslip's value ÷ the shares the plan confirmed,
	// else the plan's price, else a price mark of the month (nil: unknown).
	PriceEUR *decimal.Decimal
}
