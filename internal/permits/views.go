package permits

import (
	"context"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// What both APIs show alike (ARCH-V2 §7.2: /api/permits and lifeholder.permits.v1 serve the same
// use cases, so this lives here once).

// shown is the document as the caller may see it: the spouse sees a shared item, not the owner's
// bookkeeping about it (the person it is filed under, the hint, the source document, the notes).
func (v DocumentView) shown() Document {
	d := v.Document
	if !v.Mine {
		d.HolderID, d.HolderHint, d.DocumentID, d.Notes = nil, "", nil, ""
	}
	return d
}

// InitialReadiness is a person's readiness before the next overview computes it (a holder just
// added or saved), under the caller's household's law.
func (s *Service) InitialReadiness(ctx context.Context, sc scope.Scope) Readiness {
	return s.legalFor(ctx, sc).of().Initial()
}
