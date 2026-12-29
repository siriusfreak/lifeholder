package invest

import (
	"encoding/json"
	"errors"

	"github.com/google/uuid"
)

// ErrBrokerOff answers a link, sync or import of a broker whose plugin is not enabled
// (LIFEHOLDER_DISABLE, or not compiled into the build).
var ErrBrokerOff = errors.New("invest: this broker's plugin is not enabled")

// StatementReader reads one statement file of a broker into a batch (a pure parser: no database,
// no network). A file of another format is ErrBadFile.
type StatementReader func(data []byte) (Batch, error)

// BrokerSource is a broker's contribution to invest.
type BrokerSource struct {
	// Broker is the account's broker key (broker_accounts.broker), registered by the contributing
	// unit's vocabulary.
	Broker Broker
	// Unit is the contributing unit's id (filled by the host's contribution, for messages).
	Unit string
	// Feed fetches statements over the broker's API with a member's token (IBKR's Flex Web
	// Service: invest's connections hold the sealed tokens, its sync job plans the ranges,
	// reads the statements with ReadFeed and reconciles the holdings). Nil for a broker without one.
	Feed FlexFetcher
	// ReadFeed reads what Feed fetched into statements (IBKR's Flex XML); required with a Feed.
	ReadFeed FeedReader
	// Statement reads an uploaded statement file (Trade Republic's Transaktionsexport). Nil for a
	// broker without one.
	Statement StatementReader
	// Plan reads the files of an employee share plan platform (EquatePlus): invest books what it
	// reads (vests matched with the payslips, sales, transfers out of the plan, the schedule of
	// future vests). Nil for a broker without one.
	Plan PlanReader
	// MatchVest matches the plan's allocations vests with the owner's payslip vests; required with
	// a Plan.
	MatchVest VestMatcher
}

// PlanReader reads the files of an employee share plan platform (EquatePlus, the equateplus
// plugin): pure parsers, no database, no network. A file of another format is ErrBadFile; a value
// the caller gave that cannot be right (an invalid ISIN, a date order the dates contradict) is
// ErrInvalid.
type PlanReader interface {
	// ReadPlan reads an upload of the plan: the completed-transactions workbook, an allocations
	// download, or otherwise the transaction history, whose missing security, currency and date
	// order opt fills in.
	ReadPlan(data []byte, opt EquatePlusOptions) (PlanFile, error)
	// ReadAllocations reads an allocations download; ok is false when data is none.
	ReadAllocations(data []byte) (a EquatePlusAllocations, ok bool, err error)
	// ReadSchedule reads the schedule of future vests («Upcoming asset availability»).
	ReadSchedule(data []byte) ([]UpcomingVest, error)
	// ReadConfirmation reads the text layer of a PDF (one string per page) as the plan's
	// confirmation of a transfer out; ok is false when it is none, an error when it is one with a
	// field that cannot be read.
	ReadConfirmation(pages []string) (t EquatePlusTransfer, ok bool, err error)
	// Extraction is the LLM task that reads the plan's other PDFs (release and sale
	// confirmations); ReadExtraction checks its answer and turns it into rows whose source ids
	// carry documentID, with defISIN for a document that prints no ISIN.
	Extraction() PlanExtraction
	ReadExtraction(raw json.RawMessage, documentID uuid.UUID, defISIN string) (EquatePlusFile, error)
}

// PlanExtraction is a structured-output task of the LLM extractor: its name (with a version), its
// instructions and its JSON schema.
type PlanExtraction struct {
	Task         string
	Instructions string
	Schema       json.RawMessage
}

// What an upload of a share plan is (PlanFile.Kind).
const (
	PlanHistory     = "history"     // the transaction history
	PlanAllocations = "allocations" // an allocations download (AllocVest or AllocTransfer)
	PlanOrders      = "orders"      // the completed-transactions workbook
)

// PlanFile is one upload of a share plan as its reader read it: Kind says which part is set.
type PlanFile struct {
	Kind        string                 `json:"kind"`
	History     *EquatePlusFile        `json:"history,omitempty"`
	Allocations *EquatePlusAllocations `json:"allocations,omitempty"`
	// Orders are the workbook's orders, oldest first.
	Orders []EquatePlusOrder `json:"orders,omitempty"`
}
