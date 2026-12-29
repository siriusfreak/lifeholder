import { useMemo, useState } from 'react'
import {
  type GetSubscriptionSummaryResponse,
  type Upcoming,
  UpcomingKind,
} from '../../gen/lifeholder/subscriptions/v1/subscriptions_pb.ts'
import { INTL_LOCALE } from '../../i18n/format.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../../ui/icons.tsx'
import { Amount } from '../../ui/kit/Amount.tsx'
import { IconButton } from '../../ui/kit/Button.tsx'
import { messages } from './i18n.ts'
import { daysUntil, moneyOf, todayIso } from './queries.ts'
import s from './subscriptions.module.css'

// «Списания в декабре» beside the list (obligations-subscriptions.html .cal): one month as a grid
// with the days that have a charge or a last day to cancel, its charges' sum per currency in the
// head and its entries below; a click opens the subscription. The summary knows the next 30 days,
// so the arrows go from this month to the month that window ends in, and the month shown first is
// the one of the next charge (on 30.11 with the next charge on 05.12: December).
export function UpcomingCalendar({
  summary,
  onOpen,
}: {
  summary: GetSubscriptionSummaryResponse
  onOpen: (id: string) => void
}) {
  const t = useT(messages)
  const { locale, fmt } = useLocale()
  const today = todayIso()
  const entries = useMemo(
    () =>
      [
        ...summary.upcoming.filter((u) => u.date >= today),
        ...summary.deadlines.filter((d) => d.date >= today && daysUntil(d.date) <= 30),
      ].sort((a, b) => a.date.localeCompare(b.date) || a.name.localeCompare(b.name)),
    [summary, today],
  )
  const first = today.slice(0, 7)
  const last = addMonthDays(today, 30).slice(0, 7)
  const next = entries.find((e) => e.kind !== UpcomingKind.CANCEL_BY)?.date.slice(0, 7)
  const [picked, setPicked] = useState<string | null>(null)
  const month = picked ?? next ?? first
  const shown = entries.filter((e) => e.date.startsWith(month))
  // The month's charges by currency: a USD subscription is not added in as if it were EUR.
  const totals = useMemo(() => {
    const m = new Map<string, number>()
    for (const e of shown) {
      if (e.kind === UpcomingKind.CANCEL_BY) continue
      const a = moneyOf(e.amount, e.currency)
      m.set(a.currency, (m.get(a.currency) ?? 0) + Number(a.amount))
    }
    return [...m].sort(([a], [b]) => (a === 'EUR' ? -1 : b === 'EUR' ? 1 : a.localeCompare(b)))
  }, [shown])
  const days = useMemo(() => monthGrid(month), [month])
  const marks = useMemo(() => {
    const m = new Map<string, { charge: boolean; deadline: boolean }>()
    for (const e of entries) {
      const cur = m.get(e.date) ?? { charge: false, deadline: false }
      if (e.kind === UpcomingKind.CANCEL_BY) cur.deadline = true
      else cur.charge = true
      m.set(e.date, cur)
    }
    return m
  }, [entries])
  const lang = INTL_LOCALE[locale]
  const monthName = (ym: string) => {
    const name = new Intl.DateTimeFormat(lang, { month: 'long' }).format(
      new Date(`${ym}-01T12:00:00`),
    )
    return name.charAt(0).toLocaleUpperCase(lang) + name.slice(1)
  }
  const weekdays = useMemo(() => {
    const f = new Intl.DateTimeFormat(lang, { weekday: 'short' })
    // 2024-01-01 was a Monday.
    return Array.from({ length: 7 }, (_, i) => f.format(new Date(2024, 0, 1 + i)))
  }, [lang])
  const prev = shiftMonth(month, -1)
  const after = shiftMonth(month, 1)
  const windowEnd = addMonthDays(today, 30)
  return (
    <section className={s.cal} aria-labelledby="subs-cal-title" data-testid="subs-calendar">
      <header className={s.calHead}>
        <h2 id="subs-cal-title" className={s.calTitle}>
          {t('cal.titleIn', { month: t(MONTH_IN[Number(month.slice(5)) - 1] ?? 'cal.in.1') })}
        </h2>
        <span className={s.calTotal} data-testid="subs-cal-total">
          {totals.length === 0 ? (
            <Amount value="0.00" currency="EUR" tone="none" />
          ) : (
            totals.map(([cur, sum]) => (
              <Amount key={cur} value={sum.toFixed(2)} currency={cur} tone="none" />
            ))
          )}
        </span>
      </header>
      <div className={s.calNav}>
        <IconButton
          size="sm"
          label={monthName(prev)}
          icon={<Icon name="chevronLeft" size={16} />}
          isDisabled={month <= first}
          onPress={() => setPicked(prev)}
          data-testid="subs-cal-prev"
        />
        <p className={s.calMonth}>
          {monthName(month)} {month.slice(0, 4)}
        </p>
        <IconButton
          size="sm"
          label={monthName(after)}
          icon={<Icon name="chevron" size={16} />}
          isDisabled={month >= last}
          onPress={() => setPicked(after)}
          data-testid="subs-cal-next"
        />
      </div>
      <div className={s.calGrid} aria-hidden="true">
        {weekdays.map((w) => (
          <span key={w} className={s.calWd}>
            {w}
          </span>
        ))}
        {days.map((d, i) =>
          d === null ? (
            // biome-ignore lint/suspicious/noArrayIndexKey: the blank days before the 1st have no other identity.
            <span key={`blank-${i}`} />
          ) : (
            <span
              key={d}
              className={s.calDay}
              data-charge={marks.get(d)?.charge ? '' : undefined}
              data-deadline={marks.get(d)?.deadline ? '' : undefined}
              data-today={d === today ? '' : undefined}
            >
              {Number(d.slice(8))}
            </span>
          ),
        )}
      </div>
      <p className={s.calLegend}>
        <span data-kind="charge">{t('cal.charge')}</span>
        <span data-kind="deadline">{t('cal.deadline')}</span>
      </p>
      {shown.length === 0 ? (
        <p className={s.muted}>{t('kpi.upcomingNone')}</p>
      ) : (
        <ul className={s.calList}>
          {shown.map((u) => (
            <CalendarEntry key={`${u.subscriptionId}-${u.kind}-${u.date}`} u={u} onOpen={onOpen} />
          ))}
        </ul>
      )}
      {month === last && windowEnd.slice(0, 7) === month && (
        <p className={s.muted}>{t('cal.window', { date: fmt.date(windowEnd) })}</p>
      )}
    </section>
  )
}

