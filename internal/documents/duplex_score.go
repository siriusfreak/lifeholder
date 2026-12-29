package documents

import (
	"slices"
	"time"
)

// Scoring of a duplex pair (§9.69): two scans of one stack, the fronts and (after flipping the
// stack) the backs. Pure functions over PageFacts, no file and no model: the pair score P says
// whether the two belong together at all, the order score O whether the backs came in reverse
// (the last back first, as a face-down stack flipped on a simplex feeder gives) or in the same
// order. Points are integers; every point given is kept as a Signal (enum code and points only) so
// the card and later tuning can show why.

// Back orders.
const (
	OrderReversed = "reversed"
	OrderSame     = "same"
)

// Confidence levels of the order.
const (
	ConfidenceHigh   = "high"
	ConfidenceMedium = "medium"
	ConfidenceLow    = "low"
)

// Signal is one scoring reason: a code, its points and (for order signals) the order it counts for.
type Signal struct {
	Code   string `json:"code"`
	Points int    `json:"points"`
	Order  string `json:"order,omitempty"`
}

// Signal codes.
const (
	SigGapClose        = "gap_close"       // Δt ≤ 120 s
	SigGapNear         = "gap_near"        // Δt ≤ 300 s
	SigFrontsNoBlank   = "fronts_no_blank" // a fronts pass has no blank page
	SigBacksBlank      = "backs_blank"     // some backs are blank (one-sided sheets)
	SigBacksNoStart    = "backs_no_start"  // no back starts a letter (model)
	SigBackStarts      = "back_starts"     // a back starts a letter (model), each
	SigMarkersFit      = "markers_fit"     // printed numbers: back = front + 1, each sheet
	SigMarkersClash    = "markers_clash"   // printed numbers contradict, each sheet
	SigSizesFit        = "sizes_fit"       // mixed page sizes line up
	SigSizesClash      = "sizes_clash"     // the sizes fit under neither order
	SigPrior           = "prior"           // the profile's (learned) order
	SigContinues       = "continues"       // front ends mid-sentence, back starts mid-sentence
	SigBreaks          = "breaks"          // front ends mid-sentence, the back does not continue it
	SigBlankAtEnd      = "blank_at_end"    // a blank back ends a letter
	SigBlankInLetter   = "blank_in_letter" // a blank back inside a running letter
	SigUpsideDownBacks = "upside_down"     // backs upside down (flipped over the short edge)
)

// Pair score threshold for a proposal.
const minPairScore = 3

// Score is the verdict on a candidate pair.
type Score struct {
	Pair int
	// BacksEvidence: something marks the second scan as backs (blank backs, fitting printed
	// numbers, a continued sentence, or the model saw no letter start on them). Two unrelated
	// front-only scans a minute apart have none; the detector proposes only with it.
	BacksEvidence bool
	Order         int // S(reversed) − S(same)
	// Chosen is the back order (OrderReversed or OrderSame).
	Chosen         string
	Confidence     string
	Contradictions int
	// MarkersFit counts the sheets whose printed numbers fit under the chosen order.
	MarkersFit int
	Signals    []Signal
	// RotateBacks are the backs (backs file numbering) to turn by 180°.
	RotateBacks []int
}

// scoreInput is what the scoring needs.
type scoreInput struct {
	fronts, backs []PageFact
	gap           time.Duration
	prior         string
	// strongPrior: the profile has at least three accepted pairs and no flipped one.
	strongPrior bool
	backsModel  bool
}

// backIndex is the backs file index (0-based) of sheet i (0-based) under order.
func backIndex(order string, n, i int) int {
	if order == OrderReversed {
		return n - 1 - i
	}
	return i
}

func boolIs(p *bool, v bool) bool { return p != nil && *p == v }

// sizeTolerance is how far two sides of one paper size may differ. A sheet-fed scanner crops each
// side to what it detects, so the same A4 sheet comes out between about 568 and 595 points wide
// (4.5 %); A4 against A5 (30 %) or a receipt still differs far beyond it. Letter and A4 (3 %) count
// as one size.
const sizeTolerance = 0.08

