import type { Meta, StoryObj } from '@storybook/react-vite'
import { expect, fn, within } from 'storybook/test'
import { ActorChip } from './Chip.tsx'
import { QuestionCard } from './QuestionCard.tsx'
import { inCompact, inDark } from './showcase/modes.ts'

const meta = {
  title: 'Kit/QuestionCard',
  component: QuestionCard,
  args: {
    question: 'Поездка в München 2–3 ноября — это командировка или отпуск?',
    author: <ActorChip kind="agent" name="Claude · Ноутбук Анны" />,
    meta: 'ещё 5 дн.',
    fields: [
      {
        kind: 'choice',
        name: 'kind',
        label: 'Что это',
        options: [
          { value: 'business', label: 'Командировка' },
          { value: 'vacation', label: 'Отпуск' },
          { value: 'mixed', label: 'Смешанно' },
        ],
      },
      { kind: 'money', name: 'refund', label: 'Работодатель возместил', optional: true },
    ],
    footnote: 'ответ вернётся в поручение «Поездки 2026»',
    onAnswer: fn(),
    onDontKnow: fn(),
    onSkip: fn(),
  },
} satisfies Meta<typeof QuestionCard>

export default meta
type Story = StoryObj<typeof meta>

export const Question: Story = {
  play: async ({ canvasElement, args, userEvent }) => {
    const c = within(canvasElement)
    await userEvent.click(c.getByRole('radio', { name: 'Отпуск' }))
    await userEvent.click(c.getByRole('button', { name: 'Ответить' }))
    await expect(args.onAnswer).toHaveBeenCalledWith({ kind: 'vacation', refund: '' })
  },
}
export const QuestionDark = inDark(Question)
export const QuestionCompact = inCompact(Question)

export const RequiredText: Story = {
  args: {
    question: 'Какой из двух договоров действующий?',
    fields: [{ kind: 'text', name: 'contract', label: 'Номер договора' }],
  },
}
