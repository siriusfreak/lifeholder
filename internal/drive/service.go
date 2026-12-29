package drive

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// DB is the part of db.DB the use cases need: scoped transactions only.
type DB interface {
	InScope(ctx context.Context, s scope.Scope, fn func(pgx.Tx) error) error
}

// Inserter enqueues jobs inside a transaction (River client or jobs.Deferred).
type Inserter interface {
	InsertTx(ctx context.Context, tx pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error)
}

// Event kinds this module publishes.
const (
	KindFileImported = "drive.file_imported"
	KindWatchUpdated = "drive.watch_updated"
)

// KindSpecs declares the kinds for the event catalog.
func KindSpecs() []events.KindSpec {
	return []events.KindSpec{
		{Kind: KindFileImported, SubjectKind: SubjectKind, Description: "a new file in the watched Drive folder became a document"},
		{Kind: KindWatchUpdated, SubjectKind: WatchSubjectKind, Description: "Drive folder settings or sync state changed"},
	}
}

// maxDownloadsPerRun bounds one sync; the rest follows on the next run (handled files are skipped
// cheaply by their (id, md5)).
const maxDownloadsPerRun = 25

// Service holds the drive use cases.
type Service struct {
	db        DB
	publisher events.Publisher
	jobs      Inserter
	tokens    TokenProvider
	clients   ClientFactory
	sink      DocumentSink
	clock     clock.Clock
	logger    *slog.Logger
	// defaultFolder is the folder name of a watch never saved or saved without one.
	defaultFolder string
}

// NewService builds the service; a watch starts with DefaultFolderName (Config.DefaultFolder
// replaces it in New).
func NewService(db DB, pub events.Publisher, ins Inserter, tokens TokenProvider, clients ClientFactory, sink DocumentSink,
	c clock.Clock, logger *slog.Logger) *Service {
	return &Service{db: db, publisher: pub, jobs: ins, tokens: tokens, clients: clients, sink: sink, clock: c, logger: logger,
		defaultFolder: DefaultFolderName}
}

// connection asks the token provider whether Drive access is granted. It does not call Google.
func (s *Service) connection(ctx context.Context, sc scope.Scope) (Connection, error) {
	_, err := s.tokens.TokenSource(ctx, sc)
	switch {
	case err == nil:
		return ConnectionConnected, nil
	case errors.Is(err, ErrNeedsReauth):
		return ConnectionNeedsReauth, nil
	case errors.Is(err, ErrNotConnected):
		return ConnectionNotConnected, nil
	}
	return "", err
}

// Settings returns the caller's watch, or the defaults when it was never saved.
func (s *Service) Settings(ctx context.Context, sc scope.Scope) (Settings, error) {
	conn, err := s.connection(ctx, sc)
	if err != nil {
		return Settings{}, err
	}
	out := Settings{FolderName: s.defaultFolder, DefaultVisibility: scope.Private, Status: StatusPending, Connection: conn}
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		w, err := getWatch(ctx, tx, false)
		if errors.Is(err, ErrNotConfigured) {
			return nil
		}
		if err != nil {
			return err
		}
		n, err := countImported(ctx, tx)
		if err != nil {
			return err
		}
		out = toSettings(w, n, conn)
		return nil
	})
	return out, err
}

func toSettings(w watchRow, imported int, conn Connection) Settings {
	out := Settings{Configured: true, Enabled: w.Enabled, FolderName: w.FolderName, DefaultVisibility: w.DefaultVisibility,
		Status: w.Status, LastSyncAt: w.LastSyncAt, ImportedCount: imported, Connection: conn}
	if w.FolderID != nil {
		out.FolderID = *w.FolderID
	}
	if w.LastError != nil {
		out.LastError = *w.LastError
	}
	return out
}

// validFolderName bounds a folder name: at most 200 characters, one line.
func validFolderName(name string) bool {
	return utf8.RuneCountInString(name) <= 200 && !strings.ContainsAny(name, "\x00\n\r")
}

