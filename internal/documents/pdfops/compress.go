package pdfops

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"slices"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/types"
)

// Shrink is one step of re-encoding scans: at most DPI dots per inch on the page, JPEG at Quality.
type Shrink struct {
	DPI     int
	Quality int
}

// Ladder are the steps tried, mildest first, until a file fits an upload limit. The last is still
// readable for a scanned letter or an ID card.
var Ladder = []Shrink{{200, 80}, {150, 75}, {150, 60}, {120, 55}, {100, 50}, {80, 45}}

// DefaultShrink is the step used without a size to reach.
var DefaultShrink = Ladder[1]

// a4LongSide is the long side of an A4 page in points, the page assumed for a bare image.
const a4LongSide = 841.89

// maxShrinkPixels bounds one image decoded for re-encoding (a 48-MP phone photo is kept as it
// is); shrinkBudget adds the bytes its decoder may hold: an 8-bit RGBA PNG to 32 MP, a baseline
// 4:2:0 JPEG to the pixel bound, a progressive 4:4:4 one to about 9 MP (an A4 page at 300 dpi).
const maxShrinkPixels = maxImagePixels

var shrinkBudget = imageBudget{pixels: maxShrinkPixels, bytes: 128 << 20, plain: true}

// minShrinkBytes: images smaller than this are left alone (logos, signatures).
const minShrinkBytes = 32 << 10

// ShrinkPDF re-encodes the raster images of a PDF (scanned pages) as JPEG at s: images larger
// than s.DPI on the document's largest page are scaled down. Text, vector graphics, fonts and
// everything else stay as they are, so a text PDF comes back unchanged. Only 8-bit gray and RGB
// images without masks are touched (bilevel CCITT/JBIG2 scans are small already; CMYK, indexed
// and masked images could change their look), and a JPEG only when it is scaled down. eligible
// counts the images that could be re-encoded; an image whose new encoding is not smaller keeps
// its old one. Images past the decode budget (MaxDecodedImages, or the one WithDecodeBudget set
// on ctx) or its re-encoding work stay as they are. out is data itself when nothing changed.
func ShrinkPDF(ctx context.Context, data []byte, s Shrink) (out []byte, eligible int, err error) {
	return ShrinkPDFSteps(ctx, data, []Shrink{s}, nil)
}

// ShrinkPDFSteps is ShrinkPDF for each of steps in turn, mildest first, until a result fits
// (fits may be nil: every step is tried); out is the smallest result, or data itself. Each image
// is decoded once, so a ladder costs one decode of each scan and the decode budget is charged
// once: the decoded images are kept for the later steps to maxKeptDecoded, past it the image's
// first re-encoding (scaled down twice, so about a tenth larger) to maxKeptBases, or whenever it
// is smaller than the stored image (so the bases take no more than the file); past both a later
// step leaves the image as it is stored. The scaling and encoding of every step is charged to
// the budget's work too (see reencodeWork); an image past it stays as it is. So is reading and
// writing the file each step (see fileWork): when the work left does not cover the next step's,
// the ladder stops there with the smallest result so far. eligible is the first step's.
func ShrinkPDFSteps(ctx context.Context, data []byte, steps []Shrink, fits func(n int) bool) (out []byte, eligible int, err error) {
	defer guard(&err)
	if err := check(data); err != nil {
		return nil, 0, err
	}
	if len(steps) == 0 {
		return nil, 0, ErrPages
	}
	for _, s := range steps {
		if s.DPI <= 0 || s.Quality <= 0 || s.Quality > 100 {
			return nil, 0, ErrPages
		}
	}
	pctx, _, err := open(ctx, data)
	if err != nil {
		return nil, 0, err
	}
	total := budgetOf(ctx)
	// The first read is done whatever is left; it is charged all the same.
	total.spendWork(fileWork(len(pctx.Table), 0))
	long := 0.0
	if boxes, _ := pctx.PageBoundaries(ctx, nil); len(boxes) > 0 {
		for _, b := range boxes {
			if cb := b.CropBox(); cb != nil {
				d := cb.Dimensions()
				long = max(long, d.Width, d.Height)
			}
		}
	}
	if long <= 0 || long > 20*a4LongSide {
		long = a4LongSide
	}
	// Past the budget the remaining images stay as they are.
	budget := shrinkBudget
	budget.total = total
	images := &shrinkStates{byObj: map[int]*shrinkState{}}
	best := data
	for i, s := range steps {
		if i > 0 {
			// The written context is not written again: the next step reads the file anew (its
			// images come from images, not from decoding them again), past the work left not at
			// all.
			if !total.takeWork(fileWork(len(pctx.Table), 0)) {
				break
			}
			if pctx, _, err = open(ctx, data); err != nil {
				return nil, 0, err
			}
		}
		images.keep = i+1 < len(steps)
		maxSide := min(int(float64(s.DPI)*long/72), maxShrinkSide)
		n, changed, err := shrinkImages(ctx, pctx, images, maxSide, s.Quality, budget)
		if err != nil {
			return nil, 0, err
		}
		if i == 0 {
			if eligible = n; eligible == 0 {
				return data, 0, nil
			}
		}
		if changed == 0 {
			continue
		}
		var buf bytes.Buffer
		if err := api.WriteContext(bounded(ctx), pctx, &buf); err != nil {
			return nil, 0, classify(err)
		}
		total.spendWork(fileWork(len(pctx.Table), buf.Len()))
		if buf.Len() < len(best) {
			best = buf.Bytes()
		}
		if fits != nil && fits(len(best)) {
			break
		}
	}
	return best, eligible, nil
}

