// What a person types into an amount field, turned into the API's decimal string («-1234.5»).
// One parser for every form (it replaces the ~40 `.replace(',', '.')` copies the modules had):
//
// - spaces of any kind (U+00A0, U+202F from a pasted ru amount), «'» and a € / EUR at either end
//   are dropped; a leading «−» (U+2212), «–» or «-» is a minus, a leading «+» is dropped (either
//   may come before the currency: «-€12»);
// - with both «.» and «,» the later one is the decimal mark and the other one groups thousands
//   («1.234,56», «1,234.56»), so groups must have three digits;
// - a single «,» or a single «.» is the decimal mark («12,5», «1,234» = 1.234, as before);
// - the same mark twice or more groups thousands («1.234.567», «1,234,567»);
// - «,5» is 0.5, «12,» is 12, leading zeros go («007» → «7»), the fraction is kept as typed.
//
// Returns '' for an empty field and null for anything that is not a number (or has more fraction
// digits than allowed, or a minus where none is allowed).

export interface ParseDecimalOptions {
  // Fraction digits allowed; more makes the input invalid (not rounded).
  maxFractionDigits?: number
  allowNegative?: boolean
}

const STRIP = /[\s  ']/g
const CURRENCY = /^(?:€|eur)|(?:€|eur)$/gi
const LEADING_CURRENCY = /^(?:€|eur)/i
const MINUS = /^[-−–]/
const DIGITS = /^\d*$/

function grouped(int: string, mark: string): string | null {
  const parts = int.split(mark)
  const [head = '', ...tail] = parts
  if (!/^\d{1,3}$/.test(head) || tail.some((g) => !/^\d{3}$/.test(g))) return null
  return parts.join('')
}

export function parseDecimalInput(raw: string, opts: ParseDecimalOptions = {}): string | null {
  const { maxFractionDigits = Number.POSITIVE_INFINITY, allowNegative = true } = opts
  let s = raw.replace(STRIP, '').replace(CURRENCY, '')
  if (s === '') return ''
  let negative = false
  if (MINUS.test(s)) {
    negative = true
    s = s.slice(1)
  } else if (s.startsWith('+')) {
    s = s.slice(1)
  }
  // The sign may stand before the currency too: «-€12», «−€ 12,50».
  s = s.replace(LEADING_CURRENCY, '')
  if (s === '') return null

  const commas = s.split(',').length - 1
  const dots = s.split('.').length - 1
  let int: string | null
  let frac = ''
  if (commas > 0 && dots > 0) {
    const mark = s.lastIndexOf(',') > s.lastIndexOf('.') ? ',' : '.'
    const group = mark === ',' ? '.' : ','
    if ((mark === ',' ? commas : dots) > 1) return null
    const at = s.lastIndexOf(mark)
    int = grouped(s.slice(0, at), group)
    frac = s.slice(at + 1)
  } else if (commas > 1 || dots > 1) {
    int = grouped(s, commas > 1 ? ',' : '.')
  } else if (commas === 1 || dots === 1) {
    const at = s.indexOf(commas === 1 ? ',' : '.')
    int = s.slice(0, at)
    frac = s.slice(at + 1)
  } else {
    int = s
  }
  if (int === null || !DIGITS.test(int) || !DIGITS.test(frac)) return null
  if (int === '' && frac === '') return null
  if (frac.length > maxFractionDigits) return null
  if (negative && !allowNegative) return null
  const whole = int.replace(/^0+(?=\d)/, '') || '0'
  const value = frac === '' ? whole : `${whole}.${frac}`
  const zero = /^0(\.0*)?$/.test(value)
  return negative && !zero ? `-${value}` : value
}

// An amount of money: at most two fraction digits unless told otherwise.
export function parseMoneyInput(raw: string, opts: ParseDecimalOptions = {}): string | null {
  return parseDecimalInput(raw, { maxFractionDigits: 2, ...opts })
}

// For forms that leave the verdict to the server: the parsed amount, or what was typed (trimmed)
// when it does not parse, so the server's validation message still reaches the person.
export function normalizeMoneyInput(raw: string, opts: ParseDecimalOptions = {}): string {
  return parseMoneyInput(raw, opts) ?? raw.trim()
}

export function normalizeDecimalInput(raw: string, opts: ParseDecimalOptions = {}): string {
  return parseDecimalInput(raw, opts) ?? raw.trim()
}

// A formatted amount with the typographic minus (U+2212) the kit's Amount shows, for an amount
// written into a sentence or a group header: «−450,00 €», «-€12.34» → «−€12.34».
export function typographicMinus(text: string): string {
  return text.replace(/^-|^−/, '−').replace(/(\s)-/, '$1−')
}
