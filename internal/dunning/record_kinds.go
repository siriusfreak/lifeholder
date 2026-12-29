package dunning

import platformrefs "github.com/siriusfreak/lifeholder/sdk/refs"

// RecordKinds implements platformrefs.RecordKindsProvider (ADR 0002 §5a): a dunning letter is read from
// its owner's mail and never becomes household-visible, wherever it is linked or indexed; the
// database checks stay the backstop.
func (m *Module) RecordKinds() []platformrefs.KindSpec {
	return []platformrefs.KindSpec{{Name: SubjectLetter, PrivateOnly: true}}
}
