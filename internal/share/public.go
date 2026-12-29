package share

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The public link: GET /share/<token> outside /api and outside the session. The token is the only
// credential. Its lookup runs on the system path and reads (id, owner_id, household_id) only; every
// other read and every write happens in the creator's scope, so the recipient gets exactly what the
// creator sees at that moment (a document deleted or made private again is no longer delivered).

// maxFileBytes bounds a delivered document (read into memory to stamp it); maxZipBytes the archive.
const (
	maxFileBytes = 100 << 20
	maxZipBytes  = 300 << 20
)

// ErrZipTooBig: the archive would exceed maxZipBytes; the files can still be downloaded one by one.
var ErrZipTooBig = errors.New("share: too big for one archive")

// Session is an opened, active link (PIN checked when it has one).
type Session struct {
	bundle Bundle
	sc     scope.Scope
	ip     string
	now    time.Time
}

// Bundle is the opened bundle.
func (s *Session) Bundle() Bundle { return s.bundle }

// resolve finds the bundle of a token. Unknown and malformed tokens are ErrNotFound alike.
func (s *Service) resolve(ctx context.Context, token string) (uuid.UUID, scope.Scope, error) {
	var id uuid.UUID
	var sc scope.Scope
	if !tokenPattern.MatchString(token) {
		return id, sc, ErrNotFound
	}
	err := s.db.AsSystem(ctx, "share: link token lookup", func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT id, owner_id, household_id FROM share_bundles WHERE token_hash = $1`,
			hashToken(token)).Scan(&id, &sc.UserID, &sc.HouseholdID)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return id, sc, ErrNotFound
	}
	return id, sc, err
}

// Lang is the page language of a token's bundle ("de" when unknown), for the error pages.
func (s *Service) Lang(ctx context.Context, token string) string {
	id, sc, err := s.resolve(ctx, token)
	if err != nil {
		return "de"
	}
	lang := "de"
	_ = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT lang FROM share_bundles WHERE id = $1`, id).Scan(&lang)
	})
	return lang
}

// Enter opens a link: ErrNotFound for an unknown token, ErrEnded (logged as refused) for an expired,
// revoked or locked one, ErrPINRequired when the PIN cookie is missing or stale.
func (s *Service) Enter(ctx context.Context, token, unlock, ip string) (*Session, error) {
	id, sc, err := s.resolve(ctx, token)
	if err != nil {
		return nil, err
	}
	now := s.now()
	var b Bundle
	ended := false
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if b, err = getBundle(ctx, tx, id, false); err != nil {
			return err
		}
		if b.Status(now) != StatusActive {
			ended = true
			return logAccess(ctx, tx, id, nil, ActionRefused, ip, nil, now, 0, 0)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if ended {
		return nil, ErrEnded
	}
	if b.HasPIN && !validUnlock(unlock, b.ID, b.pinHash, now) {
		return &Session{bundle: b, sc: sc, ip: ip, now: now}, ErrPINRequired
	}
	return &Session{bundle: b, sc: sc, ip: ip, now: now}, nil
}

// Unlock checks a PIN and returns the cookie value proving it. Every wrong PIN is logged; the
// MaxPINFailures-th locks the link for good and tells the creator.
func (s *Service) Unlock(ctx context.Context, token, pin, ip string) (string, error) {
	id, sc, err := s.resolve(ctx, token)
	if err != nil {
		return "", err
	}
	now := s.now()
	var b Bundle
	var cookie string
	locked := false
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if b, err = getBundle(ctx, tx, id, true); err != nil {
			return err
		}
		if b.Status(now) != StatusActive {
			return ErrEnded
		}
		if !b.HasPIN {
			cookie = ""
			return nil
		}
		if len(pin) <= 4*maxPIN && checkPIN(pin, b.pinSalt, b.pinHash) {
			cookie = unlockValue(b.ID, b.pinHash, now)
			return nil
		}
		n, err := addPINFailure(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := logAccess(ctx, tx, id, nil, ActionPINFailed, ip, nil, now, 0, 0); err != nil {
			return err
		}
		if n >= MaxPINFailures {
			if _, err := endBundle(ctx, tx, id, ReasonLocked, now); err != nil {
				return err
			}
			if err := logAccess(ctx, tx, id, nil, ActionLocked, ip, nil, now, 0, 0); err != nil {
				return err
			}
			locked = true
		}
		return s.publish(ctx, tx, sc, KindAccessed, id, "system")
	})
	if err != nil {
		return "", err
	}
	if locked {
		var locale string
		if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
			var err error
			locale, err = userLocale(ctx, tx)
			return err
		}); err != nil {
			return "", err
		}
		b.RevokeReason = ReasonLocked
		if err := s.notifyEnded(ctx, sc, locale, b, now); err != nil {
			// The bundle stays todo_pending: the next expiry run writes the to-do.
			s.logger.ErrorContext(ctx, "share: lock to-do failed", "error", err)
		}
		return "", ErrEnded
	}
	if cookie == "" && b.HasPIN {
		return "", ErrBadPIN
	}
	return cookie, nil
}

