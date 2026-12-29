// Package pdfops holds the PDF operations of the documents module (§9.49, §9.50): decrypting a
// password-protected PDF, rotating, removing and selecting pages, merging, turning a photo into
// a PDF page, and reading what a page holds (text, vector paint, images) for blank-page and QR
// detection. Pure Go over pdfcpu.
//
// Every function works on untrusted input: inputs are size-bounded, pdfcpu panics become errors,
// and errors never carry document content or passwords.
package pdfops

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg" // image.DecodeConfig
	_ "image/png"
	"io"
	"slices"
	"strconv"
	"sync/atomic"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/types"
)

// MaxBytes bounds the PDFs these operations read (the upload limit is 50 MiB by default).
const MaxBytes = 120 << 20

// MaxPages bounds the pages of a document the page operations handle.
const MaxPages = 500

var (
	// ErrNeedsPassword: the PDF opens only with a user password none of the candidates matched.
	ErrNeedsPassword = errors.New("pdfops: password required")
	// ErrUnreadable: not a PDF pdfcpu can read.
	ErrUnreadable = errors.New("pdfops: unreadable pdf")
	// ErrTooLarge: above MaxBytes, MaxPages, maxObjects or the bounds of checkObjects.
	ErrTooLarge = errors.New("pdfops: pdf too large")
	// ErrPages: a page number outside the document, or an operation that would leave no page.
	ErrPages = errors.New("pdfops: invalid page selection")
)

// IsPDF reports whether data starts like a PDF (the header may follow some junk bytes).
func IsPDF(data []byte) bool {
	head := data[:min(len(data), 1024)]
	return bytes.Contains(head, []byte("%PDF-"))
}

// MaybeEncrypted is a cheap pre-check: an encrypted PDF names its /Encrypt dictionary in the
// trailer, which is never itself encrypted.
func MaybeEncrypted(data []byte) bool { return bytes.Contains(data, []byte("/Encrypt")) }

// Bounds handed to pdfcpu, whose defaults (512 MiB per stream, 100 MP images) let a file of a few
// hundred kilobytes take gigabytes. One decoded stream holds at most maxDecodeBytes: an A4 page
// scanned at 300 dpi in RGB with Flate is 26 MB decoded, so it is still read; a 600-dpi colour
// scan (105 MB) is copied, merged and selected as it is, but not decoded. An image has at most
// maxImagePixels (A4 at 600 dpi in gray is 35 MP) and its rendered buffer maxImageBytes (four
// bytes a pixel at the pixel bound).
const (
	maxDecodeBytes = 32 << 20
	maxImagePixels = 40_000_000
	maxImageBytes  = 4 * maxImagePixels
)

func conf() *model.Configuration {
	c := model.NewStatelessConfiguration()
	c.ValidationMode = model.ValidationRelaxed
	c.Limits.MaxDecodeBytes = maxDecodeBytes
	c.Limits.MaxImagePixels = maxImagePixels
	c.Limits.MaxImageBytes = maxImageBytes
	// Backstops of maxObjects that do not depend on how the file spells its names (see
	// objectCount): the object numbers of the cross-reference sections, and the objects of one
	// object stream.
	c.Limits.MaxObjectCount = maxObjects
	c.Limits.MaxXRefEntries = maxObjects
	c.Limits.MaxObjectStreamCount = maxObjects
	return c
}

// maxObjects bounds the objects of a PDF, or of the PDFs merged into one, as objectCount
// estimates them. pdfcpu holds every object in its context, about 400 bytes and a microsecond
// to read each, and a compression ladder reads and writes it once a step: 500,000 tiny objects
// packed into object streams fit in 5 MB and took 700 MB to shrink. A payslip has hundreds of
// objects, a 500-page scan a few thousand; objectCount counts most of them about twice.
const maxObjects = 50_000

// maxReadSteps bounds the steps pdfcpu takes in one call, counted as its checks of the
// context (see bounded): it checks once per object, or per entry of an object stream, in each
// of its passes: about 3 times an object packed in object streams and 11 a plain object to read
// one, 13 to write one. Merging files of maxObjects in all (the most a call handles) takes about
// half of it; a file that hides its objects from objectCount (spelling /ObjStm and /N with name
// escapes, say) is stopped after about 140 MB.
const maxReadSteps = 1 << 20

