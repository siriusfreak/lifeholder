package taxsys

import (
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// Evaluation is what a system's Evaluate returns.
type Evaluation struct {
	Result Result
	// Drafts are the findings before the engine stores them, in the system's rule order.
	Drafts    []Draft
	Worksheet Worksheet
	// Wanted are the deadlines the evaluation asks the engine to announce.
	Wanted []Wanted
}

// Severity of a finding.
type Severity string

const (
	SevInfo   Severity = "info"
	SevHint   Severity = "hint"   // an optimisation
	SevWarn   Severity = "warn"   // missing evidence, a likely mistake
	SevAction Severity = "action" // a deadline or an obligation
)

// Draft is a finding before it is stored.
type Draft struct {
	// RuleID is local to the system ("R010"). The engine stores it qualified ("de:R010", ADR 0006 §3).
	RuleID string
	// Key is unique per rule within a year (a person or record id); Variant selects the text.
	Key      string
	Variant  string
	Severity Severity
	// Form is the form or worksheet section the finding belongs to (system vocabulary).
	Form     string
	Person   *uuid.UUID
	Effect   *decimal.Decimal // tax effect in the year's currency
	Deadline *time.Time
	Params   map[string]string // text parameters
	Cites    []Citation
	// Private keeps the finding to the viewer: it is derived from data the household may not see.
	Private bool
	Suggest []ItemDraft
}

// ItemDraft is a tax item a rule suggests.
type ItemDraft struct {
	Person      *uuid.UUID
	Category    string // system vocabulary
	Description string
	Amount      decimal.Decimal
	// Qualifying is the part of Amount the law counts where it is not the whole (DE §35a: the
	// labour cost); nil = not given.
	Qualifying *decimal.Decimal
	PaidOn     *time.Time
	OriginKey  string // the source record; keeps re-evaluation idempotent
	Evidence   []EvidenceRef
	Private    bool
	// Register links (nil = none), the form reference (DE: the Kennzahl), the payment behind the
	// item (one payment counts once per category family) and a correction that may be negative.
	PurchaseLineID *uuid.UUID
	AssetID        *uuid.UUID
	InsuranceID    *uuid.UUID
	FormRef        string
	DedupeKey      string
	Adjustment     bool
	// Status is the stored status ("" = suggested).
	Status string
	// Sync keeps a stored item of OriginKey in step with the draft while it is still suggested (a
	// confirmed one too when Status is confirmed); undrafted ones of the rule are pruned.
	Sync bool
}

// EvidenceRef is an evidence record with its role (receipt, invoice, payment, contract, ...).
type EvidenceRef struct {
	Kind string
	ID   uuid.UUID
	Role string
}

// Citation backs a finding: a law, a year parameter or an evidence record.
type Citation struct {
	Kind  string `json:"kind"` // law | param | evidence
	Label string `json:"label"`
	URL   string `json:"url,omitempty"`
	Ref   string `json:"ref,omitempty"` // evidence: "<kind>:<uuid>"
	// Verified is false for parameters still marked "to verify".
	Verified *bool `json:"verified,omitempty"`
}

// Worksheet is what the household types into the return, in sections.
type Worksheet struct {
	Sections []WorksheetSection
}

// WorksheetSection is one form or screen of the return, for the household or one person.
type WorksheetSection struct {
	Ref    string     // DE: the Anlage ("N"); NL: the screen
	Person *uuid.UUID // nil = the household's
	Lines  []WorksheetLine
}

// WorksheetLine is one value to enter.
type WorksheetLine struct {
	Key string // the system's field key, unique within its section
	// Ref is where the value goes: DE the Kennzahl, NL the screen path ("" = not on file).
	Ref         string
	RefVerified bool
	// LabelKey is a text key; "" = Label is the text itself (DE labels are the form's wording).
	LabelKey string
	Label    string
	Value    string
	Unit     string // EUR | days | km | text
	Person   *uuid.UUID
	Required bool
	// Prefilled: the tax office pre-fills this value (NL); the worksheet compares instead.
	Prefilled bool
	Sources   []Citation
}
