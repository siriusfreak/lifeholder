import { screen, waitFor, within } from '@testing-library/react'
import { useState } from 'react'
import { I18nProvider as AriaI18nProvider } from 'react-aria-components'
import { describe, expect, it, vi } from 'vitest'
import { DateField, DatePicker, MonthPicker } from './DatePicker.tsx'
import { isMonth, thisMonthISO, toCalendarDate, todayISO } from './dates.ts'
import { renderKit } from './testing.tsx'

function useDate(initial: string, spy?: (v: string) => void) {
  const [v, setV] = useState(initial)
  return [
    v,
    (x: string) => {
      setV(x)
      spy?.(x)
    },
  ] as const
}

function Field({ spy }: { spy?: (v: string) => void }) {
  const [v, set] = useDate('2026-11-28', spy)
  return <DateField label="Дата" value={v} onChange={set} />
}

function P({ spy }: { spy: (v: string) => void }) {
  const [v, set] = useDate('2026-11-28', spy)
  return <DatePicker label="Оплачено" value={v} onChange={set} max="2026-11-30" />
}

function M({ spy }: { spy: (v: string) => void }) {
  const [v, set] = useDate('2026-03', spy)
  return <MonthPicker label="Месяц" value={v} onChange={set} max="2026-11" />
}

describe('dates helpers', () => {
  it('reads API dates and months', () => {
    expect(toCalendarDate('2026-11-28')?.toString()).toBe('2026-11-28')
    expect(toCalendarDate('2026-11-28T10:00:00Z')?.toString()).toBe('2026-11-28')
    expect(toCalendarDate('')).toBeNull()
    expect(toCalendarDate('nope')).toBeNull()
    expect(todayISO()).toMatch(/^\d{4}-\d{2}-\d{2}$/)
    expect(isMonth(thisMonthISO())).toBe(true)
    expect(isMonth('2026-13')).toBe(false)
  })
})

describe('DateField', () => {
  it('shows day, month, year segments in the ru order; ↑ changes the focused one', async () => {
    const spy = vi.fn()
    const { user } = renderKit(<Field spy={spy} />)
    const group = screen.getByRole('group', { name: 'Дата' })
    const segments = within(group).getAllByRole('spinbutton')
    expect(segments.map((s) => s.textContent)).toEqual(['28', '11', '2026'])
    await user.tab()
    expect(segments[0]).toHaveFocus()
    await user.keyboard('{ArrowUp}')
    expect(spy).toHaveBeenLastCalledWith('2026-11-29')
    await user.keyboard('{ArrowRight}')
    expect(segments[1]).toHaveFocus()
  })

  it('follows the locale: en-GB and de-DE', () => {
    const { unmount } = renderKit(<Field />, { locale: 'en' })
    expect(
      within(screen.getByRole('group', { name: 'Дата' }))
        .getAllByRole('spinbutton')
        .map((s) => s.textContent),
    ).toEqual(['28', '11', '2026'])
    unmount()
    renderKit(
      <AriaI18nProvider locale="de-DE">
        <Field />
      </AriaI18nProvider>,
    )
    const group = screen.getByRole('group', { name: 'Дата' })
    expect(group).toHaveTextContent('28.11.2026')
  })
})

describe('DatePicker', () => {
  it('opens a calendar from its button, picks a day and closes', async () => {
    const spy = vi.fn()
    const { user } = renderKit(<P spy={spy} />)
    await user.click(screen.getByRole('button', { name: /Выбрать дату/ }))
    const dialog = await screen.findByRole('dialog')
    const grid = within(dialog).getByRole('grid')
    expect(within(grid).getByRole('button', { name: /28 ноября/ })).toHaveFocus()
    await user.keyboard('{ArrowLeft}{Enter}')
    expect(spy).toHaveBeenLastCalledWith('2026-11-27')
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
  })
})

describe('MonthPicker', () => {
  it('opens a year of months; arrows only move, Enter picks, Esc gives focus back', async () => {
    const spy = vi.fn()
    const { user } = renderKit(<M spy={spy} />)
    const trigger = screen.getByRole('button', { name: 'Месяц: март 2026' })
    await user.click(trigger)
    const dialog = await screen.findByRole('dialog', { name: 'Выбрать месяц' })
    const months = within(within(dialog).getByRole('group', { name: '2026' })).getAllByRole(
      'button',
    )
    expect(months).toHaveLength(12)
    const march = within(dialog).getByRole('button', { name: 'март 2026' })
    expect(march).toHaveAttribute('aria-pressed', 'true')
    expect(march).toHaveAttribute('data-selected')
    expect(within(dialog).getByRole('button', { name: 'декабрь 2026' })).toBeDisabled()
    expect(within(dialog).getByRole('button', { name: 'Следующий год' })).toBeDisabled()
    // Focus opens on the chosen month; arrows browse without picking (one press used to save
    // April and close the popover).
    await waitFor(() => expect(march).toHaveFocus())
    await user.keyboard('{ArrowRight}')
    expect(within(dialog).getByRole('button', { name: 'апрель 2026' })).toHaveFocus()
    // ↓ moves a row of the four-column grid; ↑ back.
    await user.keyboard('{ArrowDown}')
    expect(within(dialog).getByRole('button', { name: 'август 2026' })).toHaveFocus()
    await user.keyboard('{ArrowRight}{ArrowRight}')
    expect(within(dialog).getByRole('button', { name: 'октябрь 2026' })).toHaveFocus()
    // December is past max: → stops on November.
    await user.keyboard('{ArrowRight}{ArrowRight}')
    expect(within(dialog).getByRole('button', { name: 'ноябрь 2026' })).toHaveFocus()
    await user.keyboard('{ArrowLeft}{ArrowUp}{ArrowDown}')
    expect(within(dialog).getByRole('button', { name: 'октябрь 2026' })).toHaveFocus()
    expect(spy).not.toHaveBeenCalled()
    expect(screen.getByRole('dialog')).toBeInTheDocument()
    await user.keyboard('{Enter}')
    expect(spy).toHaveBeenLastCalledWith('2026-10')
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    expect(screen.getByRole('button', { name: 'Месяц: октябрь 2026' })).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: 'Месяц: октябрь 2026' }))
    await waitFor(() => expect(screen.getByRole('button', { name: 'октябрь 2026' })).toHaveFocus())
    // PageUp shows the year before; a click picks.
    await user.keyboard('{PageUp}')
    expect(await screen.findByRole('button', { name: 'октябрь 2025' })).toHaveFocus()
    await user.click(screen.getByRole('button', { name: 'апрель 2025' }))
    expect(spy).toHaveBeenLastCalledWith('2025-04')
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())

    await user.click(screen.getByRole('button', { name: 'Месяц: апрель 2025' }))
    await screen.findByRole('dialog')
    await user.keyboard('{Escape}')
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Месяц: апрель 2025' })).toHaveFocus(),
    )
  })
})