// errTooManySteps: pdfcpu took more than maxReadSteps steps.
var errTooManySteps = fmt.Errorf("%w: too many objects", ErrTooLarge)

// stepContext is a context whose Err fails with errTooManySteps after maxReadSteps calls.
type stepContext struct {
	context.Context
	left atomic.Int64
}

func (c *stepContext) Err() error {
	if c.left.Add(-1) < 0 {
		return errTooManySteps
	}
	return c.Context.Err()
}

// bounded bounds what pdfcpu does under ctx to maxReadSteps steps; every call into pdfcpu that
// reads a file gets one.
func bounded(ctx context.Context) context.Context {
	c := &stepContext{Context: ctx}
	c.left.Store(maxReadSteps)
	return c
}

// objectCount estimates from the raw bytes, before pdfcpu reads anything, how many objects a
// PDF makes pdfcpu hold: the "obj" keywords (each plain object, and what a repaired cross
// reference finds), the largest /Size of a trailer or cross-reference stream (its entries),
// and the /N of each object stream (the objects packed in it). It does not decode name escapes;
// conf and steps bound a file that uses them.
func objectCount(data []byte) int {
	n := bytes.Count(data, []byte("obj")) - bytes.Count(data, []byte("endobj"))
	size := 0
	for rest := data; ; {
		i := bytes.Index(rest, []byte("/Size"))
		if i < 0 {
			break
		}
		rest = rest[i+len("/Size"):]
		if v, ok := directInt(rest); ok {
			size = max(size, v)
		}
	}
	n += size
	for k := 0; ; {
		i := bytes.Index(data[k:], []byte("/ObjStm"))
		if i < 0 {
			break
		}
		k += i
		// The stream's dictionary: after its "obj" keyword, before its "stream" keyword.
		lo := max(0, k-4096)
		if j := bytes.LastIndex(data[lo:k], []byte("obj")); j >= 0 {
			lo += j
		}
		k += len("/ObjStm")
		hi := min(len(data), k+4096)
		if j := bytes.Index(data[k:hi], []byte("stream")); j >= 0 {
			hi = k + j
		}
		dict := data[lo:hi]
		for {
			j := bytes.Index(dict, []byte("/N"))
			if j < 0 {
				break
			}
			dict = dict[j+len("/N"):]
			if v, ok := directInt(dict); ok {
				n += v
				break
			}
		}
		if n > 1<<40 {
			break
		}
	}
	return min(n, 1<<40)
}

// directInt reads the integer that follows a name in b: whitespace, then digits not followed by
// a generation number and R (a reference). false when the name goes on (b starts with a regular
// character) or no integer follows.
func directInt(b []byte) (int, bool) {
	if len(b) == 0 || !isSpace(b[0]) {
		return 0, false
	}
	i := 0
	for i < len(b) && isSpace(b[i]) {
		i++
	}
	v, j := 0, i
	for j < len(b) && b[j] >= '0' && b[j] <= '9' {
		v = min(v*10+int(b[j]-'0'), 1<<40)
		j++
	}
	if j == i {
		return 0, false
	}
	// "5 0 R": a reference, whose value is not here.
	k := j
	for k < len(b) && isSpace(b[k]) {
		k++
	}
	if m := k; m > j {
		for m < len(b) && b[m] >= '0' && b[m] <= '9' {
			m++
		}
		for m < len(b) && isSpace(b[m]) {
			m++
		}
		if m > k && m < len(b) && b[m] == 'R' {
			return 0, false
		}
	}
	return v, true
}