// SaveSettings stores the caller's watch and, when it is enabled, queues a sync right away.
func (s *Service) SaveSettings(ctx context.Context, sc scope.Scope, in SettingsInput) (Settings, error) {
	in.FolderName = strings.TrimSpace(in.FolderName)
	if in.FolderName == "" {
		in.FolderName = s.defaultFolder
	}
	if !validFolderName(in.FolderName) {
		return Settings{}, fmt.Errorf("%w: folder name", ErrInvalid)
	}
	if in.DefaultVisibility == "" {
		in.DefaultVisibility = scope.Private
	}
	if !in.DefaultVisibility.Valid() {
		return Settings{}, fmt.Errorf("%w: default visibility", ErrInvalid)
	}
	conn, err := s.connection(ctx, sc)
	if err != nil {
		return Settings{}, err
	}
	var out Settings
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		w, err := upsertWatch(ctx, tx, sc, in)
		if err != nil {
			return err
		}
		n, err := countImported(ctx, tx)
		if err != nil {
			return err
		}
		out = toSettings(w, n, conn)
		if err := s.publishWatch(ctx, tx, w, "user"); err != nil {
			return err
		}
		if w.Enabled && conn == ConnectionConnected {
			_, err = s.jobs.InsertTx(ctx, tx, SyncArgs{ScopedArgs: jobs.Scoped(sc)}, nil)
		}
		return err
	})
	return out, err
}

// RequestSync queues a sync of the caller's folder now.
func (s *Service) RequestSync(ctx context.Context, sc scope.Scope) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		w, err := getWatch(ctx, tx, false)
		if err != nil {
			return err
		}
		if !w.Enabled {
			return fmt.Errorf("%w: the watch is switched off", ErrInvalid)
		}
		_, err = s.jobs.InsertTx(ctx, tx, SyncArgs{ScopedArgs: jobs.Scoped(sc)}, nil)
		return err
	})
}

// Imports lists the caller's recently handled files, newest first.
func (s *Service) Imports(ctx context.Context, sc scope.Scope, limit int) ([]Import, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var out []Import
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		out, err = listImports(ctx, tx, limit)
		return err
	})
	return out, err
}

// SyncResult reports what one sync did.
type SyncResult struct {
	Imported int
	Skipped  int
	Status   Status
	// More is true when the run stopped at maxDownloadsPerRun; the feed position was kept and the
	// next periodic run continues (handled files are skipped by their id and md5).
	More bool
}

// Sync reads the folder's new files and imports them. Problems the person has to fix (no Google
// connection, revoked access, folder missing) end the run with that status and no error; transient
// API failures return an error so the job retries, without moving the feed position.
func (s *Service) Sync(ctx context.Context, sc scope.Scope) (SyncResult, error) {
	var w watchRow
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		w, err = getWatch(ctx, tx, false)
		return err
	})
	if err != nil || !w.Enabled {
		return SyncResult{}, err
	}
	ts, err := s.tokens.TokenSource(ctx, sc)
	if err != nil {
		return s.finishWith(ctx, sc, w, err)
	}
	client, err := s.clients.Client(ctx, ts)
	if errors.Is(err, errNoProvider) {
		return s.finishWith(ctx, sc, w, err)
	}
	if err != nil {
		return SyncResult{}, err
	}
	folderID := ""
	if w.FolderID != nil {
		folderID = *w.FolderID
	} else if folderID, err = client.FindFolder(ctx, w.FolderName); err != nil {
		return s.finishWith(ctx, sc, w, err)
	}
	found, err := s.collect(ctx, client, w, folderID)
	if err != nil {
		return s.finishWith(ctx, sc, w, err)
	}

	res := SyncResult{Status: StatusOK}
	downloads := 0
	for _, f := range found.files {
		if downloads >= maxDownloadsPerRun {
			res.More = true
			break
		}
		outcome, err := s.importFile(ctx, sc, w, client, f)
		if err != nil {
			return s.finishWith(ctx, sc, w, err)
		}
		switch outcome {
		case outcomeImported:
			res.Imported++
			downloads++
		case outcomeDownloadedDuplicate:
			downloads++
		case outcomeSkipped:
			res.Skipped++
		}
	}

	state := syncState{folderID: &folderID, pageToken: w.PageToken, modifiedCursor: w.ModifiedCursor, status: StatusOK,
		syncedAt: s.clock.Now()}
	if !res.More {
		state.pageToken, state.modifiedCursor = &found.nextToken, found.cursor
	}
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if err := storeSyncState(ctx, tx, w.ID, state); err != nil {
			return err
		}
		if w.Status != StatusOK || w.FolderID == nil || res.Imported > 0 {
			return s.publishWatch(ctx, tx, w, "ingest")
		}
		return nil
	})
	if err != nil {
		return SyncResult{}, err
	}
	return res, nil
}

