package qr

import (
	"errors"
	"image"
	"image/color"
)

// Code is an encoded symbol.
type Code struct {
	Version int
	Level   Level
	Mask    int
	g       *grid
}

// Size is the width of the symbol in modules (without the quiet zone).
func (c *Code) Size() int { return c.g.size }

// Dark reports whether the module at column x, row y is dark.
func (c *Code) Dark(x, y int) bool { return c.g.get(x, y) }

// ErrTooLong means the data does not fit into a version 40 symbol at the level.
var ErrTooLong = errors.New("qr: data too long")

// Encode makes a symbol holding data in byte mode at level l, in the smallest version that fits.
// mask is the data mask (0..7); a negative mask picks the one with the lowest penalty. The
// encoder exists for tests and fixtures (GiroCodes to print); lifeholder itself only decodes.
func Encode(data []byte, l Level, mask int) (*Code, error) {
	version := 0
	for v := minVersion; v <= maxVersion; v++ {
		countBits := 8
		if v >= 10 {
			countBits = 16
		}
		if len(data) < 1<<countBits && 4+countBits+8*len(data) <= dataCodewords(v, l)*8 {
			version = v
			break
		}
	}
	if version == 0 {
		return nil, ErrTooLong
	}
	var bits bitWriter
	bits.write(0b0100, 4)
	countBits := 8
	if version >= 10 {
		countBits = 16
	}
	bits.write(len(data), countBits)
	for _, b := range data {
		bits.write(int(b), 8)
	}
	capacity := dataCodewords(version, l) * 8
	bits.write(0, min(4, capacity-bits.n))
	bits.write(0, (8-bits.n%8)%8)
	for pad := 0xEC; bits.n < capacity; pad ^= 0xEC ^ 0x11 {
		bits.write(pad, 8)
	}
	codewords := interleave(bits.bytes(), version, l)

	fn := functionMask(version)
	base := newGrid(sizeOf(version))
	drawFunctionPatterns(base, version)
	i := 0
	dataOrder(base.size, fn, func(x, y int) bool {
		if i < len(codewords)*8 {
			base.set(x, y, codewords[i>>3]>>(7-uint(i&7))&1 == 1)
			i++
		}
		return true
	})

	best, bestPenalty := -1, 0
	var out *grid
	for m := range 8 {
		if mask >= 0 && m != mask {
			continue
		}
		g := &grid{size: base.size, m: append([]bool(nil), base.m...)}
		for y := range g.size {
			for x := range g.size {
				if !fn.get(x, y) && maskBit(m, x, y) {
					g.set(x, y, !g.get(x, y))
				}
			}
		}
		drawFormat(g, l, m)
		p := penalty(g)
		if best < 0 || p < bestPenalty {
			best, bestPenalty, out = m, p, g
		}
	}
	return &Code{Version: version, Level: l, Mask: best, g: out}, nil
}

type bitWriter struct {
	buf []byte
	n   int
}

func (w *bitWriter) write(v, n int) {
	for i := n - 1; i >= 0; i-- {
		if w.n%8 == 0 {
			w.buf = append(w.buf, 0)
		}
		if v>>uint(i)&1 == 1 {
			w.buf[w.n/8] |= 1 << uint(7-w.n%8)
		}
		w.n++
	}
}

func (w *bitWriter) bytes() []byte { return w.buf }

// blockLayout says how the codewords of a version and level are split into blocks.
type blockLayout struct {
	blocks, ecc, short, shortLen int
}

func layoutOf(version int, l Level) blockLayout {
	raw := rawModules(version) / 8
	n := numBlocks[l][version]
	return blockLayout{blocks: n, ecc: eccPerBlock[l][version], short: n - raw%n, shortLen: raw / n}
}

