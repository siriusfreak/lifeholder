import { type KeyboardEvent, useState } from 'react'
import { useLocale, useT } from '../i18n/I18nProvider.tsx'
import { shellMessages } from '../i18n/shell.ts'
import './PeriodPicker.css'
import { DateField } from './kit/DatePicker.tsx'
import { Popover } from './Popover.tsx'
import {
  anchoredRange,
  canStep,
  isoDate,
  monthIndex,
  monthName,
  type PeriodValue,
  PRESETS,
  type PresetId,
  periodLabel,
  periodRange,
  presetOf,
  presetValue,
  stepPeriod,
} from './period.ts'

export interface PeriodPickerProps {
  value: PeriodValue
  onChange: (v: PeriodValue) => void
  presets?: readonly PresetId[]
  // 'year' shows a grid of years instead of months (pages with yearly figures).
  granularity?: 'month' | 'year'
  label?: string
  testId?: string
  // Year mode: the first year with data; earlier years are not offered (default 2000).
  minYear?: number
  // Year mode: the only years that may be chosen (a page with figures of some years only); the
  // arrows step to the next of them, the others are greyed out in the grid.
  years?: readonly number[]
  // A month that starts on this day (a budget from the pay day): the trigger names its days,
  // «25 окт – 24 нояб 2026», and the month stands for that period.
  anchorDay?: number
  // Months after the current one that may be chosen (a budget planned ahead); none by default.
  future?: number
  // The month the current period stands for, when it is not the calendar's (a period from the
  // 25th is still last month's on the 10th): future counts from it.
  current?: { year: number; month: number }
  // The shown period's days as the server has them (a pay day moved back over a weekend):
  // the trigger names these instead of the anchor's.
  range?: { from: string; to: string }
}

// ‹ Ноябрь 2026 ▾ › — arrows step one period, the middle opens presets, a month grid and a custom
// range. ←/→ on the trigger step too; the page adds [ and ].
export function PeriodPicker({
  value,
  onChange,
  presets = PRESETS,
  granularity = 'month',
  label,
  testId = 'period-picker',
  minYear,
  years,
  anchorDay = 1,
  future = 0,
  current,
  range,
}: PeriodPickerProps) {
  const t = useT(shellMessages)
  const name = label ?? t('ui.period.label')
  const { locale } = useLocale()
  const now = new Date()
  const last =
    (current
      ? monthIndex(current.year, current.month)
      : monthIndex(now.getFullYear(), now.getMonth() + 1)) + future
  const text =
    anchorDay > 1 && value.kind === 'month'
      ? periodLabel(
          { kind: 'range', ...(range ?? anchoredRange(value.year, value.month, anchorDay)) },
          locale,
          '',
        )
      : periodLabel(value, locale, t('ui.period.all'))
  // With a list of years, an arrow steps to the nearest listed year that way.
  const listed = (d: -1 | 1) =>
    value.kind === 'year' && years
      ? years
          .filter((y) => (d < 0 ? y < value.year : y > value.year))
          .sort((a, b) => (d < 0 ? b - a : a - b))[0]
      : undefined
  const step = (d: -1 | 1): PeriodValue => {
    const y = listed(d)
    return y === undefined ? stepPeriod(value, d) : { kind: 'year', year: y }
  }
  const prev =
    value.kind === 'year' && years
      ? listed(-1) !== undefined
      : canStep(value, -1) &&
        !(minYear !== undefined && value.kind === 'year' && value.year <= minYear)
  const next =
    value.kind === 'year' && years
      ? listed(1) !== undefined
      : value.kind === 'month' && future > 0
        ? monthIndex(value.year, value.month) < last
        : canStep(value, 1)
  return (
    // biome-ignore lint/a11y/useSemanticElements: a fieldset would break the inline control layout; role=group carries the same meaning.
    <div className="ui-period-picker-period" role="group" aria-label={name}>
      <button
        type="button"
        className="ui-period-picker-step"
        aria-label={t('ui.period.prev')}
        title={t('ui.period.prev')}
        disabled={!prev}
        data-testid="period-prev"
        onClick={() => onChange(step(-1))}
      >
        ‹
      </button>
      <Popover
        label={t('ui.period.dialog')}
        className="ui-period-picker-popover"
        initialFocus="[data-period-option][aria-pressed='true']"
        trigger={(p, open) => (
          <button
            {...p}
            type="button"
            className="ui-period-picker-trigger"
            data-testid={testId}
            aria-label={`${name}: ${text}`}
            onKeyDown={(e) => {
              if (e.key === 'ArrowLeft' && prev) {
                e.preventDefault()
                onChange(step(-1))
              } else if (e.key === 'ArrowRight' && next) {
                e.preventDefault()
                onChange(step(1))
              } else if (e.key === 'ArrowDown' && !open) {
                e.preventDefault()
                p.onClick()
              }
            }}
          >
            <span className="ui-period-picker-text">{text}</span>
            <span aria-hidden="true" className="ui-period-picker-caret">
              ▾
            </span>
          </button>
        )}
      >
        {(close) => (
          <PeriodPanel
            value={value}
            presets={presets}
            granularity={granularity}
            minYear={minYear}
            years={years}
            last={last}
            onPick={(v) => {
              onChange(v)
              close()
            }}
          />
        )}
      </Popover>
      <button
        type="button"
        className="ui-period-picker-step"
        aria-label={t('ui.period.next')}
        title={t('ui.period.next')}
        disabled={!next}
        data-testid="period-next"
        onClick={() => onChange(step(1))}
      >
        ›
      </button>
    </div>
  )
}

