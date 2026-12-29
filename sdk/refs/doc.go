// Package refs resolves subject references (document, email, transaction, ...) into citations and
// evidence links shown in chat answers and tax items.
//
// A subject kind is a core kind, with a value of lifeholder.common.v1.RecordKind, or a kind a pack
// or plugin declares (KindSpec, RecordKindsProvider), which the API writes as
// RECORD_KIND_EXTENSION with Ref.kind_name (ADR 0002 §4). KindSet is the record kinds of one
// composition.
//
// Stability: experimental
package refs
