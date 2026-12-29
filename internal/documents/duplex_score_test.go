package documents

import (
	"fmt"
	"testing"
	"time"
)

func bp(v bool) *bool { return &v }
func ip(v int) *int   { return &v }

// a4 is a plain A4 page; mods change it.
func page(n int, mods ...func(*PageFact)) PageFact {
	p := PageFact{N: n, W: 595, H: 842, Ink: 0.05}
	for _, m := range mods {
		m(&p)
	}
	return p
}

func blank(p *PageFact) { p.Blank, p.Ink = true, 0 }
func printed(k, of int) func(*PageFact) {
	return func(p *PageFact) { p.Printed, p.PrintedTotal = ip(k), ip(of) }
}
func first(v bool) func(*PageFact)   { return func(p *PageFact) { p.First = bp(v) } }
func endsMid(v bool) func(*PageFact) { return func(p *PageFact) { p.EndsMid = bp(v) } }
func startsMid(v bool) func(*PageFact) {
	return func(p *PageFact) { p.StartsMid = bp(v) }
}
func a5(p *PageFact) { p.W, p.H = 420, 595 }

// reverse turns sheet-ordered backs into the order a flipped stack is scanned in.
func reverse(ps []PageFact) []PageFact {
	out := make([]PageFact, len(ps))
	for i := range ps {
		out[i] = ps[len(ps)-1-i]
	}
	for i := range out {
		out[i].N = i + 1
	}
	return out
}

func renumber(ps []PageFact) []PageFact {
	for i := range ps {
		ps[i].N = i + 1
	}
	return ps
}

