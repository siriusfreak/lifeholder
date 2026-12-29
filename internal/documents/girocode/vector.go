package girocode

import (
	"image"
	"math"
	"strconv"
)

// rasterSquares draws the small filled rectangles of a page content stream into an image: PDF
// libraries such as TCPDF and FPDF draw a QR code as one «re … f» per module or run of modules.
// Only the graphics state needed for that is followed (q/Q, cm, gray/RGB/CMYK fill colours);
// rectangles inside form XObjects or rotated ones are not drawn. nil when there is no cluster
// of small dark squares.
func rasterSquares(content []byte) image.Image {
	type mat [6]float64
	mul := func(a, b mat) mat { // a then b
		return mat{
			a[0]*b[0] + a[1]*b[2], a[0]*b[1] + a[1]*b[3],
			a[2]*b[0] + a[3]*b[2], a[2]*b[1] + a[3]*b[3],
			a[4]*b[0] + a[5]*b[2] + b[4], a[4]*b[1] + a[5]*b[3] + b[5],
		}
	}
	type rect struct{ x0, y0, x1, y1 float64 }
	type state struct {
		ctm  mat
		dark bool
	}
	st := state{ctm: mat{1, 0, 0, 1, 0, 0}, dark: true}
	var stack []state
	var nums []float64
	var path, rects []rect
	const maxRects = 20000

	toks := tokens(content)
	for _, tok := range toks {
		if v, err := strconv.ParseFloat(tok, 64); err == nil {
			nums = append(nums, v)
			if len(nums) > 16 {
				nums = nums[1:]
			}
			continue
		}
		last := func(n int) []float64 {
			if len(nums) < n {
				return nil
			}
			return nums[len(nums)-n:]
		}
		switch tok {
		case "q":
			if len(stack) < 64 {
				stack = append(stack, st)
			}
		case "Q":
			if len(stack) > 0 {
				st = stack[len(stack)-1]
				stack = stack[:len(stack)-1]
			}
		case "cm":
			if a := last(6); a != nil {
				st.ctm = mul(mat{a[0], a[1], a[2], a[3], a[4], a[5]}, st.ctm)
			}
		case "g":
			if a := last(1); a != nil {
				st.dark = a[0] < 0.5
			}
		case "rg":
			if a := last(3); a != nil {
				st.dark = 0.299*a[0]+0.587*a[1]+0.114*a[2] < 0.5
			}
		case "k":
			if a := last(4); a != nil {
				st.dark = (1-a[0])*(1-a[3])*0.3+(1-a[1])*(1-a[3])*0.59+(1-a[2])*(1-a[3])*0.11 < 0.5
			}
		case "re":
			if a := last(4); a != nil && len(path) < maxRects {
				m := st.ctm
				if math.Abs(m[1]) > 1e-6 || math.Abs(m[2]) > 1e-6 {
					break // rotated or skewed: not drawn
				}
				x0, y0 := a[0]*m[0]+m[4], a[1]*m[3]+m[5]
				x1, y1 := (a[0]+a[2])*m[0]+m[4], (a[1]+a[3])*m[3]+m[5]
				path = append(path, rect{min(x0, x1), min(y0, y1), max(x0, x1), max(y0, y1)})
			}
		case "f", "F", "f*", "B", "B*", "b", "b*":
			if st.dark {
				for _, r := range path {
					w, h := r.x1-r.x0, r.y1-r.y0
					if w > 0.2 && h > 0.2 && h < 30 && w < 300 && len(rects) < maxRects {
						rects = append(rects, r)
					}
				}
			}
			path = path[:0]
		case "n", "S", "s":
			path = path[:0]
		}
		nums = nums[:0]
	}
	if len(rects) < 40 {
		return nil
	}
	// The cluster: the bounding box of the small squares, by the smallest side seen.
	bx0, by0, bx1, by1 := math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	small := math.Inf(1)
	for _, r := range rects {
		bx0, by0 = min(bx0, r.x0), min(by0, r.y0)
		bx1, by1 = max(bx1, r.x1), max(by1, r.y1)
		small = min(small, r.x1-r.x0, r.y1-r.y0)
	}
	extent := max(bx1-bx0, by1-by0)
	scale := min(6/small, 2400/extent)
	if scale <= 0 || math.IsInf(scale, 0) {
		return nil
	}
	pad := int(extent * scale / 8)
	w, h := int((bx1-bx0)*scale)+2*pad, int((by1-by0)*scale)+2*pad
	if w <= 0 || h <= 0 || w*h > 9_000_000 {
		return nil
	}
	img := image.NewGray(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = 0xFF
	}
	for _, r := range rects {
		x0 := int(math.Round((r.x0-bx0)*scale)) + pad
		x1 := int(math.Round((r.x1-bx0)*scale)) + pad
		// PDF y grows upwards.
		y0 := h - pad - int(math.Round((r.y1-by0)*scale))
		y1 := h - pad - int(math.Round((r.y0-by0)*scale))
		for y := max(y0, 0); y < min(y1, h); y++ {
			for x := max(x0, 0); x < min(x1, w); x++ {
				img.Pix[y*img.Stride+x] = 0
			}
		}
	}
	return img
}

// tokens splits a content stream into operator and operand tokens, skipping strings, names'
// slashes and comments well enough for numbers and operators.
func tokens(c []byte) []string {
	var out []string
	i := 0
	for i < len(c) {
		ch := c[i]
		switch {
		case ch == '(':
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
			out = append(out, "()")
		case ch == '%':
			for i < len(c) && c[i] != '\n' && c[i] != '\r' {
				i++
			}
		case ch == ' ' || ch == '\n' || ch == '\r' || ch == '\t' || ch == '\f' || ch == 0 ||
			ch == '[' || ch == ']' || ch == '<' || ch == '>' || ch == '{' || ch == '}':
			i++
		default:
			j := i + 1
			for j < len(c) && !isTokEnd(c[j]) {
				j++
			}
			out = append(out, string(c[i:j]))
			i = j
		}
	}
	return out
}

func isTokEnd(c byte) bool {
	switch c {
	case ' ', '\n', '\r', '\t', '\f', 0, '(', ')', '<', '>', '[', ']', '{', '}', '/', '%':
		return true
	}
	return false
}
