package qr

import (
	"errors"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
)

// errFormat means the format or version information is unreadable, errData that the payload is
// malformed; both mean "not this symbol" to the caller.
var (
	errFormat = errors.New("qr: unreadable format information")
	errData   = errors.New("qr: malformed data")
)

// decodeGrid reads the payload of a sampled symbol. It tries the grid as sampled and mirrored
// (a symbol seen from behind or with swapped axes).
func decodeGrid(g *grid) ([]byte, error) {
	out, err := decodeOriented(g)
	if err == nil {
		return out, nil
	}
	m := newGrid(g.size)
	for y := range g.size {
		for x := range g.size {
			m.set(y, x, g.get(x, y))
		}
	}
	if out, err2 := decodeOriented(m); err2 == nil {
		return out, nil
	}
	return nil, err
}

func decodeOriented(g *grid) ([]byte, error) {
	if g.size < 21 || (g.size-17)%4 != 0 {
		return nil, errFormat
	}
	version := (g.size - 17) / 4
	if version > maxVersion {
		return nil, errFormat
	}
	l, mask, err := readFormat(g)
	if err != nil {
		return nil, err
	}
	if version >= 7 {
		v, err := readVersion(g)
		if err != nil {
			return nil, err
		}
		if v != version {
			return nil, errFormat
		}
	}
	fn := functionMask(version)
	raw := make([]byte, rawModules(version)/8)
	i := 0
	dataOrder(g.size, fn, func(x, y int) bool {
		if i >= len(raw)*8 {
			return false
		}
		bit := g.get(x, y) != maskBit(mask, x, y)
		if bit {
			raw[i>>3] |= 1 << uint(7-i&7)
		}
		i++
		return true
	})
	data, err := deinterleave(raw, version, l)
	if err != nil {
		return nil, err
	}
	return parseSegments(data, version)
}

func readFormat(g *grid) (Level, int, error) {
	first, second := formatPositions(g.size)
	read := func(pos [15][2]int) int {
		v := 0
		for _, p := range pos {
			v <<= 1
			if g.get(p[0], p[1]) {
				v |= 1
			}
		}
		return v
	}
	a, b := read(first), read(second)
	best, bestDist := -1, 4
	for data := range 32 {
		l, mask := levelFromBits(data>>3), data&7
		c := formatCode(l, mask)
		for _, v := range []int{a, b} {
			if d := popcount(v ^ c); d < bestDist {
				best, bestDist = data, d
			}
		}
	}
	if best < 0 {
		return 0, 0, errFormat
	}
	return levelFromBits(best >> 3), best & 7, nil
}

func readVersion(g *grid) (int, error) {
	tr, bl := versionPositions(g.size)
	read := func(pos [18][2]int) int {
		v := 0
		for i := 17; i >= 0; i-- {
			v <<= 1
			if g.get(pos[i][0], pos[i][1]) {
				v |= 1
			}
		}
		return v
	}
	a, b := read(tr), read(bl)
	best, bestDist := 0, 4
	for v := 7; v <= maxVersion; v++ {
		c := versionCode(v)
		for _, x := range []int{a, b} {
			if d := popcount(x ^ c); d < bestDist {
				best, bestDist = v, d
			}
		}
	}
	if best == 0 {
		return 0, errFormat
	}
	return best, nil
}

// deinterleave splits the codewords into blocks, corrects each and returns the data codewords.
func deinterleave(raw []byte, version int, l Level) ([]byte, error) {
	lay := layoutOf(version, l)
	blocks := make([][]byte, lay.blocks)
	for i := range blocks {
		n := lay.shortLen
		if i >= lay.short {
			n++
		}
		blocks[i] = make([]byte, 0, n)
	}
	k := 0
	for i := 0; i <= lay.shortLen; i++ {
		for j := range blocks {
			if i == lay.shortLen-lay.ecc && j < lay.short {
				continue // short blocks have no codeword here
			}
			if k >= len(raw) {
				return nil, errData
			}
			blocks[j] = append(blocks[j], raw[k])
			k++
		}
	}
	var out []byte
	for _, b := range blocks {
		if err := rsCorrect(b, lay.ecc); err != nil {
			return nil, err
		}
		out = append(out, b[:len(b)-lay.ecc]...)
	}
	return out, nil
}

type bitReader struct {
	b []byte
	n int
}

