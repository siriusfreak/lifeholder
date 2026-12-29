package pdfops

import (
	"bytes"
	"errors"
	"strconv"
	"strings"

	"github.com/pdfcpu/pdfcpu/pkg/filter"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/types"
)

// Bounds on the objects of a read PDF that objectCount and maxReadSteps do not see.
//
// pdfcpu parses an object packed in an object stream only when something asks for it, without
// a bound on its size and without checking the context: an object stream of 30 MB decoded
// holding one array of 15 million empty arrays costs 1.5 GB of heap to parse, from a file of
// 200 KB. The objects streams of a file together hold at most maxPackedBytes decoded, and one
// object packed in them at most maxPackedObject. A 500-page tagged text PDF packs about a
// megabyte of small dictionaries; the largest objects it packs (a font's widths, a page tree's
// kids, a structure tree's number tree) are tens of kilobytes.
//
// pdfcpu copies a dictionary with types.Dict.Clone, which takes time quadratic in its keys
// (each insert compares the new key against every key, decoding each), and the page operations
// copy every dictionary a page reaches: a dictionary of 64k keys takes over half a minute. A
// dictionary has at most maxDictKeys keys (the limit the PDF specification gives for 32-bit
// readers, Annex C), and all of them together at most maxDictWork keys squared.
const (
	maxPackedBytes  = 8 << 20
	maxPackedObject = 1 << 20
	maxDictKeys     = 4096
	maxDictWork     = 50_000_000
	// maxNesting bounds the arrays and dictionaries nested in one packed object; pdfcpu parses
	// at most 100 levels (MaxRecursionDepth).
	maxNesting = 256
)

// checkObjects refuses a read PDF whose objects, plain or packed in object streams, exceed the
// bounds above: ErrTooLarge, or ErrUnreadable for an object stream that does not decode.
func checkObjects(pctx *model.Context) error { return checkObjectsOf(pctx, true) }

// checkObjectsOf is checkObjects, with the dictionary bounds only when dicts is set: they bound
// what the page operations copy, not what reading and validating a file costs.
func checkObjectsOf(pctx *model.Context, dicts bool) error {
	c := objectChecker{noDicts: !dicts}
	for _, e := range pctx.Table {
		if e == nil || e.Free || e.Object == nil {
			continue
		}
		if osd, ok := e.Object.(types.ObjectStreamDict); ok {
			if err := c.objectStream(osd); err != nil {
				return err
			}
		}
		if err := c.object(e.Object); err != nil {
			return err
		}
	}
	return nil
}

// objectChecker sums what checkObjects has seen.
type objectChecker struct {
	noDicts bool // the dictionary bounds are not checked
	packed  int  // decoded bytes of object streams
	work    int  // keys squared of dictionaries
	stack   []types.Object
}

func (c *objectChecker) dict(keys int) error {
	if c.noDicts {
		return nil
	}
	if keys > maxDictKeys {
		return ErrTooLarge
	}
	if c.work += keys * keys; c.work > maxDictWork {
		return ErrTooLarge
	}
	return nil
}

// object charges the dictionaries in a parsed object, nested ones included. A lazy object of
// an object stream is left to objectStream.
func (c *objectChecker) object(o types.Object) error {
	c.stack = append(c.stack[:0], o)
	for len(c.stack) > 0 {
		o := c.stack[len(c.stack)-1]
		c.stack = c.stack[:len(c.stack)-1]
		var d types.Dict
		switch o := o.(type) {
		case types.Dict:
			d = o
		case *types.Dict:
			if o != nil {
				d = *o
			}
		case types.StreamDict:
			d = o.Dict
		case *types.StreamDict:
			if o != nil {
				d = o.Dict
			}
		case types.ObjectStreamDict:
			d = o.Dict
		case types.XRefStreamDict:
			d = o.Dict
		case types.Array:
			c.stack = append(c.stack, o...)
		case *types.Array:
			if o != nil {
				c.stack = append(c.stack, *o...)
			}
		}
		if d == nil {
			continue
		}
		if err := c.dict(len(d)); err != nil {
			return err
		}
		for _, v := range d {
			c.stack = append(c.stack, v)
		}
	}
	return nil
}

