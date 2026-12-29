// Package vocab is the registry of open value sets (ADR 0002 §3): the columns whose values name a
// provider, a file format, a country concept or a record kind, which units extend without a core
// migration.
//
// The database keeps only a value's shape (a CHECK per column); a write checks the value against
// this registry. A module that owns a column declares its Set (SetsProvider) with exactly the
// values its CHECK listed before (Provider); a pack or plugin adds its own keys to a set through
// Provider. New builds the registry of one composition and refuses what would make it ambiguous:
// a set or key declared twice (both units named, ADR 0002 §6), a key of the wrong shape, a pack
// key in another pack's namespace.
//
// Namespaces. In a Namespaced set a pack writes "<pack>:<key>" ("nl:zorgkosten"); a key without
// a namespace is the owning module's: a core value or a legacy German one stored before packs
// existed, never rewritten. In the other sets a key is a provider's name ("enablebanking",
// "postnl"), unprefixed.
//
// Reading never checks: a stored key that no enabled unit registers (a removed plugin's rows) is
// shown as unavailable and listed by the orphan report (Orphans, Stored; syshealth's "vocabulary
// orphans").
//
// Until the composition root hands a module the registry (Consumer), the module checks its own
// sets and keys (Holder): a module built alone, in a test or by a root that does not wire the
// registry yet, behaves exactly as before.
//
// Stability: experimental
package vocab