// read reads a PDF and checks its objects (checkObjects) before pdfcpu validates it: validation
// parses every packed object a page reaches (its /Annots, say), without a bound, so a 200 KB file
// whose annotations name one packed object of 30 MB of tiny tokens took 1.2 GB to validate.
// (api.ReadAndValidate is ReadContext and ValidateContext; the signature removal it adds applies
// to no command of conf.) dicts: the dictionary bounds of checkObjects are checked too.
func read(ctx context.Context, data []byte, dicts bool) (*model.Context, error) {
	pctx, err := api.ReadContext(bounded(ctx), bytes.NewReader(data), conf())
	if err != nil {
		return nil, classify(err)
	}
	if err := checkObjectsOf(pctx, dicts); err != nil {
		return nil, err
	}
	if err := api.ValidateContext(bounded(ctx), pctx); err != nil {
		return nil, classify(err)
	}
	return pctx, nil
}

// open reads, validates and optimizes a PDF for the readers here; ErrTooLarge above MaxPages
// or the bounds of checkObjects.
// heavy is true when its content is too much for pdfcpu to prune each page's resources (see
// contentWork): it is then read without that pruning, so a page's resources are all those of
// its resource dictionary, which may be shared by every page.
func open(ctx context.Context, data []byte) (pctx *model.Context, heavy bool, err error) {
	pctx, err = read(ctx, data, true)
	if err != nil {
		return nil, false, err
	}
	if pctx.PageCount > MaxPages {
		return nil, false, ErrTooLarge
	}
	work, tooLarge := contentWork(ctx, pctx)
	if tooLarge {
		return nil, false, ErrTooLarge
	}
	if heavy = work > maxPrunedContent; heavy {
		pctx.Configuration.OptimizeResourceDicts = false
	}
	if err := api.OptimizeContext(bounded(ctx), pctx); err != nil {
		return nil, false, classify(err)
	}
	if err := pdfcpu.CacheFormFonts(pctx); err != nil {
		return nil, false, classify(err)
	}
	return pctx, heavy, nil
}

// guard turns a pdfcpu panic on hostile input into ErrUnreadable.
func guard(err *error) {
	if r := recover(); r != nil {
		*err = fmt.Errorf("%w: panic", ErrUnreadable)
	}
}

// check refuses data above MaxBytes or maxObjects, and what is no PDF.
func check(data []byte) error {
	if len(data) > MaxBytes {
		return ErrTooLarge
	}
	if !IsPDF(data) {
		return ErrUnreadable
	}
	if objectCount(data) > maxObjects {
		return ErrTooLarge
	}
	return nil
}

// classify maps pdfcpu's errors onto this package's, without their text (it may quote content).
func classify(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, errTooManySteps):
		return ErrTooLarge // wrapped by pdfcpu in text that may quote content
	case errors.Is(err, pdfcpu.ErrWrongPassword):
		return ErrNeedsPassword
	case errors.Is(err, context.DeadlineExceeded):
		return context.DeadlineExceeded // bare: pdfcpu's wrapping may quote content
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case errors.Is(err, ErrTooLarge), errors.Is(err, ErrPages), errors.Is(err, ErrNeedsPassword):
		return err
	}
	return ErrUnreadable
}

// Info is what a PDF is.
type Info struct {
	Pages int
	// Encrypted: the file is encrypted (it may still open without a user password).
	Encrypted bool
}

// Inspect reads the page count; ErrNeedsPassword when it opens only with a password.
func Inspect(ctx context.Context, data []byte) (info Info, err error) {
	defer guard(&err)
	if err := check(data); err != nil {
		return Info{}, err
	}
	// The page count only: no page is copied, so a big dictionary does not matter yet.
	pctx, err := read(ctx, data, false)
	if err != nil {
		return Info{}, err
	}
	return Info{Pages: pctx.PageCount, Encrypted: pctx.Encrypt != nil}, nil
}