func TestScorePair(t *testing.T) {
	// The calibration shape: 8 sheets; a 7-page letter on sheets 1–4 (pages 1/7…7/7, its last back
	// blank), sheet 5 one-sided, sheets 6–7 two-sided, sheet 8 one-sided. Backs scanned in reverse:
	// blanks at backs file pages 1, 4, 5, even page numbers on the backs only.
	calFronts := renumber([]PageFact{page(0, printed(1, 7), first(true), endsMid(true)), page(0, printed(3, 7), first(false)),
		page(0, printed(5, 7), first(false)), page(0, printed(7, 7), first(false)), page(0, first(true)), page(0, first(true)),
		page(0, first(false)), page(0, first(true))})
	calBacks := []PageFact{page(0, printed(2, 7), first(false), startsMid(true)), page(0, printed(4, 7), first(false)),
		page(0, printed(6, 7), first(false)), page(0, blank), page(0, blank), page(0, first(false)), page(0, first(false)),
		page(0, blank)}
	calRev := reverse(calBacks)

	plainFronts := renumber([]PageFact{page(0), page(0), page(0), page(0)})
	plainBacks := renumber([]PageFact{page(0, blank), page(0), page(0), page(0, blank)})

	mixedFronts := renumber([]PageFact{page(0), page(0, a5), page(0), page(0, a5)})
	mixedSame := renumber([]PageFact{page(0), page(0, a5), page(0, blank), page(0, a5)})

	tests := []struct {
		name          string
		in            scoreInput
		wantPairMin   int
		wantPropose   bool
		wantOrder     string
		wantConf      string
		wantNoClashes bool
	}{
		{name: "calibration: reversed, high with per-page markers",
			in:          scoreInput{fronts: calFronts, backs: calRev, gap: 60 * time.Second, prior: OrderReversed, backsModel: true},
			wantPairMin: 6, wantPropose: true, wantOrder: OrderReversed, wantConf: ConfidenceHigh, wantNoClashes: true},
		{name: "calibration without the model: structure alone proposes, the prior picks reversed",
			in: scoreInput{fronts: stripModel(calFronts), backs: stripModel(calRev), gap: 60 * time.Second,
				prior: OrderReversed},
			wantPairMin: 5, wantPropose: true, wantOrder: OrderReversed},
		{name: "same-order backs with markers beat the reversed prior",
			in:          scoreInput{fronts: calFronts, backs: renumber(append([]PageFact{}, calBacks...)), gap: 60 * time.Second, prior: OrderReversed, backsModel: true},
			wantPropose: true, wantOrder: OrderSame, wantConf: ConfidenceHigh},
		{name: "markers contradict under both orders lower the confidence",
			in: scoreInput{fronts: renumber([]PageFact{page(0, printed(1, 2)), page(0, printed(1, 2))}),
				backs: renumber([]PageFact{page(0, printed(2, 2)), page(0, printed(1, 2))}), gap: 30 * time.Second, prior: OrderReversed},
			wantPropose: true, wantOrder: OrderReversed, wantConf: ConfidenceLow},
		{name: "continuation decides without markers",
			in: scoreInput{fronts: renumber([]PageFact{page(0, endsMid(true)), page(0, endsMid(false)), page(0, endsMid(false))}),
				backs: renumber([]PageFact{page(0, blank), page(0, blank), page(0, startsMid(true))}), gap: 50 * time.Second,
				prior: OrderSame},
			wantPropose: true, wantOrder: OrderReversed},
		{name: "size mismatch rejects the pair",
			in: scoreInput{fronts: plainFronts, backs: renumber([]PageFact{page(0, a5), page(0, a5), page(0, a5), page(0, a5)}),
				gap: 30 * time.Second, prior: OrderReversed},
			wantPropose: false},
		{name: "mixed sizes line up in the same order",
			in:          scoreInput{fronts: mixedFronts, backs: mixedSame, gap: 40 * time.Second, prior: OrderReversed},
			wantPropose: true, wantOrder: OrderSame},
		{name: "no blank backs and a slow second scan stay below the threshold",
			in:          scoreInput{fronts: plainFronts, backs: renumber([]PageFact{page(0), page(0), page(0), page(0)}), gap: 250 * time.Second, prior: OrderReversed},
			wantPropose: false},
		{name: "blank backs and a close gap propose; low confidence on the prior",
			in:          scoreInput{fronts: plainFronts, backs: plainBacks, gap: 60 * time.Second, prior: OrderReversed},
			wantPropose: true, wantOrder: OrderReversed, wantConf: ConfidenceLow},
		{name: "a learned prior: strong same",
			in:          scoreInput{fronts: plainFronts, backs: plainBacks, gap: 60 * time.Second, prior: OrderSame, strongPrior: true},
			wantPropose: true, wantOrder: OrderSame, wantConf: ConfidenceMedium},
		{name: "backs that start letters count against the pair",
			in: scoreInput{fronts: renumber([]PageFact{page(0), page(0)}), backs: renumber([]PageFact{page(0, first(true)), page(0, first(true))}),
				gap: 200 * time.Second, prior: OrderReversed, backsModel: true},
			wantPropose: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := scorePair(tc.in)
			if (s.Pair >= minPairScore) != tc.wantPropose {
				t.Fatalf("pair score %d (propose %v), want propose %v; signals %+v", s.Pair, s.Pair >= minPairScore, tc.wantPropose, s.Signals)
			}
			if tc.wantPairMin > 0 && s.Pair < tc.wantPairMin {
				t.Errorf("pair score %d < %d", s.Pair, tc.wantPairMin)
			}
			if tc.wantOrder != "" && s.Chosen != tc.wantOrder {
				t.Errorf("order %s (O=%d), want %s; signals %+v", s.Chosen, s.Order, tc.wantOrder, s.Signals)
			}
			if tc.wantConf != "" && s.Confidence != tc.wantConf {
				t.Errorf("confidence %s (O=%d, clashes %d), want %s", s.Confidence, s.Order, s.Contradictions, tc.wantConf)
			}
			if tc.wantNoClashes && s.Contradictions != 0 {
				t.Errorf("%d contradictions", s.Contradictions)
			}
		})
	}
}

func stripModel(ps []PageFact) []PageFact {
	out := make([]PageFact, len(ps))
	for i, p := range ps {
		out[i] = PageFact{N: p.N, Blank: p.Blank, Ink: p.Ink, W: p.W, H: p.H}
	}
	return out
}

func TestDuplexSequence(t *testing.T) {
	got := fmt.Sprint(duplexSequence(4, OrderReversed, []int{1, 3}, []int{2}))
	// Sheet 1's back is backs page 4, sheet 2's is 3 (dropped), sheet 3's is 2 (turned), sheet 4's 1 (dropped).
	want := "[{f 1 0} {b 4 0} {f 2 0} {f 3 0} {b 2 180} {f 4 0}]"
	if got != want {
		t.Fatalf("reversed = %s, want %s", got, want)
	}
	if got := fmt.Sprint(duplexSequence(2, OrderSame, nil, nil)); got != "[{f 1 0} {b 1 0} {f 2 0} {b 2 0}]" {
		t.Fatalf("same = %s", got)
	}
}

