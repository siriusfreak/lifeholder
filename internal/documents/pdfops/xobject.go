package pdfops

import (
	"bytes"
	"compress/zlib"
	"context"
	"image"
	"io"

	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/types"
)

// dictInt reads an integer entry of a stream dictionary (0 when missing or not one).
func dictInt(xt *model.XRefTable, sd *types.StreamDict, k string) int {
	o, ok := sd.Find(k)
	if !ok {
		return 0
	}
	o, _ = xt.Dereference(o)
	i, _ := o.(types.Integer)
	return i.Value()
}

// plainComponents is 1 for a DeviceGray image, 3 for DeviceRGB (an ICC profile of 1 or 3
// components counts as the device space), 0 for any other colour space.
func plainComponents(xt *model.XRefTable, sd *types.StreamDict) int {
	cs, ok := sd.Find("ColorSpace")
	if !ok {
		return 0
	}
	cs, _ = xt.Dereference(cs)
	switch v := cs.(type) {
	case types.Name:
		switch v {
		case "DeviceGray":
			return 1
		case "DeviceRGB":
			return 3
		}
	case types.Array:
		if len(v) != 2 {
			return 0
		}
		if n, ok := v[0].(types.Name); !ok || n != "ICCBased" {
			return 0
		}
		o, _ := xt.Dereference(v[1])
		icc, ok := o.(types.StreamDict)
		if !ok {
			return 0
		}
		nv, _ := icc.Find("N")
		nv, _ = xt.Dereference(nv)
		if n, ok := nv.(types.Integer); ok && (n.Value() == 1 || n.Value() == 3) {
			return n.Value()
		}
	}
	return 0
}

// masked: the image has a mask, a decode array or is a stencil mask itself.
func masked(sd *types.StreamDict) bool {
	for _, k := range []string{"SMask", "Mask", "ImageMask", "SMaskInData", "Decode"} {
		if _, ok := sd.Find(k); ok {
			return true
		}
	}
	return false
}

// decodeXObject decodes one image XObject within b, charging b.total its decoded size before
// the work; nil when it cannot be read, is above the bounds or the budget is spent. sd is the
// caller's copy, so the decoded samples are not kept on the document's shared object. A plain
// 8-bit gray or RGB image stored raw or with Flate is built from its samples (and, unless b is
// plain, a bilevel or inverted one and a stencil mask); a JPEG is decoded from its bytes;
// anything else, to maxRenderedPixels, goes through pdfcpu's rendering as PNG.
func decodeXObject(ctx context.Context, pctx *model.Context, sd types.StreamDict, objNr int, thumb bool, b imageBudget) image.Image {
	xt := pctx.XRefTable
	w, h := dictInt(xt, &sd, "Width"), dictInt(xt, &sd, "Height")
	if w <= 0 || h <= 0 || max(w, h) > maxImageSide || w*h > b.pixels {
		return nil
	}
	px := int64(w) * int64(h)
	if isDCT(&sd) {
		return decodeImage(bytes.NewReader(sd.Raw), "jpg", b)
	}
	var filters []string
	for _, f := range sd.FilterPipeline {
		filters = append(filters, f.Name)
	}
	if len(filters) > 0 {
		switch filters[len(filters)-1] {
		case "JPXDecode", "JBIG2Decode", "DCTDecode":
			return nil // not decoded here (a JPEG behind another filter is rare)
		}
	}
	comps, bpc := plainComponents(xt, &sd), dictInt(xt, &sd, "BitsPerComponent")
	flate := len(filters) == 0 || len(filters) == 1 && filters[0] == "FlateDecode"
	if b.plain {
		// Re-encoded as it is: only plain 8-bit samples without a decode array.
		if comps > 0 && bpc == 8 && !masked(&sd) && flate {
			return samplesImage(&sd, w, h, comps, 8, false, b)
		}
		return nil
	}
	// Read for its looks (ink, a QR code): a stencil mask, a 1-, 2- or 4-bit gray image and an
	// inverted one are built from their samples too, as pdfcpu renders them at about 9 bytes a
	// pixel.
	if flagged(xt, &sd, "ImageMask") {
		comps, bpc = 1, 1 // painted where 0, as gray 0 is black
	}
	if invert, ok := decodeArray(xt, &sd, comps); ok && comps > 0 && flate && !softMasked(&sd) &&
		(bpc == 8 || comps == 1 && (bpc == 1 || bpc == 2 || bpc == 4)) {
		return samplesImage(&sd, w, h, comps, bpc, invert, b)
	}
	// pdfcpu decodes the samples, renders them into an NRGBA image and encodes that as PNG, which
	// decodeImage decodes again (charged there): about comps*bpc/8 + 8 bytes a pixel besides.
	if px > maxRenderedPixels {
		return nil
	}
	comps = 4
	if n, err := pdfcpu.ColorSpaceComponents(xt, &sd); err == nil && n > 0 {
		comps = n
	}
	cost := px*int64(comps)*int64(min(max(bpc, 1), 16))/8 + 8*px
	if cost > b.bytes || !b.total.take(cost) {
		return nil
	}
	img, err := pdfcpu.ExtractImage(ctx, pctx, &sd, thumb, "", objNr, false)
	if err != nil || img == nil {
		return nil
	}
	return decodeImage(img.Reader, img.FileType, b)
}