function PeriodPanel({
  value,
  presets,
  granularity,
  minYear,
  years,
  last,
  onPick,
}: {
  value: PeriodValue
  presets: readonly PresetId[]
  granularity: 'month' | 'year'
  minYear: number | undefined
  years: readonly number[] | undefined
  // The last month that may be chosen (monthIndex).
  last: number
  onPick: (v: PeriodValue) => void
}) {
  const t = useT(shellMessages)
  const now = new Date()
  const active = presetOf(value, now)
  const [custom, setCustom] = useState(active === 'custom')
  const range = periodRange(value, now)
  const [from, setFrom] = useState(range.from)
  const [to, setTo] = useState(value.kind === 'all' ? isoDate(now) : range.to)
  const invalid = from !== '' && to !== '' && from > to
  const apply = () => {
    if (from && to && !invalid) onPick({ kind: 'range', from, to })
  }
  return (
    <div className="ui-period-picker-panel">
      <ul className="ui-period-picker-presets">
        {presets.map((id) => (
          <li key={id}>
            <button
              type="button"
              className="ui-period-picker-preset"
              aria-pressed={active === id}
              data-period-option=""
              data-testid={`period-preset-${id}`}
              onClick={() => {
                const v = presetValue(id, now)
                if (v) onPick(v)
                else setCustom(true)
              }}
            >
              {t(`ui.period.${id}`)}
            </button>
          </li>
        ))}
      </ul>
      <div className="ui-period-picker-main">
        {granularity === 'month' ? (
          <MonthGrid value={value} now={now} last={last} onPick={onPick} />
        ) : (
          <YearGrid
            value={value}
            now={now}
            minYear={minYear ?? 2000}
            years={years}
            onPick={onPick}
          />
        )}
        {custom && (
          // biome-ignore lint/a11y/noStaticElementInteractions: Enter in either date field applies the range.
          <div
            className="ui-period-picker-custom"
            onKeyDown={(e) => {
              if (
                e.key === 'Enter' &&
                e.target instanceof HTMLElement &&
                e.target.closest('.kit-field')
              ) {
                e.preventDefault()
                apply()
              }
            }}
          >
            {/* The kit's typed date (дд.мм.гггг in the app's language), not the browser's own. */}
            <DateField
              label={t('ui.period.from')}
              value={from}
              max={isoDate(now)}
              data-testid="period-from"
              onChange={setFrom}
            />
            <DateField
              label={t('ui.period.to')}
              value={to}
              data-testid="period-to"
              onChange={setTo}
            />
            <button
              type="button"
              className="btn pri"
              disabled={!from || !to || invalid}
              data-testid="period-apply"
              onClick={apply}
            >
              {t('ui.period.apply')}
            </button>
            {invalid && (
              <p className="ui-period-picker-error" role="alert">
                {t('ui.period.invalid')}
              </p>
            )}
          </div>
        )}
      </div>
    </div>
  )
}

// Cells per row of the month and year grids (PeriodPicker.css .ui-period-picker-grid).
const GRID_COLUMNS = 4

// Arrow keys move between cells (up and down by a row), PageUp/PageDown page the header.
function gridKeys(e: KeyboardEvent<HTMLDivElement>, page: (delta: -1 | 1) => void) {
  const cells = [...e.currentTarget.querySelectorAll<HTMLButtonElement>('button')]
  const i = cells.indexOf(document.activeElement as HTMLButtonElement)
  const move: Record<string, number> = {
    ArrowLeft: -1,
    ArrowRight: 1,
    ArrowUp: -GRID_COLUMNS,
    ArrowDown: GRID_COLUMNS,
  }
  if (e.key in move && i >= 0) {
    e.preventDefault()
    const j = Math.min(cells.length - 1, Math.max(0, i + (move[e.key] ?? 0)))
    cells[j]?.focus()
  } else if (e.key === 'PageUp' || e.key === 'PageDown') {
    e.preventDefault()
    page(e.key === 'PageUp' ? -1 : 1)
  }
}

