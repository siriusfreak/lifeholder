import { Suspense } from 'react'
import { Skeleton } from '../../ui/kit/QueryState.tsx'
import { useCatalogue } from './catalogue.tsx'
import type { TaxCardSlot, TaxPack, TaxPage, TaxSlotProps } from './packTypes.ts'

// The jurisdiction slot of the tax pages (ADR 0006 §6). The core renders what every tax system
// has (the summary, the registers, the items, the sheet, the findings, the parameters); a country
// pack's tax system brings its own sections and cards in web/src/packs/<country>/tax/pack.ts, and
// the year's catalogue (TaxCatalogue.jurisdiction) picks the pack. The folder is the jurisdiction
// in lower case, so the German pack is packs/de and serves "DE". A pack's definition is small and
// loaded with the tax pages; its sections and cards are lazy components, fetched when shown.

type PackModule = { default: TaxPack }

// Validates the packs found: a pack's jurisdiction is its folder's name, once.
export function collectTaxPacks(found: Record<string, PackModule>): ReadonlyMap<string, TaxPack> {
  const out = new Map<string, TaxPack>()
  for (const [path, m] of Object.entries(found)) {
    const folder = /\/packs\/([^/]+)\/tax\/pack\.ts$/.exec(path)?.[1] ?? ''
    const p = m.default
    if (p.jurisdiction !== folder.toUpperCase())
      throw new Error(`tax pack ${path} declares jurisdiction "${p.jurisdiction}"`)
    if (out.has(p.jurisdiction)) throw new Error(`tax pack ${p.jurisdiction} twice`)
    out.set(p.jurisdiction, p)
  }
  return out
}

const PACKS = collectTaxPacks(
  import.meta.glob<PackModule>('../../packs/*/tax/pack.ts', { eager: true }),
)

// The pack of a jurisdiction ("DE"), if the build has one.
export function taxPack(jurisdiction: string | undefined): TaxPack | undefined {
  return jurisdiction ? PACKS.get(jurisdiction) : undefined
}

// The pack of the year the tax page shows (its catalogue's jurisdiction).
export function useTaxPack(): TaxPack | undefined {
  return taxPack(useCatalogue().data?.jurisdiction)
}

// The sections of page any pack of the build renders: an address may name one before the year's
// catalogue says which pack the year has.
export function packSections(page: TaxPage, packs: Iterable<TaxPack> = PACKS.values()): string[] {
  const out = new Set<string>()
  for (const p of packs) for (const k of Object.keys(p.sections?.[page] ?? {})) out.add(k)
  return [...out]
}

// The short name the year's pack gives a finding's form on its chip (DE: Haushaltsnahe → §35a),
// else the form's key. Own keys only: a form named like an Object.prototype member ("constructor")
// is a form like any other.
export function formChip(pack: TaxPack | undefined, form: string): string {
  const chips = pack?.formChips
  return (chips && Object.hasOwn(chips, form) ? chips[form] : undefined) ?? form
}

// The section of page the year's pack renders under key, or null when it has none.
export function PackSection({
  pack,
  page,
  section,
  ...props
}: TaxSlotProps & { pack: TaxPack | undefined; page: TaxPage; section: string }) {
  const sections = pack?.sections?.[page]
  const Section = sections && Object.hasOwn(sections, section) ? sections[section] : undefined
  if (!Section) return null
  return (
    <Suspense fallback={<Skeleton rows={6} />}>
      <Section {...props} />
    </Suspense>
  )
}

// The cards the year's pack adds to a section of the core, or nothing.
export function PackCards({
  pack,
  slot,
  ...props
}: TaxSlotProps & { pack: TaxPack | undefined; slot: TaxCardSlot }) {
  const Cards = pack?.cards?.[slot]
  if (!Cards) return null
  return (
    <Suspense fallback={<Skeleton rows={4} />}>
      <Cards {...props} />
    </Suspense>
  )
}
