package pdfops

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/types"
	"golang.org/x/text/encoding/charmap"
)

// maxPageText bounds the text kept of one page.
const maxPageText = 64 << 10

// PageTexts reads the text each page shows (its text layer, OCR included), one string per page:
// the strings of the text operators in content order, decoded through the font's ToUnicode map or
// its simple encoding, lines broken at text positioning. A page whose fonts cannot be read (a
// composite font without ToUnicode) or that only holds a scan gives "". It reads only the page's
// own content stream, not form XObjects.
func PageTexts(ctx context.Context, data []byte) (out []string, err error) {
	defer guard(&err)
	if err := check(data); err != nil {
		return nil, err
	}
	pctx, _, err := open(ctx, data)
	if err != nil {
		return nil, err
	}
	out = make([]string, pctx.PageCount)
	fc := newFontCache()
	cs := newContents(pctx)
	// Pages that draw the same content stream with the same fonts show the same text (a form
	// repeated on every page): it is read once.
	seen := map[string]string{}
	for n := 1; n <= pctx.PageCount; n++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		fonts := pageFonts(ctx, pctx, n, fc)
		key := ""
		if k := cs.key(ctx, n); k > 0 {
			key = contentKey(k, fonts)
			if s, ok := seen[key]; ok {
				out[n-1] = s
				continue
			}
		}
		content, err := cs.page(ctx, n)
		if err != nil {
			return nil, err
		}
		if content == nil {
			continue
		}
		out[n-1] = pageText(content, fonts)
		if key != "" {
			seen[key] = out[n-1]
		}
	}
	return out, nil
}

// contentKey names a content stream read with a set of fonts.
func contentKey(obj int, fonts map[string]*font) string {
	names := make([]string, 0, len(fonts))
	for name := range fonts {
		names = append(names, name)
	}
	slices.Sort(names)
	var sb strings.Builder
	sb.WriteString(strconv.Itoa(obj))
	for _, name := range names {
		fmt.Fprintf(&sb, " %s=%p", name, fonts[name])
	}
	return sb.String()
}

// font decodes the codes of a text string.
type font struct {
	// cmap maps codes (as byte strings) to text; width is its code length in bytes (1 or 2).
	cmap  map[string]string
	width int
	// simple: a one-byte font without ToUnicode; diff are its /Differences.
	simple bool
	diff   map[byte]string
}

// decode turns a shown string into text, of at most about limit bytes; ok is false when the
// font cannot be read.
func (f *font) decode(b []byte, limit int) (string, bool) {
	if f == nil {
		// An unknown font name: try it as a simple font.
		return latin(b, nil, limit), true
	}
	if f.cmap != nil {
		var sb strings.Builder
		for i := 0; i+f.width <= len(b) && sb.Len() < limit; i += f.width {
			if s, ok := f.cmap[string(b[i:i+f.width])]; ok {
				sb.WriteString(s)
			}
		}
		return sb.String(), true
	}
	if f.simple {
		return latin(b, f.diff, limit), true
	}
	return "", false
}

var winAnsi = charmap.Windows1252.NewDecoder()

// latin decodes one-byte codes as WinAnsi, with /Differences first, to about limit bytes.
func latin(b []byte, diff map[byte]string, limit int) string {
	var sb strings.Builder
	for _, c := range b {
		if sb.Len() >= limit {
			break
		}
		if s, ok := diff[c]; ok {
			sb.WriteString(s)
			continue
		}
		if c < 0x80 {
			sb.WriteByte(c)
			continue
		}
		if s, err := winAnsi.Bytes([]byte{c}); err == nil {
			sb.Write(s)
		}
	}
	return sb.String()
}

// Bounds on the fonts PageTexts reads, against a file built to make it work: fonts per page, the
// /Differences entries read of one font (256 codes, each named after its number at most), and
// for the whole document the ToUnicode bytes parsed and the /Differences entries read (each font,
// font dictionary and Differences object is read once).
const (
	maxPageFonts   = 128
	maxCMapBytes   = 16 << 20
	maxDiffEntries = 512
	maxDiffWork    = 1 << 20
)

// fontCache keeps the fonts, the font sets of shared resources, the ToUnicode CMaps and the
// /Differences read so far, by object number, and the work spent.
type fontCache struct {
	fonts     map[int]*font
	sets      map[int]map[string]*font
	cmaps     map[int]*cmap
	diffs     map[int]map[byte]string
	cmapBytes int
	diffWork  int
}