func TestScanProfile(t *testing.T) {
	p := DefaultScanProfile()
	d := Document{Filename: "20300105093000_001.pdf", Source: SourceDrive, MIMEType: "application/pdf",
		CreatedAt: time.Date(2030, 1, 5, 9, 40, 0, 0, time.UTC)}
	at, byName := p.scanTime(d)
	if !byName || at.Format("150405") != "093000" {
		t.Fatalf("scan time %v by name %v", at, byName)
	}
	d.Filename = "Rechnung.pdf"
	if at, byName := p.scanTime(d); byName || !at.Equal(d.CreatedAt) {
		t.Fatal("fallback to the import time")
	}
	// Scanner output needs a PDF of a profile source with a matching name.
	if p.isScan(d) {
		t.Fatal("a name off the pattern is scanner output")
	}
	d.Filename = "20300105093000_001.pdf"
	if !p.isScan(d) || p.isScan(Document{Filename: d.Filename, Source: SourceUpload, MIMEType: "application/pdf"}) {
		t.Fatal("sources")
	}
	bad := DefaultScanProfile()
	bad.FilenamePattern = `^\d+\.pdf$`
	if bad.validate() == nil {
		t.Fatal("a pattern without a time group was accepted")
	}
	// The prior learns: three flips and no acceptance turn it.
	p.Flipped = 3
	if o, _ := p.prior(); o != OrderSame {
		t.Fatalf("learned prior %s", o)
	}
	p.Flipped, p.Accepted = 0, 3
	if o, strong := p.prior(); o != OrderReversed || !strong {
		t.Fatal("strong prior")
	}
	p.Accepted = 5
	if !p.AutoMergeReady() {
		t.Fatal("auto-merge readiness")
	}
}

func TestUnrelatedFrontsHaveNoBacksEvidence(t *testing.T) {
	plain := renumber([]PageFact{page(0), page(0), page(0)})
	s := scorePair(scoreInput{fronts: plain, backs: renumber([]PageFact{page(0), page(0), page(0)}), gap: 40 * time.Second,
		prior: OrderReversed})
	if s.Pair < minPairScore || s.BacksEvidence {
		t.Fatalf("pair %d evidence %v: two front-only scans a minute apart need backs evidence", s.Pair, s.BacksEvidence)
	}
}

// A sheet-fed scanner crops each side on its own: the same A4 sheets come out 568–595 points wide,
// and an empty back may be cropped to anything. Such a pair is still a pair; A5 against A4 is not.
func TestScorePairScannerCropping(t *testing.T) {
	w := func(x int) func(*PageFact) { return func(p *PageFact) { p.W, p.H = x, 822 } }
	fronts := renumber([]PageFact{page(0, w(568)), page(0, w(568)), page(0, w(572)), page(0, w(568)),
		page(0, w(572)), page(0, w(568)), page(0, w(576)), page(0, w(576))})
	backs := renumber([]PageFact{page(0, w(572), blank), page(0, w(572)), page(0, w(576)), page(0, w(595), blank),
		page(0, w(576), blank), page(0, w(595)), page(0, w(595)), page(0, w(595))})
	s := scorePair(scoreInput{fronts: stripModel(fronts), backs: stripModel(backs), gap: time.Minute, prior: OrderReversed})
	for _, sg := range s.Signals {
		if sg.Code == SigSizesClash {
			t.Fatalf("cropping counted as a size clash: %+v", s.Signals)
		}
	}
	if s.Pair < minPairScore || !s.BacksEvidence || s.Chosen != OrderReversed {
		t.Fatalf("pair %d evidence %v order %s, want a reversed pair: %+v", s.Pair, s.BacksEvidence, s.Chosen, s.Signals)
	}

	a5Backs := renumber([]PageFact{page(0, a5, blank), page(0, a5), page(0, a5), page(0, a5, blank),
		page(0, a5), page(0, a5), page(0, a5), page(0, a5)})
	s = scorePair(scoreInput{fronts: stripModel(fronts), backs: stripModel(a5Backs), gap: time.Minute, prior: OrderReversed})
	if s.Pair >= minPairScore {
		t.Fatalf("A5 backs behind A4 fronts scored %d: %+v", s.Pair, s.Signals)
	}
}
