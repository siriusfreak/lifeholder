package qr

import (
	"image"
	"math"
	"slices"
)

// bitmap is a binarised image, true = dark.
type bitmap struct {
	w, h int
	b    []bool
}

func (m *bitmap) dark(x, y int) bool { return m.b[y*m.w+x] }

// luminance converts any image to 8-bit grey.
func luminance(img image.Image) (w, h int, pix []byte) {
	r := img.Bounds()
	w, h = r.Dx(), r.Dy()
	pix = make([]byte, w*h)
	if g, ok := img.(*image.Gray); ok {
		for y := range h {
			copy(pix[y*w:(y+1)*w], g.Pix[(y+r.Min.Y-g.Rect.Min.Y)*g.Stride+(r.Min.X-g.Rect.Min.X):])
		}
		return w, h, pix
	}
	for y := range h {
		for x := range w {
			cr, cg, cb, ca := img.At(r.Min.X+x, r.Min.Y+y).RGBA()
			// Transparent pixels are paper.
			l := (299*cr + 587*cg + 114*cb) / 1000
			l = l*ca/0xFFFF + (0xFFFF - ca)
			pix[y*w+x] = byte(l >> 8)
		}
	}
	return w, h, pix
}

// binarize is a local threshold over 8x8 blocks averaged with their neighbours (zxing's hybrid
// binariser), which survives the uneven light of phone photos; small images use one global
// threshold.
func binarize(w, h int, pix []byte) *bitmap {
	m := &bitmap{w: w, h: h, b: make([]bool, w*h)}
	const bs = 8
	if w < 5*bs || h < 5*bs {
		t := otsu(pix)
		for i, p := range pix {
			m.b[i] = int(p) <= t
		}
		return m
	}
	bw, bh := (w+bs-1)/bs, (h+bs-1)/bs
	black := make([]int, bw*bh)
	for by := range bh {
		for bx := range bw {
			sum, n, lo, hi := 0, 0, 255, 0
			for y := by * bs; y < min((by+1)*bs, h); y++ {
				for x := bx * bs; x < min((bx+1)*bs, w); x++ {
					p := int(pix[y*w+x])
					sum += p
					n++
					lo, hi = min(lo, p), max(hi, p)
				}
			}
			avg := sum / n
			if hi-lo <= 24 {
				// Flat block: paper unless the neighbours say it is inside a dark area.
				avg = lo / 2
				if by > 0 && bx > 0 {
					nb := (black[(by-1)*bw+bx] + 2*black[by*bw+bx-1] + black[(by-1)*bw+bx-1]) / 4
					if lo < nb {
						avg = nb
					}
				}
			}
			black[by*bw+bx] = avg
		}
	}
	for by := range bh {
		for bx := range bw {
			cx, cy := min(max(bx, 2), bw-3), min(max(by, 2), bh-3)
			sum := 0
			for dy := -2; dy <= 2; dy++ {
				for dx := -2; dx <= 2; dx++ {
					sum += black[(cy+dy)*bw+cx+dx]
				}
			}
			t := sum / 25
			for y := by * bs; y < min((by+1)*bs, h); y++ {
				for x := bx * bs; x < min((bx+1)*bs, w); x++ {
					m.b[y*w+x] = int(pix[y*w+x]) <= t
				}
			}
		}
	}
	return m
}

func otsu(pix []byte) int {
	var hist [256]int
	for _, p := range pix {
		hist[p]++
	}
	total := len(pix)
	sum := 0
	for i, c := range hist {
		sum += i * c
	}
	sumB, wB, best, bestVar := 0, 0, 127, -1.0
	for t := range 256 {
		wB += hist[t]
		if wB == 0 {
			continue
		}
		wF := total - wB
		if wF == 0 {
			break
		}
		sumB += t * hist[t]
		mB := float64(sumB) / float64(wB)
		mF := float64(sum-sumB) / float64(wF)
		v := float64(wB) * float64(wF) * (mB - mF) * (mB - mF)
		if v > bestVar {
			best, bestVar = t, v
		}
	}
	return best
}

// finder is a candidate finder pattern centre with its estimated module size.
type finder struct {
	x, y, module float64
	count        int
}

func patternCross(c [5]int) bool {
	total := 0
	for _, v := range c {
		if v == 0 {
			return false
		}
		total += v
	}
	if total < 7 {
		return false
	}
	mod := float64(total) / 7
	v := mod / 2
	return math.Abs(mod-float64(c[0])) < v && math.Abs(mod-float64(c[1])) < v &&
		math.Abs(3*mod-float64(c[2])) < 3*v && math.Abs(mod-float64(c[3])) < v && math.Abs(mod-float64(c[4])) < v
}

