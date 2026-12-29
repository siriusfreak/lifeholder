import type { Meta, StoryObj } from '@storybook/react-vite'
import { Amount } from './Amount.tsx'
import { Button, ButtonLink } from './Button.tsx'
import { Card } from './Card.tsx'
import { StatusChip } from './Chip.tsx'
import { inCompact, inDark } from './showcase/modes.ts'
import { Showcase, Variant } from './showcase/Showcase.tsx'

const meta = {
  title: 'Kit/Card',
  component: Card,
  args: { title: 'Ближайшие платежи', count: 3, children: 'Три платежа на этой неделе.' },
} satisfies Meta<typeof Card>

export default meta
type Story = StoryObj<typeof meta>

export const Playground: Story = {}

export const Variants: Story = {
  render: () => (
    <Showcase>
      <Variant title="Заголовок, число, действия, подвал" layout="grid">
        <Card
          title="Ближайшие платежи"
          count={3}
          actions={
            <ButtonLink href="/obligations" variant="ghost" size="sm">
              Все
            </ButtonLink>
          }
          footer={<Button size="sm">Оплатить всё</Button>}
        >
          <p>
            Netflix · <Amount value="-13.99" /> · <StatusChip tone="warn">через 2 дня</StatusChip>
          </p>
        </Card>
        <Card title="Без подвала" level={3}>
          <p>Содержимое карточки.</p>
        </Card>
      </Variant>
      <Variant title="Плоская и без отступов" layout="grid">
        <Card flat title="Плоская">
          <p>Без тени, только рамка.</p>
        </Card>
        <Card title="Список до краёв" padding="none">
          <p>Строки таблицы идут до краёв карточки.</p>
        </Card>
        <Card>
          <p>Карточка без заголовка.</p>
        </Card>
      </Variant>
    </Showcase>
  ),
}

export const VariantsDark = inDark(Variants)
export const VariantsCompact = inCompact(Variants)