func newFontCache() *fontCache {
	return &fontCache{fonts: map[int]*font{}, sets: map[int]map[string]*font{}, cmaps: map[int]*cmap{},
		diffs: map[int]map[byte]string{}}
}

// differences reads an /Differences array (once per object) into the codes it names.
func (fc *fontCache) differences(pctx *model.Context, o types.Object) map[byte]string {
	ref, isRef := o.(types.IndirectRef)
	if isRef {
		if d, ok := fc.diffs[ref.ObjectNumber.Value()]; ok {
			return d
		}
	}
	var out map[byte]string
	if diffs, _ := pctx.DereferenceArray(o); len(diffs) > 0 && fc.diffWork < maxDiffWork {
		diffs = diffs[:min(len(diffs), maxDiffEntries)]
		fc.diffWork += len(diffs)
		out = map[byte]string{}
		code := -1
		for _, o := range diffs {
			switch v := o.(type) {
			case types.Integer:
				code = v.Value()
			case types.Name:
				if code >= 0 && code < 256 {
					if s, ok := glyphText(v.Value()); ok {
						out[byte(code)] = s
					}
					code++
				}
			}
		}
	}
	if isRef {
		fc.diffs[ref.ObjectNumber.Value()] = out
	}
	return out
}

// cmap is a parsed ToUnicode CMap; m is nil when it could not be read.
type cmap struct {
	m     map[string]string
	width int
}

// toUnicode reads the ToUnicode CMap o, once per stream object. Every stream is charged to the
// document's maxCMapBytes before it is decoded (its raw size, and maxContent more when it does
// not decode, the work spent finding that out), so a CMap that fails again on every page or
// inline font cannot make the work grow with the pages.
func (fc *fontCache) toUnicode(pctx *model.Context, o types.Object) *cmap {
	ref, isRef := o.(types.IndirectRef)
	if isRef {
		if c, ok := fc.cmaps[ref.ObjectNumber.Value()]; ok {
			return c
		}
	}
	c := &cmap{}
	if isRef {
		fc.cmaps[ref.ObjectNumber.Value()] = c
	}
	if fc.cmapBytes >= maxCMapBytes {
		return c
	}
	sd, _, err := pctx.DereferenceStreamDict(o)
	if err != nil || sd == nil {
		return c
	}
	fc.cmapBytes += max(len(sd.Raw), 1)
	if fc.cmapBytes >= maxCMapBytes {
		return c
	}
	if err := sd.DecodeWithLimit(maxContent); err != nil {
		fc.cmapBytes += maxContent
		return c
	}
	fc.cmapBytes += len(sd.Content)
	c.m, c.width = parseCMap(sd.Content)
	return c
}

// pageFonts reads the fonts of a page's resources (inherited ones included); a font dictionary
// or resource dictionary shared by pages (an object) is read once.
func pageFonts(ctx context.Context, pctx *model.Context, n int, fc *fontCache) (out map[string]*font) {
	pd, _, inh, err := pctx.PageDict(ctx, n, false)
	if err != nil || pd == nil {
		return nil
	}
	res, _ := pctx.DereferenceDict(pd["Resources"])
	if res == nil && inh != nil {
		res = inh.Resources
	}
	if res == nil {
		return nil
	}
	// The set is kept by the object number of the font dictionary, else of the resources.
	set := 0
	if ref, ok := res["Font"].(types.IndirectRef); ok {
		set = ref.ObjectNumber.Value()
	} else if ref, ok := pd["Resources"].(types.IndirectRef); ok {
		set = -ref.ObjectNumber.Value()
	}
	if set != 0 {
		if f, ok := fc.sets[set]; ok {
			return f
		}
		defer func() {
			if ctx.Err() == nil {
				fc.sets[set] = out
			}
		}()
	}
	fonts, _ := pctx.DereferenceDict(res["Font"])
	out = map[string]*font{}
	for name, o := range fonts {
		if len(out) >= maxPageFonts || ctx.Err() != nil {
			break
		}
		ref, isRef := o.(types.IndirectRef)
		if isRef {
			if f, ok := fc.fonts[ref.ObjectNumber.Value()]; ok {
				out[name] = f
				continue
			}
		}
		fd, err := pctx.DereferenceDict(o)
		if err != nil || fd == nil {
			continue
		}
		f := readFont(pctx, fd, fc)
		if isRef {
			fc.fonts[ref.ObjectNumber.Value()] = f
		}
		out[name] = f
	}
	return out
}