func centerFromEnd(c [5]int, end int) float64 {
	return float64(end-c[4]-c[3]) - float64(c[2])/2
}

// crossCheck runs the 1:1:3:1:1 test along a line through (cx, cy): vertical when vert is set.
func (m *bitmap) crossCheck(cx, cy, maxCount, origTotal int, vert bool) float64 {
	get := func(i int) bool {
		if vert {
			return m.dark(cx, i)
		}
		return m.dark(i, cy)
	}
	start, limit := cx, m.w
	if vert {
		start, limit = cy, m.h
	}
	var c [5]int
	i := start
	for i >= 0 && get(i) {
		c[2]++
		i--
	}
	if i < 0 {
		return math.NaN()
	}
	for i >= 0 && !get(i) && c[1] <= maxCount {
		c[1]++
		i--
	}
	if i < 0 || c[1] > maxCount {
		return math.NaN()
	}
	for i >= 0 && get(i) && c[0] <= maxCount {
		c[0]++
		i--
	}
	if c[0] > maxCount {
		return math.NaN()
	}
	i = start + 1
	for i < limit && get(i) {
		c[2]++
		i++
	}
	if i == limit {
		return math.NaN()
	}
	for i < limit && !get(i) && c[3] < maxCount {
		c[3]++
		i++
	}
	if i == limit || c[3] >= maxCount {
		return math.NaN()
	}
	for i < limit && get(i) && c[4] < maxCount {
		c[4]++
		i++
	}
	if c[4] >= maxCount {
		return math.NaN()
	}
	total := c[0] + c[1] + c[2] + c[3] + c[4]
	if 5*abs(total-origTotal) >= 2*origTotal || !patternCross(c) {
		return math.NaN()
	}
	return centerFromEnd(c, i)
}

// Bounds on the finder search, against an image tiled with finder-like patterns (every row hit
// is checked across, and merged with the candidates so far). A code's three finder patterns give
// a few hundred row hits on a 300-dpi scan and text a few thousand on an A4 page; past maxFinders
// candidates new ones are dropped (the best 12 are tried), past maxFinderHits the image is given
// up.
const (
	maxFinders    = 256
	maxFinderHits = 50_000
)

// findFinders scans rows for the 1:1:3:1:1 run pattern of finder patterns and confirms each hit
// vertically and horizontally; nil past maxFinderHits.
func (m *bitmap) findFinders() []finder {
	var out []finder
	hits := 0
	add := func(c [5]int, row, end int) {
		hits++
		total := c[0] + c[1] + c[2] + c[3] + c[4]
		cx := centerFromEnd(c, end)
		cy := m.crossCheck(int(cx), row, c[2], total, true)
		if math.IsNaN(cy) {
			return
		}
		cx = m.crossCheck(int(cx), int(cy), c[2], total, false)
		if math.IsNaN(cx) {
			return
		}
		mod := float64(total) / 7
		for i := range out {
			f := &out[i]
			if math.Abs(cy-f.y) <= mod && math.Abs(cx-f.x) <= mod {
				if d := math.Abs(mod - f.module); d <= 1 || d <= f.module {
					n := float64(f.count)
					f.x = (f.x*n + cx) / (n + 1)
					f.y = (f.y*n + cy) / (n + 1)
					f.module = (f.module*n + mod) / (n + 1)
					f.count++
					return
				}
			}
		}
		if len(out) < maxFinders {
			out = append(out, finder{x: cx, y: cy, module: mod, count: 1})
		}
	}
	for y := 0; y < m.h; y++ {
		if hits > maxFinderHits {
			return nil
		}
		var c [5]int
		state := 0
		for x := 0; x < m.w; x++ {
			if m.dark(x, y) {
				if state&1 == 1 {
					state++
				}
				c[state]++
				continue
			}
			if state&1 == 1 {
				c[state]++
				continue
			}
			if state == 4 {
				if patternCross(c) {
					add(c, y, x)
				}
				c = [5]int{c[2], c[3], c[4], 1, 0}
				state = 3
				continue
			}
			state++
			c[state]++
		}
		if state == 4 && patternCross(c) {
			add(c, y, m.w)
		}
	}
	if hits > maxFinderHits {
		return nil
	}
	return out
}

type point struct{ x, y float64 }

func dist(a, b point) float64 { return math.Hypot(a.x-b.x, a.y-b.y) }

// triple is three finder patterns ordered bottom-left, top-left, top-right.
type triple struct {
	bl, tl, tr point
	module     float64
	score      float64
}

