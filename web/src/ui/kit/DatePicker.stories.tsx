import type { Meta, StoryObj } from '@storybook/react-vite'
import { useState } from 'react'
import { expect, fn, within } from 'storybook/test'
import {
  DateField,
  type DateFieldProps,
  DatePicker,
  type DatePickerProps,
  MonthPicker,
} from './DatePicker.tsx'
import { inCompact, inDark } from './showcase/modes.ts'
import { Showcase, Variant } from './showcase/Showcase.tsx'

// Dates go in and out as 'YYYY-MM-DD' (months 'YYYY-MM'); the stories fix them so the calendar
// opens on the same month every run.

function useValue(initial: string, onChange: (v: string) => void) {
  const [value, setValue] = useState(initial)
  return {
    value,
    onChange: (v: string) => {
      setValue(v)
      onChange(v)
    },
  }
}

function Picker(props: DatePickerProps) {
  return <DatePicker {...props} {...useValue(props.value, props.onChange)} />
}

function Field(props: DateFieldProps) {
  return <DateField {...props} {...useValue(props.value, props.onChange)} />
}

function Month(props: {
  label: string
  value: string
  onChange: (v: string) => void
  min?: string
}) {
  return <MonthPicker {...props} {...useValue(props.value, props.onChange)} />
}

const meta = {
  title: 'Kit/DatePicker',
  component: DatePicker,
  args: { label: 'Дата оплаты', value: '2026-10-03', onChange: fn() },
  render: (args) => <Picker {...args} />,
} satisfies Meta<typeof DatePicker>

export default meta
type Story = StoryObj<typeof meta>

// The calendar opens from its button; a day picked closes it.
export const Calendar: Story = {
  play: async ({ args, canvas, canvasElement, userEvent }) => {
    const body = within(canvasElement.ownerDocument.body)
    await userEvent.click(canvas.getByRole('button', { name: /Выбрать дату/ }))
    const grid = await body.findByRole('grid')
    await userEvent.click(within(grid).getByRole('button', { name: /15 октября 2026/ }))
    await expect(args.onChange).toHaveBeenLastCalledWith('2026-10-15')
    await userEvent.click(canvas.getByRole('button', { name: /Выбрать дату/ }))
    await body.findByRole('grid')
  },
}

export const CalendarDark = inDark(Calendar)
export const CalendarCompact = inCompact(Calendar)

// A year of months as buttons.
export const Months: Story = {
  render: (args) => <Month label="Месяц" value="2026-10" onChange={args.onChange} />,
  play: async ({ args, canvas, canvasElement, userEvent }) => {
    const body = within(canvasElement.ownerDocument.body)
    await userEvent.click(canvas.getByRole('button', { name: 'Месяц: октябрь 2026' }))
    const dialog = await body.findByRole('dialog', { name: 'Выбрать месяц' })
    await userEvent.click(within(dialog).getByRole('button', { name: 'ноябрь 2026' }))
    await expect(args.onChange).toHaveBeenLastCalledWith('2026-11')
    await userEvent.click(canvas.getByRole('button', { name: 'Месяц: ноябрь 2026' }))
    await body.findByRole('dialog')
  },
}

export const MonthsDark = inDark(Months)
export const MonthsCompact = inCompact(Months)

export const Variants: Story = {
  render: (args) => (
    <Showcase>
      <Variant title="DateField, DatePicker, MonthPicker" layout="grid">
        <Field label="Дата документа" value="2026-10-03" onChange={args.onChange} />
        <Picker {...args} description="Когда деньги уйдут со счёта." />
        <Month label="Месяц" value="2026-10" onChange={args.onChange} min="2026-01" />
      </Variant>
      <Variant title="Пусто, ошибка, недоступно" layout="grid">
        <Picker {...args} label="Конец гарантии" value="" optional />
        <Picker {...args} label="Срок" errorMessage="Дата раньше начала договора" />
        <Picker {...args} label="Недоступно" isDisabled />
      </Variant>
    </Showcase>
  ),
}

export const VariantsDark = inDark(Variants)
export const VariantsCompact = inCompact(Variants)
