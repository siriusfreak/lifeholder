package share

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"path"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// DB runs work in the caller's scope.
type DB interface {
	InScope(ctx context.Context, s scope.Scope, fn func(pgx.Tx) error) error
}

// ModuleDB adds the system path: the token lookup of the public link and the expiry fan-out.
type ModuleDB interface {
	DB
	AsSystem(ctx context.Context, reason string, fn func(pgx.Tx) error) error
}

// JobClient enqueues fan-out batches.
type JobClient interface {
	InsertManyTx(ctx context.Context, tx pgx.Tx, params []river.InsertManyParams) ([]*rivertype.JobInsertResult, error)
}

// Event kinds. Ids only; everything is private to the bundle's creator.
const (
	KindCreated  = "share.created"
	KindUpdated  = "share.updated"
	KindAccessed = "share.accessed"

	SubjectBundle = "share_bundle"
)

// KindSpecs declares the module's events.
func KindSpecs() []events.KindSpec {
	return []events.KindSpec{
		{Kind: KindCreated, SubjectKind: SubjectBundle, Description: "a member made a share link (private)"},
		{Kind: KindUpdated, SubjectKind: SubjectBundle,
			Description: "a share link was revoked, extended, expired, locked or removed (private)"},
		{Kind: KindAccessed, SubjectKind: SubjectBundle,
			Description: "the recipient opened a share link or downloaded from it (private)"},
	}
}

// Service holds the use cases.
type Service struct {
	db        ModuleDB
	publisher events.Publisher
	docs      Documents
	summaries []Summaries
	tasks     Tasks
	stamper   Stamper
	origin    string
	clock     clock.Clock
	loc       *time.Location
	logger    *slog.Logger
}

func (s *Service) now() time.Time { return s.clock.Now().Truncate(time.Microsecond) }

func (s *Service) publish(ctx context.Context, tx pgx.Tx, sc scope.Scope, kind string, id uuid.UUID, origin string) error {
	return s.publisher.Publish(ctx, tx, events.Event{Kind: kind, SubjectKind: SubjectBundle, SubjectID: id,
		OwnerID: sc.UserID, HouseholdID: sc.HouseholdID, Visibility: scope.Private, Payload: json.RawMessage(`{}`),
		Origin: origin})
}

// URL is the public link of a token.
func (s *Service) URL(token string) string {
	return strings.TrimRight(s.origin, "/") + PublicPrefix + token
}

// List returns the caller's bundles.
func (s *Service) List(ctx context.Context, sc scope.Scope) ([]Bundle, error) {
	var out []Bundle
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		out, err = listBundles(ctx, tx)
		return err
	})
	now := s.now()
	for i := range out {
		out[i].State = out[i].Status(now)
	}
	return out, err
}

// Get returns one bundle with its items (availability checked now) and its log.
func (s *Service) Get(ctx context.Context, sc scope.Scope, id uuid.UUID) (Detail, error) {
	var d Detail
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if d.Bundle, err = getBundle(ctx, tx, id, false); err != nil {
			return err
		}
		if d.Entries, err = listItems(ctx, tx, id, false); err != nil {
			return err
		}
		d.Log, err = listLog(ctx, tx, id)
		return err
	})
	if err != nil {
		return Detail{}, err
	}
	d.State = d.Status(s.now())
	for i := range d.Entries {
		if d.Entries[i].Kind == KindDocument {
			_, err := s.document(ctx, sc, d.Entries[i])
			if err != nil && !errors.Is(err, ErrNotFound) {
				return Detail{}, err
			}
			d.Entries[i].Available = err == nil
		}
	}
	return d, nil
}

// document reads an item's document in the creator's scope: gone when it was deleted, when the creator
// no longer sees it, or when it is mail-derived and not the creator's own (§9.11).
func (s *Service) document(ctx context.Context, sc scope.Scope, it Item) (DocInfo, error) {
	if it.DocumentID == nil {
		return DocInfo{}, ErrNotFound
	}
	d, err := s.docs.Get(ctx, sc, *it.DocumentID)
	if err != nil {
		return DocInfo{}, err
	}
	if d.FromMail && d.OwnerID != sc.UserID {
		return DocInfo{}, ErrNotFound
	}
	return d, nil
}

// Candidate is a document for the picker.
type Candidate struct {
	DocInfo
	Mine    bool
	Allowed bool
}

// Candidates lists documents the caller sees. A mail-derived document of the other member is listed as
// not allowed (it can only reach the caller through the owner's explicit sharing, and only the owner
// may hand it to a third party).
func (s *Service) Candidates(ctx context.Context, sc scope.Scope, f DocFilter) ([]Candidate, error) {
	if f.Limit <= 0 || f.Limit > 100 {
		f.Limit = 100
	}
	f.Query = cleanLine(f.Query)
	docs, err := s.docs.Find(ctx, sc, f)
	if err != nil {
		return nil, err
	}
	out := make([]Candidate, 0, len(docs))
	for _, d := range docs {
		mine := d.OwnerID == sc.UserID
		out = append(out, Candidate{DocInfo: d, Mine: mine, Allowed: mine || !d.FromMail})
	}
	return out, nil
}

