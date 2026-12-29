import { isLocale, type Locale, REFERENCE_LOCALE } from './locales.ts'

// Intl formatters per UI locale (§9.8). en uses en-GB so dates read day-first like the German
// documents they describe; money is always formatted as EUR unless the row says otherwise.
export const INTL_LOCALE: Record<Locale, string> = { ru: 'ru-RU', en: 'en-GB', de: 'de-DE' }

// The Intl locale of a UI locale; the reference's for anything else, as the old
// `locale === 'ru' ? 'ru-RU' : 'en-GB'` did (ADR 0009 §4).
export function intlLocale(locale: string): string {
  return INTL_LOCALE[isLocale(locale) ? locale : REFERENCE_LOCALE]
}

const pluralRules = new Map<string, Intl.PluralRules>()

// The CLDR plural category of n in the locale (Intl.PluralRules): one, few, many, other, ...
export function pluralCategory(locale: string, n: number): Intl.LDMLPluralRule {
  const tag = intlLocale(locale)
  let rules = pluralRules.get(tag)
  if (!rules) {
    rules = new Intl.PluralRules(tag)
    pluralRules.set(tag, rules)
  }
  return rules.select(n)
}

// The three forms the dictionaries spell out (`<key>.one`, `.few`, `.many`; Russian needs all
// three): one and few as Intl names them, every other category many.
export type PluralForm = 'one' | 'few' | 'many'

export function pluralForm(locale: string, n: number): PluralForm {
  const c = pluralCategory(locale, n)
  return c === 'one' || c === 'few' ? c : 'many'
}

const decimalMarks = new Map<string, string>()

// The decimal mark of the locale's numbers: «,» in Russian (and German), «.» in English.
export function decimalMark(locale: string): string {
  const tag = intlLocale(locale)
  let mark = decimalMarks.get(tag)
  if (mark === undefined) {
    mark =
      new Intl.NumberFormat(tag).formatToParts(1.5).find((p) => p.type === 'decimal')?.value ?? '.'
    decimalMarks.set(tag, mark)
  }
  return mark
}

// An API decimal string («12.50») as a person types it in the locale («12,50»), for prefilled
// inputs; a value without a point is returned as it is.
export function localizeDecimal(value: string, locale: string): string {
  const mark = decimalMark(locale)
  return mark === '.' ? value : value.replace('.', mark)
}

export interface Formatters {
  number(value: number, fractionDigits?: number): string
  // amount is the API's exact decimal string ("-12.34"); it is never parsed into a float first.
  money(amount: string | number, currency?: string): string
  // A money quantity printed without its currency sign (a rate per m², an FX amount): number(),
  // masked like money() in privacy mode.
  amount(value: number, fractionDigits?: number): string
  date(value: string | Date): string
  dateTime(value: string | Date): string
  time(value: string | Date): string
  bytes(size: number): string
}

const DECIMAL_RE = /^[+-]?\d+(\.\d+)?$/

// The mask privacy mode shows instead of an amount: the currency stays, the digits do not (and
// their count does not hint at the size).
export const MONEY_MASK = '•••'

export interface FormatOptions {
  // Privacy mode (app/privacy.tsx): money() masks every amount.
  maskMoney?: boolean
}

export function createFormatters(locale: Locale, opts: FormatOptions = {}): Formatters {
  const tag = INTL_LOCALE[locale]
  const dateFmt = new Intl.DateTimeFormat(tag, {
    day: '2-digit',
    month: '2-digit',
    year: 'numeric',
  })
  const dateTimeFmt = new Intl.DateTimeFormat(tag, {
    day: '2-digit',
    month: '2-digit',
    year: 'numeric',
    hour: '2-digit',
    minute: '2-digit',
  })
  const timeFmt = new Intl.DateTimeFormat(tag, { hour: '2-digit', minute: '2-digit' })
  const moneyFmts = new Map<string, Intl.NumberFormat>()
  const moneyFmt = (currency: string) => {
    let f = moneyFmts.get(currency)
    if (!f) {
      f = new Intl.NumberFormat(tag, { style: 'currency', currency })
      moneyFmts.set(currency, f)
    }
    return f
  }
  const formatNumber = (value: number, fractionDigits?: number) => {
    const o: Intl.NumberFormatOptions =
      fractionDigits === undefined
        ? {}
        : { minimumFractionDigits: fractionDigits, maximumFractionDigits: fractionDigits }
    return new Intl.NumberFormat(tag, o).format(value)
  }
  const toDate = (v: string | Date) => (v instanceof Date ? v : new Date(v))

  return {
    number: formatNumber,
    amount(value, fractionDigits) {
      if (opts.maskMoney) return MONEY_MASK
      return formatNumber(value, fractionDigits)
    },
    money(amount, currency = 'EUR') {
      if (opts.maskMoney) {
        let zero: string
        try {
          zero = moneyFmt(currency).format(0)
        } catch {
          return MONEY_MASK
        }
        return zero.replace(/\d[\d.,\s\u00a0\u202f]*\d|\d/, MONEY_MASK)
      }
      if (typeof amount === 'number') return moneyFmt(currency).format(amount)
      const trimmed = amount.trim()
      if (!DECIMAL_RE.test(trimmed)) return amount
      // Intl accepts decimal strings exactly (ES2023), so cents never pass through a float.
      return moneyFmt(currency).format(trimmed as Intl.StringNumericLiteral)
    },
    date(value) {
      return dateFmt.format(toDate(value))
    },
    dateTime(value) {
      return dateTimeFmt.format(toDate(value))
    },
    time(value) {
      return timeFmt.format(toDate(value))
    },
    bytes(size) {
      // Intl's unit style localises the unit too ("1,5 МБ" in Russian, "1.5 MB" in English).
      const units = ['byte', 'kilobyte', 'megabyte', 'gigabyte'] as const
      let v = size
      let i = 0
      while (v >= 1024 && i < units.length - 1) {
        v /= 1024
        i++
      }
      return new Intl.NumberFormat(tag, {
        style: 'unit',
        unit: units[i],
        unitDisplay: 'short',
        maximumFractionDigits: i === 0 ? 0 : 1,
      }).format(v)
    },
  }
}
