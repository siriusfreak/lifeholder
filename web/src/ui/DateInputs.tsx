import type { ComponentProps } from 'react'
import { useLocale, useT } from '../i18n/I18nProvider.tsx'
import { defineMessages, type Locale } from '../i18n/messages.ts'
import './DateInputs.css'
import { INTL_LOCALE } from '../i18n/format.ts'

// Native date pickers follow the browser's language, not the app's: <input type="month"> reads
// «November 2026» inside a Russian page. DateInput carries the app locale in lang (Firefox formats
// by it; the value is ISO either way). Chrome and Safari ignore lang, so an empty DateInput there
// shows the app's own «дд.мм.гггг» over the browser's «dd.mm.yyyy» (DateInputs.css); a filled one
// shows the date in the browser's order, and the calendar popup stays the browser's own.
// MonthInput does not use the native control at all: a month and a year select, with month names
// from Intl in the app locale.

const INTL_TAG: Record<Locale, string> = INTL_LOCALE

export const dateInputMessages = defineMessages({
  en: { 'ui.month': 'Month', 'ui.year': 'Year', 'ui.datePlaceholder': 'dd/mm/yyyy' },
  // Every locale in the main bundle: the shell shows these before any page loads.
  eager: import.meta.glob('./DateInputs.[a-z][a-z].ts', { eager: true, import: 'default' }),
})

export type DateInputProps = Omit<ComponentProps<'input'>, 'type' | 'lang'>

export function DateInput(props: DateInputProps) {
  const { locale } = useLocale()
  const t = useT(dateInputMessages)
  // Controlled by every caller; an uncontrolled one counts as filled (no overlay over its value).
  const empty = props.value === '' || (props.value === undefined && !props.defaultValue)
  return (
    <span className="ui-date-inputs-date" data-empty={empty || undefined}>
      <input {...props} type="date" lang={INTL_TAG[locale]} />
      {empty && (
        <span className="ui-date-inputs-placeholder" aria-hidden="true">
          {t('ui.datePlaceholder')}
        </span>
      )}
    </span>
  )
}

// monthNames are the stand-alone month names (nominative: «ноябрь», not «ноября»), January first.
export function monthNames(locale: Locale): string[] {
  const f = new Intl.DateTimeFormat(INTL_TAG[locale], { month: 'long', timeZone: 'UTC' })
  return Array.from({ length: 12 }, (_, m) => {
    const name = f.format(new Date(Date.UTC(2000, m, 1)))
    return name.charAt(0).toLocaleUpperCase(INTL_TAG[locale]) + name.slice(1)
  })
}

// clampMonth keeps a YYYY-MM value inside [min, max] (both optional, also YYYY-MM).
export function clampMonth(value: string, min?: string, max?: string): string {
  if (max && value > max) return max
  if (min && value < min) return min
  return value
}

// monthAllowed says whether a YYYY-MM month lies inside [min, max]: the month select disables the
// ones outside, so picking one does not silently snap back to the bound.
export function monthAllowed(value: string, min?: string, max?: string): boolean {
  return clampMonth(value, min, max) === value
}

// monthYears lists the years the year select offers: from min (or ten years before the value or
// max) to max (or the next year), always including the value's own year.
export function monthYears(value: string, min?: string, max?: string, now = new Date()): number[] {
  const v = Number(value.slice(0, 4)) || now.getFullYear()
  const hi = max ? Number(max.slice(0, 4)) : Math.max(v, now.getFullYear() + 1)
  const lo = min ? Number(min.slice(0, 4)) : Math.min(v, hi) - 10
  const out: number[] = []
  for (let y = Math.max(hi, v); y >= Math.min(lo, v); y--) out.push(y)
  return out
}

export function MonthInput({
  id,
  value,
  onChange,
  min,
  max,
  testId,
}: {
  id?: string
  // YYYY-MM.
  value: string
  onChange: (value: string) => void
  min?: string
  max?: string
  testId?: string
}) {
  const { locale } = useLocale()
  const t = useT(dateInputMessages)
  const names = monthNames(locale)
  const year = value.slice(0, 4)
  const month = value.slice(5, 7)
  const set = (y: string, m: string) => onChange(clampMonth(`${y}-${m}`, min, max))
  return (
    <span className="ui-date-inputs-month" data-testid={testId}>
      <select
        id={id}
        className={`fld ui-date-inputs-month-name`}
        value={month}
        aria-label={id ? undefined : t('ui.month')}
        data-testid={testId && `${testId}-month`}
        onChange={(e) => set(year, e.target.value)}
      >
        {names.map((n, i) => {
          const m = String(i + 1).padStart(2, '0')
          return (
            <option key={m} value={m} disabled={!monthAllowed(`${year}-${m}`, min, max)}>
              {n}
            </option>
          )
        })}
      </select>
      <select
        className={`fld num ui-date-inputs-month-year`}
        value={year}
        aria-label={t('ui.year')}
        data-testid={testId && `${testId}-year`}
        onChange={(e) => set(e.target.value, month)}
      >
        {monthYears(value, min, max).map((y) => (
          <option key={y} value={String(y)}>
            {y}
          </option>
        ))}
      </select>
    </span>
  )
}
