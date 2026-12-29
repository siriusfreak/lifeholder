import type { Meta, StoryObj } from '@storybook/react-vite'
import { useState } from 'react'
import { expect, fn, within } from 'storybook/test'
import { ComboBox, type ComboBoxProps } from './ComboBox.tsx'
import type { Option } from './ListBox.tsx'
import { inCompact, inDark } from './showcase/modes.ts'
import { Showcase, Variant } from './showcase/Showcase.tsx'

const CATEGORIES: Option[] = [
  { id: 'food', label: 'Продукты' },
  { id: 'cafe', label: 'Кафе и рестораны' },
  { id: 'transport', label: 'Транспорт', description: 'Билеты, такси, бензин' },
  { id: 'home', label: 'Дом' },
  { id: 'health', label: 'Здоровье' },
  { id: 'subs', label: 'Подписки' },
  { id: 'gifts', label: 'Подарки' },
  { id: 'tax', label: 'Налоги', isDisabled: true },
]

function Controlled(props: ComboBoxProps<string>) {
  const [value, setValue] = useState(props.value)
  return (
    <ComboBox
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
  title: 'Kit/ComboBox',
  component: ComboBox<string>,
  args: {
    label: 'Категория',
    options: CATEGORIES,
    value: null,
    onChange: fn(),
    placeholder: 'Начните вводить',
  },
  render: (args) => <Controlled {...args} />,
} satisfies Meta<typeof ComboBox<string>>

export default meta
type Story = StoryObj<typeof meta>

// The list filters as the person types; Enter picks the highlighted option.
export const Filtering: Story = {
  play: async ({ args, canvas, canvasElement, userEvent }) => {
    const body = within(canvasElement.ownerDocument.body)
    const input = canvas.getByRole('combobox', { name: 'Категория' })
    await userEvent.type(input, 'тран')
    const list = await body.findByRole('listbox')
    await expect(within(list).getAllByRole('option')).toHaveLength(1)
    await userEvent.keyboard('{ArrowDown}{Enter}')
    await expect(args.onChange).toHaveBeenLastCalledWith('transport')
    await expect(input).toHaveValue('Транспорт')
    await userEvent.clear(input)
    await userEvent.type(input, 'о')
    await body.findByRole('listbox')
  },
}

export const FilteringDark = inDark(Filtering)
export const FilteringCompact = inCompact(Filtering)

export const Variants: Story = {
  render: (args) => (
    <Showcase>
      <Variant title="Поля" layout="grid">
        <Controlled {...args} value="food" />
        <Controlled {...args} label="Пусто" />
        <Controlled {...args} label="С ошибкой" errorMessage="Выберите категорию" />
        <Controlled {...args} label="Недоступно" value="home" isDisabled />
      </Variant>
    </Showcase>
  ),
}

export const VariantsDark = inDark(Variants)
export const VariantsCompact = inCompact(Variants)
