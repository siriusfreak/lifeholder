import type { AccountForecast } from './queries.ts'

// The forecast's labels, shared by its page, its thresholds and «Капитал».

// «25 000,00 €» → «25 000 €»: the chart's y ticks are round values.
export function wholeEuros(s: string): string {
  return s.replace(/[.,]00(?=\D*$)/, '')
}

// «05.12.2026» → «05.12.», «05/12/2026» → «05/12»: the day of a row under its month's header,
// which already names the year (a phone's card has no room for all ten characters).
export function dayMonth(date: string): string {
  return date.replace(/\/?\d{4}$/, '')
}

// «янв. 2025» without the Russian year suffix «г.» Intl adds to a month and year.
export function monthYear(locale: string, d: string): string {
  return new Intl.DateTimeFormat(locale, { month: 'short', year: 'numeric', timeZone: 'UTC' })
    .formatToParts(new Date(`${d}T00:00:00Z`))
    .filter((p) => p.type === 'month' || p.type === 'year')
    .map((p) => p.value)
    .join(' ')
}

// The IBAN tail is what tells two accounts of one bank apart: a no-break space ties it to the
// name's last word, so it never wraps onto a line of its own.
export function accountLabel(a: Pick<AccountForecast, 'name' | 'ibanTail'>): string {
  return a.ibanTail && !a.name.includes(a.ibanTail) ? `${a.name} ·${a.ibanTail}` : a.name
}

// currencyOf is an account's ISO currency (euros when the bank gave none).
export function currencyOf(a: Pick<AccountForecast, 'currency'>): string {
  const c = a.currency.trim().toUpperCase()
  return /^[A-Z]{3}$/.test(c) ? c : 'EUR'
}
