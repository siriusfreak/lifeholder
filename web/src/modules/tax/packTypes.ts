import type { ComponentType, LazyExoticComponent } from 'react'
import type { TaxOverview } from '../../gen/lifeholder/tax/v1/tax_pb.ts'

// What a country pack's tax system adds to the tax pages (packSlot.tsx, ADR 0006 §6). Type-only,
// so a pack's definition imports nothing of the tax module at run time.

// What a pack's section or card is given: the year's overview (the year, its persons, ...).
export interface TaxSlotProps {
  ov: TaxOverview
}

type SlotComponent = LazyExoticComponent<ComponentType<TaxSlotProps>> | ComponentType<TaxSlotProps>

// The pages with sections (paths.ts VIEWS but the summary).
export type TaxPage = 'expenses' | 'declaration' | 'year'

// The places in the core's sections where a pack adds cards: under the findings of
// Декларация → проверки.
export type TaxCardSlot = 'declaration.checks'

export interface TaxPack {
  // The tax system's jurisdiction (TaxCatalogue.jurisdiction, "DE"); the pack's folder is its
  // lower case.
  jurisdiction: string
  // The sections the pack renders, by page and the catalogue's section key. The catalogue lists
  // them, with their labels, among the page's sections.
  sections?: Partial<Record<TaxPage, Readonly<Record<string, SlotComponent>>>>
  // The cards the pack adds to a section of the core.
  cards?: Partial<Record<TaxCardSlot, SlotComponent>>
  // Short names of forms (TaxFinding.form) for a finding's chip; a form without one shows its key.
  formChips?: Readonly<Record<string, string>>
}
