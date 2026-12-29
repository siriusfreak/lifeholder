package pdfops

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Regression tests for objects pdfcpu parses lazily (those packed in object streams), which it
// parses without a bound, and for dictionaries it copies in time quadratic in their keys.

// packedPDF is a PDF of one page drawing a 400x400 noise image whose page dictionary names
// /Foo 6 0 R, object 6 being an array of references to every object packed in the object
// streams, one stream for each element of streams (its objects' bodies), with an xref stream.
func packedPDF(streams ...[]string) []byte { return packedPDFSep(" ", streams...) }

// packedPDFSep is packedPDF with sep after each number of the prolog's first entry.
func packedPDFSep(sep string, streams ...[]string) []byte {
	return packedPDFKey("/Foo", sep, streams...)
}

// packedPDFKey is packedPDFSep with the page naming object 6 under key instead of /Foo.
func packedPDFKey(key, sep string, streams ...[]string) []byte {
	n := 0
	for _, s := range streams {
		n += len(s)
	}
	xrefNr := 7 + len(streams)
	first := xrefNr + 1
	foo := []byte("[")
	for i := range n {
		foo = append(strconv.AppendInt(foo, int64(first+i), 10), " 0 R "...)
	}
	foo = append(foo, ']')
	const side = 400
	plainObjs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Resources << /XObject << /Im0 4 0 R >> >> /Contents 5 0 R " + key + " 6 0 R >>",
		stream(fmt.Sprintf("/Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceGray /BitsPerComponent 8", side, side),
			deflate(noise(5, side*side)), true),
		stream("", []byte("q 595 0 0 842 0 0 cm /Im0 Do Q"), false),
		string(foo),
	}
	var out bytes.Buffer
	out.WriteString("%PDF-1.7\n%\xe2\xe3\xcf\xd3\n")
	type entry struct{ typ, f2, f3 int }
	size := first + n
	entries := make([]entry, size)
	for i, o := range plainObjs {
		entries[i+1] = entry{1, out.Len(), 0}
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	nr := first
	for s, objs := range streams {
		var prolog, bodies []byte
		for k, body := range objs {
			entries[nr] = entry{2, 7 + s, k}
			if k == 0 {
				prolog = fmt.Appendf(prolog, "%d%s%d%s", nr, sep, len(bodies), sep)
			} else {
				prolog = fmt.Appendf(prolog, "%d %d ", nr, len(bodies))
			}
			bodies = append(append(bodies, body...), ' ')
			nr++
		}
		prolog = append(prolog, '\n')
		data := deflateFast(append(prolog, bodies...))
		entries[7+s] = entry{1, out.Len(), 0}
		fmt.Fprintf(&out, "%d 0 obj\n<< /Type /ObjStm /N %d /First %d /Filter /FlateDecode /Length %d >>\nstream\n%s\nendstream\nendobj\n",
			7+s, len(objs), len(prolog), len(data), data)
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
	fmt.Fprintf(&out, "%d 0 obj\n<< /Type /XRef /Size %d /W [1 4 4] /Root 1 0 R /Filter /FlateDecode /Length %d >>\nstream\n%s\nendstream\nendobj\n",
		xrefNr, size, len(xref), xref)
	fmt.Fprintf(&out, "startxref\n%d\n%%%%EOF\n", x)
	return out.Bytes()
}

// bigDict is a dictionary of n keys /k0 1 /k1 1 ...
func bigDict(n int) string {
	var b strings.Builder
	b.WriteString("<<")
	for i := range n {
		fmt.Fprintf(&b, " /k%d 1", i)
	}
	b.WriteString(" >>")
	return b.String()
}

// refusedEverywhere checks that every page operation refuses data with ErrTooLarge, within
// maxPeak and maxTime.
func refusedEverywhere(t *testing.T, data []byte, maxPeak uint64, maxTime time.Duration) {
	t.Helper()
	small := onePage(stream("", []byte("BT ET"), false), "")
	ctx := WithDecodeBudget(context.Background(), RequestDecodedImages)
	never := func(int) bool { return false }
	for _, c := range []struct {
		name string
		fn   func() error
	}{
		{"Select", func() error { _, err := Select(ctx, data, []int{1}); return err }},
		{"Collect", func() error { _, err := Collect(ctx, data, []int{1, 1}); return err }},
		{"Rotate", func() error { _, err := Rotate(ctx, data, []int{1}, 90); return err }},
		{"Remove", func() error { _, err := Remove(ctx, data, []int{1}); return err }},
		{"Merge", func() error { _, err := Merge(ctx, small, data); return err }},
		{"Interleave", func() error { _, err := Interleave(ctx, small, data, []Ref{{Src: 1, Page: 1}}); return err }},
		{"Pages", func() error { _, err := Pages(ctx, data, PageOptions{}); return err }},
		{"PageTexts", func() error { _, err := PageTexts(ctx, data); return err }},
		{"one step", func() error { _, _, err := ShrinkPDF(ctx, data, DefaultShrink); return err }},
		{"ladder", func() error { _, _, err := ShrinkPDFSteps(ctx, data, Ladder, never); return err }},
		{"Stamp", func() error { _, err := Stamp(ctx, data, "Nur für X", testStampDesc); return err }},
	} {
		var err error
		peak, alloc, took := cost(func() { err = c.fn() })
		if err != ErrTooLarge {
			t.Errorf("%s: %v, want ErrTooLarge", c.name, err)
		}
		within(t, c.name, peak, alloc, took, maxPeak, maxTime)
	}
}

// G1: one object packed in an object stream, 30 MB of tiny tokens decoded from a file of 200 KB,
// took 1.5 GB of heap to parse; it is refused before pdfcpu parses it.
func TestHugePackedObjectRefused(t *testing.T) {
	for _, tok := range []string{"[]", "/a", "<<>>", "()", "1 0 R "} {
		body := "[" + strings.Repeat(tok, (30<<20)/len(tok)) + "]"
		data := packedPDF([]string{body})
		if len(data) > 256<<10 {
			t.Fatalf("%q: %d bytes", tok, len(data))
		}
		t.Run(tok, func(t *testing.T) { refusedEverywhere(t, data, 64<<20, time.Second) })
		if raceEnabled {
			break
		}
	}
}

// G1, G2: the prolog is split as pdfcpu splits it, so a separator pdfcpu takes as white space
// (\v, a Unicode space) cannot hide the first packed object from the checks.
func TestPackedPrologSplitAsPDFCPU(t *testing.T) {
	huge := "[" + strings.Repeat("[]", 4<<20) + "]" // 8 MB
	for _, sep := range []string{"\v", "\u0085", "\u00a0"} {
		t.Run(fmt.Sprintf("%q/array", sep), func(t *testing.T) {
			refusedEverywhere(t, packedPDFSep(sep, []string{huge, "1", "2"}), 64<<20, time.Second)
		})
		t.Run(fmt.Sprintf("%q/dict", sep), func(t *testing.T) {
			refusedEverywhere(t, packedPDFSep(sep, []string{bigDict(100_000), "1", "2"}), 64<<20, time.Second)
		})
	}
}

// G1: object streams that each decode within maxDecodeBytes, of objects each within
// maxPackedObject, are refused together beyond maxPackedBytes.
func TestPackedBytesSummed(t *testing.T) {
	obj := "[" + strings.Repeat("1 ", 400_000) + "]" // 800 KB
	var streams [][]string
	for range 4 {
		streams = append(streams, []string{obj, obj, obj})
	}
	data := packedPDF(streams...)
	refusedEverywhere(t, data, 64<<20, time.Second)
}

// G2: a dictionary of 64k keys a page reaches took pdfcpu over half a minute to copy; it is
// refused at once, written plainly or packed in an object stream.
func TestHugeDictRefused(t *testing.T) {
	d := bigDict(65_536)
	plain := rawPDF(
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Contents 4 0 R /Foo 5 0 R >>",
		stream("", []byte("BT ET"), false),
		d,
	)
	packed := packedPDF([]string{d})
	ctx := context.Background()
	for name, data := range map[string][]byte{"plain": plain, "packed": packed} {
		if _, err := Inspect(ctx, data); err != nil {
			t.Fatalf("%s: Inspect: %v", name, err)
		}
		for _, c := range []struct {
			name string
			fn   func() error
		}{
			{"Select", func() error { _, err := Select(ctx, data, []int{1}); return err }},
			{"Collect", func() error { _, err := Collect(ctx, data, []int{1, 1}); return err }},
		} {
			var err error
			peak, alloc, took := cost(func() { err = c.fn() })
			if err != ErrTooLarge {
				t.Errorf("%s %s: %v, want ErrTooLarge", name, c.name, err)
			}
			within(t, name+" "+c.name, peak, alloc, took, 64<<20, time.Second)
		}
	}
}

// G2: many dictionaries each within maxDictKeys are refused together beyond maxDictWork.
func TestDictWorkSummed(t *testing.T) {
	d := bigDict(maxDictKeys)
	data := packedPDF([]string{d, d, d, d})
	if _, err := Select(context.Background(), data, []int{1}); err != ErrTooLarge {
		t.Errorf("Select: %v, want ErrTooLarge", err)
	}
	if err := checkPacked(bigDict(maxDictKeys)); err != nil {
		t.Errorf("one dictionary at the bound: %v", err)
	}
	if err := checkPacked(bigDict(maxDictKeys + 1)); err != ErrTooLarge {
		t.Errorf("one dictionary past the bound: %v", err)
	}
}

func checkPacked(obj string) error {
	var c objectChecker
	return c.packedObject([]byte(obj))
}

// packedObject counts the keys of a dictionary, not its values (references, names, strings
// with delimiters, nested dictionaries): each dictionary adds its keys squared to the work.
func TestPackedObjectKeys(t *testing.T) {
	for _, c := range []struct {
		obj  string
		keys []int
	}{
		{"<< /A 1 0 R /B /C /D (x>>]) /E << /F [1 /G] >> /H <ab> >>", []int{1, 5}},
		{"[ << /A 1 >> << >> ]", []int{1, 0}},
		{"<< /A % /B /C\n /D >>", []int{1}},
		{`<< /A (a\) /B) /C true >>`, []int{2}},
	} {
		var k objectChecker
		if err := k.packedObject([]byte(c.obj)); err != nil {
			t.Fatalf("%q: %v", c.obj, err)
		}
		want := 0
		for _, n := range c.keys {
			want += n * n
		}
		if k.work != want {
			t.Errorf("%q: work %d, want %d", c.obj, k.work, want)
		}
	}
}

// Legitimate files of a few megabytes in object streams are still handled.
func TestNormalPackedObjects(t *testing.T) {
	var streams [][]string
	for s := range 20 {
		var objs []string
		for i := range 400 {
			objs = append(objs, fmt.Sprintf(
				"<< /Type /StructElem /S /P /P %d 0 R /Pg 3 0 R /K [ %d %d << /Type /MCR /MCID %d >> ] /Lang (de-DE) /Alt (Zeile %d) /ActualText <feff0041> /ID (e%d-%d) >>",
				8+s, i, i+1, i, i, s, i))
		}
		// A font's widths, as a large array.
		objs = append(objs, "["+strings.Repeat("500 ", 20_000)+"]")
		// A few large dictionaries (an old-style /Dests, say).
		if s%5 == 0 {
			objs = append(objs, bigDict(2_000))
		}
		streams = append(streams, objs)
	}
	data := packedPDF(streams...)
	ctx := context.Background()
	decoded := 0
	for _, objs := range streams {
		for _, o := range objs {
			decoded += len(o) + 1
		}
	}
	if decoded < 2<<20 || decoded > maxPackedBytes/2 {
		t.Fatalf("%d bytes packed", decoded) // well past a typical text PDF
	}
	for _, c := range []struct {
		name string
		fn   func() error
	}{
		{"Select", func() error { _, err := Select(ctx, data, []int{1}); return err }},
		{"Collect", func() error { _, err := Collect(ctx, data, []int{1, 1}); return err }},
		{"ShrinkPDF", func() error { _, _, err := ShrinkPDF(ctx, data, DefaultShrink); return err }},
		{"Pages", func() error { _, err := Pages(ctx, data, PageOptions{}); return err }},
	} {
		if err := c.fn(); err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	// The file of many small packed objects of the object-count tests too.
	small := manyObjects{n: 5_000, referenced: true, perStream: 100}.pdf()
	if _, err := Select(ctx, small, []int{1}); err != nil {
		t.Errorf("Select many objects: %v", err)
	}
}

// G3: a cancelled or expired context comes back bare, not in pdfcpu's wrapping, whose text may
// name the document's keys.
func TestContextErrorsBare(t *testing.T) {
	leak := fmt.Errorf("page dict entry Foo: migrate object: %w", context.DeadlineExceeded)
	if got := classify(leak); got != context.DeadlineExceeded {
		t.Errorf("classify deadline: %v", got)
	}
	leak = fmt.Errorf("page dict entry Foo: migrate object: %w", context.Canceled)
	if got := classify(leak); got != context.Canceled {
		t.Errorf("classify cancel: %v", got)
	}
	data := packedPDF([]string{"<< /Secret 1 >>"})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for name, fn := range map[string]func() error{
		"Select":  func() error { _, err := Select(ctx, data, []int{1}); return err },
		"Collect": func() error { _, err := Collect(ctx, data, []int{1}); return err },
		"Inspect": func() error { _, err := Inspect(ctx, data); return err },
	} {
		if err := fn(); err != context.Canceled {
			t.Errorf("%s: %v, want bare context.Canceled", name, err)
		} else if !errors.Is(err, context.Canceled) || err.Error() != "context canceled" {
			t.Errorf("%s: %q", name, err)
		}
	}
}