// «в декабре»: the month as the title's sentence needs it.
const MONTH_IN = [
  'cal.in.1',
  'cal.in.2',
  'cal.in.3',
  'cal.in.4',
  'cal.in.5',
  'cal.in.6',
  'cal.in.7',
  'cal.in.8',
  'cal.in.9',
  'cal.in.10',
  'cal.in.11',
  'cal.in.12',
] as const

// YYYY-MM n months on.
function shiftMonth(month: string, n: number): string {
  const [y, m] = month.split('-').map(Number) as [number, number]
  const d = new Date(Date.UTC(y, m - 1 + n, 1))
  return `${d.getUTCFullYear()}-${String(d.getUTCMonth() + 1).padStart(2, '0')}`
}

// The ISO day n days after another.
function addMonthDays(iso: string, n: number): string {
  const [y, m, d] = iso.split('-').map(Number) as [number, number, number]
  return new Date(Date.UTC(y, m - 1, d + n)).toISOString().slice(0, 10)
}

function CalendarEntry({ u, onOpen }: { u: Upcoming; onOpen: (id: string) => void }) {
  const t = useT(messages)
  const { fmt } = useLocale()
  const deadline = u.kind === UpcomingKind.CANCEL_BY
  const a = moneyOf(u.amount, u.currency)
  const days = daysUntil(u.date)
  return (
    <li>
      <button
        type="button"
        className={s.calEntry}
        data-deadline={deadline ? '' : undefined}
        data-testid="subs-strip-item"
        onClick={() => onOpen(u.subscriptionId)}
      >
        <span className={s.calBadge}>{u.date.slice(8)}</span>
        <span className={s.calName}>
          <span>{u.name}</span>
          <small>
            {deadline
              ? t('cal.lastDay', { date: fmt.date(u.date) })
              : days <= 0
                ? t('strip.today')
                : t('strip.inDays', { n: days })}
          </small>
        </span>
        {!deadline && <Amount value={a.amount} currency={a.currency} tone="none" />}
      </button>
    </li>
  )
}

// The days of a month (YYYY-MM) in weeks from Monday, null for the blanks before the 1st.
export function monthGrid(month: string): (string | null)[] {
  const [y, m] = month.split('-').map(Number) as [number, number]
  const first = new Date(y, m - 1, 1)
  const lead = (first.getDay() + 6) % 7
  const count = new Date(y, m, 0).getDate()
  const out: (string | null)[] = Array.from({ length: lead }, () => null)
  for (let d = 1; d <= count; d++) out.push(`${month}-${String(d).padStart(2, '0')}`)
  return out
}
