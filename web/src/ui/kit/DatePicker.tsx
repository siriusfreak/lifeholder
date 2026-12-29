import type { CalendarDate } from '@internationalized/date'
import { type KeyboardEvent, useMemo, useState } from 'react'
import {
  DateField as AriaDateField,
  type DateFieldProps as AriaDateFieldProps,
  DatePicker as AriaDatePicker,
  type DatePickerProps as AriaDatePickerProps,
  Button,
  Calendar,
  CalendarCell,
  CalendarGrid,
  CalendarGridBody,
  CalendarGridHeader,
  CalendarHeaderCell,
  DateInput,
  DateSegment,
  Dialog,
  DialogTrigger,
  Group,
  Heading,
} from 'react-aria-components'
import { INTL_LOCALE } from '../../i18n/format.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../icons.tsx'
import { IconButton } from './Button.tsx'
import './Dates.css'
import { householdToday, isMonth, thisMonthISO, toCalendarDate, todayISO } from './dates.ts'
import './Field.css'
import { FieldFoot, FieldLabel, type FieldTextProps } from './Field.tsx'
import { kitMessages } from './messages.ts'
import { PopoverPanel } from './Popover.tsx'

// Dates go in and out as the API's strings ('YYYY-MM-DD', '' for none); React Aria works on
// CalendarDate inside, so no Date and no time zone is ever involved (PLAN 0.11).

interface DateValueProps extends FieldTextProps {
  value: string
  onChange: (value: string) => void
  min?: string
  max?: string
}

function bounds(min?: string, max?: string) {
  const lo = toCalendarDate(min)
  const hi = toCalendarDate(max)
  return { ...(lo ? { minValue: lo } : {}), ...(hi ? { maxValue: hi } : {}) }
}

function Segments() {
  return (
    <DateInput className="kit-field-segments">
      {(segment) => <DateSegment segment={segment} className="kit-field-segment" />}
    </DateInput>
  )
}

export type DateFieldProps = Omit<
  AriaDateFieldProps<CalendarDate>,
  'className' | 'style' | 'children' | 'value' | 'onChange' | 'minValue' | 'maxValue'
> &
  DateValueProps

// A typed date: day, month and year segments in the locale's order (дд.мм.гггг / dd/mm/yyyy);
// ↑/↓ change a segment, digits fill it and move on.
export function DateField({
  label,
  optional,
  description,
  errorMessage,
  value,
  onChange,
  min,
  max,
  ...rest
}: DateFieldProps) {
  return (
    <AriaDateField<CalendarDate>
      {...rest}
      {...bounds(min, max)}
      value={toCalendarDate(value)}
      onChange={(d) => onChange(d ? d.toString() : '')}
      isInvalid={rest.isInvalid || errorMessage !== undefined}
      className="kit-field"
    >
      {label && <FieldLabel optional={optional}>{label}</FieldLabel>}
      <DateInput className={`kit-field-box kit-field-segments`}>
        {(segment) => <DateSegment segment={segment} className="kit-field-segment" />}
      </DateInput>
      <FieldFoot description={description} errorMessage={errorMessage} />
    </AriaDateField>
  )
}

export type DatePickerProps = Omit<
  AriaDatePickerProps<CalendarDate>,
  'className' | 'style' | 'children' | 'value' | 'onChange' | 'minValue' | 'maxValue'
> &
  DateValueProps

