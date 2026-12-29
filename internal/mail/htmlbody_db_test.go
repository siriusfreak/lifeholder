package mail

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/blob"
)

// EmailHTML reads the stored .eml of the caller's own message only: the spouse gets ErrNotFound,
// a text-only message no HTML.
func TestEmailHTMLOwnMailOnly(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	acc := f.mustLink(t, f.hh.A, "sub-a", port.CapGmail)
	htmlID := f.ingest(t, f.hh.A, acc, "aa01", rawMailWithPDF("Muster GmbH <news@muster.example>", "Angebot",
		`<p>Hallo Anna</p><img src="https://t.example/open.gif"><script>alert(1)</script><a href="https://muster.example/a">Mehr</a>`), "INBOX")
	textID := f.ingest(t, f.hh.A, acc, "aa02", rawMail("Muster GmbH <news@muster.example>", "Nur Text", "Hallo Anna"), "INBOX")
	svc := NewService(f.db, f.outbox, f.jobs, &fakeProposer{}, f.clock.Now).WithBlobs(f.blobs)

	b, err := svc.EmailHTML(ctx, f.hh.A, htmlID, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.HTML, "<p>Hallo Anna</p>") || strings.Contains(b.HTML, "script") || strings.Contains(b.HTML, "t.example") ||
		b.RemoteImages != 1 || !strings.Contains(b.HTML, `href="/inbox/link?url=https%3A%2F%2Fmuster.example%2Fa"`) {
		t.Errorf("own: %+v", b)
	}
	if b, err := svc.EmailHTML(ctx, f.hh.A, htmlID, true); err != nil || !strings.Contains(b.HTML, "https://t.example/open.gif") {
		t.Errorf("own with images: %+v %v", b, err)
	}
	if b, err := svc.EmailHTML(ctx, f.hh.A, textID, false); err != nil || b.HTML != "" {
		t.Errorf("text only: %+v %v", b, err)
	}
	for _, id := range []uuid.UUID{htmlID, uuid.New()} {
		if b, err := svc.EmailHTML(ctx, f.hh.B, id, true); !errors.Is(err, ErrNotFound) || b.HTML != "" {
			t.Errorf("spouse: %+v %v", b, err)
		}
	}
}

// countingBlobs counts the raw messages read and may say they are larger than they are.
type countingBlobs struct {
	Blobs
	gets int
	size int64
}

func (c *countingBlobs) Get(ctx context.Context, key uuid.UUID) (io.ReadCloser, blob.Object, error) {
	c.gets++
	r, o, err := c.Blobs.Get(ctx, key)
	if c.size > 0 {
		o.Size = c.size
	}
	return r, o, err
}

// Opening a message asks for its HTML twice and «Показать картинки» once more: the .eml is read
// and parsed once, while each ask still checks the message is the caller's own. A message too
// large to parse shows its text.
func TestEmailHTMLParsesOnce(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	acc := f.mustLink(t, f.hh.A, "sub-a", port.CapGmail)
	id := f.ingest(t, f.hh.A, acc, "aa01", rawMailWithPDF("Muster GmbH <news@muster.example>", "Angebot",
		`<p>Hallo Anna</p><img src="https://t.example/open.gif">`), "INBOX")
	blobs := &countingBlobs{Blobs: f.blobs}
	svc := NewService(f.db, f.outbox, f.jobs, &fakeProposer{}, f.clock.Now).WithBlobs(blobs)

	for _, images := range []bool{false, false, true} {
		if b, err := svc.EmailHTML(ctx, f.hh.A, id, images); err != nil || !strings.Contains(b.HTML, "Hallo Anna") ||
			strings.Contains(b.HTML, "t.example") == !images {
			t.Fatalf("images=%v: %+v %v", images, b, err)
		}
	}
	if blobs.gets != 1 {
		t.Errorf("reads = %d, want 1", blobs.gets)
	}
	if b, err := svc.EmailHTML(ctx, f.hh.B, id, false); !errors.Is(err, ErrNotFound) || b.HTML != "" {
		t.Errorf("spouse after a parse: %+v %v", b, err)
	}
	f.clock.Advance(parsedTTL)
	if _, err := svc.EmailHTML(ctx, f.hh.A, id, false); err != nil || blobs.gets != 2 {
		t.Errorf("after a while: reads = %d, %v", blobs.gets, err)
	}

	large := &countingBlobs{Blobs: f.blobs, size: maxRawForHTML + 1}
	svc = NewService(f.db, f.outbox, f.jobs, &fakeProposer{}, f.clock.Now).WithBlobs(large)
	if b, err := svc.EmailHTML(ctx, f.hh.A, id, false); err != nil || b.HTML != "" {
		t.Errorf("too large: %+v %v", b, err)
	}
}

func TestParsedCacheBounds(t *testing.T) {
	c := &parsedCache{}
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	keys := make([]uuid.UUID, parsedMaxCount+2)
	for i := range keys {
		keys[i] = uuid.New()
		c.put(keys[i], parsedHTML{html: "<p>x</p>"}, now)
	}
	if _, ok := c.get(keys[0], now); ok {
		t.Error("the oldest outlived the count bound")
	}
	if _, ok := c.get(keys[len(keys)-1], now); !ok {
		t.Error("the newest is gone")
	}
	big := parsedHTML{html: strings.Repeat("x", parsedMaxBytes/2+1)}
	c.put(uuid.New(), big, now)
	c.put(uuid.New(), big, now)
	if c.bytes > parsedMaxBytes || len(c.entries) != 1 {
		t.Errorf("bytes = %d, entries = %d", c.bytes, len(c.entries))
	}
	c.put(uuid.New(), parsedHTML{html: strings.Repeat("x", parsedMaxBytes+1)}, now)
	if _, ok := c.get(keys[len(keys)-1], now.Add(parsedTTL)); ok || c.bytes != 0 {
		t.Errorf("expired: bytes = %d, entries = %d", c.bytes, len(c.entries))
	}
}