func (r *bitReader) left() int { return len(r.b)*8 - r.n }

func (r *bitReader) read(n int) (int, bool) {
	if n > r.left() {
		return 0, false
	}
	v := 0
	for range n {
		v = v<<1 | int(r.b[r.n>>3]>>uint(7-r.n&7)&1)
		r.n++
	}
	return v, true
}

const alnum = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ $%*+-./:"

// parseSegments reads numeric, alphanumeric and byte segments (and ECI designators) into bytes.
// Byte segments are kept as they are; an ECI for ISO-8859-x is converted to UTF-8.
func parseSegments(data []byte, version int) ([]byte, error) {
	r := &bitReader{b: data}
	group := 0
	if version >= 27 {
		group = 2
	} else if version >= 10 {
		group = 1
	}
	var out []byte
	eci := 0
	for r.left() >= 4 {
		mode, _ := r.read(4)
		switch mode {
		case 0:
			return out, nil
		case 0b0111: // ECI
			first, ok := r.read(8)
			if !ok {
				return nil, errData
			}
			switch {
			case first&0x80 == 0:
				eci = first
			case first&0xC0 == 0x80:
				more, ok := r.read(8)
				if !ok {
					return nil, errData
				}
				eci = (first&0x3F)<<8 | more
			default:
				more, ok := r.read(16)
				if !ok {
					return nil, errData
				}
				eci = (first&0x1F)<<16 | more
			}
		case 0b0011: // structured append: sequence and parity, then the data goes on
			if _, ok := r.read(16); !ok {
				return nil, errData
			}
		case 0b0101, 0b1001: // FNC1 (the second carries an application indicator)
			if mode == 0b1001 {
				if _, ok := r.read(8); !ok {
					return nil, errData
				}
			}
		case 0b0001:
			n, ok := r.read([3]int{10, 12, 14}[group])
			if !ok {
				return nil, errData
			}
			for n >= 3 {
				v, ok := r.read(10)
				if !ok || v >= 1000 {
					return nil, errData
				}
				out = append(out, byte('0'+v/100), byte('0'+v/10%10), byte('0'+v%10))
				n -= 3
			}
			if n == 2 {
				v, ok := r.read(7)
				if !ok || v >= 100 {
					return nil, errData
				}
				out = append(out, byte('0'+v/10), byte('0'+v%10))
			} else if n == 1 {
				v, ok := r.read(4)
				if !ok || v >= 10 {
					return nil, errData
				}
				out = append(out, byte('0'+v))
			}
		case 0b0010:
			n, ok := r.read([3]int{9, 11, 13}[group])
			if !ok {
				return nil, errData
			}
			for n >= 2 {
				v, ok := r.read(11)
				if !ok || v >= 45*45 {
					return nil, errData
				}
				out = append(out, alnum[v/45], alnum[v%45])
				n -= 2
			}
			if n == 1 {
				v, ok := r.read(6)
				if !ok || v >= 45 {
					return nil, errData
				}
				out = append(out, alnum[v])
			}
		case 0b0100:
			n, ok := r.read([3]int{8, 16, 16}[group])
			if !ok {
				return nil, errData
			}
			seg := make([]byte, 0, n)
			for range n {
				v, ok := r.read(8)
				if !ok {
					return nil, errData
				}
				seg = append(seg, byte(v))
			}
			out = append(out, fromECI(seg, eci)...)
		default:
			// Kanji, Hanzi or an unknown mode: nothing a payment code uses.
			return nil, errData
		}
	}
	return out, nil
}

// fromECI converts a byte segment to UTF-8 when an ECI names a single-byte charset; without an
// ECI the bytes are returned as they are (the payload format names its own charset, as EPC does).
func fromECI(seg []byte, eci int) []byte {
	var cm *charmap.Charmap
	switch eci {
	case 1, 3:
		cm = charmap.ISO8859_1
	case 4:
		cm = charmap.ISO8859_2
	case 17:
		cm = charmap.ISO8859_15
	default:
		return seg
	}
	if utf8.Valid(seg) && !hasHigh(seg) {
		return seg
	}
	out, err := cm.NewDecoder().Bytes(seg)
	if err != nil {
		return seg
	}
	return out
}

func hasHigh(b []byte) bool {
	for _, c := range b {
		if c >= 0x80 {
			return true
		}
	}
	return false
}
