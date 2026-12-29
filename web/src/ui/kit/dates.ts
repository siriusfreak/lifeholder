import {
  type CalendarDate,
  toCalendarDate as dateOfZoned,
  fromDate,
  parseDate,
  today,
} from '@internationalized/date'

// Days are the household's days (its time zone, Me.household.timezone), not the browser's: a phone
// abroad still files a receipt under the day it was at home. The shell sets the zone whenever
// GetMe answers (app/App.tsx); before that, and for a zone this browser does not know, it is
// Europe/Berlin, the zone of every installation before households had one of their own.
export const DEFAULT_HOUSEHOLD_TZ = 'Europe/Berlin'

let zone = DEFAULT_HOUSEHOLD_TZ

// The zone the household's days are counted in.
export function householdZone(): string {
  return zone
}

// Sets the household's zone (an IANA name); an empty one or one the browser does not know sets the
// default. Answers whether the zone changed.
export function setHouseholdZone(tz: string | undefined): boolean {
  let next = DEFAULT_HOUSEHOLD_TZ
  if (tz) {
    try {
      new Intl.DateTimeFormat('en', { timeZone: tz })
      next = tz
    } catch {
      // RangeError: not a zone of this browser's ICU data.
    }
  }
  if (next === zone) return false
  zone = next
  return true
}

export function householdToday(): CalendarDate {
  return today(zone)
}

export function todayISO(): string {
  return householdToday().toString()
}

// The household's day ('YYYY-MM-DD') at a moment: in New York at 20:00 on the 30th it is already
// the 31st in Berlin.
export function householdDay(at: Date = new Date()): string {
  return dateOfZoned(fromDate(at, zone)).toString()
}

// Whole household days from the day of at to an ISO date; negative when past.
export function householdDaysUntil(iso: string, at: Date = new Date()): number {
  const utc = (v: string) => {
    const [y, m, d] = v.split('-').map(Number)
    return Date.UTC(y ?? 1970, (m ?? 1) - 1, d ?? 1)
  }
  return Math.round((utc(iso) - utc(householdDay(at))) / 86_400_000)
}

// 'YYYY-MM-DD' (the API's date) → CalendarDate; '' or garbage → null.
export function toCalendarDate(iso: string | undefined | null): CalendarDate | null {
  if (!iso) return null
  try {
    return parseDate(iso.slice(0, 10))
  } catch {
    return null
  }
}

// 'YYYY-MM' of the household's current month.
export function thisMonthISO(): string {
  return todayISO().slice(0, 7)
}

export function isMonth(v: string): boolean {
  return /^\d{4}-(0[1-9]|1[0-2])$/.test(v)
}
