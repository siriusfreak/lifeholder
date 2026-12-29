// Package drive is drive's published port: the storage API a plugin contributes to the folder
// watcher (FolderLink).
//
// What other units may import from drive (roadmap X6): the extension point of the
// folder watcher's storage API. The drive module keeps the watches, the imported files, the sync
// jobs and the documents it makes; a plugin (plugins/gdrive) brings the Drive API client
// (FolderLink), authorised by the token source of the account mail linked.
//
// Its declarations moved here from internal/drive/port (roadmap F10b), which aliases them for the
// module and the core.
//
// Stability: experimental
package drive

import (
	"context"
	"errors"
	"time"

	"golang.org/x/oauth2"
)

// Client is the slice of the Drive v3 API the watcher uses (drive.readonly). It never moves,
// renames or deletes anything in Drive.
type Client interface {
	// FindFolder returns the id of the newest non-trashed folder with this exact name.
	FindFolder(ctx context.Context, name string) (string, error)
	// StartPageToken is the current position of the changes feed.
	StartPageToken(ctx context.Context) (string, error)
	// Changes returns one page of changed files after pageToken. next is set while more pages
	// follow; newStart is set on the last page and is where the next sync starts.
	// ErrInvalidPageToken means the token expired and the caller must re-list the folder.
	Changes(ctx context.Context, pageToken string) (files []File, next, newStart string, err error)
	// ListFolder returns one page of files in the folder modified after since (zero = all).
	ListFolder(ctx context.Context, folderID string, since time.Time, pageToken string) (files []File, next string, err error)
	// Download reads the file's content, at most limit bytes (ErrDownloadTooLarge beyond).
	Download(ctx context.Context, fileID string, limit int64) ([]byte, error)
}

// ClientFactory builds a Client for one person's token source.
type ClientFactory interface {
	Client(ctx context.Context, ts oauth2.TokenSource) (Client, error)
}

// File is a Drive file as the API reports it.
type File struct {
	ID           string
	Name         string
	MIMEType     string
	MD5          string
	Size         int64
	ModifiedTime time.Time
	Parents      []string
	Trashed      bool
}

// FolderMIME is the MIME type a Client reports for a folder; the watcher skips such entries.
const FolderMIME = "application/vnd.google-apps.folder"

// Errors a Client answers.
var (
	ErrNotConnected     = errors.New("drive: Google account not connected with Drive access")
	ErrNeedsReauth      = errors.New("drive: Google access was revoked, connect again")
	ErrInvalidPageToken = errors.New("drive: changes page token rejected")
	ErrFolderNotFound   = errors.New("drive: folder not found")
	ErrDownloadTooLarge = errors.New("drive: file larger than the limit")
)

// FolderLink is a storage API a plugin contributes (the gdrive plugin); drive takes one at most.
type FolderLink struct {
	Provider string
	Clients  ClientFactory
}
