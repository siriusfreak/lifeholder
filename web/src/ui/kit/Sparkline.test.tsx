import { screen, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { Sparkline, sparkRows } from './Sparkline.tsx'
import { renderKit } from './testing.tsx'

const points = [
  { date: '2026-11-28', value: 100 },
  { date: '2026-11-29', value: 80 },
  { date: '2026-11-30', value: 120 },
]

describe('Sparkline', () => {
  it('splits the line at today: the past and the forecast share that point', () => {
    expect(sparkRows(points, 1)).toEqual([
      { date: '2026-11-28', past: 100, future: null },
      { date: '2026-11-29', past: 80, future: 80 },
      { date: '2026-11-30', past: null, future: 120 },
    ])
  })

  it('is a named figure whose numbers are one click away as a table', async () => {
    const { user } = renderKit(
      <Sparkline
        points={points}
        label="Остаток"
        markIndex={1}
        formatValue={(v) => `${v} €`}
        formatDate={(d) => d.slice(8)}
      />,
    )
    const fig = screen.getByRole('figure', { name: 'Остаток' })
    await user.click(within(fig).getByText('Показать таблицей'))
    const table = within(fig).getByRole('table')
    expect(within(table).getAllByRole('row')).toHaveLength(4)
    expect(within(table).getByText('80 €')).toBeInTheDocument()
  })
})
