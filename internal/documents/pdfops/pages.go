package pdfops

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"maps"
	"math"
	"slices"

	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/types"
)

// Page is what one page holds.
type Page struct {
	// N is the 1-based page number.
	N int
	// Text: the content shows text (a text layer, OCR included).
	Text bool
	// Paint counts vector fill and stroke operators.
	Paint int
	// ImageCount counts the page's images; Images are those decoded, when asked for: within the
	// pixel bound and the call's decode budget (see MaxDecodedImages), up to maxKeptImages for
	// the whole call. An image object drawn on several pages is decoded once.
	ImageCount int
	Images     []image.Image
	// Inks are the ink ratios of the decoded images (see InkRatio), when asked for with Ink:
	// each image is measured and dropped at once, so a long scan never sits in memory decoded.
	// An image past the budget has none, so its page is not taken for blank.
	Inks []float64
	// Content is the page's content stream (bounded), when asked for.
	Content []byte
	// W and H are the visible page size in points (the crop box, before rotation); Rot is the
	// page's effective /Rotate (0, 90, 180, 270). Zero when the page tree could not be read.
	W, H float64
	Rot  int
}

// PageOptions say what Pages reads.
type PageOptions struct {
	// Only limits the pages read (1-based); nil reads all up to MaxPages.
	Only []int
	// Images decodes the page images; Content keeps the content stream.
	Images  bool
	Content bool
	// Ink measures each decodable image's ink ratio into Page.Inks without keeping the image; it
	// applies only to documents of at most InkMaxPages pages (0 = no bound).
	Ink         bool
	InkMaxPages int
	// MaxPixels bounds one decoded image (default 40 million).
	MaxPixels int
}

// maxContent bounds a kept content stream.
const maxContent = 4 << 20

