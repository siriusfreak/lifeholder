import { useQuery } from '@connectrpc/connect-query'
import { createContext, useContext, useEffect, useRef } from 'react'
import { useMe } from '../../app/me.ts'
import {
  type CatalogueChoice,
  type CatalogueEntry,
  type EstimateLine,
  type TaxCatalogue,
  TaxService,
} from '../../gen/lifeholder/tax/v1/tax_pb.ts'
import { useInvalidateTax } from './rpc.ts'

// The year's tax catalogue (ADR 0006 §6, TaxService.GetTaxCatalogue): the item categories, forms,
// purchase line categories with their subcategories, depreciation methods, insurance types,
// deadline kinds, summary lines, sections, parameters and the choices of a year and its persons
// the year's tax system declares, with their labels in the caller's language. The tax pages read
// their lists and labels here instead of constants of their own; TaxPage loads it with the
// overview and provides it to the views.

// The flags of a catalogue entry (taxsys.Flag*).
export const FLAG = {
  perPerson: 'per_person',
  qualifyingPart: 'qualifying_part',
  ruleOnly: 'rule_only',
  credit: 'credit',
  hideZero: 'hide_zero',
  personOnly: 'person_only',
  listed: 'listed',
  deductible: 'deductible',
} as const

export type Flag = (typeof FLAG)[keyof typeof FLAG]

export function useTaxCatalogue(year: number, enabled = true) {
  return useQuery(TaxService.method.getTaxCatalogue, { year }, { enabled })
}

// The catalogue's labels, like the findings' texts, are in the member's stored language
// (users.locale), not in the dictionary's. A language switch is stored by UpdateMe, whose answer
// replaces the cached Me: then the tax queries are fetched again, so no label stays in the old
// language.
export function useLabelsFollowLocale(): void {
  const tag = useMe().data?.localeTag
  const invalidate = useInvalidateTax()
  const seen = useRef(tag)
  useEffect(() => {
    if (tag === undefined) return
    if (seen.current !== undefined && seen.current !== tag) void invalidate()
    seen.current = tag
  }, [tag, invalidate])
}

export function hasFlag(e: Pick<CatalogueEntry, 'flags'> | undefined, flag: Flag): boolean {
  return e?.flags.includes(flag) ?? false
}

// What a person may pick from a list: the entries the system's rules alone write are left out.
export function pickable(es: readonly CatalogueEntry[]): CatalogueEntry[] {
  return es.filter((e) => !hasFlag(e, FLAG.ruleOnly))
}

function find(es: readonly CatalogueEntry[] | undefined, key: string): CatalogueEntry | undefined {
  return es?.find((e) => e.key === key)
}

// Catalogue is the year's catalogue with its look-ups. A key the catalogue does not list (or a
// catalogue not loaded) shows as itself.
export interface Catalogue {
  data: TaxCatalogue | undefined
  entry(list: readonly CatalogueEntry[] | undefined, key: string): CatalogueEntry | undefined
  category(key: string): string
  form(key: string): string
  lineCategory(key: string): string
  insuranceType(key: string): string
  // The subcategories a person may pick for a purchase line category.
  subcategories(lineCategory: string): readonly CatalogueEntry[]
  // The summary line of key, and the variant's lines in the order the summary shows them.
  summaryLine(key: string): CatalogueEntry | undefined
  summary(lines: readonly EstimateLine[]): { line: EstimateLine; entry: CatalogueEntry }[]
  // A parameter's entry (its label and the label's language) by TaxParam.key.
  param(key: string): CatalogueEntry | undefined
  // The choices of a year ("year") or a person ("person"), in the system's order, and the entry of
  // one of a choice's options.
  choices(scope: 'year' | 'person'): readonly CatalogueChoice[]
  option(choice: CatalogueChoice, key: string): CatalogueEntry | undefined
  // The sections of page the year's system fills, in its order and with its labels: those of
  // known (the sections the page has views for) that the catalogue lists. Without a catalogue,
  // every known section by its key.
  sections<S extends string>(page: string, known: readonly S[]): { key: S; label: string }[]
}

export function catalogueOf(data: TaxCatalogue | undefined): Catalogue {
  const label = (es: readonly CatalogueEntry[] | undefined, key: string) =>
    find(es, key)?.label || key
  return {
    data,
    entry: find,
    category: (k) => label(data?.categories, k),
    form: (k) => label(data?.forms, k),
    lineCategory: (k) => label(data?.lineCategories, k),
    insuranceType: (k) => label(data?.insuranceTypes, k),
    subcategories: (k) => find(data?.lineCategories, k)?.children ?? [],
    summaryLine: (k) => find(data?.summaryLines, k),
    summary: (lines) => {
      const out: { line: EstimateLine; entry: CatalogueEntry }[] = []
      for (const entry of data?.summaryLines ?? []) {
        const line = lines.find((l) => l.key === entry.key)
        if (line) out.push({ line, entry })
      }
      return out
    },
    param: (k) => find(data?.params, k),
    choices: (scope) => (data?.choices ?? []).filter((c) => c.scope === scope),
    option: (c, k) => find(c.options, k),
    sections: (page, known) => {
      if (!data) return known.map((key) => ({ key, label: key }))
      const out: { key: (typeof known)[number]; label: string }[] = []
      for (const e of data.sections) {
        const key = known.find((k) => k === e.key)
        if (e.parent === page && key !== undefined) out.push({ key, label: e.label })
      }
      return out
    },
  }
}

const CatalogueContext = createContext<Catalogue>(catalogueOf(undefined))

export const CatalogueProvider = CatalogueContext.Provider

// The catalogue of the year the tax page shows.
export function useCatalogue(): Catalogue {
  return useContext(CatalogueContext)
}