// fileWork is the work (see reencodeWork) of reading or writing a file of objects objects and
// written bytes: about 2 µs an object each way (a file of tiny objects is read and written at
// about 4 µs an object), and 4 ns a byte written. A scanned letter's few dozen objects cost
// nothing; a file at maxObjects (about 25,000 objects) about a tenth of a second a step, out of
// the 2 s of work a request has for all its files.
func fileWork(objects, written int) int64 {
	return 512*int64(objects) + int64(written)
}

// maxShrinkSide bounds the long side of a re-encoded image whatever the page: an A4 page at 300
// dpi (or A3 at 212). Above it a huge page would leave a 30-MP image at full size, and its JPEG
// (of noise, say) costs a second each step.
const maxShrinkSide = 3508

// maxKeptBases bounds the first re-encodings ShrinkPDFSteps keeps between steps of the images
// not kept decoded, not counting those smaller than the stored image (the file bounds them): a
// 300-dpi A4 scan at the first step is well under a megabyte, a page of noise several.
const maxKeptBases = 16 << 20

// maxKeptDecoded bounds the decoded images ShrinkPDFSteps keeps between steps: three 300-dpi
// A4 scans in gray, or two in colour stored as JPEG. With the bases, the image being re-encoded
// and pdfcpu's copies of the file, a ladder stays well under 256 MB.
const maxKeptDecoded = 32 << 20

// shrinkState is what ShrinkPDFSteps keeps of one image between steps.
type shrinkState struct {
	// raw is the image's stored size, to know it again in the file read anew.
	raw int
	// decoded: the stored image was decoded (once); bad: it is no image this re-encodes, or the
	// budget ran out for it.
	decoded, bad bool
	gray         bool
	// img is the decoded image while kept; base its first re-encoding, from which the later steps
	// are made when img is not kept. Past both the image stays as it is stored.
	img  image.Image
	base []byte
	// counted: base is counted against maxKeptBases.
	counted bool
}

// shrinkStates are the images of one ShrinkPDFSteps call; kept and based count the bytes of
// their decoded images and first re-encodings kept, keep tells whether more steps follow.
type shrinkStates struct {
	byObj       map[int]*shrinkState
	kept, based int64
	keep        bool
}

// drop forgets what st keeps, so its later steps leave the image as it is stored.
func (images *shrinkStates) drop(st *shrinkState) {
	images.release(st)
	st.bad = true
}

// release forgets st's decoded image and first re-encoding.
func (images *shrinkStates) release(st *shrinkState) {
	if st.img != nil {
		images.kept -= imageSize(st.img)
		st.img = nil
	}
	if st.counted {
		images.based -= int64(len(st.base))
		st.counted = false
	}
	st.base = nil
}

