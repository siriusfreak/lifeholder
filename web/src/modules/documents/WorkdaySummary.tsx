import './WorkdaySummary.css'
import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { useId, useState } from 'react'
import { svcKey } from '../../api/rpcKeys.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { WorkdayImports } from './WorkdayImports.tsx'
import {
  CalendarService,
  type Day,
  DayKind,
  DaySource,
  dayKindName,
  daySourceName,
  monthOf,
  type WorkdaySummary as Summary,
} from './work.ts'
import { workMessages } from './workI18n.ts'
import type { WorkT } from './workParts.tsx'

// The counts by their message and field; the test ids keep the REST field names.
const COUNTS = [
  ['work.office', 'officeDays', 'office_days'],
  ['work.home_office', 'homeOfficeDays', 'home_office_days'],
  ['work.business_trip', 'businessTripDays', 'business_trip_days'],
  ['work.vacation', 'vacationDays', 'vacation_days'],
  ['work.sick', 'sickDays', 'sick_days'],
  ['work.holiday', 'holidayDays', 'holiday_days'],
] as const

const KINDS: readonly DayKind[] = [
  DayKind.OFFICE,
  DayKind.HOME_OFFICE,
  DayKind.BUSINESS_TRIP,
  DayKind.VACATION,
  DayKind.SICK,
  DayKind.HOLIDAY,
  DayKind.WEEKEND,
  DayKind.OFF,
]

const CONFLICTS = ['', 'office_and_home_office', 'trip_and_home_office'] as const

// The Homeoffice line of the tax year («N days × 6 €») / Anlage N lines 110, 111, 204: the year's day counts
// from the calendar, and a per-month review where days can be corrected.
export function WorkdaySummary({ year }: { year: number }) {
  const t = useT(workMessages)
  const { fmt } = useLocale()
  const errorText = useDescribeError(workMessages)
  const id = useId()
  const summary = useQuery(
    CalendarService.method.getWorkdays,
    { year },
    {
      select: (r) => r.summary,
    },
  )
  const s = summary.data
  return (
    <section className="card" aria-labelledby={`${id}-t`} data-testid="workdays">
      <h2 id={`${id}-t`}>
        {t('work.title', { year })}
        {s && (
          <span className="muted small">{t('work.through', { date: fmt.date(s.through) })}</span>
        )}
      </h2>
      {summary.isPending && (
        <div className="empty" role="status" data-testid="workdays-loading">
          {t('work.loading')}
        </div>
      )}
      {summary.isError && (
        <div className="notice error" role="alert" data-testid="workdays-error">
          <span className="wds-error-text">
            {t('work.error', { reason: errorText(summary.error) })}
          </span>
          <button type="button" className="btn" onClick={() => void summary.refetch()}>
            {t('form.retry')}
          </button>
        </div>
      )}
      {s && <Counts t={t} s={s} />}
      {s && <ReviewDays t={t} year={year} />}
      {s && <WorkdayImports />}
    </section>
  )
}