// sizeMatch: equal sizes within sizeTolerance (a rotated page counts with its sides swapped).
func sizeMatch(a, b PageFact) bool {
	near := func(x, y int) bool {
		d := x - y
		if d < 0 {
			d = -d
		}
		return float64(d) <= sizeTolerance*float64(max(x, y, 1))
	}
	aw, ah := a.W, a.H
	if a.Rot%180 != 0 {
		aw, ah = ah, aw
	}
	bw, bh := b.W, b.H
	if b.Rot%180 != 0 {
		bw, bh = bh, bw
	}
	if aw == 0 || bw == 0 {
		return true // unknown sizes never decide
	}
	return (near(aw, bw) && near(ah, bh)) || (near(aw, bh) && near(ah, bw))
}

func sizesVary(ps []PageFact) bool {
	for _, p := range ps[1:] {
		if !sizeMatch(ps[0], p) {
			return true
		}
	}
	return false
}

func sizesFit(in scoreInput, order string) bool {
	n := len(in.fronts)
	for i := range n {
		b := in.backs[backIndex(order, n, i)]
		if b.Blank {
			continue // an empty back is cropped to whatever the scanner made of nothing
		}
		if !sizeMatch(in.fronts[i], b) {
			return false
		}
	}
	return true
}

// markers counts the sheets whose printed numbers fit (the back is the front's next page of the
// same total) or clash (same total, not the next page) under order.
func markers(in scoreInput, order string) (fit, clash int) {
	n := len(in.fronts)
	for i := range n {
		f, b := in.fronts[i], in.backs[backIndex(order, n, i)]
		if f.Printed == nil || b.Printed == nil {
			continue
		}
		if f.PrintedTotal != nil && b.PrintedTotal != nil && *f.PrintedTotal != *b.PrintedTotal {
			continue // two different letters: says nothing
		}
		if *b.Printed == *f.Printed+1 {
			fit++
		} else {
			clash++
		}
	}
	return fit, clash
}

// orderSignals scores one mapping.
func orderSignals(in scoreInput, order string) (total int, sigs []Signal) {
	add := func(code string, pts int) {
		if pts == 0 {
			return
		}
		total += pts
		for i := range sigs {
			if sigs[i].Code == code {
				sigs[i].Points += pts
				return
			}
		}
		sigs = append(sigs, Signal{Code: code, Points: pts, Order: order})
	}
	prior := in.prior
	if prior != OrderSame {
		prior = OrderReversed
	}
	if order == prior {
		if in.strongPrior {
			add(SigPrior, 2)
		} else {
			add(SigPrior, 1)
		}
	}
	fit, clash := markers(in, order)
	add(SigMarkersFit, 3*fit)
	add(SigMarkersClash, -3*clash)
	n := len(in.fronts)
	for i := range n {
		f, b := in.fronts[i], in.backs[backIndex(order, n, i)]
		if boolIs(f.EndsMid, true) && !b.Blank {
			switch {
			case boolIs(b.StartsMid, true):
				add(SigContinues, 2)
			case boolIs(b.StartsMid, false):
				add(SigBreaks, -1)
			}
		}
		if b.Blank {
			var next *PageFact
			if i+1 < n {
				next = &in.fronts[i+1]
			}
			switch {
			case next == nil, next != nil && boolIs(next.First, true),
				f.Printed != nil && f.PrintedTotal != nil && *f.Printed == *f.PrintedTotal:
				add(SigBlankAtEnd, 1)
			case boolIs(f.EndsMid, true) && next != nil && boolIs(next.First, false):
				add(SigBlankInLetter, -2)
			}
		}
	}
	if sizesVary(in.fronts) {
		if sizesFit(in, order) {
			add(SigSizesFit, 3)
		} else {
			add(SigSizesClash, -3)
		}
	}
	return total, sigs
}