// shrinkImages re-encodes the images of pctx at maxSide and quality in place (see ShrinkPDF):
// eligible counts those that could be re-encoded, changed those that were.
func shrinkImages(ctx context.Context, pctx *model.Context, images *shrinkStates, maxSide, quality int,
	budget imageBudget) (eligible, changed int, err error) {
	objs := make([]int, 0, len(pctx.Table))
	for nr := range pctx.Table {
		objs = append(objs, nr)
	}
	slices.Sort(objs)
	for _, nr := range objs {
		if err := ctx.Err(); err != nil {
			return 0, 0, err
		}
		e := pctx.Table[nr]
		if e == nil || e.Free {
			continue
		}
		sd, ok := e.Object.(types.StreamDict)
		if !ok || !shrinkable(pctx.XRefTable, sd) {
			continue
		}
		st := images.byObj[nr]
		if st == nil {
			st = &shrinkState{raw: len(sd.Raw)}
			images.byObj[nr] = st
		}
		if st.bad || st.raw != len(sd.Raw) {
			continue
		}
		xt := pctx.XRefTable
		if !st.decoded && isDCT(&sd) && max(dictInt(xt, &sd, "Width"), dictInt(xt, &sd, "Height")) <= maxSide {
			eligible++
			continue // a JPEG at or below the resolution: only a lower quality would be gained
		}
		var pic image.Image
		switch {
		case st.img != nil:
			pic = st.img
		case st.base != nil:
			// Our own baseline JPEG of at most the first step's size, decoded within the work.
			cfg, cerr := jpeg.DecodeConfig(bytes.NewReader(st.base))
			if cerr != nil || !budget.total.takeWork(jpegDecodeWork(cfg, st.gray, len(st.base))) {
				images.drop(st)
				continue
			}
			if pic, err = jpeg.Decode(bytes.NewReader(st.base)); err != nil {
				images.drop(st)
				continue
			}
		case !st.decoded:
			st.decoded = true
			// Not decoded once its re-encoding is past the work left (charged below).
			dw, dh := dictInt(xt, &sd, "Width"), dictInt(xt, &sd, "Height")
			if tw, th := scaledSize(image.Rect(0, 0, dw, dh), maxSide); !budget.total.hasWork(declaredWork(dw, dh, tw, th)) {
				st.bad = true
				continue
			}
			pic = decodeXObject(ctx, pctx, sd, nr, false, budget)
			gray, ok := plainImage(pic)
			if !ok {
				st.bad = true
				continue
			}
			st.gray = gray
			if b := pic.Bounds(); isDCT(&sd) && max(b.Dx(), b.Dy()) <= maxSide {
				// Declared larger than it is: kept as the JPEG it is.
				st.bad = true
				eligible++
				continue
			}
			if size := imageSize(pic); images.keep && images.kept+size <= maxKeptDecoded {
				st.img, images.kept = pic, images.kept+size
			}
		default:
			continue // past the budget, the kept bytes or unreadable before
		}
		eligible++
		w, h := scaledSize(pic.Bounds(), maxSide)
		if !budget.total.takeWork(reencodeWork(pic, st.gray, w, h)) {
			images.drop(st)
			continue
		}
		enc, err := encodeJPEG(downscale(pic, st.gray, w, h), quality)
		if err != nil {
			images.drop(st)
			continue
		}
		budget.total.spendWork(encodedWork(len(enc)))
		if !images.keep {
			images.release(st) // the last step: nothing is needed again
		} else if st.img == nil && st.base == nil {
			switch {
			case len(enc) < st.raw:
				st.base = enc
			case images.based+int64(len(enc)) <= maxKeptBases:
				st.base, st.counted, images.based = enc, true, images.based+int64(len(enc))
			}
		}
		if len(enc) >= len(sd.Raw)*9/10 {
			continue
		}
		cs := types.Name("DeviceRGB")
		if st.gray {
			cs = "DeviceGray"
		}
		d := sd.Dict.Clone().(types.Dict)
		for _, k := range []string{"DecodeParms", "Decode", "Interpolate"} {
			delete(d, k)
		}
		d["Filter"] = types.Name("DCTDecode")
		d["Width"], d["Height"], d["BitsPerComponent"] = types.Integer(w), types.Integer(h), types.Integer(8)
		d["ColorSpace"] = cs
		d["Length"] = types.Integer(len(enc))
		l := int64(len(enc))
		e.Object = types.StreamDict{Dict: d, StreamLength: &l, FilterPipeline: []types.PDFFilter{{Name: "DCTDecode"}},
			Raw: enc, CSComponents: map[bool]int{true: 1, false: 3}[st.gray]}
		changed++
	}
	return eligible, changed, nil
}

