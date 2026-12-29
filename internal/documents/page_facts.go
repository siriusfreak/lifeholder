package documents

import (
	"encoding/json"
	"math"

	"github.com/siriusfreak/lifeholder/internal/documents/pdfops"
)

// PageFacts are the per-page facts of a PDF the duplex detector reads (§9.69): numbers and
// booleans only, never text (the column refuses any string value). The deterministic part comes
// from the file (pdfops); the model part from the page model's single call (document_pages.v2),
// when it ran.
type PageFacts struct {
	// V is the format version.
	V int `json:"v"`
	// Model: the model part is filled (the page model answered for this file).
	Model bool       `json:"model"`
	Pages []PageFact `json:"pages"`
}

// pageFactsVersion is the current PageFacts.V.
const pageFactsVersion = 1

// PageFact is one page. Pointers are the model's answers (nil = not asked or not printed).
type PageFact struct {
	N     int  `json:"n"`
	Blank bool `json:"blank"`
	// Ink is the highest ink ratio of the page's images (0..1, rounded).
	Ink float64 `json:"ink"`
	// W and H are the page size in points (rounded), Rot its /Rotate.
	W   int `json:"w"`
	H   int `json:"h"`
	Rot int `json:"rot"`

	First        *bool `json:"first,omitempty"`
	Printed      *int  `json:"pp,omitempty"`
	PrintedTotal *int  `json:"pt,omitempty"`
	StartsMid    *bool `json:"sm,omitempty"`
	EndsMid      *bool `json:"em,omitempty"`
	UpsideDown   *bool `json:"ud,omitempty"`
}

// factsFromPages builds the deterministic facts from pdfops pages and the blank set.
func factsFromPages(pages []pdfops.Page, blank map[int]bool) PageFacts {
	out := PageFacts{V: pageFactsVersion, Pages: make([]PageFact, len(pages))}
	for i, p := range pages {
		ink := 0.0
		for _, r := range p.Inks {
			ink = max(ink, r)
		}
		out.Pages[i] = PageFact{N: p.N, Blank: blank[p.N], Ink: math.Round(ink*1e4) / 1e4,
			W: int(math.Round(p.W)), H: int(math.Round(p.H)), Rot: p.Rot}
	}
	return out
}

// withVerdicts adds the model's per-page answers (numbers and booleans only; titles and senders
// stay in the proposal, never here).
func (f *PageFacts) withVerdicts(vs []pageVerdict) {
	f.Model = true
	for _, v := range vs {
		if v.Page < 1 || v.Page > len(f.Pages) {
			continue
		}
		p := &f.Pages[v.Page-1]
		first := v.FirstPage
		p.First = &first
		p.Printed, p.PrintedTotal = boundedInt(v.PrintedPage), boundedInt(v.PrintedTotal)
		if p.Printed != nil && p.PrintedTotal != nil && *p.Printed > *p.PrintedTotal {
			p.Printed, p.PrintedTotal = nil, nil
		}
		p.StartsMid, p.EndsMid, p.UpsideDown = v.StartsMid, v.EndsMid, v.UpsideDown
	}
}

func boundedInt(v *int) *int {
	if v == nil || *v < 1 || *v > 999 {
		return nil
	}
	n := *v
	return &n
}

// blanks lists the blank pages (1-based).
func (f PageFacts) blanks() []int {
	out := []int{}
	for _, p := range f.Pages {
		if p.Blank {
			out = append(out, p.N)
		}
	}
	return out
}

func (f PageFacts) marshal() ([]byte, error) { return json.Marshal(f) }

// factsOf decodes stored facts (nil when none, unreadable or of an unknown version).
func factsOf(raw json.RawMessage) *PageFacts {
	if len(raw) == 0 {
		return nil
	}
	var f PageFacts
	if json.Unmarshal(raw, &f) != nil || f.V != pageFactsVersion || len(f.Pages) == 0 {
		return nil
	}
	return &f
}

// withProposalBlanks adds the blank pages of d's waiting clean-up proposal to f (the pages job's
// blank set also counts the model's blank pages without text, which the file alone may miss on a
// noisy scan). f is not changed; nil stays nil.
func withProposalBlanks(d Document, f *PageFacts) *PageFacts {
	if f == nil || d.PagesState == nil || *d.PagesState != PagesProposed {
		return f
	}
	prop := proposalOf(d.PagesProposal)
	if prop == nil || prop.Pages != len(f.Pages) || len(prop.Blank) == 0 {
		return f
	}
	out := *f
	out.Pages = append([]PageFact(nil), f.Pages...)
	for _, b := range prop.Blank {
		if b >= 1 && b <= len(out.Pages) {
			out.Pages[b-1].Blank = true
		}
	}
	return &out
}