func readFont(pctx *model.Context, fd types.Dict, fc *fontCache) *font {
	f := &font{width: 1}
	composite := false
	if st := fd.Subtype(); st != nil && *st == "Type0" {
		composite, f.width = true, 2
	}
	if o, ok := fd.Find("ToUnicode"); ok {
		if c := fc.toUnicode(pctx, o); len(c.m) > 0 {
			f.cmap = c.m
			if c.width > 0 {
				f.width = c.width
			}
			return f
		}
	}
	if composite {
		return f // neither cmap nor simple: unreadable
	}
	f.simple = true
	if enc, _ := pctx.DereferenceDict(fd["Encoding"]); enc != nil {
		if o, ok := enc["Differences"]; ok {
			f.diff = fc.differences(pctx, o)
		}
	}
	return f
}

// glyphs are the glyph names of German text beyond single letters and digits.
var glyphs = map[string]string{
	"space": " ", "adieresis": "ä", "odieresis": "ö", "udieresis": "ü", "Adieresis": "Ä", "Odieresis": "Ö",
	"Udieresis": "Ü", "germandbls": "ß", "hyphen": "-", "slash": "/", "period": ".", "comma": ",", "colon": ":",
	"zero": "0", "one": "1", "two": "2", "three": "3", "four": "4", "five": "5", "six": "6", "seven": "7",
	"eight": "8", "nine": "9", "parenleft": "(", "parenright": ")", "percent": "%", "asterisk": "*", "Euro": "€",
	"eacute": "é", "minus": "-", "endash": "–", "ampersand": "&",
}

func glyphText(name string) (string, bool) {
	if s, ok := glyphs[name]; ok {
		return s, true
	}
	if len(name) == 1 {
		return name, true
	}
	if strings.HasPrefix(name, "uni") && len(name) == 7 {
		if v, err := strconv.ParseUint(name[3:], 16, 32); err == nil {
			return string(rune(v)), true
		}
	}
	return "", false
}

// Bounds on one CMap: the entries kept, the codes a bfrange may expand to in all (an entry may be
// written again, so the work is counted, not the map's size), and the operand tokens kept
// (array elements included).
const (
	maxCMapEntries = 1 << 16
	maxCMapWork    = 1 << 18
	maxCMapOps     = 1 << 16
	// maxCMapDest bounds a destination (a ligature is a few UTF-16 units): one shown code
	// cannot stand for more text than that.
	maxCMapDest = 64
)

// parseCMap reads the bfchar and bfrange entries of a ToUnicode CMap and its code width (0 =
// unknown).
func parseCMap(c []byte) (map[string]string, int) {
	m := map[string]string{}
	width := 0
	work := 0
	var ops []token
	held := 0 // the tokens in ops, array elements included
	mode := ""
	full := func() bool { return len(m) >= maxCMapEntries || work >= maxCMapWork }
	lex(c, func(t token) bool {
		if t.kind != tokOp {
			if n := 1 + len(t.arr); held+n <= maxCMapOps {
				ops, held = append(ops, t), held+n
			}
			return !full()
		}
		switch t.op {
		case "begincodespacerange", "beginbfchar", "beginbfrange":
			mode, ops, held = t.op, nil, 0
		case "endcodespacerange":
			for _, o := range ops {
				if o.kind == tokString && len(o.str) > width {
					width = len(o.str)
				}
			}
			mode, ops, held = "", nil, 0
		case "endbfchar":
			for i := 0; i+1 < len(ops) && !full(); i += 2 {
				work++
				if ops[i].kind == tokString && ops[i+1].kind == tokString && len(ops[i+1].str) <= maxCMapDest {
					m[string(ops[i].str)] = utf16Text(ops[i+1].str)
				}
			}
			mode, ops, held = "", nil, 0
		case "endbfrange":
			for i := 0; i+2 < len(ops) && !full(); i += 3 {
				lo, hi, dst := ops[i], ops[i+1], ops[i+2]
				if lo.kind != tokString || hi.kind != tokString || len(lo.str) != len(hi.str) || len(lo.str) == 0 || len(lo.str) > 4 {
					continue
				}
				a, b := codeInt(lo.str), codeInt(hi.str)
				if b < a || b-a > 0xffff {
					continue
				}
				for k := a; k <= b && !full(); k++ {
					work++
					code := intCode(k, len(lo.str))
					switch dst.kind {
					case tokString:
						if len(dst.str) >= 2 && len(dst.str) <= maxCMapDest {
							d := bytes.Clone(dst.str)
							v := codeInt(d[len(d)-2:]) + (k - a)
							d[len(d)-2], d[len(d)-1] = byte(v>>8), byte(v)
							m[string(code)] = utf16Text(d)
						}
					case tokArray:
						if j := k - a; j < len(dst.arr) && dst.arr[j].kind == tokString && len(dst.arr[j].str) <= maxCMapDest {
							m[string(code)] = utf16Text(dst.arr[j].str)
						}
					}
				}
			}
			mode, ops, held = "", nil, 0
		default:
			if mode == "" {
				ops, held = nil, 0
			}
		}
		return !full()
	})
	if width > 4 {
		width = 0
	}
	return m, width
}