// A date field with a calendar popover (the button at the end, or Alt+↓).
export function DatePicker({
  label,
  optional,
  description,
  errorMessage,
  value,
  onChange,
  min,
  max,
  ...rest
}: DatePickerProps) {
  const t = useT(kitMessages)
  return (
    <AriaDatePicker<CalendarDate>
      // With no date yet the calendar opens on, and the segments count from, the household's
      // today (Berlin), not the browser's: a phone abroad near midnight is a day off.
      placeholderValue={householdToday()}
      {...rest}
      {...bounds(min, max)}
      value={toCalendarDate(value)}
      onChange={(d) => onChange(d ? d.toString() : '')}
      isInvalid={rest.isInvalid || errorMessage !== undefined}
      className="kit-field"
    >
      {label && <FieldLabel optional={optional}>{label}</FieldLabel>}
      <Group className="kit-field-box">
        <Segments />
        <Button className="kit-field-trigger" aria-label={t('kit.chooseDate')}>
          <Icon name="calendar" size={16} />
        </Button>
      </Group>
      <FieldFoot description={description} errorMessage={errorMessage} />
      <PopoverPanel placement="bottom end">
        <Dialog className="kit-dates-pop">
          <Calendar<CalendarDate>>
            <header className="kit-dates-head">
              <Button slot="previous" className="kit-field-trigger">
                <Icon name="chevronLeft" size={16} />
              </Button>
              <Heading className="kit-dates-heading" />
              <Button slot="next" className="kit-field-trigger">
                <Icon name="chevron" size={16} />
              </Button>
            </header>
            <CalendarGrid className="kit-dates-grid">
              <CalendarGridHeader>
                {(day) => (
                  <CalendarHeaderCell className="kit-dates-weekday">{day}</CalendarHeaderCell>
                )}
              </CalendarGridHeader>
              <CalendarGridBody>
                {(date) => (
                  <CalendarCell
                    date={date}
                    // React Aria's data-today is the browser's day; the ring marks the household's.
                    className={({ date: d }) =>
                      d.toString() === todayISO()
                        ? `kit-dates-cell kit-dates-today`
                        : 'kit-dates-cell'
                    }
                  />
                )}
              </CalendarGridBody>
            </CalendarGrid>
          </Calendar>
        </Dialog>
      </PopoverPanel>
    </AriaDatePicker>
  )
}

export interface MonthPickerProps extends FieldTextProps {
  // 'YYYY-MM'
  value: string
  onChange: (value: string) => void
  min?: string
  max?: string
  isDisabled?: boolean
}

function monthNames(tag: string): string[] {
  const fmt = new Intl.DateTimeFormat(tag, { month: 'long', timeZone: 'UTC' })
  return Array.from({ length: 12 }, (_, i) => fmt.format(Date.UTC(2000, i, 15)))
}

function shortMonthNames(tag: string): string[] {
  const fmt = new Intl.DateTimeFormat(tag, { month: 'short', timeZone: 'UTC' })
  return Array.from({ length: 12 }, (_, i) => fmt.format(Date.UTC(2000, i, 15)).replace('.', ''))
}

const pad = (n: number) => String(n).padStart(2, '0')

// Cells per row of the month grid (Dates.css .kit-dates-months).
const MONTH_COLUMNS = 4

function monthGridKeys(e: KeyboardEvent<HTMLElement>, page: (delta: -1 | 1) => void) {
  const move: Record<string, number> = {
    ArrowLeft: -1,
    ArrowRight: 1,
    ArrowUp: -MONTH_COLUMNS,
    ArrowDown: MONTH_COLUMNS,
  }
  if (e.key === 'PageUp' || e.key === 'PageDown') {
    e.preventDefault()
    page(e.key === 'PageUp' ? -1 : 1)
    return
  }
  const delta = move[e.key]
  if (delta === undefined) return
  const cells = [...e.currentTarget.querySelectorAll<HTMLButtonElement>('button')]
  const i = cells.indexOf(document.activeElement as HTMLButtonElement)
  if (i < 0) return
  e.preventDefault()
  // Past a month that cannot be picked to the next one that can, in the same direction.
  for (let j = i + delta; j >= 0 && j < cells.length; j += delta) {
    const cell = cells[j]
    if (cell && !cell.disabled) {
      cell.focus()
      return
    }
  }
}

