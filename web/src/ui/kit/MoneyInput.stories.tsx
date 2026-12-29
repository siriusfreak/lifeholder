import type { Meta, StoryObj } from '@storybook/react-vite'
import { useState } from 'react'
import { expect, fn } from 'storybook/test'
import { MoneyInput, type MoneyInputProps } from './MoneyInput.tsx'
import { inCompact, inDark } from './showcase/modes.ts'
import { Showcase, Variant } from './showcase/Showcase.tsx'

function Controlled(props: MoneyInputProps) {
  const [value, setValue] = useState(props.value)
  return (
    <MoneyInput
      {...props}
      value={value}
      onChange={(v) => {
        setValue(v)
        props.onChange(v)
      }}
    />
  )
}

const meta = {
  title: 'Kit/MoneyInput',
  component: MoneyInput,
  args: { label: 'Сумма', value: '', onChange: fn(), currency: 'EUR', signed: true },
  render: (args) => <Controlled {...args} />,
} satisfies Meta<typeof MoneyInput>

export default meta
type Story = StoryObj<typeof meta>

// A minus typed into the amount flips the sign switch instead of staying in the text.
export const Playground: Story = {
  play: async ({ args, canvas, userEvent }) => {
    const input = canvas.getByRole('textbox', { name: 'Сумма' })
    await userEvent.type(input, '-12,50')
    await expect(input).toHaveValue('12,50')
    await expect(args.onChange).toHaveBeenLastCalledWith('-12,50')
    await expect(canvas.getByRole('radio', { name: 'Расход' })).toBeChecked()
  },
}

export const Variants: Story = {
  render: () => (
    <Showcase>
      <Variant title="Поля" layout="grid">
        <Controlled label="Расход" value="-54,20" onChange={fn()} signed />
        <Controlled
          label="Аренда"
          value="1 234,56"
          onChange={fn()}
          description="В месяц, тёплая."
        />
        <Controlled label="В долларах" value="89.90" onChange={fn()} currency="USD" optional />
        <Controlled
          label="Сумма"
          value="12,5,0"
          onChange={fn()}
          errorMessage="Введите сумму, например 12,50"
        />
        <Controlled label="Недоступно" value="10,00" onChange={fn()} isDisabled />
      </Variant>
    </Showcase>
  ),
}

export const VariantsDark = inDark(Variants)
export const VariantsCompact = inCompact(Variants)
