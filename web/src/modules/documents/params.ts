import type { MessageInitShape } from '@bufbuild/protobuf'
import { useCallback, useMemo } from 'react'
import { links } from '../../app/links.ts'
import { param, useUrlState } from '../../app/useUrlState.ts'
import type { ListScope } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import type { ListDocumentsRequestSchema } from '../../gen/lifeholder/documents/v1/documents_pb.ts'
import { type PeriodValue, parsePeriodStrict, periodRange } from '../../ui/period.ts'
import {
  DOC_TYPE_FILTER,
  DOC_TYPES,
  type DocType,
  SORT_ENUM,
  SORTS,
  SOURCE_ENUM,
  SOURCES,
  type SortName,
  type SourceName,
  TAX_CATEGORIES,
  VIS_ENUM,
  type VisName,
} from './view.ts'

// The list's filters in the URL (useUrlState), so Back, reload and links keep them, and the old
// addresses of the list rewritten to today's.

export const INCOME_PATH = '/plan/income'
export const UNPARSED_PATH = '/inbox/unparsed'
const AMOUNT = /^(-?\d{1,12}(?:\.\d{1,2})?)?\.\.(-?\d{1,12}(?:\.\d{1,2})?)?$/
const ID = /^[0-9A-Za-z-]{1,64}$/

const pad = (n: number) => String(n).padStart(2, '0')

// The list shows all time unless a period is chosen (documents are looked up, not reviewed per
// month), so "all" is the absent param and a month is always written out.
export function docPeriodParam(v: PeriodValue): string {
  switch (v.kind) {
    case 'all':
      return ''
    case 'month':
      return `${v.year}-${pad(v.month)}`
    case 'year':
      return String(v.year)
    case 'range':
      return `${v.from}..${v.to}`
  }
}

export function parseDocPeriod(raw: string): PeriodValue {
  if (!raw) return { kind: 'all' }
  return parsePeriodStrict(raw) ?? { kind: 'all' }
}

export function parseAmount(raw: string): { min?: string; max?: string } | null {
  if (!raw) return null
  const m = AMOUNT.exec(raw)
  if (!m || (!m[1] && !m[2])) return null
  const out: { min?: string; max?: string } = {}
  if (m[1]) out.min = m[1]
  if (m[2]) out.max = m[2]
  return out
}

const TAX = ['relevant', ...TAX_CATEGORIES] as const

export const schema = {
  q: param.string({ max: 100 }),
  period: param.string({ max: 21 }),
  type: param.optionalOneOf(DOC_TYPES),
  merchant: param.string({ max: 200 }),
  tax: param.optionalOneOf(TAX),
  vis: param.optionalOneOf(['private', 'household'] as const),
  amount: param.string({ max: 40 }),
  source: param.optionalOneOf(SOURCES),
  sort: param.optionalOneOf(SORTS),
}

// The old list's source/status tabs (?filter=), its views (?view=grid) and links: where they go
// now, null when the address is current. «С ошибкой» is «Входящие → Не распознано», «Зарплата» is
// «План и капитал → Доходы» (with its year, scope and payslip), ?doc=<id> the document's page.
export function legacyListTarget(search: string): string | null {
  const p = new URLSearchParams(search)
  const filter = p.get('filter')
  if (filter === 'payroll') {
    const next = new URLSearchParams()
    for (const k of ['year', 'scope', 'doc']) {
      const v = p.get(k)
      if (v) next.set(k, v)
    }
    const qs = next.toString()
    return qs ? `${INCOME_PATH}?${qs}` : INCOME_PATH
  }
  const doc = p.get('doc')
  if (doc && ID.test(doc)) return links.document(doc, { q: p.get('q') ?? '' })
  if (filter === 'failed') return UNPARSED_PATH
  const source: Record<string, SourceName> = { scan: 'drive', mail: 'gmail', upload: 'upload' }
  if (filter === null && !p.has('view') && !p.has('doc')) return null
  p.delete('filter')
  p.delete('view')
  p.delete('doc')
  const s = filter ? source[filter] : undefined
  if (s) p.set('source', s)
  const qs = p.toString()
  return qs ? `/papers/documents?${qs}` : '/papers/documents'
}

export type ChipParam = 'type' | 'merchant' | 'tax' | 'vis' | 'amount' | 'source'

// Filters and sort of the documents list.
export function useDocParams() {
  const [st, set] = useUrlState(schema)
  const period = useMemo(() => parseDocPeriod(st.period), [st.period])
  const amount = useMemo(() => parseAmount(st.amount), [st.amount])
  const q = st.q
  // Relevance only means something while searching.
  const sort: SortName =
    st.sort === 'relevance' && !q ? 'date' : (st.sort ?? (q ? 'relevance' : 'date'))
  const merchant = st.merchant || undefined
  const activeCount =
    [st.type, merchant, st.tax, st.vis, amount, st.source, q || undefined].filter(
      (v) => v !== undefined && v !== null,
    ).length + (period.kind === 'all' ? 0 : 1)

  const request = useCallback(
    (scope: ListScope): MessageInitShape<typeof ListDocumentsRequestSchema> => {
      const range = period.kind === 'all' ? null : periodRange(period)
      return {
        scope,
        q,
        ...(st.type ? { type: DOC_TYPE_FILTER[st.type] } : {}),
        ...(merchant ? { merchant } : {}),
        ...(range ? { from: range.from, to: range.to } : {}),
        ...(amount?.min ? { amountMin: amount.min } : {}),
        ...(amount?.max ? { amountMax: amount.max } : {}),
        ...(st.tax ? { tax: st.tax } : {}),
        ...(st.vis ? { visibility: VIS_ENUM[st.vis] } : {}),
        ...(st.source ? { source: SOURCE_ENUM[st.source] } : {}),
        sort: SORT_ENUM[sort],
      }
    },
    [period, q, st.type, merchant, amount, st.tax, st.vis, st.source, sort],
  )

  return {
    q,
    period,
    type: st.type as DocType | undefined,
    merchant,
    tax: st.tax,
    visibility: st.vis as VisName | undefined,
    amount,
    source: st.source,
    sort,
    activeCount,
    request,
    setQ: (v: string) => set({ q: v }, { replace: true }),
    setPeriod: (v: PeriodValue) => set({ period: docPeriodParam(v) }),
    setChip: (name: ChipParam, v: string | undefined) =>
      set({ [name]: name === 'merchant' || name === 'amount' ? (v ?? '') : v }),
    setSort: (v: SortName) => set({ sort: v === (q ? 'relevance' : 'date') ? undefined : v }),
    reset: () =>
      set({
        q: '',
        type: undefined,
        merchant: '',
        tax: undefined,
        vis: undefined,
        amount: '',
        period: '',
        sort: undefined,
        source: undefined,
      }),
  }
}

export type DocParams = ReturnType<typeof useDocParams>