// interleave adds error correction per block and interleaves the blocks.
func interleave(data []byte, version int, l Level) []byte {
	lay := layoutOf(version, l)
	div := rsDivisor(lay.ecc)
	blocks := make([][]byte, lay.blocks)
	k := 0
	for i := range lay.blocks {
		n := lay.shortLen - lay.ecc
		if i >= lay.short {
			n++
		}
		dat := append([]byte(nil), data[k:k+n]...)
		k += n
		ecc := rsRemainder(dat, div)
		if i < lay.short {
			dat = append(dat, 0)
		}
		blocks[i] = append(dat, ecc...)
	}
	var out []byte
	for i := range blocks[0] {
		for j, b := range blocks {
			if i != lay.shortLen-lay.ecc || j >= lay.short {
				out = append(out, b[i])
			}
		}
	}
	return out
}

func drawFunctionPatterns(g *grid, version int) {
	size := g.size
	for i := range size {
		g.set(6, i, i%2 == 0)
		g.set(i, 6, i%2 == 0)
	}
	finder := func(cx, cy int) {
		for dy := -4; dy <= 4; dy++ {
			for dx := -4; dx <= 4; dx++ {
				x, y := cx+dx, cy+dy
				if x < 0 || y < 0 || x >= size || y >= size {
					continue
				}
				d := max(abs(dx), abs(dy))
				g.set(x, y, d != 2 && d != 4)
			}
		}
	}
	finder(3, 3)
	finder(size-4, 3)
	finder(3, size-4)
	al := alignmentPositions(version)
	last := len(al) - 1
	for i, ay := range al {
		for j, ax := range al {
			if (i == 0 && j == 0) || (i == 0 && j == last) || (i == last && j == 0) {
				continue
			}
			for dy := -2; dy <= 2; dy++ {
				for dx := -2; dx <= 2; dx++ {
					g.set(ax+dx, ay+dy, max(abs(dx), abs(dy)) != 1)
				}
			}
		}
	}
	if version >= 7 {
		code := versionCode(version)
		tr, bl := versionPositions(size)
		for i := range 18 {
			bit := code>>uint(i)&1 == 1
			g.set(tr[i][0], tr[i][1], bit)
			g.set(bl[i][0], bl[i][1], bit)
		}
	}
}

func drawFormat(g *grid, l Level, mask int) {
	code := formatCode(l, mask)
	first, second := formatPositions(g.size)
	for k := range 15 {
		bit := code>>uint(14-k)&1 == 1
		g.set(first[k][0], first[k][1], bit)
		g.set(second[k][0], second[k][1], bit)
	}
	g.set(8, g.size-8, true)
}

// penalty is a simplified mask penalty (runs and 2x2 blocks); any mask decodes, this only keeps
// the generated fixtures readable for other scanners too.
func penalty(g *grid) int {
	p := 0
	for y := range g.size {
		run := 1
		for x := 1; x < g.size; x++ {
			if g.get(x, y) == g.get(x-1, y) {
				run++
				if run == 5 {
					p += 3
				} else if run > 5 {
					p++
				}
			} else {
				run = 1
			}
		}
	}
	for x := range g.size {
		run := 1
		for y := 1; y < g.size; y++ {
			if g.get(x, y) == g.get(x, y-1) {
				run++
				if run == 5 {
					p += 3
				} else if run > 5 {
					p++
				}
			} else {
				run = 1
			}
		}
	}
	for y := 0; y+1 < g.size; y++ {
		for x := 0; x+1 < g.size; x++ {
			c := g.get(x, y)
			if c == g.get(x+1, y) && c == g.get(x, y+1) && c == g.get(x+1, y+1) {
				p += 3
			}
		}
	}
	return p
}

// Image renders the symbol with scale pixels per module and a quiet zone of quiet modules.
func (c *Code) Image(scale, quiet int) *image.Gray {
	n := (c.g.size + 2*quiet) * scale
	img := image.NewGray(image.Rect(0, 0, n, n))
	for i := range img.Pix {
		img.Pix[i] = 0xFF
	}
	for y := range c.g.size {
		for x := range c.g.size {
			if !c.g.get(x, y) {
				continue
			}
			for dy := range scale {
				for dx := range scale {
					img.SetGray((x+quiet)*scale+dx, (y+quiet)*scale+dy, color.Gray{})
				}
			}
		}
	}
	return img
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
