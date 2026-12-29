// What a country pack's tax sections and cards (web/src/packs/<country>/tax) may use of the tax
// module: the slot's types, the amounts of the tax messages, the links of a year's records and
// laws, the addresses of the tax pages, the catalogue and the refresh after a change. A pack
// imports the tax module only through this file.

export { type Catalogue, useCatalogue } from './catalogue.tsx'
export type { TaxCardSlot, TaxPack, TaxPage, TaxSlotProps } from './packTypes.ts'
export { EvidenceLink, LawLink } from './parts.tsx'
export { taxPath } from './paths.ts'
export { amt, num, useInvalidateTax } from './rpc.ts'