func orderTriple(a, b, c finder) (triple, bool) {
	pa, pb, pc := point{a.x, a.y}, point{b.x, b.y}, point{c.x, c.y}
	ab, bc, ac := dist(pa, pb), dist(pb, pc), dist(pa, pc)
	var A, B, C point
	switch {
	case bc >= ab && bc >= ac:
		B, A, C = pa, pb, pc
	case ac >= bc && ac >= ab:
		B, A, C = pb, pa, pc
	default:
		B, A, C = pc, pa, pb
	}
	if (C.x-B.x)*(A.y-B.y)-(C.y-B.y)*(A.x-B.x) < 0 {
		A, C = C, A
	}
	mod := (a.module + b.module + c.module) / 3
	lo, hi := min(a.module, b.module, c.module), max(a.module, b.module, c.module)
	if hi > 1.6*lo {
		return triple{}, false
	}
	d1, d2 := dist(B, C), dist(B, A)
	if d1 < 14*mod*0.8 || d2 < 14*mod*0.8 {
		return triple{}, false
	}
	ratio := d1 / d2
	if ratio < 0.7 || ratio > 1.43 {
		return triple{}, false
	}
	cos := ((C.x-B.x)*(A.x-B.x) + (C.y-B.y)*(A.y-B.y)) / (d1 * d2)
	if math.Abs(cos) > 0.35 {
		return triple{}, false
	}
	score := math.Abs(cos) + math.Abs(1-ratio) + (hi-lo)/mod
	return triple{bl: A, tl: B, tr: C, module: mod, score: score}, true
}

// candidates lists plausible finder triples, best first.
func candidates(fs []finder) []triple {
	slices.SortFunc(fs, func(a, b finder) int { return b.count - a.count })
	if len(fs) > 12 {
		fs = fs[:12]
	}
	var out []triple
	for i := range fs {
		for j := i + 1; j < len(fs); j++ {
			for k := j + 1; k < len(fs); k++ {
				if t, ok := orderTriple(fs[i], fs[j], fs[k]); ok {
					out = append(out, t)
				}
			}
		}
	}
	slices.SortFunc(out, func(a, b triple) int {
		switch {
		case a.score < b.score:
			return -1
		case a.score > b.score:
			return 1
		}
		return 0
	})
	return out
}

func (t triple) dimension() (int, bool) {
	a := int(math.Round(dist(t.tl, t.tr) / t.module))
	b := int(math.Round(dist(t.tl, t.bl) / t.module))
	d := (a+b)/2 + 7
	switch d & 3 {
	case 0:
		d++
	case 2:
		d--
	case 3:
		return 0, false
	}
	return d, d >= 21 && d <= sizeOf(maxVersion)
}

// homography maps module space to image space.
type homography [8]float64

func (h homography) apply(x, y float64) (float64, float64) {
	den := h[6]*x + h[7]*y + 1
	return (h[0]*x + h[1]*y + h[2]) / den, (h[3]*x + h[4]*y + h[5]) / den
}

// solveHomography finds the projective map sending src[i] to dst[i] (Gaussian elimination).
func solveHomography(src, dst [4]point) (homography, bool) {
	var a [8][9]float64
	for i := range 4 {
		x, y, u, v := src[i].x, src[i].y, dst[i].x, dst[i].y
		a[2*i] = [9]float64{x, y, 1, 0, 0, 0, -x * u, -y * u, u}
		a[2*i+1] = [9]float64{0, 0, 0, x, y, 1, -x * v, -y * v, v}
	}
	for c := range 8 {
		p := c
		for r := c + 1; r < 8; r++ {
			if math.Abs(a[r][c]) > math.Abs(a[p][c]) {
				p = r
			}
		}
		if math.Abs(a[p][c]) < 1e-12 {
			return homography{}, false
		}
		a[c], a[p] = a[p], a[c]
		for r := range 8 {
			if r == c {
				continue
			}
			f := a[r][c] / a[c][c]
			for k := c; k < 9; k++ {
				a[r][k] -= f * a[c][k]
			}
		}
	}
	var h homography
	for i := range 8 {
		h[i] = a[i][8] / a[i][i]
	}
	return h, true
}