// found is what one sync has to look at.
type found struct {
	files     []File
	nextToken string
	cursor    *time.Time
}

// collect reads the changes feed after the stored page token, keeping files in the folder. Without
// a token (first run) or when Drive rejects it, the folder is listed by modifiedTime instead; the
// new start token is fetched before listing, so a file added meanwhile shows up next time.
func (s *Service) collect(ctx context.Context, c Client, w watchRow, folderID string) (found, error) {
	out := found{cursor: w.ModifiedCursor}
	if w.PageToken != nil {
		files, next, err := s.changes(ctx, c, *w.PageToken, folderID)
		switch {
		case err == nil:
			out.files, out.nextToken = files, next
		case errors.Is(err, ErrInvalidPageToken):
			s.logger.InfoContext(ctx, "drive: page token rejected, listing the folder", "watch_id", w.ID)
		default:
			return found{}, err
		}
	}
	if out.nextToken == "" {
		start, err := c.StartPageToken(ctx)
		if err != nil {
			return found{}, err
		}
		var since time.Time
		if w.ModifiedCursor != nil {
			since = *w.ModifiedCursor
		}
		if out.files, err = listFolder(ctx, c, folderID, since); err != nil {
			return found{}, err
		}
		out.nextToken = start
	}
	slices.SortStableFunc(out.files, func(a, b File) int { return a.ModifiedTime.Compare(b.ModifiedTime) })
	for _, f := range out.files {
		if out.cursor == nil || f.ModifiedTime.After(*out.cursor) {
			t := f.ModifiedTime
			out.cursor = &t
		}
	}
	return out, nil
}

func (s *Service) changes(ctx context.Context, c Client, token, folderID string) ([]File, string, error) {
	var out []File
	byID := map[string]int{}
	for range 1000 {
		files, next, newStart, err := c.Changes(ctx, token)
		if err != nil {
			return nil, "", err
		}
		for _, f := range files {
			if f.Trashed || !slices.Contains(f.Parents, folderID) || f.MIMEType == folderMIME {
				continue
			}
			// The feed lists a file once per change; keep its latest revision.
			if i, ok := byID[f.ID]; ok {
				out[i] = f
				continue
			}
			byID[f.ID] = len(out)
			out = append(out, f)
		}
		if newStart != "" {
			return out, newStart, nil
		}
		if next == "" {
			return nil, "", errors.New("drive: changes feed ended without a new start token")
		}
		token = next
	}
	return nil, "", errors.New("drive: changes feed did not end")
}

func listFolder(ctx context.Context, c Client, folderID string, since time.Time) ([]File, error) {
	var out []File
	page := ""
	for range 1000 {
		files, next, err := c.ListFolder(ctx, folderID, since, page)
		if err != nil {
			return nil, err
		}
		for _, f := range files {
			if !f.Trashed && f.MIMEType != folderMIME {
				out = append(out, f)
			}
		}
		if next == "" {
			return out, nil
		}
		page = next
	}
	return nil, errors.New("drive: folder listing did not end")
}

