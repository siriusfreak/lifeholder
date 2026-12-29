package share

import "github.com/google/uuid"

// What both APIs read and show alike (ARCH-V2 §7.2: /api/share and lifeholder.share.v1 serve the
// same use cases, so this lives here once).

// bundleRequest is a new bundle as a person sends it; nil is unset.
type bundleRequest struct {
	// Lang is the deprecated enum's value, LangTag the BCP 47 tag; the tag wins, and both given
	// must agree.
	Title, Note, Lang, LangTag, PIN *string
	Recipient, Purpose              string
	Days                            *int
	// Watermark: unset is on.
	Watermark              *bool
	Documents, ConfirmMail []uuid.UUID
	Summaries              []SummaryRef
}

func (r bundleRequest) input() Input {
	in := Input{Title: deref(r.Title), Recipient: r.Recipient, Purpose: r.Purpose, Note: deref(r.Note), Lang: deref(r.Lang),
		Days: deref(r.Days), PIN: deref(r.PIN), Watermark: r.Watermark == nil || *r.Watermark, Documents: r.Documents,
		ConfirmMail: r.ConfirmMail, Summaries: r.Summaries}
	if r.LangTag != nil {
		in.Lang = *r.LangTag
		if r.Lang != nil {
			in.langEnum = *r.Lang
		}
	}
	return in
}

func deref[T any](p *T) T {
	var z T
	if p == nil {
		return z
	}
	return *p
}
