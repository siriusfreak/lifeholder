import { parseDate } from '@internationalized/date'
import { screen, within } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { DatePicker } from './DatePicker.tsx'
import './Dates.css'
import { renderKit } from './testing.tsx'

// The household's day (Berlin) differs from the browser's here, as on a phone abroad near
// midnight: the calendar must open on, and ring, the Berlin day.
vi.mock('./dates.ts', async (importOriginal) => {
  const real = await importOriginal<typeof import('./dates.ts')>()
  return {
    ...real,
    householdToday: () => parseDate('2025-02-10'),
    todayISO: () => '2025-02-10',
    thisMonthISO: () => '2025-02',
  }
})

describe('DatePicker today', () => {
  it("opens an empty field on the household's month and rings the household's day", async () => {
    const { user } = renderKit(<DatePicker label="Оплачено" value="" onChange={() => {}} />)
    await user.click(screen.getByRole('button', { name: /Выбрать дату/ }))
    const dialog = await screen.findByRole('dialog')
    expect(within(dialog).getByRole('heading')).toHaveTextContent(/февраль 2025/i)
    const grid = within(dialog).getByRole('grid')
    const day = within(grid).getByRole('button', { name: /10 февраля/ })
    expect('kit-dates-today').toBeTruthy()
    expect(day).toHaveClass('kit-dates-today')
    // The browser's day carries no ring.
    for (const other of within(grid).getAllByRole('button')) {
      if (other !== day) expect(other).not.toHaveClass('kit-dates-today')
    }
  })
})