// SummaryOptions lists the summaries the caller may add.
func (s *Service) SummaryOptions(ctx context.Context, sc scope.Scope) ([]SummaryOption, error) {
	var locale string
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		locale, err = userLocale(ctx, tx)
		return err
	}); err != nil {
		return nil, err
	}
	out := []SummaryOption{}
	for _, src := range s.summaries {
		opts, err := src.Options(ctx, sc, locale)
		if err != nil {
			s.logger.WarnContext(ctx, "share: summary options failed", "kind", src.Kind(), "error", err)
			continue
		}
		out = append(out, opts...)
	}
	return out, nil
}

func (s *Service) summary(kind string) Summaries {
	for _, src := range s.summaries {
		if src.Kind() == kind {
			return src
		}
	}
	return nil
}

// Create makes a bundle: every document must be one the caller sees; a mail-derived one must be the
// caller's own and listed in ConfirmMail. Summaries are rendered now, in the caller's scope, and kept
// as a snapshot until the bundle ends. The link is returned once.
func (s *Service) Create(ctx context.Context, sc scope.Scope, in Input) (Created, error) {
	if err := in.normalize(); err != nil {
		return Created{}, err
	}
	now := s.now()
	items := make([]Item, 0, len(in.Documents)+len(in.Summaries))
	confirmed := map[int]bool{}
	for _, id := range in.Documents {
		d, err := s.docs.Get(ctx, sc, id)
		if errors.Is(err, ErrNotFound) {
			return Created{}, fmt.Errorf("%w: document %s is not visible", ErrInvalid, id)
		}
		if err != nil {
			return Created{}, err
		}
		if d.FromMail {
			if d.OwnerID != sc.UserID {
				return Created{}, ErrMailForeign
			}
			if !slices.Contains(in.ConfirmMail, id) {
				return Created{}, ErrMailConfirm
			}
			confirmed[len(items)] = true
		}
		docID := d.ID
		title := cleanLine(d.Title)
		if title == "" {
			title = cleanLine(d.Filename)
		}
		if title == "" {
			title = "Dokument"
		}
		items = append(items, Item{Position: len(items), Kind: KindDocument, DocumentID: &docID, Title: clip(title, 200),
			Filename: fileName(title, extension(d.Filename, d.MIMEType)), MIMEType: clip(d.MIMEType, 120), Size: d.Size,
			FromMail: d.FromMail})
	}
	for _, ref := range in.Summaries {
		src := s.summary(ref.Kind)
		if src == nil {
			return Created{}, fmt.Errorf("%w: summary %s", ErrInvalid, ref.Kind)
		}
		r, err := src.Render(ctx, sc, ref.Key, in.Lang)
		if err != nil {
			return Created{}, err
		}
		if len(r.HTML) == 0 || len(r.HTML) > maxSnapshot {
			return Created{}, fmt.Errorf("%w: summary %s is empty or too big", ErrInvalid, ref.Kind)
		}
		title := clip(cleanLine(r.Title), 200)
		if title == "" {
			title = ref.Kind
		}
		name := r.Filename
		if name == "" {
			name = fileName(title, ".html")
		}
		items = append(items, Item{Position: len(items), Kind: KindSummary, SummaryKind: ref.Kind, SummaryKey: ref.Key,
			Title: title, Filename: clip(name, 200), MIMEType: "text/html; charset=utf-8", Size: int64(len(r.HTML)),
			snapshot: r.HTML})
	}
	token, err := newToken()
	if err != nil {
		return Created{}, err
	}
	nb := newBundle{Input: in, TokenHash: hashToken(token), TokenHint: tokenHint(token),
		ExpiresAt: now.Add(time.Duration(in.Days) * 24 * time.Hour)}
	if in.PIN != "" {
		if nb.PINSalt, nb.PINHash, err = newPIN(in.PIN); err != nil {
			return Created{}, err
		}
	}
	var id uuid.UUID
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if id, err = insertBundle(ctx, tx, nb); err != nil {
			return err
		}
		for i, it := range items {
			var at *time.Time
			if confirmed[i] {
				at = &now
			}
			if err := insertItem(ctx, tx, id, it, at); err != nil {
				return err
			}
		}
		return s.publish(ctx, tx, sc, KindCreated, id, "user")
	})
	if err != nil {
		return Created{}, err
	}
	d, err := s.Get(ctx, sc, id)
	if err != nil {
		return Created{}, err
	}
	return Created{Detail: d, URL: s.URL(token)}, nil
}

// Revoke ends an active link now (an ended one stays as it is).
func (s *Service) Revoke(ctx context.Context, sc scope.Scope, id uuid.UUID) (Detail, error) {
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if _, err := getBundle(ctx, tx, id, true); err != nil {
			return err
		}
		ended, err := endBundle(ctx, tx, id, ReasonManual, s.now())
		if err != nil || !ended {
			return err
		}
		return s.publish(ctx, tx, sc, KindUpdated, id, "user")
	})
	if err != nil {
		return Detail{}, err
	}
	return s.Get(ctx, sc, id)
}

