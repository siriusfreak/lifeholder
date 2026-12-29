import { parseMoneyInput } from '../../ui/kit/money.ts'

// «Наличные» (§9.48) reads and changes lifeholder.cash.v1 with connect-query; this file keeps the
// helpers its forms share.
export { cashKeys } from './keys.ts'

// normalizeAmount accepts what a phone keyboard types («12,50», «12.5») and returns the API form,
// or null when it is not a positive amount with at most two decimals.
export function normalizeAmount(raw: string): string | null {
  const s = parseMoneyInput(raw, { allowNegative: false })
  if (!s || !/^[0-9]{1,9}(\.|$)/.test(s)) return null
  if (Number(s) <= 0) return null
  return s
}

// The local calendar day as YYYY-MM-DD (the entry's default date).
export function today(now: Date = new Date()): string {
  const p = (n: number) => String(n).padStart(2, '0')
  return `${now.getFullYear()}-${p(now.getMonth() + 1)}-${p(now.getDate())}`
}
