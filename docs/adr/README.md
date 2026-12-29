# Architecture Decision Records: plugins, country packs, households (R2) and the Netherlands frame (R3)

These records describe how lifeholder grows from a single-country, single-household-shape application into a core
with plugins and country packs, without breaking existing installations at any step.

| ADR | Title | Status |
|---|---|---|
| [0001](0001-plugin-sdk.md) | Plugin SDK, the unit model and optional modules | Proposed |
| [0002](0002-registries-for-closed-lists.md) | Registries instead of closed lists, CHECKs and enums | Proposed |
| [0003](0003-migration-ledgers.md) | One migration ledger per source | Proposed |
| [0004](0004-country-packs.md) | Country packs, catalogues, regimes and per-household selection | Proposed |
| [0005](0005-region-port.md) | The region port: legal calendars and deadline rules | Proposed |
| [0006](0006-tax-system-seam.md) | The tax system seam, tax units and facts | Proposed |
| [0007](0007-payroll-pack.md) | Payroll parsers per pack and generic payslip figures | Proposed |
| [0008](0008-household-members.md) | Households of 1..N members | Proposed |
| [0009](0009-locales.md) | Locales, translations and full-text search languages | Proposed |
| [0010](0010-private-overlay.md) | Distributions and private overlays | Proposed |
| [0011](0011-schema-evolution-and-rollback.md) | Schema evolution, rollback and rehearsal | Proposed |

The implementation order is in [../roadmap.md](../roadmap.md).

### Completeness review, 2026-12-24

The records were checked against the code map (closed lists, module classification, integrations, the NL MVP,
household-of-two sites, owner continuity, i18n, search, prompts, plugin security, testing, author docs). A sample of
anchors was verified against the tree of that day; one was wrong (`buf.gen.yaml`) and is fixed. What was added:

- **0001:** §7 trust rules for units (tool names, scopes, autonomy cap, LLM, egress, secrets, export coverage, parse
  sandbox, provenance); §9 the provider-redirect exception to "RPC-only"; §12 the author kit.
- **0002:** lists 25-26 (polymorphic subject kinds, Google-shaped columns); more value sets in §3; §5a private-only
  record kinds.
- **0004:** language-keyed core data; the first-upgrade and fresh-install rules for enabling packs; the tax registers
  gated by jurisdiction; §9 testing a pack; §10 docs, verification policy and yearly maintenance.
- **0006:**
  - §4: all 20 member-count lines, and `NULLS NOT DISTINCT`;
  - §5: value origins and entered 1 January values, box 3 asset classification, the broker certificate extractor;
  - §6: registers in the catalogue, agent tools and prompts;
  - §8: expat caveats (partial non-resident option, movers, foreign withholding tax);
  - §10: tax case files per year.
- **0008:** missing two-member sites (emergency release, "partner" labels, comment reviewers); the guarded approval
  policy change; rotation storage; §6a emergency recipients; leaving a household (not designed, owner decision).
- **0009:** content languages as a third axis; documents for third parties in the pack's legal language; every
  Postgres text-search configuration mapped and tested; query expansion over the content languages.
- **0010:** step 1 of the overlay move runs early; hook points are a compatibility surface until then.

## Conventions used in these records

- **Anchors** are `path:line` in the tree at the start of this work. They were taken before the first public release
  and drift as the code changes; the path and the symbol named next to them are the stable part. Since F10 (wave 7e)
  `internal/platform/<pkg>` of a package the SDK publishes is `sdk/<pkg>` (the list is `movedPlatform` in
  `internal/archtest/sdk_module_test.go`); `internal/platform` keeps config, prompts, regimes, verify, investtax,
  payrollsys, restbridge, the `region/de` alias and the deprecated aliases of five moved packages.
- **"Unit"** is the common word for a core module, a country pack or a plugin (ADR 0001).
- **Namespaced values** use `<pack>:<key>` (colon = namespace, dot = hierarchy inside a key): `de:R010`,
  `nl:zorgkosten`, `nl:box3.tax`. A value without a namespace is either a core value or a legacy German value that
  existed before packs (ADR 0002).
- **`[V]`** marks a legal fact or number that must be verified against an official source before it is marked
  `verified: true` in a pack. Unverified values ship visibly flagged, never silently.
- **Expand / contract**: every schema change ships first in a form the previous release can run on, and is tightened
  at least one release later (ADR 0011). "Rollback" always means "start the previous image on the migrated database";
  goose Down migrations never run in production.

## Principles shared by all records

1. **An installation keeps working after every merge.** Defaults reproduce today's behaviour; renamed configuration
   keys keep their old names as aliases for at least one release.
2. **Abstract only what two countries fill.** An interface enters the core only if Germany (as implemented) and the
   Netherlands both implement it without stubs; Austria and Belgium serve as a third-country sanity check
   (ADR 0004). Everything else is pack-owned code or pack data.
3. **A mechanism ships with its first real user**, and every refactor is proven by a golden test that must not change
   (composition golden, German tax golden, `lifeholder verify` snapshots).
4. **The server is the boundary.** The web UI hides what is disabled as a courtesy; the API refuses it.
