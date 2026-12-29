package qr

import "errors"

// GF(256) with the QR primitive polynomial x^8+x^4+x^3+x^2+1 (0x11D) and generator α = 2.
var (
	gfExp [512]byte
	gfLog [256]int
)

func init() {
	x := 1
	for i := range 255 {
		gfExp[i] = byte(x)
		gfLog[x] = i
		x <<= 1
		if x&0x100 != 0 {
			x ^= 0x11D
		}
	}
	for i := 255; i < 512; i++ {
		gfExp[i] = gfExp[i-255]
	}
}

func gfMul(a, b byte) byte {
	if a == 0 || b == 0 {
		return 0
	}
	return gfExp[gfLog[a]+gfLog[b]]
}

func gfInv(a byte) byte { return gfExp[255-gfLog[a]] }

// rsDivisor is the generator polynomial of degree n with roots α^0..α^(n-1), highest coefficient
// first without the leading 1 (Nayuki's layout).
func rsDivisor(n int) []byte {
	out := make([]byte, n)
	out[n-1] = 1
	root := byte(1)
	for range n {
		for j := range n {
			out[j] = gfMul(out[j], root)
			if j+1 < n {
				out[j] ^= out[j+1]
			}
		}
		root = gfMul(root, 2)
	}
	return out
}

// rsRemainder is the error correction of data for a divisor from rsDivisor.
func rsRemainder(data, divisor []byte) []byte {
	out := make([]byte, len(divisor))
	for _, b := range data {
		factor := b ^ out[0]
		copy(out, out[1:])
		out[len(out)-1] = 0
		for i, c := range divisor {
			out[i] ^= gfMul(c, factor)
		}
	}
	return out
}

// errRS means a block has more errors than its error correction can repair.
var errRS = errors.New("qr: too many errors")

// poly is a polynomial over GF(256), highest degree first, without leading zeros (zxing's layout).
type poly []byte

func newPoly(c []byte) poly {
	i := 0
	for i < len(c)-1 && c[i] == 0 {
		i++
	}
	return poly(c[i:])
}

func (p poly) degree() int     { return len(p) - 1 }
func (p poly) zero() bool      { return p[0] == 0 }
func (p poly) coef(d int) byte { return p[len(p)-1-d] }

func (p poly) eval(a byte) byte {
	if a == 0 {
		return p.coef(0)
	}
	var r byte
	for _, c := range p {
		r = gfMul(a, r) ^ c
	}
	return r
}

func (p poly) add(q poly) poly {
	if p.zero() {
		return q
	}
	if q.zero() {
		return p
	}
	small, large := p, q
	if len(small) > len(large) {
		small, large = large, small
	}
	out := make([]byte, len(large))
	diff := len(large) - len(small)
	copy(out, large[:diff])
	for i := diff; i < len(large); i++ {
		out[i] = small[i-diff] ^ large[i]
	}
	return newPoly(out)
}

func (p poly) mul(q poly) poly {
	if p.zero() || q.zero() {
		return poly{0}
	}
	out := make([]byte, len(p)+len(q)-1)
	for i, a := range p {
		for j, b := range q {
			out[i+j] ^= gfMul(a, b)
		}
	}
	return newPoly(out)
}

func (p poly) scale(s byte) poly {
	if s == 0 {
		return poly{0}
	}
	out := make([]byte, len(p))
	for i, c := range p {
		out[i] = gfMul(c, s)
	}
	return newPoly(out)
}

func (p poly) mulMonomial(degree int, s byte) poly {
	if s == 0 {
		return poly{0}
	}
	out := make([]byte, len(p)+degree)
	for i, c := range p {
		out[i] = gfMul(c, s)
	}
	return newPoly(out)
}

func monomial(degree int, s byte) poly {
	if s == 0 {
		return poly{0}
	}
	out := make([]byte, degree+1)
	out[0] = s
	return out
}

// rsCorrect repairs block (data then nsym error correction codewords) in place, as zxing's
// ReedSolomonDecoder does: syndromes, the Euclidean algorithm, Chien search and Forney.
func rsCorrect(block []byte, nsym int) error {
	p := newPoly(append([]byte(nil), block...))
	synd := make([]byte, nsym)
	clean := true
	for i := range nsym {
		v := p.eval(gfExp[i])
		synd[nsym-1-i] = v
		if v != 0 {
			clean = false
		}
	}
	if clean {
		return nil
	}
	sigma, omega, err := rsEuclid(monomial(nsym, 1), newPoly(synd), nsym)
	if err != nil {
		return err
	}
	locs, err := rsErrorLocations(sigma)
	if err != nil {
		return err
	}
	mags, err := rsErrorMagnitudes(omega, locs)
	if err != nil {
		return err
	}
	for i, l := range locs {
		pos := len(block) - 1 - gfLog[l]
		if pos < 0 {
			return errRS
		}
		block[pos] ^= mags[i]
	}
	return nil
}

func rsEuclid(a, b poly, r int) (poly, poly, error) {
	if a.degree() < b.degree() {
		a, b = b, a
	}
	rLast, rr := a, b
	tLast, t := poly{0}, poly{1}
	for 2*rr.degree() >= r {
		rLastLast, tLastLast := rLast, tLast
		rLast, tLast = rr, t
		if rLast.zero() {
			return nil, nil, errRS
		}
		rr = rLastLast
		q := poly{0}
		dlt := gfInv(rLast.coef(rLast.degree()))
		for rr.degree() >= rLast.degree() && !rr.zero() {
			diff := rr.degree() - rLast.degree()
			s := gfMul(rr.coef(rr.degree()), dlt)
			q = q.add(monomial(diff, s))
			rr = rr.add(rLast.mulMonomial(diff, s))
		}
		t = q.mul(tLast).add(tLastLast)
		if rr.degree() >= rLast.degree() {
			return nil, nil, errRS
		}
	}
	at0 := t.coef(0)
	if at0 == 0 {
		return nil, nil, errRS
	}
	inv := gfInv(at0)
	return t.scale(inv), rr.scale(inv), nil
}

func rsErrorLocations(locator poly) ([]byte, error) {
	n := locator.degree()
	if n == 1 {
		return []byte{locator.coef(1)}, nil
	}
	out := make([]byte, 0, n)
	for i := 1; i < 256 && len(out) < n; i++ {
		if locator.eval(byte(i)) == 0 {
			out = append(out, gfInv(byte(i)))
		}
	}
	if len(out) != n {
		return nil, errRS
	}
	return out, nil
}

func rsErrorMagnitudes(evaluator poly, locs []byte) ([]byte, error) {
	out := make([]byte, len(locs))
	for i, l := range locs {
		xiInv := gfInv(l)
		den := byte(1)
		for j, m := range locs {
			if i != j {
				term := gfMul(m, xiInv)
				den = gfMul(den, term^1)
			}
		}
		if den == 0 {
			return nil, errRS
		}
		out[i] = gfMul(evaluator.eval(xiInv), gfInv(den))
	}
	return out, nil
}