// Decrypt returns the PDF without encryption, trying the empty password first (permissions-only
// encryption) and then each candidate as user and owner password. used is the index of the
// candidate that opened it (-1 for none needed). ErrNeedsPassword when none did.
func Decrypt(ctx context.Context, data []byte, candidates []string) (out []byte, used int, err error) {
	defer guard(&err)
	if err := check(data); err != nil {
		return nil, -1, err
	}
	try := func(pw string) ([]byte, error) {
		c := conf()
		c.UserPW, c.OwnerPW = pw, pw
		// Decrypting needs no pruned resources, and the content is unread before the password.
		c.OptimizeResourceDicts = false
		var buf bytes.Buffer
		if err := api.Decrypt(bounded(ctx), bytes.NewReader(data), &buf, c); err != nil {
			return nil, classify(err)
		}
		return buf.Bytes(), nil
	}
	out, err = try("")
	if err == nil {
		return out, -1, nil
	}
	if !errors.Is(err, ErrNeedsPassword) {
		return nil, -1, err
	}
	for i, pw := range candidates {
		if err := ctx.Err(); err != nil {
			return nil, -1, err
		}
		out, err := try(pw)
		if err == nil {
			return out, i, nil
		}
		if !errors.Is(err, ErrNeedsPassword) {
			return nil, -1, err
		}
	}
	return nil, -1, ErrNeedsPassword
}

// selection renders page numbers for pdfcpu ("1,3,4").
func selection(pages []int) []string {
	s := make([]string, len(pages))
	for i, p := range pages {
		s[i] = strconv.Itoa(p)
	}
	return s
}

// validPages checks 1-based page numbers against the count and removes duplicates.
func validPages(pages []int, count int) ([]int, error) {
	if len(pages) == 0 {
		return nil, ErrPages
	}
	out := slices.Clone(pages)
	slices.Sort(out)
	out = slices.Compact(out)
	if out[0] < 1 || out[len(out)-1] > count {
		return nil, ErrPages
	}
	return out, nil
}

// pageCount reads a PDF's page count and the configuration to process it with: without resource
// pruning when its content is heavy (see open).
func pageCount(ctx context.Context, data []byte) (int, *model.Configuration, error) {
	n, _, c, err := pageWork(ctx, data)
	return n, c, err
}

// pageWork is pageCount with the content work of the document (see contentWork).
func pageWork(ctx context.Context, data []byte) (int, int, *model.Configuration, error) {
	pctx, err := read(ctx, data, true)
	if err != nil {
		return 0, 0, nil, err
	}
	if pctx.PageCount > MaxPages {
		return 0, 0, nil, ErrTooLarge
	}
	c := conf()
	work, tooLarge := contentWork(ctx, pctx)
	if tooLarge {
		return 0, 0, nil, ErrTooLarge
	}
	c.OptimizeResourceDicts = work <= maxPrunedContent
	return pctx.PageCount, work, c, nil
}

// Rotate turns the given pages clockwise by degrees (90, 180 or 270).
func Rotate(ctx context.Context, data []byte, pages []int, degrees int) (out []byte, err error) {
	defer guard(&err)
	if err := check(data); err != nil {
		return nil, err
	}
	if degrees != 90 && degrees != 180 && degrees != 270 {
		return nil, ErrPages
	}
	n, c, err := pageCount(ctx, data)
	if err != nil {
		return nil, err
	}
	if pages, err = validPages(pages, n); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := api.Rotate(bounded(ctx), bytes.NewReader(data), &buf, degrees, selection(pages), c); err != nil {
		return nil, classify(err)
	}
	return buf.Bytes(), nil
}

// Remove deletes the given pages; at least one page must remain.
func Remove(ctx context.Context, data []byte, pages []int) (out []byte, err error) {
	defer guard(&err)
	if err := check(data); err != nil {
		return nil, err
	}
	n, c, err := pageCount(ctx, data)
	if err != nil {
		return nil, err
	}
	if pages, err = validPages(pages, n); err != nil {
		return nil, err
	}
	if len(pages) >= n {
		return nil, ErrPages
	}
	var buf bytes.Buffer
	if err := api.RemovePages(bounded(ctx), bytes.NewReader(data), &buf, selection(pages), c); err != nil {
		return nil, classify(err)
	}
	return buf.Bytes(), nil
}

