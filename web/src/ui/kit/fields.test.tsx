import { screen, waitFor, within } from '@testing-library/react'
import { useState } from 'react'
import { describe, expect, it, vi } from 'vitest'
import { ComboBox } from './ComboBox.tsx'
import { MoneyInput } from './MoneyInput.tsx'
import { NumberField } from './NumberField.tsx'
import { SegmentedControl } from './SegmentedControl.tsx'
import { Select } from './Select.tsx'
import { TextField } from './TextField.tsx'
import { Checkbox, Switch } from './Toggle.tsx'
import { renderKit } from './testing.tsx'

function Money({
  signed,
  initial = '',
  onValue,
}: {
  signed?: boolean
  initial?: string
  onValue?: (v: string) => void
}) {
  const [v, setV] = useState(initial)
  return (
    <MoneyInput
      label="Сумма"
      value={v}
      {...(signed === undefined ? {} : { signed })}
      onChange={(x) => {
        setV(x)
        onValue?.(x)
      }}
    />
  )
}

function S({ onChange }: { onChange: (v: string | null) => void }) {
  const [v, setV] = useState<string | null>('monthly')
  return (
    <Select
      label="Периодичность"
      options={CADENCE}
      value={v}
      onChange={(x) => {
        setV(x)
        onChange(x)
      }}
    />
  )
}

function Seg({ onChange }: { onChange: (v: string) => void }) {
  const [v, setV] = useState<'mine' | 'shared' | 'all'>('mine')
  return (
    <>
      <SegmentedControl
        label="Чьи"
        value={v}
        onChange={(x) => {
          setV(x)
          onChange(x)
        }}
        options={[
          { value: 'mine', label: 'Мои' },
          { value: 'shared', label: 'Общие', count: 4 },
          { value: 'all', label: 'Все' },
        ]}
      />
      <button type="button">после</button>
    </>
  )
}

describe('TextField', () => {
  it('ties the label, description and error to the input', async () => {
    const onChange = vi.fn()
    const { user } = renderKit(
      <TextField
        label="Название"
        optional
        description="Как в выписке"
        errorMessage="Слишком длинно"
        onChange={onChange}
      />,
    )
    const input = screen.getByRole('textbox', { name: /Название/ })
    expect(screen.getByText('· необязательно')).toBeInTheDocument()
    expect(input).toHaveAttribute('aria-invalid', 'true')
    expect(input).toHaveAccessibleDescription(/Как в выписке/)
    expect(input).toHaveAccessibleDescription(/Слишком длинно/)
    await user.click(screen.getByText(/Название/))
    expect(input).toHaveFocus()
    await user.keyboard('Аренда')
    expect(onChange).toHaveBeenLastCalledWith('Аренда')
  })

  it('is a textarea when multiline', () => {
    renderKit(<TextField label="Заметка" multiline />)
    expect(screen.getByRole('textbox', { name: 'Заметка' }).tagName).toBe('TEXTAREA')
  })
})

describe('NumberField', () => {
  it('formats in the UI locale and steps with the arrow keys', async () => {
    const onChange = vi.fn()
    const { user } = renderKit(
      <NumberField label="Доля" unit="%" defaultValue={1234.5} onChange={onChange} />,
    )
    const input = screen.getByRole('textbox', { name: 'Доля' })
    expect(input).toHaveValue('1 234,5')
    await user.click(input)
    await user.keyboard('{ArrowUp}')
    expect(onChange).toHaveBeenLastCalledWith(1235)
  })

  it('uses en-GB in English', () => {
    renderKit(<NumberField label="Share" defaultValue={1234.5} />, { locale: 'en' })
    expect(screen.getByRole('textbox', { name: 'Share' })).toHaveValue('1,234.5')
  })
})

describe('MoneyInput', () => {
  it('is a decimal text field with the currency; unreadable input is flagged after blur', async () => {
    const { user } = renderKit(<Money />)
    const input = screen.getByRole('textbox', { name: 'Сумма' })
    expect(input).toHaveAttribute('inputmode', 'decimal')
    expect(screen.getByText('€')).toBeInTheDocument()
    await user.type(input, '12,3,4')
    expect(input).not.toHaveAttribute('aria-invalid')
    await user.tab()
    expect(input).toHaveAttribute('aria-invalid', 'true')
    expect(input).toHaveAccessibleDescription('Введите сумму, например 12,50')
    await user.clear(input)
    await user.type(input, '1.234,56')
    expect(input).not.toHaveAttribute('aria-invalid')
  })

  it('a signed field keeps the sign in a radio-like switch; a typed minus flips it', async () => {
    const onValue = vi.fn()
    const { user } = renderKit(<Money signed onValue={onValue} />)
    const sign = screen.getByRole('radiogroup', { name: 'Знак' })
    const minus = within(sign).getByRole('radio', { name: 'Расход' })
    const plus = within(sign).getByRole('radio', { name: 'Приход' })
    expect(plus).toBeChecked()
    await user.click(minus)
    expect(minus).toBeChecked()
    const input = screen.getByRole('textbox', { name: 'Сумма' })
    await user.type(input, '12,5')
    expect(onValue).toHaveBeenLastCalledWith('-12,5')
    expect(input).toHaveValue('12,5')
    await user.type(input, '-')
    expect(onValue).toHaveBeenLastCalledWith('12,5')
    expect(plus).toBeChecked()
    // ←/→ move the sign from the keyboard.
    plus.focus()
    await user.keyboard('{ArrowLeft}')
    expect(minus).toHaveFocus()
  })

  it('a pasted or autofilled negative amount stays negative', async () => {
    // A minus in pasted text used to toggle the switch: «-80» pasted over «−12,50» became +80.
    const onValue = vi.fn()
    const { user } = renderKit(<Money signed initial="-12,50" onValue={onValue} />)
    const minus = screen.getByRole('radio', { name: 'Расход' })
    expect(minus).toBeChecked()
    const input = screen.getByRole('textbox', { name: 'Сумма' })
    expect(input).toHaveValue('12,50')
    await user.tripleClick(input)
    await user.paste('-80')
    expect(onValue).toHaveBeenLastCalledWith('-80')
    expect(minus).toBeChecked()
    expect(input).toHaveValue('80')
    // Onto a positive amount too.
    await user.click(screen.getByRole('radio', { name: 'Приход' }))
    expect(onValue).toHaveBeenLastCalledWith('80')
    await user.tripleClick(input)
    await user.paste('−5,10')
    expect(onValue).toHaveBeenLastCalledWith('-5,10')
    expect(minus).toBeChecked()
  })

  it('an unsigned field, signed left out or false, flags a negative amount', async () => {
    // Its callers parse with allowNegative: false, so «-12» looked valid and failed on submit.
    for (const signed of [undefined, false]) {
      const { user, unmount } = renderKit(<Money {...(signed === undefined ? {} : { signed })} />)
      const input = screen.getByRole('textbox', { name: 'Сумма' })
      await user.type(input, '-12')
      await user.tab()
      expect(input).toHaveAttribute('aria-invalid', 'true')
      unmount()
    }
  })
})

