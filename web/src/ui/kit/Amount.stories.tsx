import type { Meta, StoryObj } from '@storybook/react-vite'
import { expect } from 'storybook/test'
import { Amount } from './Amount.tsx'
import { inCompact, inDark } from './showcase/modes.ts'
import { Showcase, Variant } from './showcase/Showcase.tsx'

const meta = {
  title: 'Kit/Amount',
  component: Amount,
  args: { value: '-1234.56', currency: 'EUR', sign: 'auto', tone: 'auto', size: 'md' },
  argTypes: {
    sign: { control: 'inline-radio', options: ['auto', 'always'] },
    tone: { control: 'inline-radio', options: ['auto', 'none', 'muted'] },
    size: { control: 'inline-radio', options: ['md', 'lg', 'xl'] },
  },
} satisfies Meta<typeof Amount>

export default meta
type Story = StoryObj<typeof meta>

export const Playground: Story = {}

export const Variants: Story = {
  render: () => (
    <Showcase>
      <Variant title="Расход и приход">
        <Amount value="-12.34" />
        <Amount value="6400" />
        <Amount value="6400" sign="always" />
        <Amount value="0" />
        <Amount value={-89.9} currency="USD" />
      </Variant>
      <Variant title="Тон">
        <Amount value="250" sign="always" tone="none" />
        <Amount value="-42.10" tone="muted" />
      </Variant>
      <Variant title="Размеры">
        <Amount value="-2840" />
        <Amount value="-2840" size="lg" />
        <Amount value="-2840" size="xl" />
      </Variant>
    </Showcase>
  ),
}

export const VariantsDark = inDark(Variants)
export const VariantsCompact = inCompact(Variants)

// Privacy mode masks every amount and names it «сумма скрыта».
export const Hidden: Story = {
  globals: { privacy: 'on' },
  play: async ({ canvas }) => {
    await expect(canvas.getByRole('img', { name: 'сумма скрыта' })).toBeInTheDocument()
  },
}
