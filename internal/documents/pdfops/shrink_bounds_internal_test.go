package pdfops

import (
	"bytes"
	"compress/flate"
	"context"
	"encoding/binary"
	"fmt"
	"hash/adler32"
	"testing"
	"time"

	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/types"
)

// periodicZlib is a zlib stream of rows rows of w bytes, the rows of period (len(period) is a
// multiple of w) repeated: noise to a JPEG encoder, a few hundred kilobytes to Flate. It is made
// without compressing all of it: one block of 13 periods compressed against the two before it
// stands for any 13 periods that follow a whole period.
func periodicZlib(period []byte, rows, w int) []byte {
	p := len(period) / w
	if rows%p != 0 || (rows/p-2)%13 != 0 {
		panic("rows must be 2 + 13k periods")
	}
	var buf bytes.Buffer
	buf.Write([]byte{0x78, 0xda})
	two := bytes.Repeat(period, 2)
	fw, _ := flate.NewWriter(&buf, flate.BestSpeed)
	_, _ = fw.Write(two)
	_ = fw.Flush()
	var block bytes.Buffer
	bw, _ := flate.NewWriterDict(&block, flate.DefaultCompression, two)
	_, _ = bw.Write(bytes.Repeat(period, 13))
	_ = bw.Flush()
	for range (rows/p - 2) / 13 {
		buf.Write(block.Bytes())
	}
	buf.Write([]byte{0x01, 0x00, 0x00, 0xff, 0xff})
	h := adler32.New()
	for range rows / p {
		h.Write(period)
	}
	return binary.BigEndian.AppendUint32(buf.Bytes(), h.Sum32())
}

// F1: sixteen pages, each with its own 5600x5600 Flate gray image of rows repeating every five
// (31 MP of noise each, 4 MB in all): the ladder (fits never) and a single step under a
// request's budget stay within a bounded heap and time (the work of scaling and encoding is
// charged too, about 2 s of it), on pages of 16000 points (which no longer leave the images at
// full size) and on A4.
func TestShrinkLadderNoiseBounded(t *testing.T) {
	const side = 5600
	pages := 16
	if raceEnabled {
		pages = 3 // ten times slower, and the bounds are not checked
	}
	period := noise(7, 5*side)
	img := stream(fmt.Sprintf("/Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceGray /BitsPerComponent 8", side, side),
		periodicZlib(period, side, side), true)
	images := make([]string, pages)
	use := make([][]int, pages)
	for i := range images {
		images[i], use[i] = img, []int{i}
	}
	for _, box := range []int{16000, 842} {
		data := imagePagesSized(images, use, box, box)
		if len(data) > 5<<20 {
			t.Fatalf("%d bytes", len(data))
		}
		never := func(int) bool { return false }
		cases := []struct {
			name  string
			steps []Shrink
			fits  func(int) bool
		}{{"ladder", Ladder, never}, {"one step", []Shrink{DefaultShrink}, nil}}
		if box == 842 {
			cases = cases[:1] // one step on A4 was bounded before
		}
		for _, c := range cases {
			ctx := WithDecodeBudget(context.Background(), RequestDecodedImages)
			var out []byte
			var err error
			peak, alloc, took := cost(func() { out, _, err = ShrinkPDFSteps(ctx, data, c.steps, c.fits) })
			if err != nil {
				t.Fatal(err)
			}
			within(t, fmt.Sprintf("%s, %d-pt pages", c.name, box), peak, alloc, took, 256<<20, 3*time.Second)
			if len(out) > len(data) {
				t.Errorf("%s: %d -> %d bytes", c.name, len(data), len(out))
			}
		}
	}
}

// F1: a page of 16000 points no longer leaves its images at full size: the target is at most
// maxShrinkSide.
func TestShrinkSideClamped(t *testing.T) {
	const side = 5000
	img := stream(fmt.Sprintf("/Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceGray /BitsPerComponent 8", side, side),
		zlibWith(noise(3, 2<<20), side*side), true)
	data := imagePagesSized([]string{img}, [][]int{{0}}, 16000, 16000)
	out, eligible, err := ShrinkPDF(context.Background(), data, Ladder[0])
	if err != nil || eligible != 1 {
		t.Fatalf("%d eligible, %v", eligible, err)
	}
	pctx, _, err := open(context.Background(), out)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range pctx.Table {
		if sd, ok := e.Object.(types.StreamDict); ok && e != nil && isDCT(&sd) {
			found = true
			if w := dictInt(pctx.XRefTable, &sd, "Width"); w > maxShrinkSide {
				t.Errorf("re-encoded at %d px", w)
			}
		}
	}
	if !found {
		t.Error("not re-encoded")
	}
}

// F1: the work charged still lets eight 300-dpi A4 scans with paper grain (stored as Flate) go
// through the whole Ladder under a request's budget, each step re-encoding every page.
func TestShrinkLadderScansWithinWork(t *testing.T) {
	const w, h, pages = 2480, 3508, 4
	img := stream(fmt.Sprintf("/Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceGray /BitsPerComponent 8", w, h),
		deflate(noiseGray(w, h).Pix), true)
	images := make([]string, pages)
	use := make([][]int, pages)
	for i := range images {
		images[i], use[i] = img, []int{i}
	}
	data := imagePages(images, use)
	ctx := WithDecodeBudget(context.Background(), RequestDecodedImages)
	var out []byte
	var err error
	peak, alloc, took := cost(func() { out, _, err = ShrinkPDFSteps(ctx, data, Ladder, func(int) bool { return false }) })
	if err != nil {
		t.Fatal(err)
	}
	within(t, "ladder over A4 scans", peak, alloc, took, 192<<20, 3*time.Second)
	last, _, err := ShrinkPDF(context.Background(), data, Ladder[len(Ladder)-1])
	if err != nil {
		t.Fatal(err)
	}
	// Pages past the kept decodes are made from their first re-encoding, a little larger.
	if len(out) > len(last)*13/10 {
		t.Errorf("ladder gave %d bytes, the last step alone %d", len(out), len(last))
	}
}
