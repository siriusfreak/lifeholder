package parsebox

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/gob"
	"errors"
	"fmt"
	"image"
	_ "image/png" // image.DecodeConfig
	"io"
	"regexp"

	"github.com/siriusfreak/lifeholder/internal/documents/einvoice"
	"github.com/siriusfreak/lifeholder/internal/documents/girocode"
	"github.com/siriusfreak/lifeholder/internal/documents/pdfops"
)

// The protocol, one call per worker process. The parent writes a request to the worker's stdin,
// the worker writes a response to its stdout and exits 0. Both are a message: a gob-encoded
// header (op name, small arguments, small results) behind its uint32 length, then a uint32 count
// of blobs (the files), each behind its uint64 length. Files are written as they are, never
// through gob, so neither side holds an encoded copy of them.

// Bounds on a message. A request comes from the parent (trusted); a response from a worker that
// read a hostile file, so the parent reads it within responseBounds: what the parent holds of a
// response counts toward no worker's limit.
const (
	// maxHeader bounds a request's header; maxTextsHeader a response's that carries page texts
	// (at most MaxPages × 64 KiB, 32 MiB) and maxSmallHeader any other response's (info, page
	// facts of at most MaxPages pages, a GiroCode).
	maxHeader      = 64 << 20
	maxTextsHeader = 40 << 20
	maxSmallHeader = 4 << 20
	maxBlobs       = 64
	// maxRequestBlobs bounds the files of a request (a merge's parts, at most pdfops.MaxBytes
	// in all, plus some slack for the caller's own checks).
	maxRequestBlobs = 2 * pdfops.MaxBytes
	// responseSlack is what a response's files may exceed twice the input by (a small file's
	// decrypted or merged form; an image's PDF).
	responseSlack = 16 << 20
)

// responseBounds are the header and files sizes the parent accepts back for op on files. No op
// makes a file much larger than its input (shrinking, decrypting, rotating, selecting, merging,
// stamping, wrapping a JPEG in a PDF), so the files are bounded by twice the input plus a little,
// and never more than pdfops.MaxBytes. A PNG is the exception: pdfcpu stores its pixels with
// plain Flate, without PNG's predictors, so a smooth 24-MP PNG of 17 MB makes a PDF of 60 MB; its
// PDF is bounded by its decoded pixels instead (read from its header, which is all the parent
// reads of it).
func responseBounds(op string, files [][]byte) (header int, blobs int64) {
	header = maxSmallHeader
	if op == "page-texts" {
		header = maxTextsHeader
	}
	input := int64(inputBytes(files))
	blobs = 2*input + responseSlack
	if op == "image-to-pdf" {
		blobs = max(blobs, pngPDFBound(file(files, 0)))
	}
	return header, min(int64(pdfops.MaxBytes), blobs)
}

// pngPDFBound bounds the PDF pdfcpu makes of a PNG: its samples (three bytes of colour and one of
// alpha a pixel), Flate's worst case on them, the PNG itself and the slack. 0 for no PNG.
func pngPDFBound(img []byte) int64 {
	cfg, kind, err := image.DecodeConfig(bytes.NewReader(img))
	if err != nil || kind != "png" || cfg.Width <= 0 || cfg.Height <= 0 {
		return 0
	}
	samples := 4 * int64(cfg.Width) * int64(cfg.Height)
	return samples + samples/64 + int64(len(img)) + responseSlack
}

// errProtocol: a message that breaks the format or its bounds; errMalformed one that was read
// and is wrong (past a bound, not gob), not one cut short by its writer's death.
var (
	errProtocol  = errors.New("parsebox: malformed worker message")
	errMalformed = fmt.Errorf("%w: past its bounds", errProtocol)
)