// findAlignment looks for the alignment pattern (a dark module in a light ring in a dark ring)
// near (ex, ey): runs of light, dark, light of about one module each, confirmed vertically.
func (m *bitmap) findAlignment(ex, ey, module float64, allowance int) (point, bool) {
	r := int(float64(allowance) * module)
	x0, x1 := max(0, int(ex)-r), min(m.w-1, int(ex)+r)
	y0, y1 := max(0, int(ey)-r), min(m.h-1, int(ey)+r)
	if x1-x0 < int(3*module) || y1-y0 < int(3*module) {
		return point{}, false
	}
	ok := func(n int) bool { return math.Abs(module-float64(n)) < module/2 }
	best, bestD := point{}, math.Inf(1)
	type run struct {
		dark     bool
		start, n int
	}
	for y := y0; y <= y1; y++ {
		var runs []run
		for x := x0; x <= x1; {
			c, s := m.dark(x, y), x
			for x <= x1 && m.dark(x, y) == c {
				x++
			}
			runs = append(runs, run{dark: c, start: s, n: x - s})
		}
		for i := 1; i+1 < len(runs); i++ {
			if !runs[i].dark || runs[i-1].dark || runs[i+1].dark || !ok(runs[i-1].n) || !ok(runs[i].n) || !ok(runs[i+1].n) {
				continue
			}
			cx := float64(runs[i].start) + float64(runs[i].n)/2
			cy, good := m.alignVertical(int(cx), y, module)
			if !good {
				continue
			}
			if d := math.Hypot(cx-ex, cy-ey); d < bestD {
				best, bestD = point{cx, cy}, d
			}
		}
	}
	return best, !math.IsInf(bestD, 1)
}

func (m *bitmap) alignVertical(x, y int, module float64) (float64, bool) {
	ok := func(n int) bool { return math.Abs(module-float64(n)) < module/2 }
	if !m.dark(x, y) {
		return 0, false
	}
	up := y
	for up > 0 && m.dark(x, up-1) {
		up--
	}
	down := y
	for down < m.h-1 && m.dark(x, down+1) {
		down++
	}
	if !ok(down - up + 1) {
		return 0, false
	}
	l := 0
	for i := up - 1; i >= 0 && !m.dark(x, i); i-- {
		l++
	}
	r := 0
	for i := down + 1; i < m.h && !m.dark(x, i); i++ {
		r++
	}
	if !ok(l) || !ok(r) {
		return 0, false
	}
	return float64(up+down+1) / 2, true
}

// sample reads a dim x dim grid through h (module centres).
func (m *bitmap) sample(h homography, dim int) (*grid, bool) {
	g := newGrid(dim)
	for y := range dim {
		for x := range dim {
			u, v := h.apply(float64(x)+0.5, float64(y)+0.5)
			iu, iv := int(math.Floor(u)), int(math.Floor(v))
			if iu < 0 || iv < 0 || iu >= m.w || iv >= m.h {
				if iu < -1 || iv < -1 || iu > m.w || iv > m.h {
					return nil, false
				}
				iu, iv = min(max(iu, 0), m.w-1), min(max(iv, 0), m.h-1)
			}
			g.set(x, y, m.dark(iu, iv))
		}
	}
	return g, true
}

// decodeTriple samples and decodes the symbol the finder triple belongs to, trying the alignment
// pattern and a parallelogram estimate, and neighbouring sizes.
func (m *bitmap) decodeTriple(t triple) ([]byte, bool) {
	dim, ok := t.dimension()
	if !ok {
		return nil, false
	}
	for _, d := range []int{dim, dim - 4, dim + 4} {
		if d < 21 || d > sizeOf(maxVersion) {
			continue
		}
		version := (d - 17) / 4
		br := point{t.tr.x - t.tl.x + t.bl.x, t.tr.y - t.tl.y + t.bl.y}
		var tries [][4]point
		src := [4]point{{3.5, 3.5}, {float64(d) - 3.5, 3.5}, {float64(d) - 3.5, float64(d) - 3.5}, {3.5, float64(d) - 3.5}}
		if version >= 2 {
			between := float64(d - 7)
			corr := 1 - 3/between
			ex := t.tl.x + corr*(br.x-t.tl.x)
			ey := t.tl.y + corr*(br.y-t.tl.y)
			for _, allow := range []int{4, 8, 16} {
				if ap, found := m.findAlignment(ex, ey, t.module, allow); found {
					s := src
					s[2] = point{float64(d) - 6.5, float64(d) - 6.5}
					tries = append(tries, [4]point{s[0], s[1], s[2], s[3]}, [4]point{t.tl, t.tr, ap, t.bl})
					break
				}
			}
		}
		tries = append(tries, src, [4]point{t.tl, t.tr, br, t.bl})
		for i := 0; i+1 < len(tries); i += 2 {
			h, ok := solveHomography(tries[i], tries[i+1])
			if !ok {
				continue
			}
			g, ok := m.sample(h, d)
			if !ok {
				continue
			}
			if out, err := decodeGrid(g); err == nil {
				return out, true
			}
		}
	}
	return nil, false
}
