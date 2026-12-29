# Writing units

A **unit** is a core module, a country pack or a plugin (ADR 0001 §1). These pages are for people who write one.

| Page | For |
|---|---|
| [Plugin guide](plugin-guide.md) | an integration or an optional feature: manifest, `Build`, ports and contributions, ledgers, tools and taint, the trust rules, testing, the release checklist |
| [Pack guide](pack-guide.md) | a country: manifest, regions, catalogues, regimes, tax and payroll systems, prompts and glossary, tests, maintenance |
| [Verification policy](verification-policy.md) | legal values: sources, `status` and `verified`, who may mark a value verified |
| [Reference](reference/README.md) | generated from the Go declarations: manifest fields, the unit contract, capabilities, extension points, catalogue schemas, vocabulary sets |
| [Packs](../packs/) | one page per pack: scope, coverage, gaps, maintainers, yearly calendar ([de](../packs/de.md)) |

The reference is written by `go run ./cmd/lhgen docs`; `cmd/lhgen/docs_test.go` fails in CI while the committed
reference differs from what the generator writes, so a change to a declaration (a new capability, a catalogue
kind's field, a vocabulary set, a doc comment) regenerates it in the same commit.

Decisions behind all of this: [docs/adr/](../adr/README.md), ADR 0001 to 0011; the plan: [docs/roadmap.md](../roadmap.md).
