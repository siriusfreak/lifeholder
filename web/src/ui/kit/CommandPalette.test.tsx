import { screen, waitFor, within } from '@testing-library/react'
import { useState } from 'react'
import { describe, expect, it, vi } from 'vitest'
import { Button } from './Button.tsx'
import { CommandPalette, type PaletteSection } from './CommandPalette.tsx'
import { renderKit } from './testing.tsx'

const sections: PaletteSection[] = [
  {
    id: 'go',
    title: 'Перейти',
    items: [
      { id: 'money', title: 'Деньги', subtitle: 'хаб' },
      { id: 'tax', title: 'Налоги' },
    ],
  },
  { id: 'empty', title: 'Пусто', items: [] },
  { id: 'ask', items: [{ id: 'ask', title: 'Спросить агента', ask: true }] },
]

function Host({
  onAction,
  list = sections,
}: {
  onAction: (id: string, alt: boolean) => void
  list?: PaletteSection[]
}) {
  const [open, setOpen] = useState(false)
  const [value, setValue] = useState('')
  return (
    <>
      <Button onPress={() => setOpen(true)}>Открыть</Button>
      <CommandPalette
        label="Палитра"
        isOpen={open}
        onOpenChange={setOpen}
        value={value}
        onValueChange={setValue}
        inputLabel="Что найти"
        sections={list}
        onAction={(item, { alt }) => onAction(item.id, alt)}
        status={value ? <span>ищем «{value}»</span> : null}
      />
    </>
  )
}

describe('CommandPalette', () => {
  it('is a modal dialog with a combobox over grouped options', async () => {
    const { user } = renderKit(<Host onAction={vi.fn()} />)
    await user.click(screen.getByRole('button', { name: 'Открыть' }))
    const dialog = await screen.findByRole('dialog', { name: 'Палитра' })
    expect(dialog).toHaveAttribute('aria-modal', 'true')
    const input = within(dialog).getByRole('combobox', { name: 'Что найти' })
    expect(input).toHaveFocus()
    expect(input).toHaveAttribute('aria-expanded', 'true')
    const groups = within(dialog).getAllByRole('group')
    // An empty section is left out; an untitled one is named after the dialog.
    expect(groups.map((g) => g.getAttribute('aria-label'))).toEqual(['Перейти', 'Палитра'])
    const first = within(dialog).getByRole('option', { name: 'Деньги' })
    expect(first).toHaveAccessibleDescription('хаб')
    expect(first).toHaveAttribute('aria-selected', 'true')
    expect(input).toHaveAttribute('aria-activedescendant', first.id)
    await user.type(input, 'нал')
    expect(dialog).toHaveTextContent('ищем «нал»')
  })

  it('moves with the arrows, wraps round, runs with Enter and ⌘Enter, and clicks', async () => {
    const onAction = vi.fn()
    const { user } = renderKit(<Host onAction={onAction} />)
    await user.click(screen.getByRole('button', { name: 'Открыть' }))
    await screen.findByRole('dialog')
    await user.keyboard('{ArrowDown}')
    expect(screen.getByRole('option', { name: 'Налоги' })).toHaveAttribute('aria-selected', 'true')
    await user.keyboard('{Enter}')
    expect(onAction).toHaveBeenLastCalledWith('tax', false)
    await user.keyboard('{ArrowDown}{ArrowDown}')
    expect(screen.getByRole('option', { name: 'Деньги' })).toHaveAttribute('aria-selected', 'true')
    await user.keyboard('{ArrowUp}')
    await user.keyboard('{Meta>}{Enter}{/Meta}')
    expect(onAction).toHaveBeenLastCalledWith('ask', true)
    await user.click(screen.getByRole('option', { name: 'Налоги' }))
    expect(onAction).toHaveBeenLastCalledWith('tax', false)
  })

  it('closes with Esc and gives the focus back', async () => {
    const { user } = renderKit(<Host onAction={vi.fn()} list={[]} />)
    const trigger = screen.getByRole('button', { name: 'Открыть' })
    await user.click(trigger)
    const input = await screen.findByRole('combobox')
    // No options: nothing to run, the list is collapsed.
    expect(input).toHaveAttribute('aria-expanded', 'false')
    await user.keyboard('{Enter}{Escape}')
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    await waitFor(() => expect(trigger).toHaveFocus())
  })
})
