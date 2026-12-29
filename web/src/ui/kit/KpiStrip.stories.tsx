import type { Meta, StoryObj } from '@storybook/react-vite'
import { Amount } from './Amount.tsx'
import { KpiStrip } from './KpiStrip.tsx'
import { inCompact, inDark } from './showcase/modes.ts'

const meta = {
  title: 'Kit/KpiStrip',
  component: KpiStrip,
  args: {
    label: 'Итоги месяца',
    items: [
      {
        id: 'out',
        label: 'Расходы',
        value: <Amount value="-2840" size="xl" />,
        sub: '−6 % к октябрю',
      },
      {
        id: 'in',
        label: 'Доходы',
        value: <Amount value="6400" sign="always" size="xl" />,
        sub: 'как в октябре',
        tone: 'positive',
      },
      { id: 'left', label: 'Осталось', value: <Amount value="3560" size="xl" />, tone: 'positive' },
      { id: 'due', label: 'Просрочено', value: '2', sub: 'счёта', tone: 'danger' },
    ],
  },
} satisfies Meta<typeof KpiStrip>

export default meta
type Story = StoryObj<typeof meta>

export const Playground: Story = {}
export const Dark = inDark(Playground)
export const Compact = inCompact(Playground)

export const TwoFigures: Story = {
  args: {
    label: 'Счёт',
    items: [
      { id: 'balance', label: 'Баланс', value: <Amount value="12480.20" size="xl" /> },
      { id: 'warn', label: 'Не разобрано', value: '14', sub: 'транзакций', tone: 'warn' },
    ],
  },
}

// A narrow column (Home «Состояние»): four figures as 2×2.
export const TwoByTwo: Story = {
  args: { columns: 2 },
  decorators: [
    (Story) => (
      <div style={{ maxWidth: 400 }}>
        <Story />
      </div>
    ),
  ],
}
