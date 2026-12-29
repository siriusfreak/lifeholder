// Package taxsys is the seam between the tax engine and a jurisdiction's tax law (ADR 0006).
//
// The engine (internal/tax) keeps tax years, items, findings and their lifecycle, the registers,
// fact gathering, deadline announcement and the agent tools. A System computes a household's year,
// evaluates its own rules over a Snapshot the engine gathered, fills the worksheet, lists its
// deadlines and the instalments its notices set. Each system keeps its own rule context, so no
// country's internals become an exported API.
//
// Phase A (ADR 0006 §2) wraps today's German code as the system "DE" in package tax and routes the
// engine through it without changing any result. The interface grows with the work packages that
// need each part:
//
//   - T2: Validate (validate.go), the region rules (ADR 0005) as a parameter of Deadlines and
//     Prepayments, and the read-both forms of namespaced rule ids (ruleid.go);
//   - T4: Catalogue and Texts (catalogue.go);
//   - T6: FactNeeds and a FactSet in the Snapshot (facts.go), parameter-state findings;
//   - T8: UnitPolicy and the tax unit in the Snapshot and Deadlines (units.go).
//
// Until T6 and T8, a system reads the snapshot it needs from Snapshot.Native, which the engine
// fills with that system's own type.
//
// Stability: experimental
package taxsys