// reencodeWork is the work of scaling src to w x h and encoding it, in units of about 4 ns
// (measured on gray and RGB scans and on noise): scaling walks every source pixel (2 ns a gray
// one, 10 ns one of a JPEG), encoding every target pixel (4 ns gray, 9 ns colour) and pays again
// for what it writes (encodedWork), as noise costs about 30 ns a written byte to Huffman-code; a
// JPEG decoded again costs the same by its pixels and bytes (jpegDecodeWork).
func reencodeWork(src image.Image, gray bool, w, h int) int64 {
	b := src.Bounds()
	px := int64(b.Dx()) * int64(b.Dy())
	scale := 3 * px
	if _, ok := src.(*image.Gray); ok && gray {
		scale = px / 2 // summed straight from its rows
	}
	out := int64(w) * int64(h)
	if !gray {
		out *= 2
	}
	return scale + out
}

// declaredWork is the least reencodeWork of an image declared w x h scaled to tw x th: a gray
// one, as the declared colour space may not be what is decoded.
func declaredWork(w, h, tw, th int) int64 {
	return int64(w)*int64(h)/2 + int64(tw)*int64(th)
}

// encodedWork is the work charged for n bytes written by the JPEG encoder.
func encodedWork(n int) int64 { return 8 * int64(n) }

// jpegDecodeWork is the work of decoding one of our own JPEGs of n bytes.
func jpegDecodeWork(cfg image.Config, gray bool, n int) int64 {
	px := int64(cfg.Width) * int64(cfg.Height)
	if !gray {
		px *= 2
	}
	return px + encodedWork(n)
}

// shrinkable: an 8-bit gray or RGB image XObject without a mask, of some size.
func shrinkable(xt *model.XRefTable, sd types.StreamDict) bool {
	if st := sd.Subtype(); st == nil || *st != "Image" {
		return false
	}
	if len(sd.Raw) < minShrinkBytes {
		return false
	}
	// Refused by its declared size before it is decoded: a few hundred kilobytes of Flate can
	// declare an image of gigabytes.
	w, h := dictInt(xt, &sd, "Width"), dictInt(xt, &sd, "Height")
	if w <= 0 || h <= 0 || max(w, h) > maxImageSide || w*h > maxShrinkPixels || (w*h > maxDecodeBytes && !isDCT(&sd)) {
		return false
	}
	if masked(&sd) {
		return false
	}
	if _, ok := sd.Find("BitsPerComponent"); ok && dictInt(xt, &sd, "BitsPerComponent") != 8 {
		return false
	}
	return plainComponents(xt, &sd) > 0
}

// isDCT: the image is stored as JPEG (pdfcpu hands its bytes on without decoding them).
func isDCT(sd *types.StreamDict) bool {
	return len(sd.FilterPipeline) == 1 && sd.FilterPipeline[0].Name == "DCTDecode"
}

// plainImage tells whether img is gray or plain RGB (not CMYK or a palette) and which.
func plainImage(img image.Image) (gray, ok bool) {
	switch img.(type) {
	case *image.Gray:
		return true, true
	case *image.YCbCr, *image.RGBA, *image.NRGBA:
		return false, true
	}
	return false, false
}

// reencode scales img so its long side is at most maxSide (averaging the source pixels each
// target pixel covers), turns it upright by its EXIF orientation (1 = as stored) and encodes it
// as JPEG; transparency becomes white paper.
func reencode(img image.Image, gray bool, maxSide, quality, orientation int) ([]byte, error) {
	w, h := scaledSize(img.Bounds(), maxSide)
	return encodeJPEG(orient(downscale(img, gray, w, h), orientation), quality)
}