function Counts({ t, s }: { t: WorkT; s: Summary }) {
  const { fmt } = useLocale()
  return (
    <>
      {!s.configured && (
        <div className="notice" data-testid="workdays-not-configured">
          {t('work.notConfigured')}
        </div>
      )}
      <div className="grid3 wds-kpis">
        {COUNTS.map(([label, field, testId]) => (
          <div className="kpi" key={field} data-testid={`workdays-${testId}`}>
            <div className="label">{t(label)}</div>
            <div className="v num">{s[field]}</div>
          </div>
        ))}
      </div>
      <p className="small" data-testid="workdays-commute">
        {t('work.commute', {
          days: s.officeDays,
          km: fmt.number(Number(s.distanceKm)),
          total: fmt.number(Number(s.commuteKm)),
        })}
      </p>
      {s.homeOfficeDays > 210 && <p className="muted xsmall">{t('work.homeCap')}</p>}
      {s.conflictDays > 0 && (
        <div className="notice" data-testid="workdays-conflicts">
          {t(s.noOtherWorkplace ? 'work.conflictsNoOther' : 'work.conflicts', {
            count: s.conflictDays,
          })}
        </div>
      )}
      {s.trips.length > 0 && (
        <p className="small" data-testid="workdays-trips">
          {t('work.trips', {
            count: s.trips.length,
            days: s.trips.reduce((n, tr) => n + tr.days, 0),
          })}
        </p>
      )}
      <details>
        <summary className="small">{t('work.months')}</summary>
        <div className="tblwrap">
          <table className="table" data-testid="workdays-months">
            <thead>
              <tr>
                <th>{t('work.month')}</th>
                {COUNTS.map(([label]) => (
                  <th className="r" key={label}>
                    {t(label)}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {s.months
                .filter((m) => m.counted)
                .map((m) => (
                  <tr key={m.month}>
                    <td>{m.month}</td>
                    <td className="r num">{m.office}</td>
                    <td className="r num">{m.homeOffice}</td>
                    <td className="r num">{m.businessTrip}</td>
                    <td className="r num">{m.vacation}</td>
                    <td className="r num">{m.sick}</td>
                    <td className="r num">{m.holiday}</td>
                  </tr>
                ))}
            </tbody>
          </table>
        </div>
      </details>
    </>
  )
}

function monthsOf(year: number, now: Date): string[] {
  const last = year === now.getFullYear() ? now.getMonth() + 1 : 12
  return Array.from({ length: last }, (_, i) => `${year}-${String(i + 1).padStart(2, '0')}`)
}

function ReviewDays({ t, year }: { t: WorkT; year: number }) {
  const queryClient = useQueryClient()
  const { fmt } = useLocale()
  const errorText = useDescribeError(workMessages)
  const now = new Date()
  const months = monthsOf(year, now)
  const [month, setMonth] = useState(() =>
    year === now.getFullYear() ? monthOf(now) : (months[months.length - 1] ?? `${year}-12`),
  )
  const [open, setOpen] = useState(false)
  const selectId = useId()
  const days = useQuery(
    CalendarService.method.listDays,
    { month },
    {
      enabled: open,
      select: (r) => r.items,
    },
  )
  const refresh = {
    onSettled: () => queryClient.invalidateQueries({ queryKey: svcKey(CalendarService) }),
  }
  const set = useMutation(CalendarService.method.setDay, refresh)
  const reset = useMutation(CalendarService.method.resetDay, refresh)
  // A kind sets the day, none puts it back to what the calendar says.
  const setDay = {
    isPending: set.isPending || reset.isPending,
    isError: set.isError || reset.isError,
    error: set.error ?? reset.error,
    mutate: ({ date, kind }: { date: string; kind: DayKind | null }) =>
      kind === null ? reset.mutate({ date }) : set.mutate({ date, kind }),
  }
  return (
    <details onToggle={(e) => setOpen(e.currentTarget.open)} data-testid="workdays-review">
      <summary className="small">{t('work.review')}</summary>
      <label className="field wds-field" htmlFor={selectId}>
        {t('work.reviewMonth')}
        <select
          id={selectId}
          className="fld"
          value={month}
          data-testid="workdays-review-month"
          onChange={(e) => setMonth(e.target.value)}
        >
          {months.map((m) => (
            <option key={m} value={m}>
              {m}
            </option>
          ))}
        </select>
      </label>
      {setDay.isError && (
        <div className="notice error" role="alert">
          {errorText(setDay.error)}
        </div>
      )}
      {days.data && (
        <div className="tblwrap">
          <table className="table" data-testid="workdays-days">
            <thead>
              <tr>
                <th>{t('work.day')}</th>
                <th>{t('work.kind')}</th>
                <th>{t('work.why')}</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {days.data.map((d) => (
                <DayRow
                  key={d.date}
                  t={t}
                  day={d}
                  label={fmt.date(`${d.date}T12:00:00`)}
                  busy={setDay.isPending}
                  onSet={(kind) => setDay.mutate({ date: d.date, kind })}
                />
              ))}
            </tbody>
          </table>
        </div>
      )}
    </details>
  )
}

function DayRow({
  t,
  day,
  label,
  busy,
  onSet,
}: {
  t: WorkT
  day: Day
  label: string
  busy: boolean
  onSet: (kind: DayKind | null) => void
}) {
  return (
    <tr data-testid="workday-row" data-kind={dayKindName(day.kind)}>
      <td className="num">{label}</td>
      <td>
        <select
          className="fld"
          value={dayKindName(day.kind)}
          disabled={busy}
          aria-label={`${t('work.kind')} ${label}`}
          data-testid={`workday-kind-${day.date}`}
          onChange={(e) => onSet(KINDS.find((k) => dayKindName(k) === e.target.value) ?? null)}
        >
          {KINDS.map((k) => (
            <option key={k} value={dayKindName(k)}>
              {t(`work.kind.${dayKindName(k)}`)}
            </option>
          ))}
        </select>
      </td>
      <td className="muted small">
        {t(`work.source.${daySourceName(day.source, day.sourceKey)}`)}
        {day.reason ? ` · ${day.reason}` : ''}
        {day.conflict && CONFLICTS[day.conflict] && (
          <span className="chip amber" data-testid={`workday-conflict-${day.date}`}>
            {t(
              `work.conflict.${CONFLICTS[day.conflict] as Exclude<(typeof CONFLICTS)[number], ''>}`,
            )}
          </span>
        )}
        {day.homeOffice && day.kind !== DayKind.HOME_OFFICE && (
          <span className="chip teal">{t('work.alsoHome')}</span>
        )}
      </td>
      <td>
        {day.source === DaySource.USER && (
          <button
            type="button"
            className="btn ghost"
            disabled={busy}
            data-testid={`workday-reset-${day.date}`}
            onClick={() => onSet(null)}
          >
            {t('work.reset')}
          </button>
        )}
      </td>
    </tr>
  )
}
