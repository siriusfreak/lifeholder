import type { Meta, StoryObj } from '@storybook/react-vite'
import { expect, within } from 'storybook/test'
import { Sparkline } from './Sparkline.tsx'
import { inDark } from './showcase/modes.ts'

const base = Date.UTC(2026, 10, 1)
const values = [
  8200, 8150, 8100, 8600, 8500, 8450, 8420, 8380, 8300, 8200, 8000, 7800, 7400, 6900, 6150, 6400,
  7200, 8100, 8900, 9300, 9780,
]
const points = values.map((value, i) => ({
  date: new Date(base + i * 3 * 86_400_000).toISOString().slice(0, 10),
  value,
}))

const meta = {
  title: 'Kit/Sparkline',
  component: Sparkline,
  args: {
    points,
    label: 'Остаток на счетах, прогноз на 60 дней',
    nowIndex: 6,
    markIndex: 14,
    formatValue: (v: number) => `${v.toLocaleString('ru-RU')} €`,
    formatDate: (d: string) => d.split('-').reverse().join('.'),
  },
  parameters: { layout: 'padded' },
} satisfies Meta<typeof Sparkline>

export default meta
type Story = StoryObj<typeof meta>

export const Forecast: Story = {
  play: async ({ canvasElement, userEvent }) => {
    const c = within(canvasElement)
    await expect(c.getByRole('figure', { name: /Остаток на счетах/ })).toBeInTheDocument()
    await userEvent.click(c.getByText('Показать таблицей'))
    await expect(c.getAllByRole('row')).toHaveLength(points.length + 1)
  },
}
export const ForecastDark = inDark(Forecast)