// limits are the worker's resource limits, set before it reads the files.
type limits struct {
	// DataBytes is RLIMIT_DATA (Linux): the private writable memory the worker may map.
	DataBytes int64
	// SoftMemory is the Go runtime's memory limit (debug.SetMemoryLimit).
	SoftMemory int64
	// CPUSeconds is RLIMIT_CPU (Linux): the worker is killed past it.
	CPUSeconds uint64
}

// request is one call. Blobs follow it: the files of the op.
type request struct {
	Op     string
	Limits limits
	// Budget is the rest of the caller's decode budget; nil when ctx has none (each call has
	// pdfops.MaxDecodedImages then).
	Budget    *pdfops.Budget
	Pages     []int
	Degrees   int
	Passwords []string
	Steps     []pdfops.Shrink
	// MaxBytes: a shrink ladder stops at the first result of at most MaxBytes (0: none does).
	MaxBytes int64
	PageOpts PageOptions
	Seq      []pdfops.Ref
	MIME     string
	// Text and Desc are a stamp's line and its pdfcpu description (the share module's, not a
	// file's).
	Text, Desc string
}

// code is how a worker reports an error: the sentinels callers check with errors.Is. An error's
// text never crosses (it could quote the file).
type code uint8

const (
	codeOK code = iota
	codeTooLarge
	codeUnreadable
	codeNeedsPassword
	codePages
	codeGiroInvalid
	codeNotEInvoice
	codeEInvoice // an *einvoice.Error; Reason holds its reason
	codeUnknownOp
)

// response is a call's result. Blobs follow it: Out of the op (a PDF, a JPEG, the invoice XML).
type response struct {
	Code code
	// Reason is an einvoice reason (codeEInvoice), one of its fixed words.
	Reason string
	// Spent is what the call charged to the budget it was given.
	Spent    pdfops.Budget
	Info     pdfops.Info
	Used     int
	Eligible int
	OK       bool
	Pages    []pageFacts
	Texts    []string
	// Found is the GiroCode, nil when there is none. Gob keeps its amount's exponent (12.30
	// stays 12.30; JSON would hand back 12.3).
	Found *girocode.Found
	// Name is the e-invoice attachment's name.
	Name string
	// Peak is the worker's own peak resident memory in bytes (VmHWM on Linux, 0 elsewhere): the
	// child's rusage on Linux counts the parent's memory at the fork too.
	Peak int64
}

// pageFacts is a pdfops.Page without decoded images or content (they stay in the worker).
type pageFacts struct {
	N, Paint, ImageCount, Rot int
	Text                      bool
	Inks                      []float64
	W, H                      float64
}

func toFacts(ps []pdfops.Page) []pageFacts {
	out := make([]pageFacts, len(ps))
	for i, p := range ps {
		out[i] = pageFacts{N: p.N, Paint: p.Paint, ImageCount: p.ImageCount, Rot: p.Rot, Text: p.Text, Inks: p.Inks, W: p.W, H: p.H}
	}
	return out
}

func fromFacts(fs []pageFacts) []pdfops.Page {
	out := make([]pdfops.Page, len(fs))
	for i, f := range fs {
		out[i] = pdfops.Page{N: f.N, Paint: f.Paint, ImageCount: f.ImageCount, Rot: f.Rot, Text: f.Text, Inks: f.Inks, W: f.W, H: f.H}
	}
	return out
}

// reasonWord: an einvoice reason is a short machine word ("xml_malformed"); nothing else crosses.
var reasonWord = regexp.MustCompile(`^[A-Za-z0-9_:.-]{1,64}$`)

// errCode turns a worker's error into its code (and einvoice reason).
func errCode(err error) (code, string) {
	var ee *einvoice.Error
	switch {
	case err == nil:
		return codeOK, ""
	case errors.Is(err, pdfops.ErrTooLarge):
		return codeTooLarge, ""
	case errors.Is(err, pdfops.ErrNeedsPassword):
		return codeNeedsPassword, ""
	case errors.Is(err, pdfops.ErrPages):
		return codePages, ""
	case errors.Is(err, girocode.ErrInvalid):
		return codeGiroInvalid, ""
	case errors.Is(err, einvoice.ErrNotEInvoice):
		return codeNotEInvoice, ""
	case errors.As(err, &ee):
		if !reasonWord.MatchString(ee.Reason) {
			return codeEInvoice, ""
		}
		return codeEInvoice, ee.Reason
	}
	return codeUnreadable, ""
}

