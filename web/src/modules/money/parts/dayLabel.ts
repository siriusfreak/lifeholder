import { useMemo } from 'react'
import { INTL_LOCALE } from '../../../i18n/format.ts'
import { useLocale, useT } from '../../../i18n/I18nProvider.tsx'
import { isoDate } from '../../../ui/period.ts'
import { txMessages } from '../txMessages.ts'

// withYearFor says whether day headers need the year: some booking is from another year than
// this one, or «15 декабря» of last year would read as out of order above «26 ноября».
export function withYearFor(dates: readonly string[], now = new Date()): boolean {
  const year = String(now.getFullYear())
  return dates.some((d) => d !== '' && !d.startsWith(year))
}

// useDayLabel is the day header of a list grouped by booking day, the same in Транзакции and
// «На проверке»: «Сегодня, 29 ноября», «Вчера, …», else «Чт, 26 ноября» (with the year when asked),
// capitalised.
export function useDayLabel(withYear: boolean): (date: string) => string {
  const t = useT(txMessages)
  const { locale } = useLocale()
  return useMemo(() => {
    const fmtDay = new Intl.DateTimeFormat(INTL_LOCALE[locale], {
      weekday: 'short',
      day: 'numeric',
      month: 'long',
      ...(withYear ? { year: 'numeric' as const } : {}),
    })
    const fmtPlain = new Intl.DateTimeFormat(INTL_LOCALE[locale], { day: 'numeric', month: 'long' })
    const today = isoDate(new Date())
    const yesterday = isoDate(new Date(Date.now() - 86_400_000))
    return (date: string) => {
      const d = new Date(`${date}T00:00:00`)
      if (date === today) return t('day.today', { date: fmtPlain.format(d) })
      if (date === yesterday) return t('day.yesterday', { date: fmtPlain.format(d) })
      const text = fmtDay.format(d)
      return text.charAt(0).toLocaleUpperCase(locale) + text.slice(1)
    }
  }, [locale, withYear, t])
}