// PageItem is one entry on the recipient's page.
type PageItem struct {
	ID       uuid.UUID
	Title    string
	Filename string
	Size     int64
}

// Page is what the recipient sees.
type Page struct {
	Title, Recipient, Note, Lang string
	ExpiresAt                    time.Time
	Watermark                    bool
	Items                        []PageItem
}

// Page lists the deliverable items and logs the view.
func (s *Service) Page(ctx context.Context, sess *Session) (Page, error) {
	b := sess.bundle
	items, err := s.items(ctx, sess)
	if err != nil {
		return Page{}, err
	}
	p := Page{Title: b.Title, Recipient: b.Recipient, Note: b.Note, Lang: b.Lang, ExpiresAt: b.ExpiresAt.In(s.loc),
		Watermark: b.Watermark, Items: []PageItem{}}
	for _, it := range items {
		p.Items = append(p.Items, PageItem{ID: it.ID, Title: it.Title, Filename: deliveredName(b, it), Size: it.Size})
	}
	err = s.db.InScope(ctx, sess.sc, func(tx pgx.Tx) error {
		if err := logAccess(ctx, tx, b.ID, nil, ActionView, sess.ip, nil, sess.now, 1, 0); err != nil {
			return err
		}
		return s.publish(ctx, tx, sess.sc, KindAccessed, b.ID, "system")
	})
	return p, err
}

// items are the bundle's deliverable items: summaries with a snapshot, documents the creator still sees.
func (s *Service) items(ctx context.Context, sess *Session) ([]Item, error) {
	var all []Item
	err := s.db.InScope(ctx, sess.sc, func(tx pgx.Tx) error {
		var err error
		all, err = listItems(ctx, tx, sess.bundle.ID, true)
		return err
	})
	if err != nil {
		return nil, err
	}
	out := make([]Item, 0, len(all))
	for _, it := range all {
		if it.Kind == KindSummary {
			if it.Available {
				out = append(out, it)
			}
			continue
		}
		if _, err := s.document(ctx, sess.sc, it); err != nil {
			if errors.Is(err, ErrNotFound) {
				continue
			}
			return nil, err
		}
		it.Available = true
		out = append(out, it)
	}
	return out, nil
}

// File is one delivered file.
type File struct {
	Name     string
	MIMEType string
	Body     []byte
	// Inline: a summary page (our own HTML) may be shown in the browser; documents are attachments.
	Inline bool
}

// File delivers one item (stamped when the bundle says so) and logs the download.
func (s *Service) File(ctx context.Context, sess *Session, itemID uuid.UUID) (File, error) {
	items, err := s.items(ctx, sess)
	if err != nil {
		return File{}, err
	}
	for _, it := range items {
		if it.ID != itemID {
			continue
		}
		f, wm, err := s.deliver(ctx, sess, it)
		if err != nil {
			return File{}, err
		}
		err = s.db.InScope(ctx, sess.sc, func(tx pgx.Tx) error {
			if err := countItemDownload(ctx, tx, it.ID); err != nil {
				return err
			}
			if err := logAccess(ctx, tx, sess.bundle.ID, &it.ID, ActionDownload, sess.ip, wm, sess.now, 0, 1); err != nil {
				return err
			}
			return s.publish(ctx, tx, sess.sc, KindAccessed, sess.bundle.ID, "system")
		})
		return f, err
	}
	return File{}, ErrNotFound
}

// Zip streams every deliverable item into one archive and logs it as one download_all.
func (s *Service) Zip(ctx context.Context, sess *Session, w io.Writer) error {
	items, err := s.items(ctx, sess)
	if err != nil {
		return err
	}
	if len(items) == 0 {
		return ErrNotFound
	}
	zw := zip.NewWriter(w)
	used := map[string]int{}
	var sent []uuid.UUID
	// The archive counts as stamped only when every file in it is: one file that could not carry a stamp
	// (Word, text, HEIC) or failed to take it makes the log say «unstamped».
	all := true
	total := 0
	for _, it := range items {
		f, wm, err := s.deliver(ctx, sess, it)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		if wm == nil || !*wm {
			all = false
		}
		if total += len(f.Body); total > maxZipBytes {
			return ErrZipTooBig
		}
		name := uniqueName(used, f.Name)
		hw, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: sess.now})
		if err != nil {
			return err
		}
		if _, err := hw.Write(f.Body); err != nil {
			return err
		}
		sent = append(sent, it.ID)
	}
	if err := zw.Close(); err != nil {
		return err
	}
	var wm *bool
	if sess.bundle.Watermark {
		wm = &all
	}
	return s.db.InScope(ctx, sess.sc, func(tx pgx.Tx) error {
		for _, id := range sent {
			if err := countItemDownload(ctx, tx, id); err != nil {
				return err
			}
		}
		if err := logAccess(ctx, tx, sess.bundle.ID, nil, ActionDownloadAll, sess.ip, wm, sess.now, 0, len(sent)); err != nil {
			return err
		}
		return s.publish(ctx, tx, sess.sc, KindAccessed, sess.bundle.ID, "system")
	})
}

