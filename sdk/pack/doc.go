// Package pack is the country-pack registry of ADR 0004 §1 and §4: what a pack is (Pack, its
// Manifest), how it contributes (Registrar: its regions, its data catalogues and typed
// contributions to the core's contribution points), which packs an installation enables
// (LIFEHOLDER_PACKS, Select) and how a module asks for the contribution of the caller's household's
// pack (Get, with the module's country-neutral default when there is none).
//
// The lifecycle:
//
//  1. A pack registers itself from its package's init (Register), like database/sql drivers: the
//     binary's build profile decides which packs are compiled in (the blank import of packs/de in
//     the composition root).
//  2. At the start, after the core migrations, the composition root decides which compiled packs
//     run (Select): LIFEHOLDER_PACKS when set ("none" for an installation without packs),
//     otherwise the countries of the existing households, where a household with an empty country
//     counts as DE (every installation from before packs is German), or, on a fresh database, the
//     country its first household will get (HOUSEHOLD_COUNTRY, else the built-in default). Two
//     packs at once need LIFEHOLDER_MULTI_COUNTRY=1 (one country per installation until the
//     per-household stage C1).
//  3. Enable runs each selected pack's Contribute, loads and validates its catalogues with the
//     kinds the binary's modules declare (a broken file stops the start, naming the pack, the file
//     and the entry), registers its regions with the region port and enables exactly the selected
//     countries there, so region.Default is the default of the only enabled pack and a household of
//     another country runs on the neutral region. Packs are enabled only at startup: a running
//     process never gains or loses one.
//  4. Modules read the household's pack through a Resolver (Set.Household over the identity
//     settings): Get[T] returns the pack's contribution of type T, false when the household's
//     country has no enabled pack or the pack does not implement T. false is a normal state; every
//     consumer has a country-neutral default (weekends only, EU consumer rules, no tax system, the
//     core category tree, English prompts without a country fragment), which is what the core
//     profile, without packs, runs on.
//
// Rules for imports (ADR 0004 §6, archtest packs_imports_test.go): packs/<p>/** may import
// internal/platform/**, internal/<m>/port and, during R2, internal/tax, internal/payroll and
// internal/invest for the adapters; no core package imports packs/**; packs do not import each
// other.
//
// Stability: experimental
package pack
