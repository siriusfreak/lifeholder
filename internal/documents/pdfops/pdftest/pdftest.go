// Package pdftest makes small PDFs for tests: scanned pages (letters, blank backs, pages with a
// QR code), stacks of them, and encrypted copies.
package pdftest

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"io"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/types"

	"github.com/siriusfreak/lifeholder/internal/documents/pdfops"
)

// Page sizes of the synthetic scans (A4 at 60 dpi keeps the fixtures small).
const (
	W = 496
	H = 702
)

func paper(seed uint64) *image.Gray {
	img := image.NewGray(image.Rect(0, 0, W, H))
	r := rand.New(rand.NewPCG(seed, 99))
	for i := range img.Pix {
		img.Pix[i] = uint8(238 + r.IntN(12))
		// Scanner specks.
		if r.Float64() < 0.0004 {
			img.Pix[i] = 40
		}
	}
	// The scanner's edge shadow.
	for y := range H {
		for x := range 4 {
			img.Pix[y*W+x] = 90
		}
	}
	return img
}

// Letter is a page with a letterhead and text lines; lines varies the content.
func Letter(seed uint64, lines int) *image.Gray {
	img := paper(seed)
	ink := color.Gray{Y: 30}
	draw.Draw(img, image.Rect(40, 30, 200, 60), image.NewUniform(ink), image.Point{}, draw.Src)
	for i := range lines {
		y := 120 + i*18
		if y > H-60 {
			break
		}
		for x := 40; x < W-60; x++ {
			if (x/5+i)%4 != 0 {
				for dy := range 7 {
					img.SetGray(x, y+dy, ink)
				}
			}
		}
	}
	return img
}

// Blank is an empty duplex back.
func Blank(seed uint64) *image.Gray { return paper(seed) }

// WithImage pastes img onto page at (x, y).
func WithImage(page *image.Gray, img image.Image, x, y int) *image.Gray {
	draw.Draw(page, img.Bounds().Add(image.Pt(x, y)), img, img.Bounds().Min, draw.Src)
	return page
}

