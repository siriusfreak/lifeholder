package pdfops

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/binary"
	"fmt"
	"strconv"
	"testing"
	"time"
)

// Regression tests for PDFs of many tiny objects: pdfcpu holds each object in its context, so a
// file of a few megabytes packing hundreds of thousands of them into object streams took
// hundreds of megabytes to open, and a compression ladder opened and wrote it six times.

// manyObjects describes a PDF of one page drawing a 400x400 noise image, plus n objects
// << /A 1 >> and n/1000 arrays of 1000 references to them.
type manyObjects struct {
	n int
	// referenced: the catalog's /Extra lists the arrays (otherwise nothing refers to them).
	referenced bool
	// plain: the objects are written as they are; otherwise in Flate object streams of
	// perStream objects with an xref stream.
	plain     bool
	perStream int
	// hidden spells the object streams' /Type and /N with name escapes (#53, #4E), which a
	// reader decodes but a scan of the bytes does not see.
	hidden bool
	// listed: when above 0, the cross-reference stream lists only listed objects packed in
	// object streams, spread over all the streams (the others are only in the streams).
	listed int
	// dense: every object of a stream is at offset 0 (one body serves them all), no arrays.
	dense bool
}

func (m manyObjects) pdf() []byte {
	arrays := m.n / 1000
	if m.dense {
		arrays = 0
	}
	streams := 0
	if !m.plain {
		streams = (m.n + arrays + m.perStream - 1) / m.perStream
	}
	// Objects 1-6 are the page, 7 on the object streams and the cross-reference stream, then
	// the n objects and the arrays.
	xrefNr := 7 + streams
	first := xrefNr + 1
	firstArr := first + m.n
	last := firstArr + arrays - 1
	extra := []byte("[")
	if m.referenced {
		for i := range arrays {
			extra = append(strconv.AppendInt(extra, int64(firstArr+i), 10), " 0 R "...)
		}
	}
	extra = append(extra, ']')
	const side = 400
	plainObjs := []string{
		"<< /Type /Catalog /Pages 2 0 R /Extra 6 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Resources << /XObject << /Im0 4 0 R >> >> /Contents 5 0 R >>",
		stream(fmt.Sprintf("/Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceGray /BitsPerComponent 8", side, side),
			deflate(noise(5, side*side)), true),
		stream("", []byte("q 595 0 0 842 0 0 cm /Im0 Do Q"), false),
		string(extra),
	}
	body := func(b []byte, nr int) []byte {
		if nr < firstArr {
			return append(b, "<< /A 1 >>"...)
		}
		b = append(b, '[')
		base := first + (nr-firstArr)*1000
		for i := range 1000 {
			b = append(strconv.AppendInt(b, int64(base+i), 10), " 0 R "...)
		}
		return append(b, ']')
	}
	if m.plain {
		objs := plainObjs
		for nr := first; nr <= last; nr++ {
			objs = append(objs, string(body(nil, nr)))
		}
		return rawPDF(objs...)
	}

	var out bytes.Buffer
	out.WriteString("%PDF-1.7\n%\xe2\xe3\xcf\xd3\n")
	type entry struct{ typ, f2, f3 int }
	size := last + 1
	if m.listed > 0 {
		size = first + m.listed
	}
	entries := make([]entry, size)
	for i, o := range plainObjs {
		entries[i+1] = entry{1, out.Len(), 0}
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	typ := "/Type /ObjStm /N"
	if m.hidden {
		typ = "/Type /Obj#53tm /#4E"
	}
	var prolog, bodies []byte
	for s := range streams {
		start := first + s*m.perStream
		end := min(start+m.perStream-1, last)
		prolog, bodies = prolog[:0], bodies[:0]
		for nr := start; nr <= end; nr++ {
			if m.listed == 0 {
				entries[nr] = entry{2, 7 + s, nr - start}
			}
			prolog = strconv.AppendInt(append(strconv.AppendInt(prolog, int64(nr), 10), ' '), int64(len(bodies)), 10)
			prolog = append(prolog, ' ')
			if !m.dense || nr == end {
				bodies = append(body(bodies, nr), ' ')
			}
		}
		prolog = append(prolog, '\n')
		data := deflateFast(append(prolog, bodies...))
		entries[7+s] = entry{1, out.Len(), 0}
		fmt.Fprintf(&out, "%d 0 obj\n<< %s %d /First %d /Filter /FlateDecode /Length %d >>\nstream\n%s\nendstream\nendobj\n",
			7+s, typ, end-start+1, len(prolog), len(data), data)
	}
	for k := range m.listed {
		entries[first+k] = entry{2, 7 + k%streams, k / streams}
	}
	entries[0] = entry{0, 0, 0xffff}
	entries[xrefNr] = entry{1, out.Len(), 0}
	rows := make([]byte, 0, 9*size)
	for _, e := range entries {
		rows = append(rows, byte(e.typ))
		rows = binary.BigEndian.AppendUint32(rows, uint32(e.f2))
		rows = binary.BigEndian.AppendUint32(rows, uint32(e.f3))
	}
	xref := deflateFast(rows)
	x := out.Len()
	sizeKey := "/Size"
	if m.hidden {
		sizeKey = "/Si#7Ae"
	}
	fmt.Fprintf(&out, "%d 0 obj\n<< /Type /XRef %s %d /W [1 4 4] /Root 1 0 R /Filter /FlateDecode /Length %d >>\nstream\n%s\nendstream\nendobj\n",
		xrefNr, sizeKey, size, len(xref), xref)
	fmt.Fprintf(&out, "startxref\n%d\n%%%%EOF\n", x)
	return out.Bytes()
}

// deflateFast is a zlib stream of data at level 5: a few megabytes of tiny objects compress
// about as well as at BestCompression, five times as fast.
func deflateFast(data []byte) []byte {
	var buf bytes.Buffer
	w, _ := zlib.NewWriterLevel(&buf, 5)
	_, _ = w.Write(data)
	_ = w.Close()
	return buf.Bytes()
}

// F2: a file of 500k tiny objects in object streams (under 5 MB) is refused by every entry
// point before pdfcpu reads it, within a bounded heap and time.
func TestManyObjectsRefused(t *testing.T) {
	data := manyObjects{n: 500_000, referenced: true, perStream: 50_000}.pdf()
	if len(data) > 5<<20 {
		t.Fatalf("%d bytes", len(data))
	}
	small := onePage(stream("", []byte("BT ET"), false), "")
	ctx := WithDecodeBudget(context.Background(), RequestDecodedImages)
	never := func(int) bool { return false }
	for _, c := range []struct {
		name string
		fn   func() error
	}{
		{"Inspect", func() error { _, err := Inspect(ctx, data); return err }},
		{"Pages", func() error { _, err := Pages(ctx, data, PageOptions{}); return err }},
		{"PageTexts", func() error { _, err := PageTexts(ctx, data); return err }},
		{"Select", func() error { _, err := Select(ctx, data, []int{1}); return err }},
		{"Collect", func() error { _, err := Collect(ctx, data, []int{1, 1, 1}); return err }},
		{"Rotate", func() error { _, err := Rotate(ctx, data, []int{1}, 90); return err }},
		{"Decrypt", func() error { _, _, err := Decrypt(ctx, data, nil); return err }},
		{"Merge", func() error { _, err := Merge(ctx, small, data); return err }},
		{"Interleave", func() error { _, err := Interleave(ctx, small, data, []Ref{{Src: 1, Page: 1}}); return err }},
		{"ladder", func() error { _, _, err := ShrinkPDFSteps(ctx, data, Ladder, never); return err }},
		{"one step", func() error { _, _, err := ShrinkPDF(ctx, data, DefaultShrink); return err }},
	} {
		var err error
		peak, alloc, took := cost(func() { err = c.fn() })
		if err != ErrTooLarge {
			t.Errorf("%s: %v, want ErrTooLarge", c.name, err)
		}
		within(t, c.name, peak, alloc, took, 16<<20, 100*time.Millisecond)
	}
}

// F2: Merge and Interleave bound the objects of all their files together, which the merged
// file holds: two files each within maxObjects may not be.
func TestMergeObjectsSummed(t *testing.T) {
	data := manyObjects{n: 15_000, referenced: true, perStream: 100}.pdf()
	if n := objectCount(data); n <= maxObjects/2 || n > maxObjects {
		t.Fatalf("objectCount %d", n)
	}
	ctx := context.Background()
	if info, err := Inspect(ctx, data); err != nil || info.Pages != 1 {
		t.Fatalf("%+v, %v", info, err)
	}
	if _, err := Merge(ctx, data, data); err != ErrTooLarge {
		t.Errorf("Merge: %v, want ErrTooLarge", err)
	}
	if _, err := Interleave(ctx, data, data, []Ref{{Src: 0, Page: 1}, {Src: 1, Page: 1}}); err != ErrTooLarge {
		t.Errorf("Interleave: %v, want ErrTooLarge", err)
	}
}

// F2: a file that hides millions of objects from objectCount (object streams whose /Type, /N
// and the cross-reference /Size are spelt with name escapes, each stream's objects all at
// offset 0, a few of them in the cross-reference) is stopped by the steps pdfcpu may take,
// within a bounded heap and time, as plain ErrTooLarge.
func TestHiddenObjectsBounded(t *testing.T) {
	data := manyObjects{n: 2_000_000, dense: true, hidden: true, perStream: 50_000, listed: 40}.pdf()
	if len(data) > 5<<20 {
		t.Fatalf("%d bytes", len(data))
	}
	if n := objectCount(data); n > maxObjects {
		t.Fatalf("objectCount %d: not hidden", n)
	}
	ctx := WithDecodeBudget(context.Background(), RequestDecodedImages)
	never := func(int) bool { return false }
	calls := []struct {
		name string
		fn   func() error
	}{
		{"Inspect", func() error { _, err := Inspect(ctx, data); return err }},
		{"Pages", func() error { _, err := Pages(ctx, data, PageOptions{}); return err }},
		{"Merge", func() error { _, err := Merge(ctx, data, data); return err }},
		{"ladder", func() error { _, _, err := ShrinkPDFSteps(ctx, data, Ladder, never); return err }},
	}
	if raceEnabled {
		calls = calls[:1] // ten times slower, and the bounds are not checked
	}
	for _, c := range calls {
		var err error
		peak, alloc, took := cost(func() { err = c.fn() })
		if err != ErrTooLarge {
			t.Errorf("%s: %v, want ErrTooLarge", c.name, err)
		}
		within(t, c.name, peak, alloc, took, 192<<20, time.Second)
	}
}

// F2: a ladder charges reading and writing the file each step to the request's work, so a
// file of many objects stops it early once the work is spent: here its plain objects
// are read once, not six times.
func TestShrinkLadderChargesFileWork(t *testing.T) {
	n := 20_000
	if raceEnabled {
		n = 4_000 // ten times slower
	}
	data := manyObjects{n: n, referenced: true, plain: true}.pdf()
	if n := objectCount(data); n > maxObjects {
		t.Fatalf("objectCount %d", n)
	}
	never := func(int) bool { return false }
	ctx := WithDecodeBudget(context.Background(), RequestDecodedImages)
	b := budgetOf(ctx)
	before := b.work.Load()
	var out []byte
	var err error
	peak, full, took := cost(func() { out, _, err = ShrinkPDFSteps(ctx, data, Ladder, never) })
	if err != nil || len(out) >= len(data) {
		t.Fatalf("%d -> %d bytes, %v", len(data), len(out), err)
	}
	t.Logf("ladder: peak %d MB, %d MB allocated, %v", peak>>20, full>>20, took)
	if !raceEnabled && (peak > 128<<20 || took > 2*time.Second) {
		t.Errorf("ladder: peak %d MB, %v", peak>>20, took)
	}
	if spent, want := before-b.work.Load(), int64(len(Ladder))*fileWork(n, 0); spent < want {
		t.Errorf("ladder charged %d of work, want at least %d", spent, want)
	}

	// The image of the first step fits in the work left, the next step's read does not.
	ctx = WithDecodeBudget(context.Background(), RequestDecodedImages)
	budgetOf(ctx).work.Store(fileWork(n, 0) + 2_000_000)
	_, short, _ := cost(func() { out, _, err = ShrinkPDFSteps(ctx, data, Ladder, never) })
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("ladder with little work left: %d MB allocated", short>>20)
	if short > full/3 {
		t.Errorf("ladder with little work left allocated %d MB, the whole ladder %d MB", short>>20, full>>20)
	}
}