// maxRenderedPixels bounds an image decoded through pdfcpu's rendering (masked, indexed, CMYK):
// an A4 page at 300 dpi is 8.7 million, and blank detection and QR codes need no more.
const maxRenderedPixels = 12_000_000

// samplesImage builds an image from its raw or Flate samples (see plainSamples), charging b its
// size first; nil when the samples are more than a decoded stream may be (maxDecodeBytes).
func samplesImage(sd *types.StreamDict, w, h, comps, bpc int, invert bool, b imageBudget) image.Image {
	px := int64(w) * int64(h)
	if int64(h)*int64((w*comps*bpc+7)/8) > maxDecodeBytes {
		return nil
	}
	cost := px * int64(comps)
	if comps == 3 {
		cost = 4 * px // the RGBA image built from the samples
	}
	if cost > b.bytes || !b.total.take(cost) {
		return nil
	}
	return plainSamples(sd, w, h, comps, bpc, invert)
}

// flagged: a boolean entry of a stream dictionary is true.
func flagged(xt *model.XRefTable, sd *types.StreamDict, k string) bool {
	o, ok := sd.Find(k)
	if !ok {
		return false
	}
	o, _ = xt.Dereference(o)
	v, _ := o.(types.Boolean)
	return v.Value()
}

// softMasked: the image is drawn through a mask (or carries one).
func softMasked(sd *types.StreamDict) bool {
	for _, k := range []string{"SMask", "Mask", "SMaskInData"} {
		if _, ok := sd.Find(k); ok {
			return true
		}
	}
	return false
}

// decodeArray reads an image's /Decode array: ok when there is none or it maps every component
// straight ([0 1 ...]) or inverted ([1 0 ...], invert), as scanners write it for bilevel pages.
func decodeArray(xt *model.XRefTable, sd *types.StreamDict, comps int) (invert, ok bool) {
	o, found := sd.Find("Decode")
	if !found {
		return false, true
	}
	o, _ = xt.Dereference(o)
	arr, isArr := o.(types.Array)
	if !isArr || comps <= 0 || len(arr) != 2*comps {
		return false, false
	}
	num := func(o types.Object) (float64, bool) {
		o, _ = xt.Dereference(o)
		switch v := o.(type) {
		case types.Integer:
			return float64(v.Value()), true
		case types.Float:
			return v.Value(), true
		}
		return 0, false
	}
	for c := range comps {
		lo, ok1 := num(arr[2*c])
		hi, ok2 := num(arr[2*c+1])
		inv := lo == 1 && hi == 0
		if !ok1 || !ok2 || !inv && (lo != 0 || hi != 1) || c > 0 && inv != invert {
			return false, false
		}
		invert = inv
	}
	return invert, true
}

