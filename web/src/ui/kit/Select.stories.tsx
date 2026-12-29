import type { Meta, StoryObj } from '@storybook/react-vite'
import { useState } from 'react'
import { expect, fn, within } from 'storybook/test'
import type { Option } from './ListBox.tsx'
import { Select, type SelectProps } from './Select.tsx'
import { inCompact, inDark } from './showcase/modes.ts'
import { Showcase, Variant } from './showcase/Showcase.tsx'

type Account = 'giro' | 'card' | 'cash' | 'old'

const ACCOUNTS: Option<Account>[] = [
  { id: 'giro', label: 'Girokonto', description: 'Musterbank · •••• 1234' },
  { id: 'card', label: 'Кредитная карта', description: 'Kreditkarte · •••• 5678' },
  { id: 'cash', label: 'Наличные' },
  { id: 'old', label: 'Закрытый счёт', isDisabled: true },
]

function Controlled(props: SelectProps<Account>) {
  const [value, setValue] = useState(props.value)
  return (
    <Select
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
  title: 'Kit/Select',
  component: Select<Account>,
  args: { label: 'Счёт', options: ACCOUNTS, value: 'giro', onChange: fn() },
  render: (args) => <Controlled {...args} />,
} satisfies Meta<typeof Select<Account>>

export default meta
type Story = StoryObj<typeof meta>

// Enter opens the list on the selected option; ↓ and Enter pick the next one.
export const Open: Story = {
  play: async ({ args, canvas, canvasElement, userEvent }) => {
    const body = within(canvasElement.ownerDocument.body)
    const trigger = canvas.getByRole('button', { name: /Счёт/ })
    await userEvent.click(trigger)
    const list = await body.findByRole('listbox')
    await expect(within(list).getByRole('option', { name: /Girokonto/ })).toHaveFocus()
    await userEvent.keyboard('{ArrowDown}{Enter}')
    await expect(args.onChange).toHaveBeenLastCalledWith('card')
    await userEvent.click(trigger)
    await body.findByRole('listbox')
  },
}

export const OpenDark = inDark(Open)
export const OpenCompact = inCompact(Open)

export const Variants: Story = {
  render: (args) => (
    <Showcase>
      <Variant title="Поля" layout="grid">
        <Controlled {...args} />
        <Controlled {...args} value={null} label="Без выбора" placeholder="Выберите счёт" />
        <Controlled {...args} value={null} label="С ошибкой" errorMessage="Выберите счёт" />
        <Controlled {...args} label="Недоступно" isDisabled />
      </Variant>
    </Showcase>
  ),
}

export const VariantsDark = inDark(Variants)
export const VariantsCompact = inCompact(Variants)
