package server

import (
	"bytes"
	"fmt"
	"strings"
)

// demoPDF renders lines of text as a one-page A4 PDF 1.4 (Helvetica, WinAnsi, uncompressed): a
// real file that viewers and the parsers open, small enough to build in memory. The first line is
// set larger, as a letterhead. Runes outside WinAnsi become '?'; the demo's model reads the text
// back from the "(...) Tj" operators (pdfTextLines).
func demoPDF(lines []string) []byte {
	var content bytes.Buffer
	content.WriteString("BT\n")
	y := 790
	for i, l := range lines {
		size := 10
		if i == 0 {
			size = 15
		}
		fmt.Fprintf(&content, "/F1 %d Tf\n1 0 0 1 56 %d Tm\n(", size, y)
		content.Write(pdfString(l))
		content.WriteString(") Tj\n")
		y -= size + 7
		if i == 0 {
			y -= 10
		}
		if y < 60 {
			break
		}
	}
	content.WriteString("ET\n")

	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", content.Len(), content.String()),
		"<< /Producer (lifeholder demo seed) /Title (" + string(pdfString(firstOr(lines, "lifeholder demo"))) + ") >>",
	}
	var out bytes.Buffer
	out.WriteString("%PDF-1.4\n%\xe2\xe3\xcf\xd3\n")
	offsets := make([]int, len(objs))
	for i, o := range objs {
		offsets[i] = out.Len()
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, off := range offsets {
		fmt.Fprintf(&out, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root 1 0 R /Info %d 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, len(objs), xref)
	return out.Bytes()
}

func firstOr(lines []string, def string) string {
	if len(lines) > 0 && strings.TrimSpace(lines[0]) != "" {
		return lines[0]
	}
	return def
}

// pdfString encodes s for a PDF literal string in WinAnsi: Latin-1 as is, the euro sign at 0x80,
// parentheses and backslashes escaped.
func pdfString(s string) []byte {
	var b []byte
	for _, r := range s {
		switch {
		case r == '(' || r == ')' || r == '\\':
			b = append(b, '\\', byte(r))
		case r == '€':
			b = append(b, 0x80)
		case r == '\n' || r == '\r' || r == '\t':
			b = append(b, ' ')
		case r < 0x20 || (r >= 0x7f && r < 0xa0) || r > 0xff:
			b = append(b, '?')
		default:
			b = append(b, byte(r))
		}
	}
	return b
}
