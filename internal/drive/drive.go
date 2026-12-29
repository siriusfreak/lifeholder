package drive

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"golang.org/x/oauth2"

	"github.com/siriusfreak/lifeholder/internal/drive/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// SubjectKind is how imported files appear in events.
const SubjectKind = "drive_file"

// WatchSubjectKind is the subject of watch (settings / sync state) events.
const WatchSubjectKind = "drive_watch"

// DefaultFolderName is the folder a watch starts with until its owner names another: the one
// Brother scanners create and upload into with «Scan to Google Drive» (Brother Web Connect).
// DRIVE_DEFAULT_FOLDER replaces it for an installation whose scanner uploads elsewhere.
const DefaultFolderName = "From_BrotherDevice"

// MaxFileBytes bounds one downloaded file; larger files are recorded as skipped.
const MaxFileBytes = 50 << 20

// TokenProvider hands out a Google token source with the drive.readonly scope for the person in s.
// The mail module owns the Google connection; MailTokens adapts its port and maps its errors onto
// ErrNotConnected and ErrNeedsReauth.
type TokenProvider interface {
	TokenSource(ctx context.Context, s scope.Scope) (oauth2.TokenSource, error)
}

// DocumentSink turns a downloaded file into a document of the person in s (documents.Service.Upload
// with source=drive, adapted in main). created is false when the person already had the same bytes.
type DocumentSink interface {
	Upload(ctx context.Context, s scope.Scope, f ImportedFile) (documentID uuid.UUID, created bool, err error)
}

// ImportedFile is one file handed to the DocumentSink.
type ImportedFile struct {
	Filename   string
	Data       []byte
	Visibility scope.Visibility
	// SourceRef is "<drive file id>:<md5>", unique per person and revision.
	SourceRef string
}

// Status is the watch's sync state shown in Settings.
type Status string

const (
	StatusPending        Status = "pending"
	StatusOK             Status = "ok"
	StatusNotConnected   Status = "not_connected"
	StatusNeedsReauth    Status = "needs_reauth"
	StatusFolderNotFound Status = "folder_not_found"
	StatusError          Status = "error"
)

// Connection is whether the Google connection currently grants Drive access.
type Connection string

const (
	ConnectionConnected    Connection = "connected"
	ConnectionNotConnected Connection = "not_connected"
	ConnectionNeedsReauth  Connection = "needs_reauth"
)

// Settings is the person's watch configuration and its state. Configured is false until saved.
type Settings struct {
	Configured        bool
	Enabled           bool
	FolderName        string
	FolderID          string
	DefaultVisibility scope.Visibility
	Status            Status
	LastSyncAt        *time.Time
	LastError         string
	ImportedCount     int
	Connection        Connection
}

// SettingsInput is what the person edits.
type SettingsInput struct {
	Enabled           bool
	FolderName        string
	DefaultVisibility scope.Visibility
}

// Import is one row of the import log.
type Import struct {
	ID          uuid.UUID
	Name        string
	MIMEType    string
	SizeBytes   *int64
	Status      string // imported | skipped
	SkipReason  string
	DocumentID  *uuid.UUID
	ImportedAt  time.Time
	DriveFileID string
}

// File is a Drive file as the API reports it.
type File = port.File

// Errors.
var (
	ErrNotConnected     = port.ErrNotConnected
	ErrNeedsReauth      = port.ErrNeedsReauth
	ErrInvalidPageToken = port.ErrInvalidPageToken
	ErrFolderNotFound   = port.ErrFolderNotFound
	ErrNotConfigured    = errors.New("drive: watch not configured")
	ErrInvalid          = errors.New("drive: invalid input")
	errDownloadTooLarge = port.ErrDownloadTooLarge
	// ErrRejectedFile is returned by a DocumentSink for a file documents will never accept (empty,
	// not really a PDF or image); the file is recorded as skipped instead of retried forever.
	ErrRejectedFile = errors.New("drive: file rejected by documents")
)

// supported reports whether a file of this MIME type becomes a document: scans arrive as PDF or
// JPEG (PNG for completeness).
func supported(mime string) bool {
	switch mime {
	case "application/pdf", "image/jpeg", "image/png":
		return true
	}
	return false
}