// objectStream decodes an object stream (a copy: pdfcpu's own decodes it again when it needs
// to) within what is left of maxPackedBytes, and checks each object packed in it.
func (c *objectChecker) objectStream(osd types.ObjectStreamDict) error {
	sd := osd.StreamDict
	left := int64(maxPackedBytes - c.packed)
	if err := sd.DecodeWithLimit(max(left, 1)); err != nil {
		if errors.Is(err, filter.ErrDecodeLimitExceeded) {
			return ErrTooLarge
		}
		return ErrUnreadable
	}
	content := sd.Content
	if c.packed += len(content); c.packed > maxPackedBytes {
		return ErrTooLarge
	}
	first := osd.FirstObjOffset
	if first < 0 || first > len(content) {
		return ErrUnreadable
	}
	prolog := content[:first]
	if i := bytes.IndexByte(prolog, '%'); i >= 0 {
		prolog = prolog[:i]
	}
	// Split exactly as pdfcpu does (NUL as a space, then strings.Fields, which also splits on \v
	// and Unicode spaces), so no packed object escapes the checks below.
	fields := strings.Fields(string(bytes.ReplaceAll(prolog, []byte{0}, []byte{' '})))
	if len(fields)%2 != 0 || len(fields)/2 != osd.ObjCount {
		return ErrUnreadable
	}
	prev := -1
	for i := 1; i <= len(fields)+1; i += 2 {
		off := len(content)
		if i < len(fields) {
			v, err := strconv.Atoi(fields[i])
			if err != nil || v < 0 || v > len(content)-first {
				return ErrUnreadable
			}
			off = first + v
		}
		if prev >= 0 {
			if off < prev {
				return ErrUnreadable
			}
			if off-prev > maxPackedObject {
				return ErrTooLarge
			}
			if err := c.packedObject(content[prev:off]); err != nil {
				return err
			}
		}
		prev = off
	}
	return nil
}

// packedObject charges the dictionaries of one object of an object stream, by its syntax: the
// names in key position of each dictionary (a name, then one value, which may be a reference
// "n g R": the numbers and R in key position are skipped).
func (c *objectChecker) packedObject(b []byte) error {
	type frame struct {
		dict      bool
		keys      int
		expectKey bool
	}
	var stack []frame
	// valueDone: a value ended inside the innermost frame.
	valueDone := func() {
		if n := len(stack); n > 0 && stack[n-1].dict {
			stack[n-1].expectKey = true
		}
	}
	push := func(dict bool) error {
		if len(stack) >= maxNesting {
			return ErrUnreadable
		}
		stack = append(stack, frame{dict: dict, expectKey: true})
		return nil
	}
	pop := func(dict bool) error {
		n := len(stack)
		if n == 0 || stack[n-1].dict != dict {
			return nil // malformed; pdfcpu decides
		}
		f := stack[n-1]
		stack = stack[:n-1]
		if f.dict {
			if err := c.dict(f.keys); err != nil {
				return err
			}
		}
		valueDone()
		return nil
	}
	for i := 0; i < len(b); {
		ch := b[i]
		switch {
		case isSpace(ch):
			i++
		case ch == '%':
			for i < len(b) && b[i] != '\n' && b[i] != '\r' {
				i++
			}
		case ch == '(':
			depth := 0
			for ; i < len(b); i++ {
				switch b[i] {
				case '\\':
					i++
				case '(':
					depth++
				case ')':
					depth--
				}
				if depth == 0 {
					i++
					break
				}
			}
			valueDone()
		case ch == '<' && i+1 < len(b) && b[i+1] == '<':
			i += 2
			if err := push(true); err != nil {
				return err
			}
		case ch == '>' && i+1 < len(b) && b[i+1] == '>':
			i += 2
			if err := pop(true); err != nil {
				return err
			}
		case ch == '<':
			for i < len(b) && b[i] != '>' {
				i++
			}
			i++
			valueDone()
		case ch == '[':
			i++
			if err := push(false); err != nil {
				return err
			}
		case ch == ']':
			i++
			if err := pop(false); err != nil {
				return err
			}
		case ch == '/':
			i++
			for i < len(b) && !isSpace(b[i]) && !isDelim(b[i]) {
				i++
			}
			if n := len(stack); n > 0 && stack[n-1].dict && stack[n-1].expectKey {
				stack[n-1].keys++
				stack[n-1].expectKey = false
			} else {
				valueDone()
			}
		default:
			start := i
			for i < len(b) && !isSpace(b[i]) && !isDelim(b[i]) {
				i++
			}
			if i == start {
				i++ // a stray delimiter: ) > { }
				continue
			}
			// In key position a number or R is the rest of a reference.
			if n := len(stack); n == 0 || !stack[n-1].dict || !stack[n-1].expectKey {
				valueDone()
			}
		}
	}
	// What is left unclosed is charged as it stands.
	for _, f := range stack {
		if f.dict {
			if err := c.dict(f.keys); err != nil {
				return err
			}
		}
	}
	return nil
}
