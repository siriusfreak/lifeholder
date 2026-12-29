import type { Meta, StoryObj } from '@storybook/react-vite'
import { Amount } from './Amount.tsx'
import { Button } from './Button.tsx'
import { DiffView } from './DiffView.tsx'
import { inCompact, inDark } from './showcase/modes.ts'

const meta = {
  title: 'Kit/DiffView',
  component: DiffView,
  args: {
    label: 'Что изменится',
    records: [
      {
        key: 'one',
        title: '',
        rows: [
          { field: 'Категория', before: 'Без категории', after: 'Продукты' },
          { field: 'Заметка', before: null, after: 'Закупка на неделю' },
        ],
      },
    ],
  },
} satisfies Meta<typeof DiffView>

export default meta
type Story = StoryObj<typeof meta>

export const OneRecord: Story = {}

export const SeveralRecords: Story = {
  args: {
    records: [
      {
        key: 'rewe',
        title: 'REWE Markt · 03.10.',
        amount: <Amount value="-54.20" />,
        rows: [{ field: 'Категория', before: 'Без категории', after: 'Продукты' }],
      },
      {
        key: 'db',
        title: 'Deutsche Bahn · 05.10.',
        amount: <Amount value="-89.90" />,
        rows: [
          { field: 'Категория', before: 'Разное', after: 'Транспорт' },
          { field: 'Налоги', before: 'нет', after: 'Werbungskosten' },
        ],
      },
      {
        key: 'rule',
        title: 'Правило «REWE»',
        rows: [
          {
            field: 'Условие',
            before: "merchant == 'REWE'",
            after: "merchant in ['REWE', 'REWE Markt']\n&& amount < 0",
            text: true,
          },
        ],
      },
    ],
    more: (
      <>
        ещё 11 изменений ·{' '}
        <Button variant="link" size="sm">
          Показать все
        </Button>
      </>
    ),
  },
}

export const Dark = inDark(SeveralRecords)
export const Compact = inCompact(SeveralRecords)
