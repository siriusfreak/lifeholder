package qr

// Level is the error correction level.
type Level int

const (
	LevelL Level = iota
	LevelM
	LevelQ
	LevelH
)

// formatBits are the two bits a level writes into the format information.
var formatBits = [4]int{LevelL: 1, LevelM: 0, LevelQ: 3, LevelH: 2}

func levelFromBits(b int) Level {
	for l, v := range formatBits {
		if v == b {
			return Level(l)
		}
	}
	return LevelM
}

// Error correction codewords per block and number of blocks, per level and version 1..40
// (ISO/IEC 18004 table 9, in Nayuki's compact form; index 0 unused).
var eccPerBlock = [4][41]int{
	{-1, 7, 10, 15, 20, 26, 18, 20, 24, 30, 18, 20, 24, 26, 30, 22, 24, 28, 30, 28, 28, 28, 28, 30, 30, 26, 28, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30},
	{-1, 10, 16, 26, 18, 24, 16, 18, 22, 22, 26, 30, 22, 22, 24, 24, 28, 28, 26, 26, 26, 26, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28},
	{-1, 13, 22, 18, 26, 18, 24, 18, 22, 20, 24, 28, 26, 24, 20, 30, 24, 28, 28, 26, 30, 28, 30, 30, 30, 30, 28, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30},
	{-1, 17, 28, 22, 16, 22, 28, 26, 26, 24, 28, 24, 28, 22, 24, 24, 30, 28, 28, 26, 28, 30, 24, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30},
}

var numBlocks = [4][41]int{
	{-1, 1, 1, 1, 1, 1, 2, 2, 2, 2, 4, 4, 4, 4, 4, 6, 6, 6, 6, 7, 8, 8, 9, 9, 10, 12, 12, 12, 13, 14, 15, 16, 17, 18, 19, 19, 20, 21, 22, 24, 25},
	{-1, 1, 1, 1, 2, 2, 4, 4, 4, 5, 5, 5, 8, 9, 9, 10, 10, 11, 13, 14, 16, 17, 17, 18, 20, 21, 23, 25, 26, 28, 29, 31, 33, 35, 37, 38, 40, 43, 45, 47, 49},
	{-1, 1, 1, 2, 2, 4, 4, 6, 6, 8, 8, 8, 10, 12, 16, 12, 17, 16, 18, 21, 20, 23, 23, 25, 27, 29, 34, 34, 35, 38, 40, 43, 45, 48, 51, 53, 56, 59, 62, 65, 68},
	{-1, 1, 1, 2, 4, 4, 4, 5, 6, 8, 8, 11, 11, 16, 16, 18, 16, 19, 21, 25, 25, 25, 34, 30, 32, 35, 37, 40, 42, 45, 48, 51, 54, 57, 60, 63, 66, 70, 74, 77, 81},
}

const (
	minVersion = 1
	maxVersion = 40
)

func sizeOf(version int) int { return version*4 + 17 }

// rawModules is the number of data and error correction modules of a version (all modules minus
// function patterns, format and version information).
func rawModules(version int) int {
	n := (16*version+128)*version + 64
	if version >= 2 {
		align := version/7 + 2
		n -= (25*align-10)*align - 55
		if version >= 7 {
			n -= 36
		}
	}
	return n
}

// dataCodewords is the number of data codewords of a version and level.
func dataCodewords(version int, l Level) int {
	return rawModules(version)/8 - eccPerBlock[l][version]*numBlocks[l][version]
}

// alignmentPositions are the centre coordinates of the alignment patterns (both axes).
func alignmentPositions(version int) []int {
	if version == 1 {
		return nil
	}
	n := version/7 + 2
	step := (version*8 + n*3 + 5) / (n*4 - 4) * 2
	size := sizeOf(version)
	out := make([]int, n)
	out[0] = 6
	for i := n - 1; i >= 1; i-- {
		out[i] = size - 7 - (n-1-i)*step
	}
	return out
}

// grid is a square of modules, [y][x], true = dark.
type grid struct {
	size int
	m    []bool
}

func newGrid(size int) *grid { return &grid{size: size, m: make([]bool, size*size)} }

func (g *grid) get(x, y int) bool    { return g.m[y*g.size+x] }
func (g *grid) set(x, y int, v bool) { g.m[y*g.size+x] = v }