// codeErr is the sentinel of a worker's code, so errors.Is works for the callers.
func codeErr(c code, reason string) error {
	switch c {
	case codeOK:
		return nil
	case codeTooLarge:
		return pdfops.ErrTooLarge
	case codeNeedsPassword:
		return pdfops.ErrNeedsPassword
	case codePages:
		return pdfops.ErrPages
	case codeGiroInvalid:
		return girocode.ErrInvalid
	case codeNotEInvoice:
		return einvoice.ErrNotEInvoice
	case codeEInvoice:
		if !reasonWord.MatchString(reason) {
			reason = "pdf_unreadable"
		}
		return &einvoice.Error{Reason: reason}
	case codeUnknownOp:
		return errUnknownOp
	}
	return pdfops.ErrUnreadable
}

var errUnknownOp = errors.New("parsebox: unknown op")

// writeMessage writes header and blobs.
func writeMessage(w io.Writer, header any, blobs [][]byte) error {
	var hb bytes.Buffer
	if err := gob.NewEncoder(&hb).Encode(header); err != nil {
		return fmt.Errorf("parsebox: encode header: %w", err)
	}
	if hb.Len() > maxHeader || len(blobs) > maxBlobs {
		return errProtocol
	}
	bw := bufio.NewWriterSize(w, 64<<10)
	var n [8]byte
	binary.BigEndian.PutUint32(n[:4], uint32(hb.Len()))
	_, _ = bw.Write(n[:4])
	_, _ = bw.Write(hb.Bytes())
	binary.BigEndian.PutUint32(n[:4], uint32(len(blobs)))
	_, _ = bw.Write(n[:4])
	for _, b := range blobs {
		binary.BigEndian.PutUint64(n[:], uint64(len(b)))
		_, _ = bw.Write(n[:])
		if _, err := bw.Write(b); err != nil {
			return err
		}
	}
	return bw.Flush()
}

// readHeader reads a message's header of at most limit bytes into header.
func readHeader(r io.Reader, header any, limit int) error {
	var n [4]byte
	if _, err := io.ReadFull(r, n[:]); err != nil {
		return errProtocol
	}
	size := binary.BigEndian.Uint32(n[:])
	if size == 0 || int64(size) > int64(limit) {
		return errMalformed
	}
	hb := make([]byte, size)
	if _, err := io.ReadFull(r, hb); err != nil {
		return errProtocol
	}
	if err := gob.NewDecoder(bytes.NewReader(hb)).Decode(header); err != nil {
		return errMalformed
	}
	return nil
}

// readBlobs reads the blobs after a header, at most maxTotal bytes in all.
func readBlobs(r io.Reader, maxTotal int64) ([][]byte, error) {
	var n [8]byte
	if _, err := io.ReadFull(r, n[:4]); err != nil {
		return nil, errProtocol
	}
	count := binary.BigEndian.Uint32(n[:4])
	if count > maxBlobs {
		return nil, errMalformed
	}
	blobs := make([][]byte, 0, count)
	var total int64
	for range count {
		if _, err := io.ReadFull(r, n[:]); err != nil {
			return nil, errProtocol
		}
		size := binary.BigEndian.Uint64(n[:])
		if size > uint64(maxTotal-total) {
			return nil, errMalformed
		}
		total += int64(size)
		b := make([]byte, size)
		if _, err := io.ReadFull(r, b); err != nil {
			return nil, errProtocol
		}
		blobs = append(blobs, b)
	}
	return blobs, nil
}
