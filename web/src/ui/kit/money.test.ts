import { describe, expect, it } from 'vitest'
import {
  normalizeDecimalInput,
  normalizeMoneyInput,
  parseDecimalInput,
  parseMoneyInput,
} from './money.ts'

// The parsers parseMoneyInput replaced, as they were (git show a104682):
// - simple: `s.trim().replace(',', '.')` (subscriptions, tax, receivables, forecast, rules, …)
// - spaced: `s.trim().replace(/\s/g, '').replace(',', '.')` (cash, settle, pension, utilities, …)
// - german: rent/api.ts decimal, documents/WageParts normAmount, networth amountInput
const simple = (s: string) => s.trim().replace(',', '.')
const spaced = (s: string) => s.trim().replace(/\s/g, '').replace(',', '.')
function german(v: string) {
  const s = v.trim().replace(/\s/g, '')
  if (s === '') return ''
  if (s.includes(',')) return s.replace(/\./g, '').replace(',', '.')
  return s
}
const DECIMAL = /^-?\d+(\.\d+)?$/

// input → what parseMoneyInput returns. `same` marks rows where every old parser that produced a
// decimal produced exactly this one; `changed` says what is different now and why.
const TABLE: { input: string; out: string | null; changed?: string }[] = [
  { input: '', out: '' },
  { input: '   ', out: '' },
  { input: '12', out: '12' },
  { input: '12,5', out: '12.5' },
  { input: '12.5', out: '12.5' },
  { input: '12,50', out: '12.50' },
  { input: ' 12,50 ', out: '12.50' },
  { input: '0,99', out: '0.99' },
  { input: '-12,34', out: '-12.34' },
  { input: '1,234', out: null, changed: 'three fraction digits: over the money limit' },
  { input: '1.234', out: null, changed: 'three fraction digits: over the money limit' },
  { input: '1 200', out: '1200', changed: 'simple sent «1 200» on to the server' },
  { input: '1 200,50', out: '1200.50', changed: 'simple kept the no-break space' },
  { input: '1.234,56', out: '1234.56', changed: 'simple made «1.234.56»' },
  { input: '1,234.56', out: '1234.56', changed: 'every old parser made «1.234.56»' },
  { input: '1.234.567', out: '1234567', changed: 'old parsers passed it on unparsed' },
  { input: '−12,34', out: '-12.34', changed: 'U+2212 (what Amount prints) was not a minus' },
  { input: '+12', out: '12', changed: 'a plus was passed on' },
  { input: '12 €', out: '12', changed: 'the € was passed on' },
  { input: '-€12', out: '-12', changed: 'the € was passed on' },
  { input: '−€ 12,50', out: '-12.50', changed: 'U+2212 and the € were passed on' },
  { input: '€-12', out: '-12', changed: 'the € was passed on' },
  { input: '+EUR 5', out: '5', changed: 'the plus and EUR were passed on' },
  { input: '-€', out: null },
  { input: ',5', out: '0.5', changed: 'was «.5»' },
  { input: '12,', out: '12', changed: 'was «12.»' },
  { input: '007', out: '7', changed: 'leading zeros were kept' },
  { input: '-0', out: '0', changed: 'a negative zero was kept' },
  { input: 'abc', out: null },
  { input: '12,3,4', out: null },
  { input: '12.34,5', out: null, changed: 'german made «1234.5» of a mistyped group' },
  { input: '1,5.3', out: null },
  { input: '-', out: null },
  { input: '.', out: null },
  { input: '12,345', out: null, changed: 'more than two fraction digits is not an amount' },
]

describe('parseMoneyInput', () => {
  it.each(TABLE)('$input → $out', ({ input, out, changed }) => {
    expect(parseMoneyInput(input)).toBe(out)
    if (changed || out === null) return
    // Unchanged rows: every old parser that read a decimal read this one.
    for (const old of [simple, spaced, german]) {
      const v = old(input)
      if (DECIMAL.test(v)) expect(v, old.name).toBe(out)
    }
    if (out === '') expect([simple(input), spaced(input), german(input)]).toEqual(['', '', ''])
  })

  it('reads a single mark as the decimal mark, as every old parser did', () => {
    expect(parseDecimalInput('1,234')).toBe('1.234')
    expect(parseDecimalInput('1.234')).toBe('1.234')
  })

  it('takes a maximum of fraction digits and forbids a minus on request', () => {
    expect(parseMoneyInput('12,345', { maxFractionDigits: 3 })).toBe('12.345')
    expect(parseDecimalInput('10,39281234', { maxFractionDigits: 8 })).toBe('10.39281234')
    expect(parseDecimalInput('10,392812345', { maxFractionDigits: 8 })).toBeNull()
    expect(parseMoneyInput('-5', { allowNegative: false })).toBeNull()
    expect(parseMoneyInput('5', { allowNegative: false })).toBe('5')
  })

  it('normalize* hand what does not parse on to the server unchanged', () => {
    expect(normalizeMoneyInput(' 12,5 ')).toBe('12.5')
    expect(normalizeMoneyInput(' abc ')).toBe('abc')
    expect(normalizeMoneyInput('')).toBe('')
    expect(normalizeDecimalInput('45,125')).toBe('45.125')
  })
})
