import type { Meta, StoryObj } from '@storybook/react-vite'
import { Icon } from '../icons.tsx'
import { ActorChip, Chip, type ChipTone, RiskChip, StatusChip, type StatusTone } from './Chip.tsx'
import { inCompact, inDark } from './showcase/modes.ts'
import { Showcase, Variant } from './showcase/Showcase.tsx'

const meta = {
  title: 'Kit/Chip',
  component: Chip,
  args: { tone: 'neutral', children: 'Подписка' },
  argTypes: {
    tone: {
      control: 'select',
      options: [
        'neutral',
        'ok',
        'warn',
        'danger',
        'info',
        'private',
        'agent',
        'accent',
        'date',
        'outline',
        'reverted',
        'plain',
      ],
    },
  },
} satisfies Meta<typeof Chip>

export default meta
type Story = StoryObj<typeof meta>

export const Playground: Story = {}

const TONES: [ChipTone, string][] = [
  ['neutral', 'Подписка'],
  ['ok', 'Оплачено'],
  ['warn', 'Скоро'],
  ['danger', 'Просрочено'],
  ['info', 'Новое'],
  ['private', 'Приватно'],
  ['agent', 'Claude'],
  ['accent', 'Общее'],
  ['date', '03.10.'],
  ['outline', 'Черновик'],
  ['reverted', 'Отменено'],
  ['plain', 'Без фона'],
]

const STATUS: [StatusTone, string][] = [
  ['neutral', 'Ожидает'],
  ['ok', 'Оплачено'],
  ['warn', 'Через 2 дня'],
  ['danger', 'Просрочено'],
  ['info', 'В пути'],
  ['private', 'Только мне'],
  ['agent', 'Предложил агент'],
  ['accent', 'Активно'],
]

export const Variants: Story = {
  render: () => (
    <Showcase>
      <Variant title="Chip">
        {TONES.map(([tone, text]) => (
          <Chip key={tone} tone={tone}>
            {text}
          </Chip>
        ))}
        <Chip tone="private" icon={<Icon name="eyeOff" size={12} />}>
          С иконкой
        </Chip>
      </Variant>
      <Variant title="StatusChip">
        {STATUS.map(([tone, text]) => (
          <StatusChip key={tone} tone={tone}>
            {text}
          </StatusChip>
        ))}
      </Variant>
      <Variant title="RiskChip">
        {(['R', 'P', 'C1', 'C2', 'C3', 'X'] as const).map((r) => (
          <RiskChip key={r} risk={r} />
        ))}
      </Variant>
      <Variant title="RiskChip compact">
        {(['R', 'P', 'C1', 'C2', 'C3', 'X'] as const).map((r) => (
          <RiskChip key={r} risk={r} compact />
        ))}
      </Variant>
      <Variant title="ActorChip">
        <ActorChip kind="human" name="Анна" />
        <ActorChip kind="human" name="Борис" member="b" />
        <ActorChip kind="agent" name="Claude · Ноутбук Анны" />
        <ActorChip kind="rule" name="REWE → Продукты" />
      </Variant>
    </Showcase>
  ),
}

export const VariantsDark = inDark(Variants)
export const VariantsCompact = inCompact(Variants)
