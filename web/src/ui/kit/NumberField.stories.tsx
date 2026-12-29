import type { Meta, StoryObj } from '@storybook/react-vite'
import { expect } from 'storybook/test'
import { NumberField } from './NumberField.tsx'
import { inCompact, inDark } from './showcase/modes.ts'
import { Showcase, Variant } from './showcase/Showcase.tsx'

const meta = {
  title: 'Kit/NumberField',
  component: NumberField,
  args: { label: 'Доля', unit: '%', defaultValue: 50, minValue: 0, maxValue: 100 },
} satisfies Meta<typeof NumberField>

export default meta
type Story = StoryObj<typeof meta>

// ↑/↓ step the number; the text follows the locale («1 234,5» in ru).
export const Playground: Story = {
  play: async ({ canvas, userEvent }) => {
    const input = canvas.getByRole('textbox', { name: 'Доля' })
    await userEvent.click(input)
    await userEvent.keyboard('{ArrowUp}')
    await expect(input).toHaveValue('51')
  },
}

export const Variants: Story = {
  render: () => (
    <Showcase>
      <Variant title="Поля" layout="grid">
        <NumberField label="Площадь кабинета" unit="м²" defaultValue={14.5} />
        <NumberField
          label="Расстояние"
          unit="км"
          defaultValue={1234.5}
          description="В одну сторону."
        />
        <NumberField
          label="Дни в офисе"
          defaultValue={230}
          errorMessage="Больше, чем рабочих дней"
        />
        <NumberField label="Недоступно" isDisabled defaultValue={3} />
      </Variant>
    </Showcase>
  ),
}

export const VariantsDark = inDark(Variants)
export const VariantsCompact = inCompact(Variants)