type outcome int

const (
	outcomeSeen outcome = iota
	outcomeSkipped
	outcomeImported
	outcomeDownloadedDuplicate
)

// importFile handles one file revision idempotently: a revision recorded before is skipped
// without a download; the document sink deduplicates by content, so a crash between upload and
// record only costs a second download.
func (s *Service) importFile(ctx context.Context, sc scope.Scope, w watchRow, c Client, f File) (outcome, error) {
	var done bool
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		done, err = seen(ctx, tx, f.ID, f.MD5)
		return err
	})
	if err != nil || done {
		return outcomeSeen, err
	}
	row := fileRow{watch: w, file: f}
	var data []byte
	switch {
	case !supported(f.MIMEType):
		row.status, row.skipReason = "skipped", "unsupported_type"
	case f.Size > MaxFileBytes:
		row.status, row.skipReason = "skipped", "too_large"
	default:
		data, err = c.Download(ctx, f.ID, MaxFileBytes)
		switch {
		case errors.Is(err, errDownloadTooLarge):
			row.status, row.skipReason = "skipped", "too_large"
		case err != nil:
			return outcomeSeen, err
		}
	}
	result := outcomeSkipped
	if data != nil {
		docID, created, err := s.sink.Upload(ctx, sc, ImportedFile{Filename: f.Name, Data: data,
			Visibility: w.DefaultVisibility, SourceRef: f.ID + ":" + f.MD5})
		switch {
		case errors.Is(err, ErrRejectedFile):
			row.status, row.skipReason = "skipped", "rejected"
		case err != nil:
			return outcomeSeen, fmt.Errorf("drive: hand file to documents: %w", err)
		default:
			row.status, row.documentID = "imported", &docID
			result = outcomeImported
			if !created {
				result = outcomeDownloadedDuplicate
			}
		}
	}
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		id, inserted, err := insertFile(ctx, tx, row)
		if err != nil || !inserted || row.status != "imported" {
			return err
		}
		return s.publisher.Publish(ctx, tx, events.Event{Kind: KindFileImported, SubjectKind: SubjectKind, SubjectID: id,
			OwnerID: w.OwnerID, HouseholdID: w.HouseholdID, Visibility: scope.Private, Origin: "ingest"})
	})
	return result, err
}

// finishWith records why a sync stopped. Conditions the person must fix become a status and end
// the job; anything else is also returned so River retries.
func (s *Service) finishWith(ctx context.Context, sc scope.Scope, w watchRow, cause error) (SyncResult, error) {
	var st Status
	var rl *jobs.RateLimitError
	switch {
	case errors.Is(cause, ErrNotConnected):
		st = StatusNotConnected
	case errors.Is(cause, ErrNeedsReauth):
		st = StatusNeedsReauth
	case errors.Is(cause, ErrFolderNotFound):
		st = StatusFolderNotFound
	case errors.As(cause, &rl):
		return SyncResult{}, cause
	default:
		st = StatusError
	}
	var msg *string
	if st == StatusError {
		m := truncate(jobs.Redact(cause).Error(), 300)
		msg = &m
	}
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if err := setStatus(ctx, tx, w.ID, st, msg, s.clock.Now()); err != nil {
			return err
		}
		if st != w.Status {
			return s.publishWatch(ctx, tx, w, "ingest")
		}
		return nil
	})
	if st == StatusError {
		return SyncResult{Status: st}, errors.Join(cause, err)
	}
	return SyncResult{Status: st}, err
}

func (s *Service) publishWatch(ctx context.Context, tx pgx.Tx, w watchRow, origin string) error {
	return s.publisher.Publish(ctx, tx, events.Event{Kind: KindWatchUpdated, SubjectKind: WatchSubjectKind, SubjectID: w.ID,
		OwnerID: w.OwnerID, HouseholdID: w.HouseholdID, Visibility: scope.Private, Origin: origin})
}