// Pages reads the pages of a PDF: whether each shows text or vector paint, its images and
// content stream. Pages the document does not have are skipped.
func Pages(ctx context.Context, data []byte, o PageOptions) (out []Page, err error) {
	defer guard(&err)
	if err := check(data); err != nil {
		return nil, err
	}
	if o.MaxPixels <= 0 {
		o.MaxPixels = 40_000_000
	}
	pctx, heavy, err := open(ctx, data)
	if err != nil {
		return nil, err
	}
	if heavy {
		// Without pruned resources every page would hold the images of a shared resource
		// dictionary, each decoded once per page.
		return nil, ErrTooLarge
	}
	ink := o.Ink && (o.InkMaxPages <= 0 || pctx.PageCount <= o.InkMaxPages)
	decoder := &pageImages{pctx: pctx, ink: ink, keep: o.Images, budget: imageBudget{pixels: o.MaxPixels, bytes: maxImageBytes,
		total: budgetOf(ctx)}, seen: map[int]decoded{}}
	cs := newContents(pctx)
	type facts struct {
		text  bool
		paint int
	}
	// Pages drawing the same content stream are scanned once (unless their content is kept).
	scanned := map[int]facts{}
	forms := map[int]facts{}
	// Page sizes and rotation in one walk of the page tree (a damaged tree leaves them zero).
	boxes, _ := pctx.PageBoundaries(ctx, nil)
	for n := 1; n <= pctx.PageCount; n++ {
		if o.Only != nil && !slices.Contains(o.Only, n) {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		p := Page{N: n}
		if n-1 < len(boxes) {
			if cb := boxes[n-1].CropBox(); cb != nil {
				d := cb.Dimensions()
				p.W, p.H = d.Width, d.Height
			}
			p.Rot = ((boxes[n-1].Rot % 360) + 360) % 360
		}
		key := cs.key(ctx, n)
		if f, ok := scanned[key]; ok && key > 0 && !o.Content {
			p.Text, p.Paint = f.text, f.paint
		} else {
			content, err := cs.page(ctx, n)
			if err != nil {
				return nil, err
			}
			p.Text, p.Paint = scanContent(content)
			if o.Content {
				p.Content = content
			}
			scanned[key] = facts{p.Text, p.Paint}
		}
		// Text and vector paint drawn inside form XObjects (stamps, N-up, templates) count too.
		t, paint, err := formFacts(ctx, pctx, n, cs, func(obj int, scan func() (bool, int)) (bool, int) {
			if f, ok := forms[obj]; ok {
				return f.text, f.paint
			}
			t, p := scan()
			forms[obj] = facts{t, p}
			return t, p
		})
		if err != nil {
			return nil, err
		}
		if t || paint > 0 {
			p.Text = p.Text || t
			p.Paint += paint
		}
		// Stubs only: the images are decoded below one at a time, each object once.
		imgs, err := pdfcpu.ExtractPageImages(ctx, pctx, n, true)
		if err != nil {
			// An image pdfcpu refuses (damaged) is still on the page: it counts, undecoded, so the
			// page is never taken for blank.
			p.ImageCount = max(1, len(pdfcpu.ImageObjNrs(pctx, n)))
		} else {
			p.ImageCount = len(imgs)
			if o.Images || ink {
				for _, k := range slices.Sorted(maps.Keys(imgs)) {
					d := decoder.image(ctx, n, k, imgs[k].Thumb)
					if !d.ok {
						continue
					}
					if ink {
						p.Inks = append(p.Inks, d.ink)
					}
					if o.Images && d.img != nil {
						p.Images = append(p.Images, d.img)
					}
				}
			}
		}
		out = append(out, p)
	}
	return out, nil
}

// decoded is what Pages read of one image object: its ink ratio and, when kept, the image; ok
// is false when it was not decoded.
type decoded struct {
	img image.Image
	ink float64
	ok  bool
}

// pageImages decodes the images of one Pages call, each object once (an image drawn on every
// page is read once), within the call's budget.
type pageImages struct {
	pctx      *model.Context
	ink, keep bool
	budget    imageBudget
	seen      map[int]decoded
	// kept counts the decoded bytes handed back (maxKeptImages).
	kept int64
}

func (pi *pageImages) image(ctx context.Context, page, objNr int, thumb bool) decoded {
	if d, ok := pi.seen[objNr]; ok {
		return d
	}
	var sd *types.StreamDict
	if thumb {
		if ref, ok := pi.pctx.PageThumbs[page]; ok {
			sd, _, _ = pi.pctx.DereferenceStreamDict(ref)
		}
	} else if obj := pi.pctx.Optimize.ImageObjects[objNr]; obj != nil {
		sd = obj.ImageDict
	}
	var d decoded
	if sd != nil && !pi.ink {
		// Only kept: an image past maxKeptImages (a byte a pixel at least) is not decoded.
		xt := pi.pctx.XRefTable
		if pi.kept+int64(dictInt(xt, sd, "Width"))*int64(dictInt(xt, sd, "Height")) > maxKeptImages {
			sd = nil
		}
	}
	if sd != nil {
		if img := decodeXObject(ctx, pi.pctx, *sd, objNr, thumb, pi.budget); img != nil {
			d.ok = true
			if pi.ink {
				d.ink = InkRatio(img)
			}
			if size := imageSize(img); pi.keep && pi.kept+size <= maxKeptImages {
				d.img, pi.kept = img, pi.kept+size
			}
		}
	}
	pi.seen[objNr] = d
	return d
}

// imageSize is the bytes of a decoded image's pixels.
func imageSize(img image.Image) int64 {
	b := img.Bounds()
	px := int64(b.Dx()) * int64(b.Dy())
	switch v := img.(type) {
	case *image.Gray, *image.Paletted:
		return px
	case *image.YCbCr:
		return int64(len(v.Y) + len(v.Cb) + len(v.Cr))
	case *image.Gray16:
		return 2 * px
	case *image.RGBA64, *image.NRGBA64:
		return 8 * px
	}
	return 4 * px
}

// maxImageSide bounds either side of a decoded image: wider rows only make buffers per column
// (JPEG cannot exceed it).
const maxImageSide = 65535

// imageBudget is what one decoded image may cost.
type imageBudget struct {
	pixels int
	bytes  int64
	// plain: only 8-bit gray, RGB and palette images are worth decoding (re-encoding as JPEG), so
	// 16-bit and CMYK ones are refused before their decoder runs.
	plain bool
	// total, when set, is charged every decode before it runs (see decodeBudget).
	total *decodeBudget
}

// decodeImage decodes a JPEG or PNG within the budget; nil when it is not one or above it. The
// budget is in the bytes the decoder holds (see imageBytes), as a pixel count alone lets a
// 16-bit or progressive image take several times its pixels.
func decodeImage(r io.Reader, fileType string, b imageBudget) image.Image {
	if r == nil {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(r, MaxBytes))
	if err != nil {
		return nil
	}
	var cfg image.Config
	var decode func(io.Reader) (image.Image, error)
	switch fileType {
	case "jpg", "jpeg":
		fileType = "jpg"
		cfg, err = jpeg.DecodeConfig(bytes.NewReader(data))
		decode = jpeg.Decode
	case "png":
		cfg, err = png.DecodeConfig(bytes.NewReader(data))
		decode = png.Decode
	default:
		return nil
	}
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || max(cfg.Width, cfg.Height) > maxImageSide ||
		cfg.Width*cfg.Height > b.pixels {
		return nil
	}
	if b.plain && !plainModel(cfg.ColorModel) {
		return nil
	}
	// The budget is charged the decoder's bytes, or a JPEG's scan work when it costs more time
	// than its bytes do (many scans of a small image).
	est, work := imageCost(data, fileType, cfg)
	if est < 0 || est > b.bytes || !b.total.take(max(est, jpegWorkBytes*work)) {
		return nil
	}
	img, err := decode(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	return img
}

// DecodeImage decodes a JPEG or PNG (told by its first bytes) of at most maxPixels, whose decoder
// holds at most maxBytes (see imageBytes) and, for a JPEG, whose scans are cheap to walk (see
// maxJPEGScans); nil when it is neither, damaged or above them.
func DecodeImage(data []byte, maxPixels int, maxBytes int64) image.Image {
	kind := ""
	switch {
	case bytes.HasPrefix(data, []byte("\xff\xd8")):
		kind = "jpg"
	case bytes.HasPrefix(data, []byte("\x89PNG")):
		kind = "png"
	default:
		return nil
	}
	return decodeImage(bytes.NewReader(data), kind, imageBudget{pixels: maxPixels, bytes: maxBytes})
}

// plainModel: an 8-bit gray, RGB or palette colour model.
func plainModel(m color.Model) bool {
	if _, ok := m.(color.Palette); ok {
		return true
	}
	switch m {
	case color.GrayModel, color.YCbCrModel, color.RGBAModel, color.NRGBAModel:
		return true
	}
	return false
}

// imageBytes estimates the bytes the standard decoder holds for an image: its pixels at their
// decoded size, and for a progressive JPEG its coefficients too (256 bytes per 8x8 block of each
// component, so 4:4:4 takes 15 bytes a pixel). -1 when the colour model is unknown or a JPEG's
// scans would take too long (see maxJPEGScans).
func imageBytes(data []byte, fileType string, cfg image.Config) int64 {
	est, _ := imageCost(data, fileType, cfg)
	return est
}

// imageCost is imageBytes and, for a JPEG, the work of its scans (see maxJPEGScanWork).
func imageCost(data []byte, fileType string, cfg image.Config) (est, work int64) {
	px := int64(cfg.Width) * int64(cfg.Height)
	if fileType != "jpg" {
		if _, ok := cfg.ColorModel.(color.Palette); ok {
			return px, 0
		}
		switch cfg.ColorModel {
		case color.GrayModel:
			return px, 0
		case color.Gray16Model:
			return 2 * px, 0
		case color.RGBAModel, color.NRGBAModel:
			return 4 * px, 0
		case color.RGBA64Model, color.NRGBA64Model:
			return 8 * px, 0
		}
		return -1, 0
	}
	j := jpegFrame(data)
	progressive, planes := j.progressive, j.planes
	if planes <= 0 || !j.cheap() {
		return -1, 0
	}
	// planes is in quarter pixels: the share of a full-size plane summed over the components.
	est = px * int64(planes) / 4
	if cfg.ColorModel == color.CMYKModel {
		est += 4 * px // converted from the decoded planes into image.CMYK
	}
	if progressive {
		est += px * int64(planes) // 4 bytes a pixel of each plane
	}
	return est, j.work
}

// Bounds on the scans of a JPEG. The standard decoder walks every block of a component in every
// scan, and a progressive scan can skip them all with a few bytes of end-of-band runs, so a small
// file of many scans costs seconds per 100 KB. The work of a scan is its blocks weighted by what
// the decoder spends on each (in units of about 20 ns): 1 for a DC scan or a first AC scan, 5 for
// an AC refinement scan (it reads the coefficients already set), 10 for a baseline or sequential
// scan (each block decoded in full and transformed). Encoders write one scan per component
// (sequential) or about 10 (progressive; mozjpeg up to about 20): a 20-MP progressive photo (the
// largest the byte budget lets through) is about 6 million units, a 40-MP baseline one 9.
const (
	maxJPEGScans = 64
	// maxJPEGScanWork bounds a progressive JPEG's work (about 0.4 s). A sequential one reads
	// each component in one scan, so its work is bounded by its pixels; a component in a second
	// scan is refused.
	maxJPEGScanWork = 20_000_000
	// jpegWorkBytes converts work into the decoded bytes charged to a decodeBudget: its 256 MB
	// then stand for about 1.3 s of scans.
	jpegWorkBytes = 4
)

// Weights of a block in a scan, by its kind (see maxJPEGScanWork).
const (
	firstScanWork      = 1
	refineScanWork     = 5
	sequentialScanWork = 10
)

// jpegInfo is what jpegFrame reads of a JPEG's structure.
type jpegInfo struct {
	progressive bool
	// planes is the size of the component planes summed, in quarter pixels (4:2:0 YCbCr is
	// 4+1+1 = 6, 4:4:4 is 12, gray 4); 0 when there is no frame the decoder reads.
	planes int
	// scans counts the scans before the end of the image, blocks the 8x8 blocks they walk and
	// work those blocks weighted by the kind of scan.
	scans  int
	blocks int64
	work   int64
	// rescanned: a sequential JPEG reads a component in more than one scan.
	rescanned bool
}

// cheap: the scans are within maxJPEGScans, a progressive JPEG's work within maxJPEGScanWork, and
// a sequential JPEG reads each component once (its work is then bounded by its pixels).
func (j jpegInfo) cheap() bool {
	return j.scans <= maxJPEGScans && !j.rescanned && (!j.progressive || j.work <= maxJPEGScanWork)
}

// jpegFrame walks a JPEG's marker segments, skipping the entropy-coded data of each scan: the
// frame header and the scans the decoder would run. planes is 0 when there is no frame before
// the first scan.
func jpegFrame(data []byte) (info jpegInfo) {
	type comp struct {
		id, h, v int
		scanned  bool
	}
	var comps []comp
	var mcusX, mcusY int64
	i := 2
	for i+2 <= len(data) {
		if data[i] != 0xff {
			// Extraneous bytes, which the decoder skips to the next marker as libjpeg does.
			k := bytes.IndexByte(data[i:], 0xff)
			if k < 0 {
				return info
			}
			i += k
			continue
		}
		marker := data[i+1]
		if marker == 0xff {
			i++ // fill byte
			continue
		}
		if marker == 0xd9 { // end of image: the decoder stops here
			return info
		}
		if marker == 0xd8 || (marker >= 0xd0 && marker <= 0xd7) || marker == 0x01 {
			i += 2
			continue
		}
		if i+4 > len(data) {
			return info
		}
		n := int(data[i+2])<<8 | int(data[i+3])
		if n < 2 || i+2+n > len(data) {
			return info // truncated: the decoder fails here
		}
		seg := data[i+4 : i+2+n]
		i += 2 + n
		switch marker {
		case 0xc0, 0xc1, 0xc2:
			if comps != nil {
				continue // the decoder refuses a second frame
			}
			if len(seg) < 6 {
				return jpegInfo{}
			}
			height, width := int(seg[1])<<8|int(seg[2]), int(seg[3])<<8|int(seg[4])
			nc := int(seg[5])
			if nc == 0 || len(seg) < 6+3*nc {
				return jpegInfo{}
			}
			hmax, vmax := 1, 1
			for c := range nc {
				f := seg[6+3*c+1]
				h, v := max(1, int(f>>4)), max(1, int(f&15))
				comps = append(comps, comp{id: int(seg[6+3*c]), h: h, v: v})
				hmax, vmax = max(hmax, h), max(vmax, v)
			}
			for _, c := range comps {
				// Rounded up to a quarter, as the decoder rounds planes up to whole blocks.
				info.planes += (4*c.h*c.v + hmax*vmax - 1) / (hmax * vmax)
			}
			info.progressive = marker == 0xc2
			mcusX = int64((width + 8*hmax - 1) / (8 * hmax))
			mcusY = int64((height + 8*vmax - 1) / (8 * vmax))
		case 0xda:
			if comps == nil {
				return jpegInfo{} // a scan before any frame
			}
			info.scans++
			if len(seg) >= 1 {
				ns := int(seg[0])
				weight := int64(sequentialScanWork)
				if info.progressive {
					// Spectral selection start and successive approximation high bit follow
					// the components; a scan of AC coefficients that refines is the costly one.
					weight = firstScanWork
					if p := 1 + 2*ns; p+2 < len(seg) && seg[p] > 0 && seg[p+2]>>4 > 0 {
						weight = refineScanWork
					}
				}
				for k := 0; k < ns && 1+2*k < len(seg); k++ {
					for ci := range comps {
						c := &comps[ci]
						if c.id != int(seg[1+2*k]) {
							continue
						}
						if c.scanned && !info.progressive {
							info.rescanned = true
						}
						c.scanned = true
						// The decoder walks whole MCUs, each of h*v blocks of the component.
						b := mcusX * mcusY * int64(c.h*c.v)
						info.blocks += b
						info.work += b * weight
					}
				}
			}
			if !info.cheap() {
				return info
			}
			// The entropy-coded data runs to the next marker that is not a stuffed 0xff00 or a
			// restart marker.
			for i < len(data) {
				k := bytes.IndexByte(data[i:], 0xff)
				if k < 0 || i+k+1 >= len(data) {
					return info
				}
				i += k
				m := data[i+1]
				if m == 0x00 || (m >= 0xd0 && m <= 0xd7) {
					i += 2
					continue
				}
				if m == 0xff {
					i++
					continue
				}
				break
			}
		}
	}
	return info
}

// paintOps are the path painting operators that leave marks.
var paintOps = map[string]bool{"f": true, "F": true, "f*": true, "S": true, "s": true, "B": true, "B*": true,
	"b": true, "b*": true}

// scanContent tells whether a content stream shows text and counts its paint operators. Strings
// are skipped so their bytes are never taken for operators.
func scanContent(c []byte) (text bool, paint int) {
	i := 0
	for i < len(c) {
		switch ch := c[i]; {
		case ch == '(':
			// Literal string with nesting and escapes.
			depth := 0
			for i < len(c) {
				switch c[i] {
				case '\\':
					i++
				case '(':
					depth++
				case ')':
					depth--
				}
				i++
				if depth == 0 {
					break
				}
			}
		case ch == '<' && i+1 < len(c) && c[i+1] != '<':
			for i < len(c) && c[i] != '>' {
				i++
			}
			i++
		case ch == '%':
			for i < len(c) && c[i] != '\n' && c[i] != '\r' {
				i++
			}
		case isSpace(ch) || ch == '[' || ch == ']' || ch == '/' || ch == '<' || ch == '>' || ch == '{' || ch == '}':
			if ch == '/' {
				// A name: skip it whole.
				i++
				for i < len(c) && !isSpace(c[i]) && !isDelim(c[i]) {
					i++
				}
				continue
			}
			i++
		default:
			j := i
			for j < len(c) && !isSpace(c[j]) && !isDelim(c[j]) {
				j++
			}
			tok := string(c[i:j])
			switch {
			case tok == "Tj" || tok == "TJ" || tok == "'" || tok == "\"":
				text = true
			case paintOps[tok]:
				paint++
			}
			if j == i {
				j++
			}
			i = j
		}
	}
	return text, paint
}

func isSpace(c byte) bool {
	return c == ' ' || c == '\n' || c == '\r' || c == '\t' || c == '\f' || c == 0
}

func isDelim(c byte) bool {
	return c == '(' || c == ')' || c == '<' || c == '>' || c == '[' || c == ']' || c == '{' || c == '}' || c == '/' || c == '%'
}

// Blank reports whether a page carries nothing: no text, no vector paint, and only images that
// are (near) white paper — the empty back of a duplex scan.
func Blank(p Page) bool {
	if p.Text || p.Paint > 0 {
		return false
	}
	if p.ImageCount == 0 {
		return true
	}
	if len(p.Inks) > 0 || len(p.Images) == 0 {
		if len(p.Inks) < p.ImageCount {
			// An image we could not look at (CCITT, JPEG 2000): not provably blank.
			return false
		}
		for _, r := range p.Inks {
			if r >= blankInk {
				return false
			}
		}
		return true
	}
	if len(p.Images) < p.ImageCount {
		return false
	}
	for _, img := range p.Images {
		if InkRatio(img) >= blankInk {
			return false
		}
	}
	return true
}

// Bounds of the form XObject walk: nesting depth, forms read per page, bytes per form.
const (
	maxFormDepth = 4
	maxForms     = 64
)

// formFacts tells whether the form XObjects in a page's resources (nested ones included) show
// text or vector paint. A form in the resources but never drawn counts as well: the walk errs on
// "not blank", which only keeps a page that could have been dropped. memo scans each form object
// once per document (its scan only, not the forms it nests, which the walk visits itself).
func formFacts(ctx context.Context, pctx *model.Context, n int, cs *contents,
	memo func(obj int, scan func() (bool, int)) (bool, int)) (text bool, paint int, err error) {
	pd, _, inh, perr := pctx.PageDict(ctx, n, false)
	if perr != nil || pd == nil {
		return false, 0, nil
	}
	res, _ := pctx.DereferenceDict(pd["Resources"])
	if res == nil && inh != nil {
		res = inh.Resources
	}
	seen := map[int]bool{}
	var walk func(res types.Dict, depth int)
	walk = func(res types.Dict, depth int) {
		if res == nil || depth > maxFormDepth || err != nil {
			return
		}
		xobjs, _ := pctx.DereferenceDict(res["XObject"])
		for _, o := range xobjs {
			ref, ok := o.(types.IndirectRef)
			if !ok || seen[ref.ObjectNumber.Value()] || len(seen) >= maxForms || err != nil {
				continue
			}
			seen[ref.ObjectNumber.Value()] = true
			sd, _, derr := pctx.DereferenceStreamDict(ref)
			if derr != nil || sd == nil {
				continue
			}
			if st := sd.Dict.Subtype(); st == nil || *st != "Form" {
				continue
			}
			t, p := memo(ref.ObjectNumber.Value(), func() (bool, int) {
				c, ok, cerr := cs.stream(ref)
				if cerr != nil {
					err = cerr
					return false, 0
				}
				if !ok {
					return false, 1 // unreadable or huge: not provably empty
				}
				return scanContent(c)
			})
			text = text || t
			paint += p
			sub, _ := pctx.DereferenceDict(sd.Dict["Resources"])
			walk(sub, depth+1)
		}
	}
	walk(res, 0)
	return text, paint, err
}

// blankInk is the share of inked cells below which a page counts as blank. A single line of
// text inks about 0.5 % of the cells; scanner dust and specks are averaged away by the cells.
const blankInk = 0.002

// maxInkCells bounds the cells InkRatio averages an image into.
const maxInkCells = 80_000

// InkRatio is the share of a page image that carries ink: the image is averaged into cells of
// about 1/200 of its width (text lines stay visible, specks vanish; larger for a tall image, so
// there are at most about maxInkCells), the margins (scanner edge shadows) are left out, and a
// cell is inked when clearly darker than the paper.
func InkRatio(img image.Image) float64 {
	r := img.Bounds()
	w, h := r.Dx(), r.Dy()
	if w == 0 || h == 0 {
		return 0
	}
	cell := max(1, w/200, int(math.Sqrt(float64(w)*float64(h)/maxInkCells)))
	cw, ch := w/cell, h/cell
	if cw < 4 || ch < 4 {
		return 0
	}
	// Sums of luminance in thousandths of a level (0..255000 a pixel).
	sums := make([]uint64, cw*ch)
	var lum func(x, y int) uint64
	switch v := img.(type) {
	case *image.RGBA:
		lum = func(x, y int) uint64 {
			o := v.PixOffset(x, y)
			return 299*uint64(v.Pix[o]) + 587*uint64(v.Pix[o+1]) + 114*uint64(v.Pix[o+2])
		}
	case *image.NRGBA:
		lum = func(x, y int) uint64 {
			o := v.PixOffset(x, y)
			a := uint64(v.Pix[o+3])
			return (299*uint64(v.Pix[o]) + 587*uint64(v.Pix[o+1]) + 114*uint64(v.Pix[o+2])) * a / 255
		}
	default:
		lum = func(x, y int) uint64 {
			cr, cg, cb, _ := img.At(x, y).RGBA()
			return (299*uint64(cr) + 587*uint64(cg) + 114*uint64(cb)) / 257
		}
	}
	// One row of 8-bit luminance at a time: gray and JPEG images straight from their planes.
	var line func(y int) []byte
	switch v := img.(type) {
	case *image.Gray:
		line = func(y int) []byte { o := v.PixOffset(r.Min.X, r.Min.Y+y); return v.Pix[o : o+w] }
	case *image.YCbCr:
		line = func(y int) []byte { o := v.YOffset(r.Min.X, r.Min.Y+y); return v.Y[o : o+w] }
	}
	for y := range ch * cell {
		row := sums[(y/cell)*cw:]
		if line != nil {
			px := line(y)
			for cx := range cw {
				var sum uint64
				for _, l := range px[cx*cell : (cx+1)*cell] {
					sum += uint64(l)
				}
				row[cx] += 1000 * sum
			}
			continue
		}
		for x := range cw * cell {
			row[x/cell] += lum(r.Min.X+x, r.Min.Y+y)
		}
	}
	n := float64(cell*cell) * 1000
	mx, my := cw*4/100, ch*4/100
	inner := make([]float64, 0, (cw-2*mx)*(ch-2*my))
	for y := my; y < ch-my; y++ {
		for x := mx; x < cw-mx; x++ {
			inner = append(inner, float64(sums[y*cw+x])/n)
		}
	}
	if len(inner) == 0 {
		return 0
	}
	slices.Sort(inner)
	paper := inner[len(inner)*9/10]
	if paper < 60 {
		// A dark image (a photo, a black page): not paper.
		return 1
	}
	// Sorted: the inked cells are those before the first one at paper*0.8.
	inked, _ := slices.BinarySearch(inner, paper*0.8)
	return float64(inked) / float64(len(inner))
}