// plainSamples decodes a gray or RGB image's stream into an image, row by row: only the image is
// held, not its samples besides it. Gray may have 1, 2, 4 or 8 bits a sample, RGB 8; invert
// applies a /Decode of [1 0].
func plainSamples(sd *types.StreamDict, w, h, comps, bpc int, invert bool) image.Image {
	rows, ok := sampleRows(sd, (w*comps*bpc+7)/8, comps, bpc)
	if !ok {
		return nil
	}
	var flip byte
	if invert {
		flip = 0xff
	}
	rect := image.Rect(0, 0, w, h)
	if comps == 1 {
		img := image.NewGray(rect)
		var packed []byte
		if bpc < 8 {
			packed = make([]byte, (w*bpc+7)/8)
		}
		top := byte(1<<bpc - 1)
		for y := range h {
			dst := img.Pix[y*img.Stride : y*img.Stride+w]
			if bpc == 8 {
				if !rows(dst) {
					return nil
				}
				if invert {
					for i := range dst {
						dst[i] ^= flip
					}
				}
				continue
			}
			if !rows(packed) {
				return nil
			}
			perByte := 8 / bpc
			for x := range dst {
				s := packed[x/perByte] >> (8 - bpc*(x%perByte+1)) & top
				dst[x] = byte(int(s)*255/int(top)) ^ flip
			}
		}
		return img
	}
	img := image.NewRGBA(rect)
	row := make([]byte, w*3)
	for y := range h {
		if !rows(row) {
			return nil
		}
		dst := img.Pix[y*img.Stride:]
		for i, j := 0, 0; i < len(row); i, j = i+3, j+4 {
			dst[j], dst[j+1], dst[j+2], dst[j+3] = row[i]^flip, row[i+1]^flip, row[i+2]^flip, 255
		}
	}
	return img
}

// sampleRows reads an unfiltered or Flate image stream of comps samples of bpc bits a pixel as
// rows of n bytes: next fills the next row, false at the end of the data. A PNG predictor is
// undone row by row; a stream zlib cannot read (or a TIFF predictor) is decoded whole by pdfcpu.
func sampleRows(sd *types.StreamDict, n, comps, bpc int) (next func([]byte) bool, ok bool) {
	if len(sd.FilterPipeline) == 0 {
		r := bytes.NewReader(sd.Raw)
		return func(row []byte) bool { _, err := io.ReadFull(r, row); return err == nil }, true
	}
	predictor, colors, columns, pbpc := 1, 1, 1, 8
	if p := sd.FilterPipeline[0].DecodeParms; p != nil {
		get := func(k string, v *int) {
			if i, ok := p[k].(types.Integer); ok {
				*v = i.Value()
			}
		}
		get("Predictor", &predictor)
		get("Colors", &colors)
		get("Columns", &columns)
		get("BitsPerComponent", &pbpc)
	}
	png := predictor >= 10 && predictor <= 15 && pbpc == bpc && colors == comps && columns > 0 &&
		(colors*columns*pbpc+7)/8 == n
	zr, err := zlib.NewReader(bytes.NewReader(sd.Raw))
	if err != nil || (predictor > 1 && !png) {
		if err := sd.DecodeWithLimit(maxDecodeBytes); err != nil {
			return nil, false
		}
		r := bytes.NewReader(sd.Content)
		sd.Content = nil
		return func(row []byte) bool { _, err := io.ReadFull(r, row); return err == nil }, true
	}
	if !png {
		return func(row []byte) bool { _, err := io.ReadFull(zr, row); return err == nil }, true
	}
	// PNG predictors: each row starts with its filter type; bpp is the bytes of one pixel (at least
	// one).
	bpp := max(1, colors*pbpc/8)
	cur, prev := make([]byte, n+1), make([]byte, n+1)
	return func(row []byte) bool {
		cur, prev = prev, cur
		if _, err := io.ReadFull(zr, cur); err != nil {
			return false
		}
		unfilter(cur[0], cur[1:], prev[1:], bpp)
		copy(row, cur[1:])
		return true
	}, true
}

// unfilter undoes one PNG row filter (0 none, 1 sub, 2 up, 3 average, 4 Paeth) in place.
func unfilter(ft byte, cur, prev []byte, bpp int) {
	switch ft {
	case 1:
		for i := bpp; i < len(cur); i++ {
			cur[i] += cur[i-bpp]
		}
	case 2:
		for i := range cur {
			cur[i] += prev[i]
		}
	case 3:
		for i := range cur {
			var left int
			if i >= bpp {
				left = int(cur[i-bpp])
			}
			cur[i] += byte((left + int(prev[i])) / 2)
		}
	case 4:
		for i := range cur {
			var a, c int
			if i >= bpp {
				a, c = int(cur[i-bpp]), int(prev[i-bpp])
			}
			b := int(prev[i])
			p := a + b - c
			pa, pb, pc := abs(p-a), abs(p-b), abs(p-c)
			switch {
			case pa <= pb && pa <= pc:
				cur[i] += byte(a)
			case pb <= pc:
				cur[i] += byte(b)
			default:
				cur[i] += byte(c)
			}
		}
	}
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