func codeInt(b []byte) int {
	v := 0
	for _, c := range b {
		v = v<<8 | int(c)
	}
	return v
}

func intCode(v, n int) []byte {
	b := make([]byte, n)
	for i := n - 1; i >= 0; i-- {
		b[i] = byte(v)
		v >>= 8
	}
	return b
}

// utf16Text decodes a CMap destination (UTF-16BE).
func utf16Text(b []byte) string {
	if len(b)%2 == 1 {
		return string(b)
	}
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = uint16(b[2*i])<<8 | uint16(b[2*i+1])
	}
	return string(utf16.Decode(u))
}

// maxTextOps is the operands kept before an operator (Tf takes two, TJ one array).
const maxTextOps = 8

// pageText interprets a content stream's text operators.
func pageText(c []byte, fonts map[string]*font) string {
	var sb strings.Builder
	var cur *font
	var ops []token
	newline := func() {
		if sb.Len() > 0 && !strings.HasSuffix(sb.String(), "\n") {
			sb.WriteByte('\n')
		}
	}
	show := func(b []byte) {
		if sb.Len() >= maxPageText {
			return
		}
		if s, ok := cur.decode(b, maxPageText-sb.Len()); ok {
			sb.WriteString(strings.Map(func(r rune) rune {
				if r == utf8.RuneError || (r < 0x20 && r != '\t') {
					return -1
				}
				return r
			}, s))
		}
	}
	lex(c, func(t token) bool {
		if t.kind != tokOp {
			// No operator takes more than a few operands: a stream of operands alone keeps the last.
			if len(ops) == maxTextOps {
				copy(ops, ops[1:])
				ops = ops[:maxTextOps-1]
			}
			ops = append(ops, t)
			return true
		}
		switch t.op {
		case "Tf":
			if len(ops) >= 2 && ops[len(ops)-2].kind == tokName {
				cur = fonts[ops[len(ops)-2].name]
			}
		case "Tj":
			if len(ops) > 0 && ops[len(ops)-1].kind == tokString {
				show(ops[len(ops)-1].str)
			}
		case "'", "\"":
			newline()
			if len(ops) > 0 && ops[len(ops)-1].kind == tokString {
				show(ops[len(ops)-1].str)
			}
		case "TJ":
			if len(ops) > 0 && ops[len(ops)-1].kind == tokArray {
				for _, e := range ops[len(ops)-1].arr {
					switch {
					case e.kind == tokString:
						show(e.str)
					case e.kind == tokNumber && e.num < -250 && sb.Len() < maxPageText:
						sb.WriteByte(' ') // a kerning gap wide enough to be a space
					}
				}
			}
		case "Td", "TD", "T*", "Tm", "BT", "ET":
			newline()
		}
		ops = ops[:0]
		return sb.Len() < maxPageText
	})
	return sb.String()
}

type tokKind int

const (
	tokNumber tokKind = iota
	tokName
	tokString
	tokArray
	tokOp
)

type token struct {
	kind tokKind
	num  float64
	name string
	str  []byte
	arr  []token
	op   string
}

// maxArrayTokens bounds the tokens lex keeps of one array.
const maxArrayTokens = 1 << 14