function MonthGrid({
  value,
  now,
  last,
  onPick,
}: {
  value: PeriodValue
  now: Date
  last: number
  onPick: (v: PeriodValue) => void
}) {
  const t = useT(shellMessages)
  const { locale } = useLocale()
  const [year, setYear] = useState(
    value.kind === 'month' || value.kind === 'year' ? value.year : now.getFullYear(),
  )
  const thisYear = now.getFullYear()
  const thisMonth = now.getMonth() + 1
  const lastYear = Math.floor(last / 12)
  return (
    <div>
      <div className="ui-period-picker-head">
        <button
          type="button"
          className="btn icon ghost"
          aria-label={t('ui.period.prevYear')}
          disabled={year <= 2000}
          onClick={() => setYear(year - 1)}
        >
          ‹
        </button>
        <span className="num" aria-live="polite">
          {year}
        </span>
        <button
          type="button"
          className="btn icon ghost"
          aria-label={t('ui.period.nextYear')}
          disabled={year >= lastYear}
          onClick={() => setYear(year + 1)}
        >
          ›
        </button>
      </div>
      {/* biome-ignore lint/a11y/noStaticElementInteractions: arrow-key navigation between the month buttons. */}
      <div
        className="ui-period-picker-grid"
        onKeyDown={(e) =>
          gridKeys(e, (d) => setYear((y) => Math.min(lastYear, Math.max(2000, y + d))))
        }
      >
        {Array.from({ length: 12 }, (_, i) => i + 1).map((m) => {
          const future = monthIndex(year, m) > last
          const sel = value.kind === 'month' && value.year === year && value.month === m
          const current = year === thisYear && m === thisMonth
          return (
            <button
              key={m}
              type="button"
              className="ui-period-picker-cell"
              aria-pressed={sel}
              aria-current={current ? 'date' : undefined}
              data-period-option=""
              aria-label={`${monthName(m, locale)} ${year}`}
              disabled={future}
              data-testid={`period-month-${year}-${String(m).padStart(2, '0')}`}
              onClick={() => onPick({ kind: 'month', year, month: m })}
            >
              {monthName(m, locale, 'short')}
            </button>
          )
        })}
      </div>
    </div>
  )
}

function YearGrid({
  value,
  now,
  minYear,
  years: only,
  onPick,
}: {
  value: PeriodValue
  now: Date
  minYear: number
  years: readonly number[] | undefined
  onPick: (v: PeriodValue) => void
}) {
  const t = useT(shellMessages)
  const thisYear = now.getFullYear()
  const first = Math.max(2000, Math.min(minYear, thisYear))
  const [end, setEnd] = useState(thisYear)
  const years = Array.from({ length: 12 }, (_, i) => end - 11 + i).filter((y) => y >= first)
  return (
    <div>
      <div className="ui-period-picker-head">
        <button
          type="button"
          className="btn icon ghost"
          aria-label={t('ui.period.prevYear')}
          disabled={end - 12 < first}
          onClick={() => setEnd(end - 12)}
        >
          ‹
        </button>
        <span className="num">
          {years[0]}–{years.at(-1)}
        </span>
        <button
          type="button"
          className="btn icon ghost"
          aria-label={t('ui.period.nextYear')}
          disabled={end >= thisYear}
          onClick={() => setEnd(Math.min(thisYear, end + 12))}
        >
          ›
        </button>
      </div>
      {/* biome-ignore lint/a11y/noStaticElementInteractions: arrow-key navigation between the year buttons. */}
      <div
        className="ui-period-picker-grid"
        onKeyDown={(e) => gridKeys(e, (d) => setEnd((x) => Math.min(thisYear, x + d * 12)))}
      >
        {years.map((y) => {
          const sel = value.kind === 'year' && value.year === y
          return (
            <button
              key={y}
              type="button"
              className={`ui-period-picker-cell num`}
              aria-pressed={sel}
              aria-current={y === thisYear ? 'date' : undefined}
              data-period-option=""
              data-testid={`period-year-${y}`}
              disabled={only !== undefined && !only.includes(y)}
              onClick={() => onPick({ kind: 'year', year: y })}
            >
              {y}
            </button>
          )
        })}
      </div>
    </div>
  )
}
