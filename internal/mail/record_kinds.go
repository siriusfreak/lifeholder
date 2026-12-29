package mail

import "github.com/siriusfreak/lifeholder/sdk/refs"

// RecordKinds implements refs.RecordKindsProvider (ADR 0002 §5a): an email never becomes
// household-visible, wherever it is linked or indexed. The shared writers (case items, comments,
// chunks, evidence links through the SDK's port) refuse or keep private a household-visible row of
// it; the database checks on those tables stay the backstop.
func (m *Module) RecordKinds() []refs.KindSpec {
	return []refs.KindSpec{{Name: SubjectEmail, PrivateOnly: true}}
}
