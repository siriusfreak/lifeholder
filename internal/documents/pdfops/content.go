package pdfops

import (
	"bytes"
	"compress/zlib"
	"context"
	"errors"
	"io"

	"github.com/pdfcpu/pdfcpu/pkg/filter"

	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/types"
)

// Bounds on reading the content streams of one document, against a file built to make it work:
// many pages may draw one large stream, or many large ones. maxDocContent bounds the bytes
// decoded and interpreted for the whole document (a stream drawn again from the cache still
// counts what interpreting it costs); maxCachedContent bounds the decoded streams kept for
// reuse. A 500-page statement of 50 KB pages needs 25 MB.
const (
	maxDocContent    = 64 << 20
	maxCachedContent = 32 << 20
)

// contents reads the content streams of one document's pages and forms, each decoded stream
// object once while the cache has room.
type contents struct {
	pctx   *model.Context
	cache  map[int][]byte // by object number; nil for a stream that does not decode
	cached int
	// spent counts the bytes decoded and handed out so far.
	spent int
}

func newContents(pctx *model.Context) *contents {
	return &contents{pctx: pctx, cache: map[int][]byte{}}
}

// charge counts n bytes of work; false when the document's budget is spent.
func (cs *contents) charge(n int) bool {
	cs.spent += n
	return cs.spent <= maxDocContent
}

// stream decodes a stream object (at most maxContent bytes); ok is false when it does not
// decode, and err is ErrTooLarge when the budget is spent.
func (cs *contents) stream(o types.Object) (c []byte, ok bool, err error) {
	ref, isRef := o.(types.IndirectRef)
	if isRef {
		if c, hit := cs.cache[ref.ObjectNumber.Value()]; hit {
			if !cs.charge(len(c)) {
				return nil, false, ErrTooLarge
			}
			return c, c != nil, nil
		}
	}
	sd, _, err := cs.pctx.DereferenceStreamDict(o)
	if err != nil || sd == nil {
		return nil, false, nil
	}
	// Charged before decoding: a stream that inflates past maxContent costs that much to find out.
	if !cs.charge(len(sd.Raw)) {
		return nil, false, ErrTooLarge
	}
	if err := sd.DecodeWithLimit(maxContent); err != nil {
		if !cs.charge(maxContent) {
			return nil, false, ErrTooLarge
		}
		if isRef {
			cs.cache[ref.ObjectNumber.Value()] = nil
		}
		return nil, false, nil
	}
	c = sd.Content
	if c == nil {
		c = []byte{}
	}
	if !cs.charge(len(c)) {
		return nil, false, ErrTooLarge
	}
	if isRef && cs.cached+len(c) <= maxCachedContent {
		cs.cache[ref.ObjectNumber.Value()] = c
		cs.cached += len(c)
	}
	return c, true, nil
}

// page returns a page's content (its streams joined, at most maxContent bytes); nil when it has
// none that decodes.
func (cs *contents) page(ctx context.Context, n int) ([]byte, error) {
	pd, _, _, err := cs.pctx.PageDict(ctx, n, false)
	if err != nil || pd == nil {
		return nil, nil
	}
	o, found := pd.Find("Contents")
	if !found {
		return nil, nil
	}
	if ref, isRef := o.(types.IndirectRef); isRef {
		// A single stream, or an array of them behind a reference.
		if d, err := cs.pctx.Dereference(ref); err == nil {
			if arr, isArr := d.(types.Array); isArr {
				o = arr
			}
		}
	}
	arr, isArr := o.(types.Array)
	if !isArr {
		c, _, err := cs.stream(o)
		return c, err
	}
	var out []byte
	for _, e := range arr {
		if e == nil {
			continue
		}
		c, ok, err := cs.stream(e)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		if len(out)+len(c)+1 > maxContent {
			break
		}
		if len(out) > 0 {
			out = append(out, '\n')
		}
		out = append(out, c...)
	}
	return out, nil
}

// key identifies a page's content for reuse: the object number of its single content stream, 0
// when it has several or none.
func (cs *contents) key(ctx context.Context, n int) int {
	pd, _, _, err := cs.pctx.PageDict(ctx, n, false)
	if err != nil || pd == nil {
		return 0
	}
	if ref, ok := pd["Contents"].(types.IndirectRef); ok {
		if d, err := cs.pctx.Dereference(ref); err == nil {
			if _, isStream := d.(types.StreamDict); isStream {
				return ref.ObjectNumber.Value()
			}
		}
	}
	return 0
}

// maxPrunedContent bounds the page content pdfcpu parses, page by page, to prune each page's
// resources to those it uses: a stream drawn by every page is parsed once per page, so 300 pages
// sharing 1 MB of content cost 300 MB of parsing (seconds, and gigabytes allocated). Beyond it a
// document is read without that pruning (see open).
const maxPrunedContent = 128 << 20

// contentWork is what pruning a document's resources parses: the decoded content of every page
// summed, a stream counted on every page that draws it (each stream object is decoded once to
// learn its size). It stops past maxPrunedContent. tooLarge: a page's content inflates past
// maxDecodeBytes, which pdfcpu would decode again to fail on.
func contentWork(ctx context.Context, pctx *model.Context) (work int, tooLarge bool) {
	sizes := map[int]int{}
	size := func(o types.Object) int {
		ref, isRef := o.(types.IndirectRef)
		if isRef {
			if n, ok := sizes[ref.ObjectNumber.Value()]; ok {
				return n
			}
		}
		n := 0
		if sd, _, err := pctx.DereferenceStreamDict(o); err == nil && sd != nil {
			if k, ok := inflatedSize(sd); ok {
				n, tooLarge = k, k > maxDecodeBytes
			} else if err := sd.DecodeWithLimit(maxDecodeBytes); errors.Is(err, filter.ErrDecodeLimitExceeded) {
				tooLarge = true
			} else if err == nil {
				n = len(sd.Content)
			}
		}
		if isRef {
			sizes[ref.ObjectNumber.Value()] = n
		}
		return n
	}
	total := 0
	for n := 1; n <= pctx.PageCount; n++ {
		if ctx.Err() != nil || tooLarge {
			return maxPrunedContent + 1, tooLarge
		}
		pd, _, _, err := pctx.PageDict(ctx, n, false)
		if err != nil || pd == nil {
			continue
		}
		o, found := pd.Find("Contents")
		if !found {
			continue
		}
		if ref, isRef := o.(types.IndirectRef); isRef {
			if d, err := pctx.Dereference(ref); err == nil {
				if arr, isArr := d.(types.Array); isArr {
					o = arr
				}
			}
		}
		if arr, isArr := o.(types.Array); isArr {
			for _, e := range arr {
				if e != nil {
					total += size(e)
				}
			}
		} else {
			total += size(o)
		}
		if total > maxPrunedContent || tooLarge {
			break
		}
	}
	return total, tooLarge
}

// inflatedSize counts the bytes a plain Flate stream (the usual content stream) inflates to, up
// to one past maxDecodeBytes, without holding them; ok is false for other streams or broken data.
func inflatedSize(sd *types.StreamDict) (int, bool) {
	if len(sd.FilterPipeline) != 1 || sd.FilterPipeline[0].Name != filter.Flate || sd.FilterPipeline[0].DecodeParms != nil {
		return 0, false
	}
	r, err := zlib.NewReader(bytes.NewReader(sd.Raw))
	if err != nil {
		return 0, false
	}
	n, err := io.Copy(io.Discard, io.LimitReader(r, maxDecodeBytes+1))
	if err != nil && n <= maxDecodeBytes {
		return 0, false // pdfcpu's reader may be more forgiving
	}
	return int(n), true
}