// JPEG encodes an image.
func JPEG(t testing.TB, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// Scan makes a PDF with one scanned page per image, as a sheet feeder does.
func Scan(t testing.TB, pages ...image.Image) []byte {
	t.Helper()
	ctx := context.Background()
	var parts [][]byte
	for _, p := range pages {
		pdf, err := pdfops.ImageToPDF(ctx, JPEG(t, p))
		if err != nil {
			t.Fatal(err)
		}
		parts = append(parts, pdf)
	}
	if len(parts) == 1 {
		return parts[0]
	}
	out, err := pdfops.Merge(ctx, parts...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// Encrypt locks a PDF with a user password (AES-256).
func Encrypt(t testing.TB, pdf []byte, password string) []byte {
	t.Helper()
	conf := model.NewAESConfiguration(password, password+"-owner", 256)
	var buf bytes.Buffer
	if err := api.Encrypt(context.Background(), bytes.NewReader(pdf), &buf, conf); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// A5 is the size of a half-sheet scan in points (portrait), for mixed A4/A5 stacks.
var A5 = [2]float64{419.53, 595.28}

// ScanSized makes a one-page-per-image PDF like Scan, with each page of the given size in points
// (sizes[i] for pages[i]; a missing or zero entry is A4).
func ScanSized(t testing.TB, sizes [][2]float64, pages ...image.Image) []byte {
	t.Helper()
	ctx := context.Background()
	var parts [][]byte
	for i, p := range pages {
		imp := pdfcpu.DefaultImportConfig()
		imp.Pos, imp.Scale = types.Center, 0.97
		if i < len(sizes) && sizes[i][0] > 0 {
			imp.PageDim = &types.Dim{Width: sizes[i][0], Height: sizes[i][1]}
			imp.PageSize, imp.UserDim = "", true
		}
		var buf bytes.Buffer
		if err := api.ImportImages(ctx, nil, &buf, []io.Reader{bytes.NewReader(JPEG(t, p))}, imp, model.NewDefaultConfiguration()); err != nil {
			t.Fatal(err)
		}
		parts = append(parts, buf.Bytes())
	}
	if len(parts) == 1 {
		return parts[0]
	}
	out, err := pdfops.Merge(ctx, parts...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// TextPage is one page of a text PDF: its lines, top to bottom, and an optional scan drawn
// beneath them (a scan with an OCR text layer).
type TextPage struct {
	Lines []string
	Scan  image.Image
}

// Text makes a text PDF (as a payroll program prints it) with one A4 page per TextPage. Lines are
// shown in Helvetica (WinAnsi); with cid they use a composite font whose codes only its ToUnicode
// map explains, as many generators embed subset fonts.
func Text(t testing.TB, cid bool, pages ...TextPage) []byte {
	t.Helper()
	var objs []string
	add := func(s string) int {
		objs = append(objs, s)
		return len(objs)
	}
	add("") // 1 catalog
	add("") // 2 pages
	var font int
	glyph := map[rune]int{}
	if cid {
		var runes []rune
		for _, p := range pages {
			for _, l := range p.Lines {
				for _, r := range l {
					if _, ok := glyph[r]; !ok {
						glyph[r] = len(runes) + 3
						runes = append(runes, r)
					}
				}
			}
		}
		var cm bytes.Buffer
		cm.WriteString("/CIDInit /ProcSet findresource begin\n12 dict begin\nbegincmap\n1 begincodespacerange\n<0000> <FFFF>\nendcodespacerange\n")
		fmt.Fprintf(&cm, "%d beginbfchar\n", len(runes))
		for _, r := range runes {
			fmt.Fprintf(&cm, "<%04X> <%04X>\n", glyph[r], r)
		}
		cm.WriteString("endbfchar\nendcmap\nCMapName currentdict /CMap defineresource pop\nend\nend\n")
		tu := add(fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", cm.Len(), cm.String()))
		fd := add("<< /Type /FontDescriptor /FontName /Arial /Flags 32 /FontBBox [-665 -325 2000 1006] /ItalicAngle 0 /Ascent 905 /Descent -212 /CapHeight 716 /StemV 80 >>")
		desc := add(fmt.Sprintf("<< /Type /Font /Subtype /CIDFontType2 /BaseFont /Arial /CIDSystemInfo << /Registry (Adobe) /Ordering (Identity) /Supplement 0 >> /FontDescriptor %d 0 R /DW 500 /CIDToGIDMap /Identity >>", fd))
		font = add(fmt.Sprintf("<< /Type /Font /Subtype /Type0 /BaseFont /Arial /Encoding /Identity-H /DescendantFonts [%d 0 R] /ToUnicode %d 0 R >>", desc, tu))
	} else {
		font = add("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>")
	}
	var kids []string
	for _, p := range pages {
		var c bytes.Buffer
		res := fmt.Sprintf("/Font << /F1 %d 0 R >>", font)
		if p.Scan != nil {
			jp := JPEG(t, p.Scan)
			b := p.Scan.Bounds()
			cs := "/DeviceRGB"
			if _, ok := p.Scan.(*image.Gray); ok {
				cs = "/DeviceGray"
			}
			im := add(fmt.Sprintf("<< /Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace %s /BitsPerComponent 8 /Filter /DCTDecode /Length %d >>\nstream\n%s\nendstream",
				b.Dx(), b.Dy(), cs, len(jp), jp))
			res += fmt.Sprintf(" /XObject << /Im1 %d 0 R >>", im)
			c.WriteString("q 595 0 0 842 0 0 cm /Im1 Do Q\n")
		}
		c.WriteString("BT /F1 10 Tf 50 800 Td 12 TL\n")
		for _, l := range p.Lines {
			if cid {
				c.WriteString("<")
				for _, r := range l {
					fmt.Fprintf(&c, "%04X", glyph[r])
				}
				c.WriteString("> Tj T*\n")
				continue
			}
			c.WriteString("(")
			for _, r := range l {
				b, _ := winAnsi(r)
				switch b {
				case '(', ')', '\\':
					c.WriteByte('\\')
					c.WriteByte(b)
				default:
					if b >= 0x80 {
						fmt.Fprintf(&c, "\\%03o", b)
					} else {
						c.WriteByte(b)
					}
				}
			}
			c.WriteString(") Tj T*\n")
		}
		c.WriteString("ET\n")
		content := add(fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", c.Len(), c.String()))
		page := add(fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Resources << %s >> /Contents %d 0 R >>", res, content))
		kids = append(kids, fmt.Sprintf("%d 0 R", page))
	}
	objs[0] = "<< /Type /Catalog /Pages 2 0 R >>"
	objs[1] = fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), len(kids))
	var out bytes.Buffer
	out.WriteString("%PDF-1.7\n%\xe2\xe3\xcf\xd3\n")
	offs := make([]int, len(objs))
	for i, o := range objs {
		offs[i] = out.Len()
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, o := range offs {
		fmt.Fprintf(&out, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	return out.Bytes()
}

// winAnsi encodes a rune of German text in WinAnsi.
func winAnsi(r rune) (byte, bool) {
	if r < 0x80 {
		return byte(r), true
	}
	if r <= 0xff {
		return byte(r), true // Latin-1 letters (ä ö ü ß) sit at the same codes
	}
	return '?', false
}

// Photo is a noisy color image of w×h pixels, as a phone photo or color scan of a card: it
// compresses badly, so it makes large files.
func Photo(seed uint64, w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	r := rand.New(rand.NewPCG(seed, 7))
	for y := range h {
		for x := range w {
			i := img.PixOffset(x, y)
			img.Pix[i] = uint8(180 + x*40/w + r.IntN(30))
			img.Pix[i+1] = uint8(170 + y*50/h + r.IntN(30))
			img.Pix[i+2] = uint8(160 + r.IntN(40))
			img.Pix[i+3] = 255
		}
	}
	// A dark band of "text".
	for y := h / 3; y < h/3+h/20; y++ {
		for x := w / 10; x < w*9/10; x++ {
			if (x/7)%3 != 0 {
				i := img.PixOffset(x, y)
				img.Pix[i], img.Pix[i+1], img.Pix[i+2] = 30, 30, 40
			}
		}
	}
	return img
}

// DATEVPage is a page of a DATEV Brutto/Netto-Abrechnung for month (e.g. "September 2026"):
// sheet 1 carries the title, a later sheet (a long payslip's second page) does not. recomputed
// marks a Rückrechnung of an earlier month that a later print carries. Names and numbers are
// made up.
func DATEVPage(month string, sheet int, recomputed bool) TextPage {
	var ls []string
	if sheet == 1 {
		ls = append(ls, "Abrechnung der Brutto/Netto-Bezüge für "+month)
		if recomputed {
			ls = append(ls, "Rückrechnung")
		}
	}
	ls = append(ls, fmt.Sprintf("25.10.2026 Blatt: %d", sheet), "Form.-Nr. LOGN17", "Muster Werke GmbH*Musterallee 5*10115 Berlin",
		"Erika Beispiel", "200 Festbezug Lohn/Gehalt L L J 9.000,00", "Gesamt-Brutto 9.550,00", "Auszahlungsbetrag 6.159,81")
	return TextPage{Lines: ls}
}
