package share

import (
	"context"
	"fmt"
	"strings"
	"unicode"
)

// The stamp is a diagonal, translucent line across every page, on top of the content so a full-page
// scan cannot hide it. Core font Helvetica: no font files, WinAnsi characters only (watermarkText).
const stampDesc = "fontname:Helvetica, points:28, scalefactor:0.85 rel, diagonal:1, opacity:0.3, fillcolor:#b00000, rendermode:0"

// maxWatermarkBytes bounds what is stamped; a bigger file goes out unstamped.
const maxWatermarkBytes = 40 << 20

// WatermarkText is «Nur für <recipient>, <dd.mm.yyyy>» in characters the PDF core fonts can draw.
func WatermarkText(recipient, day string) string {
	return "Nur für " + latin1(recipient) + ", " + day
}

// latin1 keeps what WinAnsi encodes: Latin-1 letters stay, Cyrillic is transliterated, anything
// else becomes «?». '%' starts a pdfcpu placeholder (page numbers) and is dropped.
func latin1(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '%' || r == '\\':
			continue
		case unicode.IsControl(r):
			b.WriteByte(' ')
		case r < 0x100:
			b.WriteRune(r)
		default:
			if t, ok := translit[unicode.ToLower(r)]; ok {
				if unicode.IsUpper(r) && t != "" {
					t = strings.ToUpper(t[:1]) + t[1:]
				}
				b.WriteString(t)
			} else {
				b.WriteByte('?')
			}
		}
	}
	return strings.TrimSpace(b.String())
}

var translit = map[rune]string{
	'а': "a", 'б': "b", 'в': "v", 'г': "g", 'д': "d", 'е': "e", 'ё': "e", 'ж': "zh", 'з': "z", 'и': "i",
	'й': "y", 'к': "k", 'л': "l", 'м': "m", 'н': "n", 'о': "o", 'п': "p", 'р': "r", 'с': "s", 'т': "t",
	'у': "u", 'ф': "f", 'х': "kh", 'ц': "ts", 'ч': "ch", 'ш': "sh", 'щ': "shch", 'ъ': "", 'ы': "y", 'ь': "",
	'э': "e", 'ю': "yu", 'я': "ya", 'і': "i", 'ї': "yi", 'є': "ye", 'ґ': "g",
}

// Stamper stamps shared documents. The stored file is untrusted (uploaded, mailed), and pdfcpu
// can take gigabytes on a hostile one of a few hundred kilobytes, so it is never parsed in this
// process: production hands it to the documents module's parse worker (§9.49), under its
// pre-checks and its memory and CPU limits.
type Stamper interface {
	// Stamp draws text on every page of a PDF, laid out by pdfcpu's watermark description desc.
	Stamp(ctx context.Context, pdf []byte, text, desc string) ([]byte, error)
	// ImageToPDF puts a JPEG or PNG scan on an A4 page.
	ImageToPDF(ctx context.Context, img []byte) ([]byte, error)
}

// stampPDF puts text on every page.
func (s *Service) stampPDF(ctx context.Context, data []byte, text string) ([]byte, error) {
	if len(data) > maxWatermarkBytes {
		return nil, fmt.Errorf("share: watermark: %d bytes is too big", len(data))
	}
	out, err := s.stamper.Stamp(ctx, data, text, stampDesc)
	if err != nil {
		return nil, fmt.Errorf("share: watermark: %w", err)
	}
	return out, nil
}

// imageToPDF puts a JPEG or PNG scan on an A4 page, so it can carry the stamp.
func (s *Service) imageToPDF(ctx context.Context, data []byte) ([]byte, error) {
	if len(data) > maxWatermarkBytes {
		return nil, fmt.Errorf("share: image to pdf: %d bytes is too big", len(data))
	}
	out, err := s.stamper.ImageToPDF(ctx, data)
	if err != nil {
		return nil, fmt.Errorf("share: image to pdf: %w", err)
	}
	return out, nil
}