// scorePair scores fronts and backs of equal length (the caller gates on that).
func scorePair(in scoreInput) Score {
	var s Score
	addP := func(code string, pts int) {
		if pts == 0 {
			return
		}
		s.Pair += pts
		s.Signals = append(s.Signals, Signal{Code: code, Points: pts})
	}
	switch {
	case in.gap <= 120*time.Second:
		addP(SigGapClose, 2)
	case in.gap <= 300*time.Second:
		addP(SigGapNear, 1)
	}
	frontBlanks, backBlanks, backStarts := 0, 0, 0
	for _, p := range in.fronts {
		if p.Blank {
			frontBlanks++
		}
	}
	for _, p := range in.backs {
		if p.Blank {
			backBlanks++
		}
		if boolIs(p.First, true) {
			backStarts++
		}
	}
	if frontBlanks == 0 {
		addP(SigFrontsNoBlank, 1)
	}
	if backBlanks >= 1 {
		addP(SigBacksBlank, 2)
	}
	if in.backsModel {
		if backStarts == 0 {
			addP(SigBacksNoStart, 1)
		} else {
			addP(SigBackStarts, -backStarts)
		}
	}

	s.BacksEvidence = backBlanks >= 1 || (in.backsModel && backStarts == 0)

	rev, revSigs := orderSignals(in, OrderReversed)
	same, sameSigs := orderSignals(in, OrderSame)
	s.Order = rev - same
	switch {
	case s.Order > 0:
		s.Chosen = OrderReversed
	case s.Order < 0:
		s.Chosen = OrderSame
	case in.prior == OrderSame:
		s.Chosen = OrderSame
	default:
		s.Chosen = OrderReversed
	}

	// Pair evidence under the better order: fitting markers (capped), contradictions, sizes.
	fit, clash := markers(in, s.Chosen)
	s.MarkersFit = fit
	if fit > 0 {
		s.BacksEvidence = true
	}
	for _, sg := range append(revSigs, sameSigs...) {
		if sg.Code == SigContinues && sg.Order == s.Chosen {
			s.BacksEvidence = true
		}
	}
	addP(SigMarkersFit, 3*min(fit, 2))
	addP(SigMarkersClash, -3*clash)
	s.Contradictions = clash
	revFit, sameFit := sizesFit(in, OrderReversed), sizesFit(in, OrderSame)
	switch {
	case !revFit && !sameFit:
		addP(SigSizesClash, -6)
		s.Contradictions++
	case sizesVary(in.fronts):
		addP(SigSizesFit, 3)
	}
	s.Signals = append(s.Signals, revSigs...)
	s.Signals = append(s.Signals, sameSigs...)

	ao := s.Order
	if ao < 0 {
		ao = -ao
	}
	switch {
	case ao >= 4 && s.Contradictions == 0:
		s.Confidence = ConfidenceHigh
	case ao >= 2:
		s.Confidence = ConfidenceMedium
	default:
		s.Confidence = ConfidenceLow
	}
	for _, b := range in.backs {
		if boolIs(b.UpsideDown, true) && !b.Blank {
			s.RotateBacks = append(s.RotateBacks, b.N)
		}
	}
	if len(s.RotateBacks) > 0 {
		s.Signals = append(s.Signals, Signal{Code: SigUpsideDownBacks, Points: 0})
	}
	slices.Sort(s.RotateBacks)
	return s
}

// duplexSequence is the page order of the merged document: for each sheet its front, then its
// back unless dropped. drop and rotate are in backs file numbering.
func duplexSequence(n int, order string, drop, rotate []int) []seqRef {
	out := make([]seqRef, 0, 2*n)
	for i := range n {
		out = append(out, seqRef{Src: srcFronts, Page: i + 1})
		b := backIndex(order, n, i) + 1
		if slices.Contains(drop, b) {
			continue
		}
		r := 0
		if slices.Contains(rotate, b) {
			r = 180
		}
		out = append(out, seqRef{Src: srcBacks, Page: b, Rotate: r})
	}
	return out
}

// Sources of a merged page.
const (
	srcFronts = "f"
	srcBacks  = "b"
)

// seqRef is one page of the merged document (src f or b, page in that file, rotation).
type seqRef struct {
	Src    string `json:"src"`
	Page   int    `json:"page"`
	Rotate int    `json:"rotate,omitempty"`
}