func encodeJPEG(img image.Image, quality int) ([]byte, error) {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// scaledSize is the size of an image of bounds b scaled so its long side is at most maxSide.
func scaledSize(b image.Rectangle, maxSide int) (w, h int) {
	w, h = b.Dx(), b.Dy()
	if long := max(w, h); long > maxSide && maxSide > 0 {
		w = max(1, w*maxSide/long)
		h = max(1, h*maxSide/long)
	}
	return w, h
}

// downscale is a box filter: every target pixel is the mean of the source pixels it covers. It
// keeps one target row of sums, so memory stays O(width) besides the result.
func downscale(img image.Image, gray bool, w, h int) image.Image {
	b := img.Bounds()
	sw, sh := b.Dx(), b.Dy()
	ch := 3
	if gray {
		ch = 1
	}
	var out image.Image
	var pix []uint8
	var stride int
	if gray {
		g := image.NewGray(image.Rect(0, 0, w, h))
		out, pix, stride = g, g.Pix, g.Stride
	} else {
		r := image.NewRGBA(image.Rect(0, 0, w, h))
		out, pix, stride = r, r.Pix, r.Stride
	}
	sums := make([]uint64, w*ch)
	counts := make([]uint32, w)
	flush := func(dy int) {
		for dx := range w {
			n := uint64(max(counts[dx], 1))
			if gray {
				pix[dy*stride+dx] = uint8(sums[dx] / n)
			} else {
				o := dy*stride + dx*4
				pix[o], pix[o+1], pix[o+2], pix[o+3] = uint8(sums[dx*3]/n), uint8(sums[dx*3+1]/n), uint8(sums[dx*3+2]/n), 255
			}
		}
		clear(sums)
		clear(counts)
	}
	row := 0
	for y := range sh {
		dy := y * h / sh
		if dy != row {
			flush(row)
			row = dy
		}
		if g, ok := img.(*image.Gray); ok && gray {
			// The common scan: summed straight from the row.
			o := g.PixOffset(b.Min.X, b.Min.Y+y)
			for x, p := range g.Pix[o : o+sw] {
				dx := x * w / sw
				counts[dx]++
				sums[dx] += uint64(p)
			}
			continue
		}
		for x := range sw {
			r, g, bl := pixel(img, b.Min.X+x, b.Min.Y+y)
			dx := x * w / sw
			counts[dx]++
			if gray {
				sums[dx] += uint64(r) // gray sources give r = g = b
			} else {
				sums[dx*3] += uint64(r)
				sums[dx*3+1] += uint64(g)
				sums[dx*3+2] += uint64(bl)
			}
		}
	}
	flush(row)
	return out
}

// pixel reads one pixel as 8-bit RGB over white, with fast paths for the decoders' types.
func pixel(img image.Image, x, y int) (r, g, b uint8) {
	switch v := img.(type) {
	case *image.Gray:
		p := v.Pix[v.PixOffset(x, y)]
		return p, p, p
	case *image.YCbCr:
		yi, ci := v.YOffset(x, y), v.COffset(x, y)
		return color.YCbCrToRGB(v.Y[yi], v.Cb[ci], v.Cr[ci])
	case *image.RGBA:
		o := v.PixOffset(x, y)
		a := uint32(v.Pix[o+3]) // premultiplied: add white for the missing coverage
		return uint8(uint32(v.Pix[o]) + 255 - a), uint8(uint32(v.Pix[o+1]) + 255 - a), uint8(uint32(v.Pix[o+2]) + 255 - a)
	case *image.NRGBA:
		o := v.PixOffset(x, y)
		a := uint32(v.Pix[o+3])
		over := func(c uint8) uint8 { return uint8((uint32(c)*a + 255*(255-a)) / 255) }
		return over(v.Pix[o]), over(v.Pix[o+1]), over(v.Pix[o+2])
	}
	cr, cg, cb, ca := img.At(x, y).RGBA()
	white := 0xffff - ca
	return uint8((cr + white) >> 8), uint8((cg + white) >> 8), uint8((cb + white) >> 8)
}

// ShrinkImage re-encodes a JPEG or PNG scan as JPEG at s, taking it for an A4 page. ok is false
// when it is no image this can read (CMYK, 16-bit, too many pixels) or the result is not smaller;
// the caller then keeps the file as it is.
func ShrinkImage(data []byte, s Shrink) (out []byte, ok bool) {
	return ShrinkImageSteps(data, []Shrink{s}, nil)
}

// ShrinkImageSteps is ShrinkImage for each of steps in turn, mildest first, until a result fits
// (fits may be nil: every step is tried); out is the smallest result. The image is decoded once
// and every step encoded from it.
func ShrinkImageSteps(data []byte, steps []Shrink, fits func(n int) bool) (out []byte, ok bool) {
	if len(data) > MaxBytes || len(steps) == 0 {
		return nil, false
	}
	for _, s := range steps {
		if s.DPI <= 0 || s.Quality <= 0 || s.Quality > 100 {
			return nil, false
		}
	}
	kind := ""
	switch {
	case bytes.HasPrefix(data, []byte("\xff\xd8")):
		kind = "jpg"
	case bytes.HasPrefix(data, []byte("\x89PNG")):
		kind = "png"
	default:
		return nil, false
	}
	img := decodeImage(bytes.NewReader(data), kind, shrinkBudget)
	gray, plain := plainImage(img)
	if !plain {
		if p, isPal := img.(*image.Paletted); isPal {
			img, gray = p, false // a PNG screenshot with a palette: drawn onto RGB
		} else {
			return nil, false
		}
	}
	// The encoder writes no EXIF, so a photo stored sideways with an Orientation tag is turned
	// upright here, or it would show sideways.
	orientation := 1
	if kind == "jpg" {
		orientation = exifOrientation(data)
	}
	for _, s := range steps {
		enc, err := reencode(img, gray, maxSideA4(s), s.Quality, orientation)
		if err != nil {
			return nil, false
		}
		if len(enc) >= len(data) || (out != nil && len(enc) >= len(out)) {
			continue
		}
		out = enc
		if fits != nil && fits(len(out)) {
			break
		}
	}
	return out, out != nil
}

// maxSideA4 is the long side in pixels of an A4 page at s.DPI.
func maxSideA4(s Shrink) int { return int(float64(s.DPI) * a4LongSide / 72) }

// exifOrientation reads the Orientation tag (1..8) of a JPEG's EXIF block; 1 when there is none.
func exifOrientation(data []byte) int {
	i := 2
	for i+4 <= len(data) && data[i] == 0xff {
		marker := data[i+1]
		if marker == 0xda || marker == 0xd9 { // start of scan: no more headers
			break
		}
		n := int(data[i+2])<<8 | int(data[i+3])
		if n < 2 || i+2+n > len(data) {
			break
		}
		seg := data[i+4 : i+2+n]
		if marker == 0xe1 && len(seg) > 6 && string(seg[:6]) == "Exif\x00\x00" {
			return tiffOrientation(seg[6:])
		}
		i += 2 + n
	}
	return 1
}

// tiffOrientation reads tag 0x0112 of IFD0 of a TIFF header.
func tiffOrientation(t []byte) int {
	if len(t) < 8 {
		return 1
	}
	var u16 func([]byte) int
	var u32 func([]byte) int
	switch string(t[:2]) {
	case "II":
		u16 = func(b []byte) int { return int(b[0]) | int(b[1])<<8 }
		u32 = func(b []byte) int { return u16(b) | u16(b[2:])<<16 }
	case "MM":
		u16 = func(b []byte) int { return int(b[0])<<8 | int(b[1]) }
		u32 = func(b []byte) int { return u16(b)<<16 | u16(b[2:]) }
	default:
		return 1
	}
	ifd := u32(t[4:])
	if ifd < 8 || ifd+2 > len(t) {
		return 1
	}
	count := u16(t[ifd:])
	for k := range count {
		e := ifd + 2 + k*12
		if e+12 > len(t) {
			break
		}
		if u16(t[e:]) == 0x0112 {
			if o := u16(t[e+8:]); o >= 1 && o <= 8 {
				return o
			}
			return 1
		}
	}
	return 1
}

// orient turns an image as its EXIF orientation says to show it: 2 mirrored, 3 turned 180°, 4
// flipped, 5 transposed, 6 turned 90° clockwise, 7 transversed, 8 turned 90° counter-clockwise.
func orient(img image.Image, o int) image.Image {
	if o < 2 || o > 8 {
		return img
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	ow, oh := w, h
	if o >= 5 {
		ow, oh = h, w
	}
	// src maps a target pixel to its source pixel.
	src := func(x, y int) (int, int) {
		switch o {
		case 2:
			return w - 1 - x, y
		case 3:
			return w - 1 - x, h - 1 - y
		case 4:
			return x, h - 1 - y
		case 5:
			return y, x
		case 6:
			return y, h - 1 - x
		case 7:
			return w - 1 - y, h - 1 - x
		default: // 8
			return w - 1 - y, x
		}
	}
	switch v := img.(type) {
	case *image.Gray:
		dst := image.NewGray(image.Rect(0, 0, ow, oh))
		for y := range oh {
			for x := range ow {
				sx, sy := src(x, y)
				dst.Pix[y*dst.Stride+x] = v.Pix[v.PixOffset(b.Min.X+sx, b.Min.Y+sy)]
			}
		}
		return dst
	case *image.RGBA:
		dst := image.NewRGBA(image.Rect(0, 0, ow, oh))
		for y := range oh {
			for x := range ow {
				sx, sy := src(x, y)
				so := v.PixOffset(b.Min.X+sx, b.Min.Y+sy)
				copy(dst.Pix[y*dst.Stride+x*4:y*dst.Stride+x*4+4], v.Pix[so:so+4])
			}
		}
		return dst
	}
	return img
}
