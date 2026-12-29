import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useState } from 'react'
import { describe, expect, it } from 'vitest'
import { I18nProvider } from '../i18n/I18nProvider.tsx'
import type { Locale } from '../i18n/messages.ts'
import {
  clampMonth,
  DateInput,
  MonthInput,
  monthAllowed,
  monthNames,
  monthYears,
} from './DateInputs.tsx'

function Month({
  initial,
  max,
  locale = 'ru',
}: {
  initial: string
  max?: string
  locale?: Locale
}) {
  const [v, setV] = useState(initial)
  return (
    <I18nProvider initialLocale={locale}>
      <MonthInput value={v} onChange={setV} testId="m" {...(max ? { max } : {})} />
      <output data-testid="out">{v}</output>
    </I18nProvider>
  )
}

describe('DateInputs', () => {
  it('names months in the app language, nominative and capitalised', () => {
    expect(monthNames('ru')[10]).toBe('Ноябрь')
    expect(monthNames('ru')[0]).toBe('Январь')
    expect(monthNames('en')[10]).toBe('November')
  })

  it('clamps a month to its bounds and lists the years around it', () => {
    expect(clampMonth('2026-12', undefined, '2026-11')).toBe('2026-11')
    expect(clampMonth('2019-01', '2020-03')).toBe('2020-03')
    expect(clampMonth('2025-05', '2020-03', '2026-11')).toBe('2025-05')
    const years = monthYears('2026-11', undefined, '2026-11')
    expect(years[0]).toBe(2026)
    expect(years.at(-1)).toBe(2016)
    // A value older than the default range keeps its year selectable.
    expect(monthYears('2001-04', undefined, '2026-11')).toContain(2001)
  })

  it('shows a Russian month and year instead of the browser-language native control', async () => {
    const user = userEvent.setup()
    render(<Month initial="2026-11" max="2026-11" />)
    const month = screen.getByTestId('m-month') as HTMLSelectElement
    expect(month.selectedOptions[0]?.textContent).toBe('Ноябрь')
    expect(screen.getByTestId('m-year')).toHaveAccessibleName('Год')
    await user.selectOptions(month, '03')
    expect(screen.getByTestId('out')).toHaveTextContent('2026-03')
    await user.selectOptions(screen.getByTestId('m-year'), '2024')
    expect(screen.getByTestId('out')).toHaveTextContent('2024-03')
    // December 2024 → 2026 would be past max: clamped to the latest allowed month.
    await user.selectOptions(month, '12')
    await user.selectOptions(screen.getByTestId('m-year'), '2026')
    expect(screen.getByTestId('out')).toHaveTextContent('2026-11')
  })

  it('gives a native date input the app locale as lang', () => {
    render(
      <I18nProvider initialLocale="ru">
        <DateInput data-testid="d" value="2026-11-23" onChange={() => {}} />
      </I18nProvider>,
    )
    const el = screen.getByTestId('d')
    expect(el).toHaveAttribute('type', 'date')
    expect(el).toHaveAttribute('lang', 'ru-RU')
  })

  it('disables the months past max instead of snapping a choice back', () => {
    expect(monthAllowed('2026-11', undefined, '2026-11')).toBe(true)
    expect(monthAllowed('2026-12', undefined, '2026-11')).toBe(false)
    expect(monthAllowed('2020-02', '2020-03')).toBe(false)
    render(<Month initial="2026-11" max="2026-11" />)
    const month = screen.getByTestId('m-month') as HTMLSelectElement
    const dec = [...month.options].find((o) => o.value === '12')
    const nov = [...month.options].find((o) => o.value === '11')
    expect(dec?.disabled).toBe(true)
    expect(nov?.disabled).toBe(false)
  })

  it('puts the app-language placeholder over an empty date input only', () => {
    const { rerender } = render(
      <I18nProvider initialLocale="ru">
        <DateInput aria-label="Дата" value="" onChange={() => {}} />
      </I18nProvider>,
    )
    const wrapper = () => screen.getByLabelText('Дата').parentElement
    expect(screen.getByText('дд.мм.гггг')).toHaveAttribute('aria-hidden', 'true')
    expect(wrapper()).toHaveAttribute('data-empty')
    rerender(
      <I18nProvider initialLocale="ru">
        <DateInput aria-label="Дата" value="2026-11-23" onChange={() => {}} />
      </I18nProvider>,
    )
    expect(screen.queryByText('дд.мм.гггг')).toBeNull()
    expect(wrapper()).not.toHaveAttribute('data-empty')
  })
})