func uniqueName(used map[string]int, name string) string {
	key := strings.ToLower(name)
	used[key]++
	if n := used[key]; n > 1 {
		ext := ""
		if i := strings.LastIndexByte(name, '.'); i > 0 {
			name, ext = name[:i], name[i:]
		}
		return fmt.Sprintf("%s (%d)%s", name, n, ext)
	}
	return name
}

// stampable reports whether a document of this type is stamped (PDF) or put on a stamped page (scan).
func stampable(mimeType string) (pdf, image bool) {
	base, _, _ := mime.ParseMediaType(mimeType)
	return base == "application/pdf", base == "image/jpeg" || base == "image/png"
}

// deliveredName is the name the recipient gets: a stamped scan becomes a PDF.
func deliveredName(b Bundle, it Item) string {
	if _, img := stampable(it.MIMEType); b.Watermark && it.Kind == KindDocument && img {
		return strings.TrimSuffix(it.Filename, extension(it.Filename, "")) + ".pdf"
	}
	return it.Filename
}

// deliver reads an item and stamps it. watermarked is nil when the bundle has no watermark or the type
// cannot carry one, false when stamping failed (the original goes out, the log says so).
func (s *Service) deliver(ctx context.Context, sess *Session, it Item) (File, *bool, error) {
	b := sess.bundle
	text := WatermarkText(b.Recipient, sess.now.In(s.loc).Format("02.01.2006"))
	yes, no := true, false
	if it.Kind == KindSummary {
		f := File{Name: it.Filename, MIMEType: "text/html; charset=utf-8", Body: it.snapshot, Inline: true}
		if !b.Watermark {
			return f, nil, nil
		}
		f.Body = stampHTML(it.snapshot, cleanLine(b.Recipient), sess.now.In(s.loc).Format("02.01.2006"))
		return f, &yes, nil
	}
	if _, err := s.document(ctx, sess.sc, it); err != nil {
		return File{}, nil, err
	}
	rc, err := s.docs.Open(ctx, sess.sc, *it.DocumentID)
	if err != nil {
		return File{}, nil, err
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, maxFileBytes+1))
	if err != nil {
		return File{}, nil, err
	}
	if len(data) > maxFileBytes {
		return File{}, nil, fmt.Errorf("share: document %s is larger than %d bytes", it.ID, maxFileBytes)
	}
	f := File{Name: it.Filename, MIMEType: it.MIMEType, Body: data}
	pdf, img := stampable(it.MIMEType)
	if !b.Watermark || (!pdf && !img) {
		return f, nil, nil
	}
	src := data
	if img {
		if src, err = s.imageToPDF(ctx, data); err != nil {
			s.logger.WarnContext(ctx, "share: scan not converted; sent as is", "item", it.ID, "error", err)
			return f, &no, nil
		}
	}
	out, err := s.stampPDF(ctx, src, text)
	if err != nil {
		s.logger.WarnContext(ctx, "share: document not stamped; sent as is", "item", it.ID, "error", err)
		return f, &no, nil
	}
	return File{Name: deliveredName(b, it), MIMEType: "application/pdf", Body: out}, &yes, nil
}

// stampHTML puts a fixed «Nur für …» band on every printed page of a summary.
func stampHTML(page []byte, recipient, day string) []byte {
	band := `<div style="position:fixed;top:0;left:0;right:0;padding:4px 8px;background:#fde8e8;color:#8b0000;` +
		`font:600 12px system-ui,sans-serif;text-align:center;border-bottom:1px solid #e3a5a5;z-index:9">Nur für ` +
		htmlEscape(recipient) + `, ` + day + `</div><div style="height:28px"></div>`
	i := bytes.Index(bytes.ToLower(page), []byte("<body"))
	if i < 0 {
		return append([]byte(band), page...)
	}
	j := bytes.IndexByte(page[i:], '>')
	if j < 0 {
		return append([]byte(band), page...)
	}
	at := i + j + 1
	out := make([]byte, 0, len(page)+len(band))
	out = append(out, page[:at]...)
	out = append(out, band...)
	return append(out, page[at:]...)
}

var htmlReplacer = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&#34;", "'", "&#39;")

func htmlEscape(s string) string { return htmlReplacer.Replace(s) }
