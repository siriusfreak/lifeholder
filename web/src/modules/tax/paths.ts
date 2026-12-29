// The addresses of «Бумаги и дела → Налоги» (PLAN §2.2): four views of one year instead of the 14
// views of ?view=, each with its sections as a path segment:
//
//   /papers/tax/:year/summary
//   /papers/tax/:year/expenses/(purchases|workroom|trips|insurances|medical|unterhalt|nebenkosten)
//   /papers/tax/:year/declaration/(items|sheet|checks)
//   /papers/tax/:year/year/(params|<the year's pack's sections>)
//
// The sections listed here are the core's; a country pack's tax system adds its own (packSlot.tsx:
// the German one bescheid and simulator under «Год»), which an address names alike.
//
// A record opens with ?open=<kind>:<id> on its section (OPEN_SECTIONS): tax_item on Декларация →
// позиции, tax_finding on Декларация → проверки, tax_trip, tax_purchase_line, tax_insurance,
// tax_unterhalt_recipient and tax_nebenkosten on their sections of Расходы. The old addresses (/tax?year=&view=&item=&finding=, /nebenkosten,
// ?open= on /papers/tax) redirect here (legacyTarget); this file is plain data so the manifest
// and the tests can use it without the pages.

export const TAX_BASE = '/papers/tax'

export const VIEWS = ['summary', 'expenses', 'declaration', 'year'] as const
export type View = (typeof VIEWS)[number]

export const SECTIONS = {
  summary: [],
  expenses: ['purchases', 'workroom', 'trips', 'insurances', 'medical', 'unterhalt', 'nebenkosten'],
  declaration: ['items', 'sheet', 'checks'],
  year: ['params'],
} as const satisfies Record<View, readonly string[]>

export type ExpenseSection = (typeof SECTIONS.expenses)[number]
export type DeclarationSection = (typeof SECTIONS.declaration)[number]
// A section of «Год»: the core's parameters or a section of the year's pack.
export type YearSection = (typeof SECTIONS.year)[number] | (string & {})
export type Section = ExpenseSection | DeclarationSection | YearSection

// The shape of a section key (the catalogue's, taxsys sectionKey): what an address may name.
const SECTION_KEY = /^[a-z][a-z0-9_]{0,39}$/

export const MIN_YEAR = 2020
export const MAX_YEAR = 2100

export function isView(v: string | undefined): v is View {
  return (VIEWS as readonly string[]).includes(v ?? '')
}

// isSection: s is a section of view the core has.
export function isSection(view: View, s: string | undefined): s is Section {
  return (SECTIONS[view] as readonly string[]).includes(s ?? '')
}

// The section a view opens with; Расходы has none (its index lists the sections).
export function defaultSection(view: View): Section | undefined {
  return view === 'declaration' ? 'items' : view === 'year' ? 'params' : undefined
}

// A year as written in an address, or null.
export function parseYear(v: string | null | undefined): number | null {
  if (!v || !/^\d{4}$/.test(v)) return null
  const n = Number(v)
  return n >= MIN_YEAR && n <= MAX_YEAR ? n : null
}

type Query = URLSearchParams | Record<string, string> | undefined

// The address of a view (and section) of a year, with its query. A section of a view without
// sections, or one that is no section key, is left out.
export function taxPath(year: number, view: View = 'summary', section?: Section, query?: Query) {
  const parts = [TAX_BASE, String(year), view]
  if (section && view !== 'summary' && SECTION_KEY.test(section)) parts.push(section)
  const q = new URLSearchParams(query instanceof URLSearchParams ? query : (query ?? {}))
  const s = q.toString()
  return s ? `${parts.join('/')}?${s}` : parts.join('/')
}

// The year to open by default: the last finished year (the one being filed), else the newest.
export function defaultYear(
  years: readonly { year: number }[],
  now = new Date(),
): number | undefined {
  const sorted = [...years].sort((a, b) => b.year - a.year)
  return (sorted.find((y) => y.year < now.getFullYear()) ?? sorted[0])?.year
}

// The year of the list nearest to y (a year without parameters falls back to one that has them).
export function nearestYear(years: readonly number[], y: number): number | undefined {
  let best: number | undefined
  for (const x of years) {
    if (best === undefined || Math.abs(x - y) < Math.abs(best - y)) best = x
  }
  return best
}

// The 14 views of the old page (?view=) and where each lives now (bescheid and simulator are the
// German pack's sections).
export const OLD_VIEWS: Readonly<Record<string, readonly [View, Section?]>> = {
  summary: ['summary'],
  purchases: ['expenses', 'purchases'],
  arbeitszimmer: ['expenses', 'workroom'],
  trips: ['expenses', 'trips'],
  insurances: ['expenses', 'insurances'],
  medical: ['expenses', 'medical'],
  unterhalt: ['expenses', 'unterhalt'],
  nebenkosten: ['expenses', 'nebenkosten'],
  items: ['declaration', 'items'],
  sheet: ['declaration', 'sheet'],
  checks: ['declaration', 'checks'],
  params: ['year', 'params'],
  bescheid: ['year', 'bescheid'],
  simulator: ['year', 'simulator'],
}

const OPEN = 'open'

// The section each kind of record opens on (?open=<kind>:<id>).
export const OPEN_SECTIONS: Readonly<Record<string, readonly [View, Section]>> = {
  tax_item: ['declaration', 'items'],
  tax_finding: ['declaration', 'checks'],
  tax_trip: ['expenses', 'trips'],
  tax_purchase_line: ['expenses', 'purchases'],
  tax_insurance: ['expenses', 'insurances'],
  tax_unterhalt_recipient: ['expenses', 'unterhalt'],
  tax_nebenkosten: ['expenses', 'nebenkosten'],
}

// own is rec[key] when rec has key of its own (not inherited from Object.prototype).
function own<V>(rec: Readonly<Record<string, V>>, key: string): V | undefined {
  return Object.hasOwn(rec, key) ? rec[key] : undefined
}

// Where an old address of the tax page goes: its ?year= (when the list has it, else the default
// year), its ?view=, and the record it named — ?item= becomes ?open=tax_item: on the items,
// ?finding= ?open=tax_finding: on the checks, the purchases' ?line= ?open=tax_purchase_line: and
// the insurances' ?ins= ?open=tax_insurance:, and ?open= of a tax kind picks its section. The
// other parameters (?scope=) stay.
export function legacyTarget(search: string, years: readonly number[], fallback: number): string {
  const p = new URLSearchParams(search)
  const asked = parseYear(p.get('year'))
  const year = asked !== null && years.includes(asked) ? asked : fallback
  // Own keys only: ?view=constructor or ?open=__proto__:x must not reach Object.prototype.
  let [view, section] = own(OLD_VIEWS, p.get('view') ?? '') ?? (['summary'] as const)
  const named: [string, string][] = [
    ['item', 'tax_item'],
    ['finding', 'tax_finding'],
    ['line', 'tax_purchase_line'],
    ['ins', 'tax_insurance'],
  ]
  for (const [key, kind] of named) {
    const id = p.get(key)
    p.delete(key)
    if (id && !p.has(OPEN)) p.set(OPEN, `${kind}:${id}`)
  }
  p.delete('year')
  p.delete('view')
  const kind = (p.get(OPEN) ?? '').split(':')[0] ?? ''
  const at = own(OPEN_SECTIONS, kind)
  if (at) [view, section] = at
  return taxPath(year, view, section, p)
}
