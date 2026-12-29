import type { Formatters } from '../../i18n/format.ts'

// How the History drawer prints a stored value (§9.55). The server sends each changed column as the
// row's JSON (to_jsonb): numerics as numbers, dates and timestamps as ISO strings, bytea as "\x…"
// hex, uuids as strings. The drawer is shared by every module, so the rules here are generic: the
// column name says what kind of value it is where the shape cannot (money, sizes, hashes), the shape
// says it otherwise (dates, timestamps, ids), and a host module can name its own enum values.

// A host's names for its enum values (documents: status, doc_type, source…); undefined = no name.
export type ValueLabel = (column: string, value: string) => string | undefined

export interface FormatContext {
  fmt: Formatters
  yes: string
  no: string
  // The currency the record's money columns are in, when the change says so.
  currency?: string | undefined
  valueLabel?: ValueLabel | undefined
}

export interface Formatted {
  text: string
  // The full value when text is shortened (an id or hash), for a tooltip.
  title?: string
}

const MONEY_COLUMNS = new Set(['amount', 'total', 'labour_amount'])
// Columns holding a share between 0 and 1.
const RATIO_COLUMNS = new Set(['confidence', 'category_confidence'])

const BYTES_COLUMNS = new Set(['size_bytes', 'original_size'])
// Internal keys that mean nothing to a person beyond "it changed": printed shortened.
const KEY_COLUMNS = new Set([
  'blob_key',
  'original_blob_key',
  'sha256',
  'original_sha256',
  'dedupe_hash',
  'dedupe_key',
  'dup_key',
  'detect_key',
  'origin_key',
  'merchant_key',
])

const UUID_RE = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i
const HEX_RE = /^\\x[0-9a-f]*$/i
const DATE_RE = /^\d{4}-\d{2}-\d{2}$/
const TIMESTAMP_RE = /^\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}/
const DECIMAL_RE = /^[+-]?\d+(\.\d+)?$/
const MAX_TEXT = 120

const cut = (s: string) => (s.length > MAX_TEXT ? `${s.slice(0, MAX_TEXT - 1)}…` : s)

// shortKey keeps the first 8 characters of an id or hash («3f2a9c1e…»), the full value as a title.
function shortKey(s: string): Formatted {
  const bare = HEX_RE.test(s) ? s.slice(2) : s
  if (bare.length <= 8) return { text: bare }
  return { text: `${bare.slice(0, 8)}…`, title: bare }
}

// formatValue renders one stored JSON value of a column in the app locale.
export function formatValue(column: string, v: unknown, ctx: FormatContext): Formatted {
  const { fmt } = ctx
  if (v === null || v === undefined || v === '') return { text: '—' }
  if (typeof v === 'boolean') return { text: v ? ctx.yes : ctx.no }
  if (typeof v === 'number' || (typeof v === 'string' && DECIMAL_RE.test(v))) {
    const n = typeof v === 'number' ? v : Number(v)
    if (MONEY_COLUMNS.has(column)) {
      return { text: ctx.currency ? fmt.money(String(v), ctx.currency) : fmt.amount(n, 2) }
    }
    if (BYTES_COLUMNS.has(column)) return { text: fmt.bytes(n) }
    // A 0…1 confidence reads as a percentage («90 %», not «0,9»).
    if (RATIO_COLUMNS.has(column) && n >= 0 && n <= 1)
      return { text: `${fmt.number(Math.round(n * 100))} %` }
    if (typeof v === 'number') return { text: fmt.number(n) }
  }
  if (typeof v === 'string') {
    const named = ctx.valueLabel?.(column, v)
    if (named !== undefined) return { text: named }
    if (KEY_COLUMNS.has(column) || HEX_RE.test(v) || UUID_RE.test(v)) return shortKey(v)
    if (DATE_RE.test(v)) return { text: fmt.date(v) }
    if (TIMESTAMP_RE.test(v)) {
      const d = new Date(v)
      if (!Number.isNaN(d.getTime())) return { text: fmt.dateTime(d) }
    }
    return { text: cut(v) }
  }
  if (Array.isArray(v) && v.every((x) => typeof x === 'string' || typeof x === 'number')) {
    return { text: cut(v.map((x) => formatValue(column, x, ctx).text).join(', ')) }
  }
  return { text: cut(JSON.stringify(v)) }
}

// humanizeColumn is the fallback name of a column nobody named yet: «epc_checked_at» → «Epc checked
// at». Better than the raw name, and a nudge to add the label to columns.ts.
export function humanizeColumn(column: string): string {
  const words = column.replace(/_/g, ' ').trim()
  return words ? words.charAt(0).toUpperCase() + words.slice(1) : column
}
