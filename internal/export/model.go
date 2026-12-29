package export

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"github.com/shopspring/decimal"

	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Errors the HTTP layer maps.
var (
	ErrNotFound = errors.New("export: not found")
	ErrInvalid  = errors.New("export: invalid input")
	// ErrMailConfirm: mail was ticked without the explicit confirmation of this run (§9.11).
	ErrMailConfirm = errors.New("export: mail needs an explicit confirmation")
	// ErrRunning: an archive of the member is already being made (one at a time), or the run is still
	// being built (it cannot be deleted then).
	ErrRunning = errors.New("export: an archive is being made")
	// ErrNotReady: the run has no archive (queued, running or failed).
	ErrNotReady = errors.New("export: the archive is not ready")
	// ErrExpired: the archive was removed after its expiry.
	ErrExpired = errors.New("export: the archive has expired")
	// ErrBusy: too many downloads at once.
	ErrBusy = errors.New("export: too many downloads at once")
)

// Presets, statuses and languages (CHECKs in the migration).
const (
	PresetFull = "full"

	StatusQueued  = "queued"
	StatusRunning = "running"
	StatusDone    = "done"
	StatusFailed  = "failed"
	StatusExpired = "expired"
)

// Limits.
const (
	// SchemaVersion is the version of manifest.json and of the table files' layout. A reader refuses a
	// higher major version than it knows.
	SchemaVersion = 1
	// ExpiryDays an archive stays downloadable after it was made.
	ExpiryDays = 7
	// partSize is the largest archive part held in memory and stored as one blob.
	partSize = 16 << 20
	// maxArchive bounds an archive; documents beyond it are listed as skipped (limit).
	maxArchive int64 = 8 << 30
	// maxRuns are listed; ended runs are deleted 30 days after they ended.
	maxRuns = 20
	// buildTimeout stays below River's stuck-job rescue (15 min).
	buildTimeout = 13 * time.Minute
	// staleRunning: a run still «running» after this long lost its job (restart) and is failed.
	staleRunning = time.Hour // also written as interval '1 hour' in the SQL
	// maxDownloads at once (each holds one part in memory).
	maxDownloads = 2
)

// Run is one export as the member sees it. The blob keys never leave the service.
type Run struct {
	ID               uuid.UUID
	Preset           string
	TaxYear          *int
	Lang             string
	IncludeHousehold bool
	IncludeFiles     bool
	IncludeMail      bool
	Status           string
	ErrorClass       string
	SizeBytes        int64
	TableCount       int
	RowCount         int
	FileCount        int
	SkippedCount     int
	Downloads        int
	CreatedAt        time.Time
	StartedAt        *time.Time
	FinishedAt       *time.Time
	ExpiresAt        *time.Time
	LastDownloadAt   *time.Time
}

// Input asks for an archive.
type Input struct {
	Preset           string
	TaxYear          *int
	Lang             string
	IncludeHousehold bool
	IncludeFiles     bool
	IncludeMail      bool
	// ConfirmMail is the explicit tick that the member's own mail goes into this archive.
	ConfirmMail bool
}

// Overview is the page: the runs and what can be chosen.
type Overview struct {
	Runs     []Run
	TaxYears []int
	HasMail  bool
}

// Doc is a document as the export sees it.
type Doc struct {
	ID               uuid.UUID
	OwnerID          uuid.UUID
	Shared           bool
	Title            string
	Filename         string
	MIMEType         string
	Size             int64
	SHA256           []byte
	DocType          string
	Issuer           string
	Date             *time.Time
	CreatedAt        time.Time
	Total            *decimal.Decimal
	Currency         string
	TaxCategory      string
	Status           string
	Source           string
	OriginalLocation string
	// FromMail: made from a mail attachment (§9.11).
	FromMail bool
}

// Documents reads the documents the member sees (server adapts documents.Service). Each calls fn
// for every document of the query (the tax_advisor preset: the year's tax documents).
type Documents interface {
	Each(ctx context.Context, sc scope.Scope, q Query, fn func(Doc) error) error
	Open(ctx context.Context, sc scope.Scope, id uuid.UUID) (io.ReadCloser, error)
}

// Options says what the member can choose.
type Options interface {
	TaxYears(ctx context.Context, sc scope.Scope) ([]int, error)
	HasMail(ctx context.Context, sc scope.Scope) (bool, error)
}

// Tasks makes and closes the «archive ready» to-do.
type Tasks interface {
	tasksport.Creator
	tasksport.Closer
}

// DB is the scoped path.
type DB interface {
	InScope(ctx context.Context, s scope.Scope, fn func(pgx.Tx) error) error
}

// ModuleDB adds the system path for the hourly fan-out.
type ModuleDB interface {
	DB
	AsSystem(ctx context.Context, reason string, fn func(pgx.Tx) error) error
}

// JobClient enqueues the build and the fan-out.
type JobClient interface {
	InsertTx(ctx context.Context, tx pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error)
	InsertManyTx(ctx context.Context, tx pgx.Tx, params []river.InsertManyParams) ([]*rivertype.JobInsertResult, error)
}