// functionMask marks the modules that are not data: finder patterns with separators, timing,
// alignment patterns, format and version information and the dark module.
func functionMask(version int) *grid {
	size := sizeOf(version)
	f := newGrid(size)
	fill := func(x0, y0, w, h int) {
		for y := max(y0, 0); y < min(y0+h, size); y++ {
			for x := max(x0, 0); x < min(x0+w, size); x++ {
				f.set(x, y, true)
			}
		}
	}
	// Finders, separators and format information.
	fill(0, 0, 9, 9)
	fill(size-8, 0, 8, 9)
	fill(0, size-8, 9, 8)
	// Timing.
	fill(6, 0, 1, size)
	fill(0, 6, size, 1)
	al := alignmentPositions(version)
	last := len(al) - 1
	for i, ay := range al {
		for j, ax := range al {
			if (i == 0 && j == 0) || (i == 0 && j == last) || (i == last && j == 0) {
				continue
			}
			fill(ax-2, ay-2, 5, 5)
		}
	}
	if version >= 7 {
		fill(size-11, 0, 3, 6)
		fill(0, size-11, 6, 3)
	}
	return f
}

// maskBit reports whether the data mask flips the module at (x, y).
func maskBit(mask, x, y int) bool {
	switch mask {
	case 0:
		return (x+y)%2 == 0
	case 1:
		return y%2 == 0
	case 2:
		return x%3 == 0
	case 3:
		return (x+y)%3 == 0
	case 4:
		return (x/3+y/2)%2 == 0
	case 5:
		return x*y%2+x*y%3 == 0
	case 6:
		return (x*y%2+x*y%3)%2 == 0
	default:
		return ((x+y)%2+x*y%3)%2 == 0
	}
}

// dataOrder is the order data modules are read and written in: two-column strips from the right,
// zig-zagging up and down, skipping the vertical timing column.
func dataOrder(size int, fn *grid, visit func(x, y int) bool) {
	for right := size - 1; right >= 1; right -= 2 {
		if right == 6 {
			right = 5
		}
		for vert := range size {
			for j := range 2 {
				x := right - j
				upward := (right+1)&2 == 0
				y := vert
				if upward {
					y = size - 1 - vert
				}
				if !fn.get(x, y) && !visit(x, y) {
					return
				}
			}
		}
	}
}

// formatCode is the 15-bit masked format information of a level and mask.
func formatCode(l Level, mask int) int {
	data := formatBits[l]<<3 | mask
	rem := data
	for range 10 {
		rem = (rem << 1) ^ ((rem >> 9) * 0x537)
	}
	return (data<<10 | rem) ^ 0x5412
}

// versionCode is the 18-bit version information (versions 7 and up).
func versionCode(version int) int {
	rem := version
	for range 12 {
		rem = (rem << 1) ^ ((rem >> 11) * 0x1F25)
	}
	return version<<12 | rem
}

// formatPositions are the module positions of the two format information copies, most
// significant bit first.
func formatPositions(size int) (first, second [15][2]int) {
	k := 0
	for x := 0; x <= 5; x++ {
		first[k] = [2]int{x, 8}
		k++
	}
	first[k] = [2]int{7, 8}
	k++
	first[k] = [2]int{8, 8}
	k++
	first[k] = [2]int{8, 7}
	k++
	for y := 5; y >= 0; y-- {
		first[k] = [2]int{8, y}
		k++
	}
	k = 0
	for y := size - 1; y >= size-7; y-- {
		second[k] = [2]int{8, y}
		k++
	}
	for x := size - 8; x < size; x++ {
		second[k] = [2]int{x, 8}
		k++
	}
	return first, second
}

// versionPositions are the module positions of the two version information copies, bit i of
// the 18-bit code at index i.
func versionPositions(size int) (topRight, bottomLeft [18][2]int) {
	for i := range 18 {
		a, b := size-11+i%3, i/3
		topRight[i] = [2]int{a, b}
		bottomLeft[i] = [2]int{b, a}
	}
	return topRight, bottomLeft
}

func popcount(v int) int {
	n := 0
	for v != 0 {
		v &= v - 1
		n++
	}
	return n
}