// Extend moves the expiry of an active link to days from now (shortening is allowed too).
func (s *Service) Extend(ctx context.Context, sc scope.Scope, id uuid.UUID, days int) (Detail, error) {
	if days < 1 || days > MaxDays {
		return Detail{}, fmt.Errorf("%w: days", ErrInvalid)
	}
	now := s.now()
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		b, err := getBundle(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if b.Status(now) != StatusActive {
			return ErrEnded
		}
		if err := setExpiry(ctx, tx, id, now.Add(time.Duration(days)*24*time.Hour)); err != nil {
			return err
		}
		return s.publish(ctx, tx, sc, KindUpdated, id, "user")
	})
	if err != nil {
		return Detail{}, err
	}
	return s.Get(ctx, sc, id)
}

// Delete removes an ended bundle with its items and log.
func (s *Service) Delete(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		b, err := getBundle(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if b.Status(s.now()) == StatusActive {
			return ErrActive
		}
		if err := deleteBundle(ctx, tx, id); err != nil {
			return err
		}
		return s.publish(ctx, tx, sc, KindUpdated, id, "user")
	})
}

// ExpireResult is what one expiry run did.
type ExpireResult struct {
	Expired int
	Purged  int64
}

// Expire revokes the caller's links past their expiry (dropping summary snapshots), tells the creator
// with a to-do, and removes bundles that ended more than a year ago with their log. Revoking marks the
// bundle todo_pending in the same transaction; the flag is cleared only once the to-do exists, so a run
// that fails half-way (or a lock whose to-do failed) is caught up by the retry or the next hourly run.
func (s *Service) Expire(ctx context.Context, sc scope.Scope) (ExpireResult, error) {
	now := s.now()
	var res ExpireResult
	var pending []Bundle
	var locale string
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		due, err := dueBundles(ctx, tx, now)
		if err != nil {
			return err
		}
		for _, b := range due {
			ok, err := endBundle(ctx, tx, b.ID, ReasonExpired, now)
			if err != nil {
				return err
			}
			if ok {
				res.Expired++
				if err := s.publish(ctx, tx, sc, KindUpdated, b.ID, "system"); err != nil {
					return err
				}
			}
		}
		if res.Purged, err = purgeEnded(ctx, tx, now.Add(-retention)); err != nil {
			return err
		}
		if pending, err = pendingTodos(ctx, tx); err != nil {
			return err
		}
		locale, err = userLocale(ctx, tx)
		return err
	})
	if err != nil {
		return res, err
	}
	for _, b := range pending {
		if err := s.notifyEnded(ctx, sc, locale, b, now); err != nil {
			return res, err
		}
	}
	return res, nil
}

// notifyEnded writes the creator's to-do for a bundle that ended by itself and clears its pending flag.
// The to-do's dedupe key makes a repeat after a failed clear harmless.
func (s *Service) notifyEnded(ctx context.Context, sc scope.Scope, locale string, b Bundle, now time.Time) error {
	if err := s.todo(ctx, sc, locale, b, b.RevokeReason, now); err != nil {
		return err
	}
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error { return clearTodoPending(ctx, tx, b.ID) })
}

// todo tells the creator a link ended by itself (expired or locked by wrong PINs).
func (s *Service) todo(ctx context.Context, sc scope.Scope, locale string, b Bundle, reason string, now time.Time) error {
	title, notes := endedTexts(locale, b, reason, now.In(s.loc))
	day := civil(now.In(s.loc))
	_, _, err := s.tasks.CreateTask(ctx, sc, tasksport.NewTask{Title: title, Notes: notes, Due: &day,
		SourceKind: SubjectBundle, SourceID: b.ID, DedupeKey: "share." + reason + ":" + b.ID.String(),
		Visibility: scope.Private})
	return err
}

func civil(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return strings.TrimSpace(string(r[:n]))
}

// extension picks the file extension: the original file name's, else one for the type.
func extension(filename, mimeType string) string {
	if ext := strings.ToLower(path.Ext(filename)); len(ext) >= 2 && len(ext) <= 6 {
		return ext
	}
	switch base, _, _ := mime.ParseMediaType(mimeType); base {
	case "application/pdf":
		return ".pdf"
	case "image/jpeg":
		return ".jpg"
	case "image/png":
		return ".png"
	case "text/html":
		return ".html"
	}
	if exts, _ := mime.ExtensionsByType(mimeType); len(exts) > 0 {
		return exts[0]
	}
	return ""
}

// fileName makes a download name from a title: letters (umlauts included), digits, space, dot, dash
// and underscore; at most 80 characters before the extension.
func fileName(title, ext string) string {
	title = strings.TrimSuffix(title, ext)
	var b strings.Builder
	for _, r := range title {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_' || r == '.':
			b.WriteRune(r)
		case unicode.IsSpace(r) || r == '/' || r == '\\' || r == ':':
			b.WriteByte(' ')
		}
	}
	name := strings.Trim(clip(strings.Join(strings.Fields(b.String()), " "), 80), ". ")
	if name == "" {
		name = "dokument"
	}
	return name + ext
}
