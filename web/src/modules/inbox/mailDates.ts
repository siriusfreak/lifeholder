import { INTL_LOCALE } from '../../i18n/format.ts'
import type { Locale } from '../../i18n/messages.ts'
import { isoDate, monthName } from '../../ui/period.ts'

// When a mail row came, and the day and month navigation of the mail lists. A row's moment is
// either a timestamp (an email's received_at) or a date (an extraction's occurred_on, which has no
// time and no zone: it is the day printed on the document). Days are the browser's local days,
// which for the household are the server's Europe/Berlin days the month counts use.

const INTL: Record<Locale, string> = INTL_LOCALE
const DATE_ONLY = /^\d{4}-\d{2}-\d{2}$/

// The local day (YYYY-MM-DD) a row is listed under.
export function dayKey(when: string): string {
  return DATE_ONLY.test(when) ? when : isoDate(new Date(when))
}

function localDay(key: string): Date {
  const [y, m, d] = key.split('-').map(Number)
  return new Date(y ?? 0, (m ?? 1) - 1, d ?? 1)
}

// Whole days from the row's day back to today (0 = today, 1 = yesterday).
function daysAgo(key: string, now: Date): number {
  const today = new Date(now.getFullYear(), now.getMonth(), now.getDate())
  return Math.round((today.getTime() - localDay(key).getTime()) / 86_400_000)
}

function capitalise(s: string): string {
  return s.charAt(0).toUpperCase() + s.slice(1)
}

export interface RelativeWords {
  today: string
  yesterday: string
}

// The compact stamp at the right of a row: «14:32» today (a date-only row says «сегодня»),
// «вчера», «12 окт.» this year, «12.10.2025» before.
export function rowWhen(
  when: string,
  locale: Locale,
  words: RelativeWords,
  now = new Date(),
): string {
  const key = dayKey(when)
  const ago = daysAgo(key, now)
  const tag = INTL[locale]
  if (ago === 0) {
    if (DATE_ONLY.test(when)) return words.today
    return new Intl.DateTimeFormat(tag, { hour: '2-digit', minute: '2-digit' }).format(
      new Date(when),
    )
  }
  if (ago === 1) return words.yesterday
  const day = localDay(key)
  if (day.getFullYear() === now.getFullYear()) {
    return new Intl.DateTimeFormat(tag, { day: 'numeric', month: 'short' }).format(day)
  }
  return new Intl.DateTimeFormat(tag, { day: '2-digit', month: '2-digit', year: 'numeric' }).format(
    day,
  )
}

// The sticky heading over a day's rows: «Сегодня», «Вчера», «Понедельник, 17 ноября» within the
// last week, «3 ноября» this year, «3 ноября 2025» before. A day in the future (a document dated
// ahead) reads as a plain date.
export function dayHeading(
  key: string,
  locale: Locale,
  words: RelativeWords,
  now = new Date(),
): string {
  const ago = daysAgo(key, now)
  if (ago === 0) return capitalise(words.today)
  if (ago === 1) return capitalise(words.yesterday)
  const day = localDay(key)
  const tag = INTL[locale]
  if (ago > 1 && ago < 7) {
    return capitalise(
      new Intl.DateTimeFormat(tag, { weekday: 'long', day: 'numeric', month: 'long' }).format(day),
    )
  }
  const sameYear = day.getFullYear() === now.getFullYear()
  return new Intl.DateTimeFormat(tag, {
    day: 'numeric',
    month: 'long',
    ...(sameYear ? {} : { year: 'numeric' }),
  }).format(day)
}

export interface DayGroup<T> {
  key: string
  items: T[]
}

// Splits a newest-first list into runs of one day each, keeping the order.
export function groupByDay<T>(items: readonly T[], whenOf: (item: T) => string): DayGroup<T>[] {
  const out: DayGroup<T>[] = []
  for (const item of items) {
    const key = dayKey(whenOf(item))
    const last = out[out.length - 1]
    if (last && last.key === key) last.items.push(item)
    else out.push({ key, items: [item] })
  }
  return out
}

// ---- months (?month=2026-10) ----

const MONTH = /^(\d{4})-(0[1-9]|1[0-2])$/

// The ?month= value, or null when absent or malformed (the list then starts at the newest mail).
export function parseMonth(param: string | null): string | null {
  return param !== null && MONTH.test(param) ? param : null
}

// The `before` bound that starts a list at the end of a month: the first day of the next month.
export function beforeOfMonth(month: string): string {
  const [y, m] = month.split('-').map(Number)
  return isoDate(new Date(y ?? 0, m ?? 1, 1))
}

// «Октябрь 2026».
export function monthLabel(month: string, locale: Locale): string {
  const [y, m] = month.split('-').map(Number)
  return `${monthName(m ?? 1, locale)} ${y}`
}