// Select keeps only the given pages (in document order): one part of a split scan.
func Select(ctx context.Context, data []byte, pages []int) (out []byte, err error) {
	defer guard(&err)
	if err := check(data); err != nil {
		return nil, err
	}
	n, c, err := pageCount(ctx, data)
	if err != nil {
		return nil, err
	}
	if pages, err = validPages(pages, n); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := api.Trim(bounded(ctx), bytes.NewReader(data), &buf, selection(pages), c); err != nil {
		return nil, classify(err)
	}
	return buf.Bytes(), nil
}

// Collect keeps the given pages in the given order (a page may come more than once), in one pass
// over the document: resources the pages share (one image drawn on every page) are copied once.
func Collect(ctx context.Context, data []byte, pages []int) (out []byte, err error) {
	defer guard(&err)
	if err := check(data); err != nil {
		return nil, err
	}
	if len(pages) == 0 || len(pages) > MaxPages {
		return nil, ErrPages
	}
	n, c, err := pageCount(ctx, data)
	if err != nil {
		return nil, err
	}
	for _, p := range pages {
		if p < 1 || p > n {
			return nil, ErrPages
		}
	}
	var buf bytes.Buffer
	if err := api.Collect(bounded(ctx), bytes.NewReader(data), &buf, selection(pages), c); err != nil {
		return nil, classify(err)
	}
	return buf.Bytes(), nil
}

// Merge appends the PDFs in order.
func Merge(ctx context.Context, parts ...[]byte) (out []byte, err error) {
	defer guard(&err)
	if len(parts) < 2 {
		return nil, ErrPages
	}
	total, pages, work, objects := 0, 0, 0, 0
	rs := make([]io.ReadSeeker, len(parts))
	for i, p := range parts {
		if err := check(p); err != nil {
			return nil, err
		}
		if total += len(p); total > MaxBytes {
			return nil, ErrTooLarge
		}
		// The merged file holds them all.
		if objects += objectCount(p); objects > maxObjects {
			return nil, ErrTooLarge
		}
		n, w, _, err := pageWork(ctx, p)
		if err != nil {
			return nil, err
		}
		if pages += n; pages > MaxPages {
			return nil, ErrTooLarge
		}
		work += w
		rs[i] = bytes.NewReader(p)
	}
	c := conf()
	c.OptimizeResourceDicts = work <= maxPrunedContent
	var buf bytes.Buffer
	if err := api.MergeRaw(bounded(ctx), rs, &buf, false, c); err != nil {
		return nil, classify(err)
	}
	return buf.Bytes(), nil
}

// maxImportBytes bounds what pdfcpu holds to embed a PNG: the decoded image and the samples it
// writes (three bytes of colour and one of alpha a pixel). A 300-dpi A4 RGB scan needs 70 MB.
const maxImportBytes = 192 << 20

// ImageToPDF puts a JPEG or PNG photo on an A4 page (to merge photographed pages into one PDF).
// A JPEG is embedded as it is, so its size does not matter (a 200-MP phone photo is fine); a PNG
// is decoded and is ErrTooLarge beyond maxImportBytes.
func ImageToPDF(ctx context.Context, img []byte) (out []byte, err error) {
	defer guard(&err)
	if len(img) > MaxBytes {
		return nil, ErrTooLarge
	}
	c := conf()
	cfg, kind, err := image.DecodeConfig(bytes.NewReader(img))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, ErrUnreadable
	}
	switch kind {
	case "jpeg":
		// Not decoded: pdfcpu checks only its size, by the same limits as a decoded image.
		c.Limits.MaxImagePixels, c.Limits.MaxImageBytes = 1<<32, 1<<34
	case "png":
		est := imageBytes(img, "png", cfg)
		if est < 0 || max(cfg.Width, cfg.Height) > maxImageSide ||
			est+4*int64(cfg.Width)*int64(cfg.Height) > maxImportBytes {
			return nil, ErrTooLarge
		}
	default:
		return nil, ErrUnreadable
	}
	imp := pdfcpu.DefaultImportConfig()
	imp.Pos, imp.Scale = types.Center, 0.97
	var buf bytes.Buffer
	if err := api.ImportImages(ctx, nil, &buf, []io.Reader{bytes.NewReader(img)}, imp, c); err != nil {
		return nil, classify(err)
	}
	return buf.Bytes(), nil
}