// A month (payslips, statements, a budget): a button with «ноябрь 2026» that opens a year with
// its twelve months as buttons. Arrows only move focus (←/→ by one, ↑/↓ by a row of the grid),
// PageUp/PageDown change the year, Enter, Space or a click picks and closes. Not a radio group:
// a radio is chosen on every arrow press, which here saved the month and closed the popover.
export function MonthPicker({
  label,
  optional,
  description,
  errorMessage,
  value,
  onChange,
  min,
  max,
  isDisabled,
}: MonthPickerProps) {
  const t = useT(kitMessages)
  const { locale } = useLocale()
  const tag = INTL_LOCALE[locale]
  const names = useMemo(() => monthNames(tag), [tag])
  const short = useMemo(() => shortMonthNames(tag), [tag])
  const current = isMonth(value) ? value : thisMonthISO()
  const [open, setOpen] = useState(false)
  const [year, setYear] = useState(() => Number(current.slice(0, 4)))
  const allowed = (m: string) => (!min || m >= min.slice(0, 7)) && (!max || m <= max.slice(0, 7))
  const now = thisMonthISO()
  const shown = isMonth(value)
    ? `${names[Number(value.slice(5, 7)) - 1]} ${value.slice(0, 4)}`
    : t('kit.chooseMonth')
  const minYear = min ? Number(min.slice(0, 4)) : -Infinity
  const maxYear = max ? Number(max.slice(0, 4)) : Infinity
  // Focus opens on the chosen month of the year shown, else this month, else the first one
  // that can be picked.
  const yearMonths = short.map((_, i) => `${year}-${pad(i + 1)}`)
  const focusFirst =
    [value, now].find((m) => yearMonths.includes(m) && allowed(m)) ?? yearMonths.find(allowed)

  return (
    <div className="kit-field">
      {label && (
        <span className="kit-field-label">
          {label}
          {optional && <span className="kit-field-optional">· {t('kit.optional')}</span>}
        </span>
      )}
      <DialogTrigger
        isOpen={open}
        onOpenChange={(o) => {
          if (o) setYear(Number(current.slice(0, 4)))
          setOpen(o)
        }}
      >
        <Button
          className={`kit-field-box kit-dates-trigger`}
          {...(isDisabled === undefined ? {} : { isDisabled })}
          aria-label={label ? `${label}: ${shown}` : shown}
        >
          <span className="kit-field-value">{shown}</span>
          <span className="kit-field-adornment" aria-hidden="true">
            <Icon name="calendar" size={16} />
          </span>
        </Button>
        <PopoverPanel placement="bottom start">
          <Dialog aria-label={t('kit.chooseMonth')} className="kit-dates-pop">
            <div className="kit-dates-head">
              <IconButton
                size="sm"
                label={t('kit.prevYear')}
                icon={<Icon name="chevronLeft" size={16} />}
                isDisabled={year - 1 < minYear}
                onPress={() => setYear((y) => y - 1)}
              />
              <span className="kit-dates-heading" aria-live="polite">
                {year}
              </span>
              <IconButton
                size="sm"
                label={t('kit.nextYear')}
                icon={<Icon name="chevron" size={16} />}
                isDisabled={year + 1 > maxYear}
                onPress={() => setYear((y) => y + 1)}
              />
            </div>
            <Group
              aria-label={String(year)}
              className="kit-dates-months"
              onKeyDown={(e) =>
                monthGridKeys(e, (d) => setYear((y) => Math.min(maxYear, Math.max(minYear, y + d))))
              }
            >
              {short.map((name, i) => {
                const m = `${year}-${pad(i + 1)}`
                const selected = m === value
                return (
                  // Keyed by position: PageUp/PageDown keep focus on the same month of the year.
                  <Button
                    key={name}
                    className="kit-dates-month"
                    aria-pressed={selected}
                    isDisabled={!allowed(m)}
                    autoFocus={m === focusFirst}
                    data-selected={selected ? '' : undefined}
                    data-current={m === now ? '' : undefined}
                    onPress={() => {
                      onChange(m)
                      setOpen(false)
                    }}
                  >
                    {/* «янв» on screen, «январь 2026» read out: an aria-label that does not
                        contain the visible text would not match what a voice user says. */}
                    <span aria-hidden="true">{name}</span>
                    <span className="visually-hidden">{`${names[i]} ${year}`}</span>
                  </Button>
                )
              })}
            </Group>
          </Dialog>
        </PopoverPanel>
      </DialogTrigger>
      {description && <span className="kit-field-description">{description}</span>}
      {errorMessage && (
        <span className="kit-field-error" role="alert">
          {errorMessage}
        </span>
      )}
    </div>
  )
}