const CADENCE = [
  { id: 'monthly', label: 'Ежемесячно' },
  { id: 'yearly', label: 'Ежегодно' },
  { id: 'weekly', label: 'Еженедельно', isDisabled: true },
]

describe('Select', () => {
  it('opens from the keyboard, picks an option and keeps focus on the button', async () => {
    const onChange = vi.fn()
    const { user } = renderKit(<S onChange={onChange} />)
    const button = screen.getByRole('button', { name: /Периодичность/ })
    expect(button).toHaveTextContent('Ежемесячно')
    await user.tab()
    expect(button).toHaveFocus()
    await user.keyboard('{ArrowDown}')
    const list = await screen.findByRole('listbox')
    const options = within(list).getAllByRole('option')
    expect(options).toHaveLength(3)
    expect(options[2]).toHaveAttribute('aria-disabled', 'true')
    await user.keyboard('{ArrowDown}{Enter}')
    expect(onChange).toHaveBeenLastCalledWith('yearly')
    await waitFor(() => expect(screen.queryByRole('listbox')).not.toBeInTheDocument())
    expect(button).toHaveTextContent('Ежегодно')
    await waitFor(() => expect(button).toHaveFocus())
  })
})

describe('ComboBox', () => {
  it('filters as the person types and picks with Enter', async () => {
    const onChange = vi.fn()
    const { user } = renderKit(
      <ComboBox
        label="Категория"
        options={[
          { id: 'food', label: 'Продукты' },
          { id: 'cafe', label: 'Кафе' },
          { id: 'rent', label: 'Аренда' },
        ]}
        value={null}
        onChange={onChange}
      />,
    )
    const input = screen.getByRole('combobox', { name: 'Категория' })
    await user.type(input, 'аф')
    const list = await screen.findByRole('listbox')
    expect(
      within(list)
        .getAllByRole('option')
        .map((o) => o.textContent),
    ).toEqual(['Кафе'])
    await user.keyboard('{ArrowDown}{Enter}')
    expect(onChange).toHaveBeenLastCalledWith('cafe')
  })
})

describe('Checkbox and Switch', () => {
  it('a checkbox toggles with Space and has the mixed state', async () => {
    const onChange = vi.fn()
    const { user } = renderKit(
      <>
        <Checkbox onChange={onChange}>Приватно</Checkbox>
        <Checkbox isIndeterminate aria-label="Выбрать все" />
      </>,
    )
    const cb = screen.getByRole('checkbox', { name: 'Приватно' })
    await user.tab()
    expect(cb).toHaveFocus()
    await user.keyboard(' ')
    expect(onChange).toHaveBeenLastCalledWith(true)
    expect(cb).toBeChecked()
    expect(screen.getByRole('checkbox', { name: 'Выбрать все' })).toBePartiallyChecked()
  })

  it('a switch is role=switch named by its row, Space toggles it', async () => {
    const { user } = renderKit(<Switch description="Сразу после выписки">Уведомлять</Switch>)
    const sw = screen.getByRole('switch', { name: /Уведомлять/ })
    expect(sw).not.toBeChecked()
    await user.tab()
    await user.keyboard(' ')
    expect(sw).toBeChecked()
    await user.click(screen.getByText('Уведомлять'))
    expect(sw).not.toBeChecked()
  })
})

describe('SegmentedControl', () => {
  it('is a radio group: arrows move and select, Tab leaves', async () => {
    const onChange = vi.fn()
    const { user } = renderKit(<Seg onChange={onChange} />)
    const group = screen.getByRole('radiogroup', { name: 'Чьи' })
    const radios = within(group).getAllByRole('radio')
    expect(radios[0]).toBeChecked()
    await user.tab()
    expect(radios[0]).toHaveFocus()
    await user.keyboard('{ArrowRight}')
    expect(radios[1]).toBeChecked()
    expect(onChange).toHaveBeenLastCalledWith('shared')
    await user.tab()
    expect(screen.getByRole('button', { name: 'после' })).toHaveFocus()
  })
})
