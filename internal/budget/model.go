package budget

import (
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Envelope sources (budget_envelopes.source): which bookings an envelope counts.
const (
	SourceShared = "shared" // bookings on shared (household) accounts — the only source of a household envelope
	SourceMine   = "mine"   // the owner's own private accounts
	SourceAll    = "all"    // everything the owner sees
)

// Alert levels.
const (
	LevelOK   = "ok"
	LevelWarn = "warn" // from WarnPercent
	LevelOver = "over" // from 100 %
)

// WarnPercent is the share of a limit at which the first alert opens.
const WarnPercent = 80

// Settings is how the household's budget period is cut (one row per household, co-owned).
type Settings struct {
	Mode         string
	AnchorDay    int
	PaydayPerson *uuid.UUID
	LearnedOn    *time.Time
	// Saved: a row exists (else these are the defaults).
	Saved bool
}

// DefaultSettings is the calendar month.
func DefaultSettings() Settings { return Settings{Mode: ModeMonth, AnchorDay: 1} }

// Rule is the period rule the settings describe, in the household's calendar cal.
func (s Settings) Rule(cal region.Calendar) Rule {
	return Rule{Mode: s.Mode, AnchorDay: s.AnchorDay, Calendar: cal}
}

// Envelope is a spending cap for one category per period.
type Envelope struct {
	ID          uuid.UUID
	OwnerID     uuid.UUID
	Visibility  scope.Visibility
	CategoryKey string
	Amount      decimal.Decimal
	Rollover    bool
	Source      string
	// Since is the first period start the rollover counts from.
	Since time.Time
}

// EnvelopeStatus is an envelope in one period.
type EnvelopeStatus struct {
	Envelope
	// Carry is what earlier periods left (negative: overspent); zero without rollover.
	Carry     decimal.Decimal
	Limit     decimal.Decimal
	Spent     decimal.Decimal
	Remaining decimal.Decimal
	Percent   int
	Level     string
	// PayingAccount is the account most of the category's spending came from lately (nil: none).
	PayingAccount *uuid.UUID
}

// Pot is a saving pot.
type Pot struct {
	ID         uuid.UUID
	OwnerID    uuid.UUID
	Visibility scope.Visibility
	Name       string
	Target     decimal.Decimal
	TargetDate *time.Time
	Monthly    *decimal.Decimal
	AccountID  *uuid.UUID
	Archived   bool
}

// Move is money put into (positive) or taken out of a virtual pot.
type Move struct {
	ID      uuid.UUID
	PotID   uuid.UUID
	OwnerID uuid.UUID
	Day     time.Time
	Amount  decimal.Decimal
	Note    string
}

// PotStatus is a pot with its progress.
type PotStatus struct {
	Pot
	AccountName string
	// SavedKnown is false for a linked account whose balance the caller cannot see.
	SavedKnown bool
	Saved      decimal.Decimal
	Progress   int
	// MonthlyNeed is what to put in per month: the rest spread over the months to the target date,
	// else the fixed monthly amount (never more than the rest).
	MonthlyNeed decimal.Decimal
	MonthsLeft  *int
	Done        bool
	// Moves are the latest moves (virtual pots), newest first.
	Moves []Move
}

// Allowance is a member's own private allowance.
type Allowance struct {
	Amount     decimal.Decimal
	AccountIDs []uuid.UUID
	ShareTotal bool
}

// AllowanceStatus is the caller's allowance in a period.
type AllowanceStatus struct {
	Allowance
	Spent     decimal.Decimal
	Remaining decimal.Decimal
	Percent   int
	Level     string
	// PayingAccount is the account most of the allowance went from lately (nil: none).
	PayingAccount *uuid.UUID
}

// AllowanceShare is the total a member shares with the partner.
type AllowanceShare struct {
	OwnerID     uuid.UUID
	PeriodStart time.Time
	PeriodEnd   time.Time
	Amount      decimal.Decimal
	Spent       decimal.Decimal
	UpdatedAt   time.Time
}

// AccountRef is an account as the budget page lists it.
type AccountRef struct {
	ID      uuid.UUID
	OwnerID uuid.UUID
	Name    string
	Kind    string
	Shared  bool
}

// Overview is everything the page shows for one period.
type Overview struct {
	Viewer    uuid.UUID
	Today     time.Time
	Settings  Settings
	Period    Period
	Envelopes []EnvelopeStatus
	Pots      []PotStatus
	Allowance *AllowanceStatus
	// Partner is the partner's shared allowance total (nil: none or not shared).
	Partner  *AllowanceShare
	Accounts []AccountRef
	// Budgeted, Spent sum the envelopes; MonthlyNeed the active pots.
	Budgeted    decimal.Decimal
	Spent       decimal.Decimal
	MonthlyNeed decimal.Decimal
}
