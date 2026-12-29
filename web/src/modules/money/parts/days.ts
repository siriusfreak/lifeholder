import type { Transaction } from '../../../gen/lifeholder/finance/v1/finance_pb.ts'
import { amountOf } from '../queries.ts'

// The list grouped by booking day with the day's sum (the direction-B graft of
// money/money-transactions.html: «Пн, 24 ноября · 4 · −591,30 €»). Sums are exact cents and leave
// out transfers between own accounts (as the KPIs do); a day with several currencies sums the
// first one and says it left others out.

export interface Day {
  date: string
  items: Transaction[]
  // The sum in currency, as the API's decimal string.
  sum: string
  currency: string
  // Some bookings of the day are in another currency and not in sum.
  mixed: boolean
  // The list has more pages and this, its last day, may go on there: count and sum are of the
  // rows loaded so far.
  partial: boolean
}

// cents of a decimal string («-12.3» → -1230); NaN for anything else.
export function cents(amount: string): number {
  const m = /^\s*([-+]?)(\d+)(?:\.(\d{1,2})\d*)?\s*$/.exec(amount)
  if (!m) return Number.NaN
  const c = Number(m[2]) * 100 + Number((m[3] ?? '0').padEnd(2, '0'))
  return m[1] === '-' ? -c : c
}

// The decimal string of cents (-1230 → «-12.30»).
export function decimal(c: number): string {
  const sign = c < 0 ? '-' : ''
  const a = Math.abs(c)
  return `${sign}${Math.floor(a / 100)}.${String(a % 100).padStart(2, '0')}`
}

// sumOf adds the amounts in the first currency met; mixed says others were left out.
// withoutTransfers leaves out moves between own accounts (a wallet's opening balance, a
// withdrawal), as the KPIs do: a day's sum is what came in and went out that day.
export function sumOf(
  items: readonly Transaction[],
  withoutTransfers = false,
): {
  sum: string
  currency: string
  mixed: boolean
} {
  let currency = ''
  let total = 0
  let mixed = false
  for (const tx of items) {
    if (withoutTransfers && tx.isTransfer) continue
    const a = amountOf(tx)
    if (!currency) currency = a.currency
    if (a.currency !== currency) {
      mixed = true
      continue
    }
    const c = cents(a.amount)
    if (!Number.isNaN(c)) total += c
  }
  return { sum: decimal(total), currency: currency || 'EUR', mixed }
}

// groupByDay keeps the list's order (newest first) and starts a day at each new booking date.
// more says the list has pages not loaded yet: its last day is then marked partial.
export function groupByDay(items: readonly Transaction[], more = false): Day[] {
  const days: Day[] = []
  let cur: Transaction[] | null = null
  let date = ''
  for (const tx of items) {
    if (cur === null || tx.bookingDate !== date) {
      date = tx.bookingDate
      cur = []
      days.push({ date, items: cur, sum: '0.00', currency: 'EUR', mixed: false, partial: false })
    }
    cur.push(tx)
  }
  for (const d of days) Object.assign(d, sumOf(d.items, true))
  const last = days[days.length - 1]
  if (more && last) last.partial = true
  return days
}