// lex tokenizes a content stream or CMap, calling fn for each top-level token until it returns
// false. Dictionaries are skipped; arrays come whole, with at most maxArrayTokens elements;
// arrays nested in them are skipped (no reader here needs them: a TJ array holds strings and
// numbers, a bfrange destination array strings), so what one array holds stays bounded however
// deep the nesting; inline image data is skipped.
func lex(c []byte, fn func(token) bool) {
	var arr []token // the open top-level array
	open := false
	nested := 0 // arrays open inside it
	emit := func(t token) bool {
		if open {
			if nested == 0 && len(arr) < maxArrayTokens {
				arr = append(arr, t)
			}
			return true
		}
		return fn(t)
	}
	i := 0
	for i < len(c) {
		ch := c[i]
		switch {
		case isSpace(ch):
			i++
		case ch == '%':
			for i < len(c) && c[i] != '\n' && c[i] != '\r' {
				i++
			}
		case ch == '(':
			s, j := literal(c, i)
			i = j
			if !emit(token{kind: tokString, str: s}) {
				return
			}
		case ch == '<' && i+1 < len(c) && c[i+1] == '<', ch == '>' && i+1 < len(c) && c[i+1] == '>':
			i += 2
		case ch == '<':
			j := i + 1
			for j < len(c) && c[j] != '>' {
				j++
			}
			s := hexBytes(c[i+1 : min(j, len(c))])
			i = j + 1
			if !emit(token{kind: tokString, str: s}) {
				return
			}
		case ch == '[':
			if open {
				nested++
			} else {
				open, arr = true, nil
			}
			i++
		case ch == ']':
			i++
			switch {
			case nested > 0:
				nested--
			case open:
				t := token{kind: tokArray, arr: arr}
				open, arr = false, nil
				if !fn(t) {
					return
				}
			}
		case ch == '/':
			j := i + 1
			for j < len(c) && !isSpace(c[j]) && !isDelim(c[j]) {
				j++
			}
			name := string(c[i+1 : j])
			i = j
			if !emit(token{kind: tokName, name: name}) {
				return
			}
		case ch == '{' || ch == '}' || ch == ')' || ch == '>':
			i++
		default:
			j := i
			for j < len(c) && !isSpace(c[j]) && !isDelim(c[j]) {
				j++
			}
			if j == i {
				j++
			}
			w := string(c[i:j])
			i = j
			if f, err := strconv.ParseFloat(w, 64); err == nil {
				if !emit(token{kind: tokNumber, num: f}) {
					return
				}
				continue
			}
			if w == "ID" {
				// Inline image data runs to "EI" between whitespace.
				k := bytes.Index(c[i:], []byte("EI"))
				for k >= 0 {
					at := i + k
					if isSpace(c[at-1]) && (at+2 == len(c) || isSpace(c[at+2])) {
						break
					}
					n := bytes.Index(c[at+2:], []byte("EI"))
					if n < 0 {
						k = -1
						break
					}
					k += 2 + n
				}
				if k < 0 {
					return
				}
				i += k + 2
				continue
			}
			open, arr, nested = false, nil, 0
			if !fn(token{kind: tokOp, op: w}) {
				return
			}
		}
	}
}

// literal reads a literal string starting at c[i] == '('; it returns the bytes and the index after.
func literal(c []byte, i int) ([]byte, int) {
	var out []byte
	depth := 0
	for i < len(c) {
		ch := c[i]
		switch {
		case ch == '\\' && i+1 < len(c):
			i++
			e := c[i]
			switch e {
			case 'n':
				out = append(out, '\n')
			case 'r':
				out = append(out, '\r')
			case 't':
				out = append(out, '\t')
			case 'b':
				out = append(out, '\b')
			case 'f':
				out = append(out, '\f')
			case '\r', '\n':
				if e == '\r' && i+1 < len(c) && c[i+1] == '\n' {
					i++
				}
			default:
				if e >= '0' && e <= '7' {
					v, k := 0, 0
					for k < 3 && i < len(c) && c[i] >= '0' && c[i] <= '7' {
						v = v*8 + int(c[i]-'0')
						i++
						k++
					}
					out = append(out, byte(v))
					continue
				}
				out = append(out, e)
			}
			i++
			continue
		case ch == '(':
			depth++
			if depth > 1 {
				out = append(out, ch)
			}
		case ch == ')':
			depth--
			if depth == 0 {
				return out, i + 1
			}
			out = append(out, ch)
		default:
			out = append(out, ch)
		}
		i++
	}
	return out, i
}

func hexBytes(h []byte) []byte {
	var out []byte
	var hi byte
	half := false
	for _, ch := range h {
		var v byte
		switch {
		case ch >= '0' && ch <= '9':
			v = ch - '0'
		case ch >= 'a' && ch <= 'f':
			v = ch - 'a' + 10
		case ch >= 'A' && ch <= 'F':
			v = ch - 'A' + 10
		default:
			continue
		}
		if half {
			out = append(out, hi<<4|v)
		} else {
			hi = v
		}
		half = !half
	}
	if half {
		out = append(out, hi<<4)
	}
	return out
}
