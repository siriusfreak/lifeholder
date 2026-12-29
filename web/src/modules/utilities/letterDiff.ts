import type { LetterView } from '../../gen/lifeholder/utilities/v1/utilities_pb.ts'
import type { Formatters } from '../../i18n/format.ts'
import { pluralCategory } from '../../i18n/format.ts'
import type { TFunction } from '../../i18n/I18nProvider.tsx'
import type { Locale, MessageKey } from '../../i18n/messages.ts'
import { messages } from './i18n.ts'

type T = TFunction<MessageKey<typeof messages>>

// The API's letter diff carries each value as the server's plain text (internal/utilities/letters.go
// diffLetter): ISO days, decimals with a dot, enum keys and "4 week month_end anytime". formatDiffValue
// reads that text per field and prints it for people; anything it does not recognise stays verbatim.

const DATE_FIELDS = new Set([
  'supply_from',
  'supply_to',
  'previous_supply_to',
  'confirmed_on',
  'min_term_until',
  'price_guarantee_until',
])
const MONEY_FIELDS = new Set(['abschlag', 'final_bill'])
const ISO_DAY = /^\d{4}-\d{2}-\d{2}$/
const DECIMAL = /^[+-]?\d+(\.\d+)?$/

function has(key: string): key is MessageKey<typeof messages> {
  return key in messages.ru
}

function plural(t: T, locale: Locale, base: string, n: number): string {
  const rule = pluralCategory(locale, n)
  const key = `${base}.${rule === 'one' ? 'one' : rule === 'few' ? 'few' : 'many'}`
  return has(key) ? t(key, { n }) : `${n}`
}

function day(fmt: Formatters, s: string): string {
  return ISO_DAY.test(s) ? fmt.date(s) : s
}

function num(fmt: Formatters, s: string): string {
  return DECIMAL.test(s) ? fmt.number(Number(s)) : s
}

// "4 week month_end anytime" | "anytime" → «4 недели, к концу месяца, в любой момент».
function notice(t: T, locale: Locale, s: string): string {
  const words = s.split(/\s+/).filter(Boolean)
  if (words.length === 1 && words[0] === 'anytime') return t('notice.anytime')
  const n = Number.parseInt(words[0] ?? '', 10)
  const unit = words[1]
  if (!Number.isFinite(n) || (unit !== 'day' && unit !== 'week' && unit !== 'month')) return s
  const parts = [plural(t, locale, `notice.${unit}`, n)]
  if (words.includes('month_end')) parts.push(t('notice.monthEnd'))
  if (words.includes('anytime')) parts.push(t('notice.anytime'))
  return parts.join(', ')
}

// "35.4 ct/kWh, 12.5 €/Monat ab 2026-12-01" → «35,4 ct/кВт·ч, 12,50 €/мес. с 01.12.2026».
const PRICE = /^(?:([^\s,]*) ct\/kWh)?(?:,\s*)?(?:([^\s,]*) €\/Monat)?(?:\s*ab (\S+))?$/
function prices(t: T, fmt: Formatters, s: string): string {
  const m = PRICE.exec(s.trim())
  if (!m) return s
  const [, ct, base, from] = m
  const parts: string[] = []
  if (ct && DECIMAL.test(ct)) parts.push(t('diff.unitPrice', { price: num(fmt, ct) }))
  if (base && DECIMAL.test(base)) parts.push(t('diff.basePrice', { base: fmt.money(base) }))
  if (parts.length === 0) return s
  const out = parts.join(', ')
  return from ? t('diff.from', { prices: out, date: day(fmt, from) }) : out
}

// "444 €, 2027-06-01" → «444,00 €, к выплате 01.06.2027».
function bonus(t: T, fmt: Formatters, s: string): string {
  const [amount = '', due = ''] = s.split(',').map((x) => x.trim())
  const a = amount.replace(/\s*€$/, '')
  if (!DECIMAL.test(a)) return s
  const money = fmt.money(a)
  return ISO_DAY.test(due) ? t('diff.bonusDue', { amount: money, date: day(fmt, due) }) : money
}

export function formatDiffValue(
  t: T,
  fmt: Formatters,
  locale: Locale,
  field: string,
  raw: string,
): string {
  const s = raw.trim()
  if (!s) return ''
  if (DATE_FIELDS.has(field)) return day(fmt, s)
  if (MONEY_FIELDS.has(field)) return DECIMAL.test(s) ? fmt.money(s) : s
  switch (field) {
    case 'supply_type': {
      const key = `form.supply.${s}`
      return has(key) ? t(key) : s
    }
    case 'price_guarantee_scope': {
      const key = `diff.scope.${s}`
      return has(key) ? t(key) : s
    }
    case 'notice':
      return notice(t, locale, s)
    case 'prices':
      return prices(t, fmt, s)
    case 'bonus':
      return bonus(t, fmt, s)
    case 'readings': {
      const n = Number.parseInt(s, 10)
      return Number.isFinite(n) ? plural(t, locale, 'diff.readings', n) : s
    }
    default:
      return s
  }
}

// A letter often reaches the household twice (the mail attachment and the same PDF scanned or
// uploaded): same kind, supplier, date and contract, the same proposed fields. dedupeLetters keeps
// the first of each such group and returns the ids of its copies, so one card stands for all.
export function dedupeLetters(letters: LetterView[]): { lv: LetterView; copies: string[] }[] {
  const groups = new Map<string, { lv: LetterView; copies: string[] }>()
  for (const lv of letters) {
    const l = lv.letter
    if (!l) continue
    const key = JSON.stringify([
      l.kind,
      l.supplier,
      l.letterDate ?? '',
      l.contractId ?? '',
      l.meterId ?? '',
      lv.newContract,
      lv.diffs.map((d) => [d.field, d.current, d.proposed]),
    ])
    const g = groups.get(key)
    if (g) g.copies.push(l.id)
    else groups.set(key, { lv, copies: [] })
  }
  return [...groups.values()]
}
