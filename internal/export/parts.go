package export

import (
	"bytes"
	"context"
	"io"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/blob"
)

// partWriter cuts the zip stream into blobs of partSize: at most one part is held in memory (plus the
// store's envelope copy), however large the archive. onPart records each stored part right away, so a
// crash leaves no blob the run does not know about.
type partWriter struct {
	ctx    context.Context
	blobs  blob.Store
	size   int
	buf    bytes.Buffer
	onPart func(key uuid.UUID, size int64) error
	total  int64
}

func (p *partWriter) Write(b []byte) (int, error) {
	n := 0
	for len(b) > 0 {
		room := p.size - p.buf.Len()
		take := min(room, len(b))
		p.buf.Write(b[:take])
		b, n = b[take:], n+take
		if p.buf.Len() >= p.size {
			if err := p.flush(); err != nil {
				return n, err
			}
		}
	}
	return n, nil
}

func (p *partWriter) flush() error {
	if p.buf.Len() == 0 {
		return nil
	}
	if err := p.ctx.Err(); err != nil {
		return err
	}
	obj, err := p.blobs.Put(p.ctx, bytes.NewReader(p.buf.Bytes()), "application/octet-stream")
	if err != nil {
		return err
	}
	size := int64(p.buf.Len())
	p.total += size
	p.buf.Reset()
	return p.onPart(obj.Key, size)
}

// Close stores the last part.
func (p *partWriter) Close() error { return p.flush() }

// partsReader streams the stored parts back as one file, fetching one part at a time.
type partsReader struct {
	ctx   context.Context
	blobs blob.Store
	keys  []uuid.UUID
	cur   io.ReadCloser
	done  func()
}

func (r *partsReader) Read(b []byte) (int, error) {
	for {
		if r.cur == nil {
			if len(r.keys) == 0 {
				return 0, io.EOF
			}
			rc, _, err := r.blobs.Get(r.ctx, r.keys[0])
			if err != nil {
				return 0, err
			}
			r.cur, r.keys = rc, r.keys[1:]
		}
		n, err := r.cur.Read(b)
		if err == io.EOF {
			r.cur.Close()
			r.cur = nil
			if n > 0 {
				return n, nil
			}
			continue
		}
		return n, err
	}
}

// Close releases the current part and the download slot.
func (r *partsReader) Close() error {
	if r.cur != nil {
		r.cur.Close()
		r.cur = nil
	}
	if r.done != nil {
		r.done()
		r.done = nil
	}
	return nil
}
