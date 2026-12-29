import { act, screen, waitFor, within } from '@testing-library/react'
import { useState } from 'react'
import { describe, expect, it, vi } from 'vitest'
import { Button } from './Button.tsx'
import { ConfirmDialog, Dialog, DialogTrigger, question, useConfirm } from './Dialog.tsx'
import { MenuButton, MenuItem, MenuSeparator } from './Menu.tsx'
import { Popover, PopoverTrigger } from './Popover.tsx'
import { Tooltip } from './Tooltip.tsx'
import { renderKit } from './testing.tsx'

function Harness({ onConfirm }: { onConfirm: () => unknown }) {
  const [open, setOpen] = useState(false)
  return (
    <>
      <Button onPress={() => setOpen(true)}>Удалить…</Button>
      <ConfirmDialog
        isOpen={open}
        onOpenChange={setOpen}
        title="Удалить подписку Netflix?"
        message="История платежей останется."
        confirmLabel="Удалить"
        onConfirm={onConfirm}
      />
    </>
  )
}

function Page({ answers }: { answers: boolean[] }) {
  const { confirm, dialog } = useConfirm()
  return (
    <>
      <Button
        onPress={async () =>
          answers.push(await confirm({ title: 'Точно?', confirmLabel: 'Да', tone: 'default' }))
        }
      >
        Спросить
      </Button>
      {dialog}
    </>
  )
}

// useConfirm with onConfirm: the action runs inside the dialog.
function Runner({ answers, run }: { answers: boolean[]; run: () => unknown }) {
  const { confirm, dialog } = useConfirm()
  return (
    <>
      <Button
        onPress={async () =>
          answers.push(
            await confirm({ title: 'Удалить?', confirmLabel: 'Удалить', onConfirm: run }),
          )
        }
      >
        Спросить
      </Button>
      {dialog}
    </>
  )
}

describe('Dialog', () => {
  it('opens from its trigger, takes focus, closes on Esc and gives focus back', async () => {
    const { user } = renderKit(
      <DialogTrigger>
        <Button>Изменить</Button>
        <Dialog
          title="Изменить подписку"
          description="Netflix"
          footer={(close) => <Button onPress={close}>Готово</Button>}
        >
          <input aria-label="Название" />
        </Dialog>
      </DialogTrigger>,
    )
    const trigger = screen.getByRole('button', { name: 'Изменить' })
    await user.click(trigger)
    const dialog = screen.getByRole('dialog', { name: 'Изменить подписку' })
    expect(dialog).toHaveAccessibleDescription('Netflix')
    expect(dialog).toContainElement(document.activeElement as HTMLElement)
    // Tab stays inside.
    await user.tab()
    await user.tab()
    await user.tab()
    expect(dialog).toContainElement(document.activeElement as HTMLElement)
    await user.keyboard('{Escape}')
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    await waitFor(() => expect(trigger).toHaveFocus())
  })
})

describe('ConfirmDialog', () => {
  it('is an alertdialog that starts on «Отмена», so Enter does not delete', async () => {
    const onConfirm = vi.fn()
    const { user } = renderKit(<Harness onConfirm={onConfirm} />)
    await user.click(screen.getByRole('button', { name: 'Удалить…' }))
    const dialog = screen.getByRole('alertdialog', { name: 'Удалить подписку Netflix?' })
    await waitFor(() =>
      expect(within(dialog).getByRole('button', { name: 'Отмена' })).toHaveFocus(),
    )
    await user.keyboard('{Enter}')
    await waitFor(() => expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument())
    expect(onConfirm).not.toHaveBeenCalled()
    await waitFor(() => expect(screen.getByRole('button', { name: 'Удалить…' })).toHaveFocus())
  })

  it('waits for the action, then closes; a failure keeps it open with the reason', async () => {
    let fail = true
    const onConfirm = vi.fn(() => (fail ? Promise.reject(new TypeError('x')) : Promise.resolve()))
    const { user } = renderKit(<Harness onConfirm={onConfirm} />)
    await user.click(screen.getByRole('button', { name: 'Удалить…' }))
    await user.click(screen.getByRole('button', { name: 'Удалить' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('нет связи с сервером')
    expect(screen.getByRole('alertdialog')).toBeInTheDocument()
    fail = false
    await user.click(screen.getByRole('button', { name: 'Удалить' }))
    await waitFor(() => expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument())
    expect(onConfirm).toHaveBeenCalledTimes(2)
  })

  it('useConfirm resolves true on confirm and false on cancel or Esc', async () => {
    const answers: boolean[] = []
    const { user } = renderKit(<Page answers={answers} />)
    await user.click(screen.getByRole('button', { name: 'Спросить' }))
    await user.click(screen.getByRole('button', { name: 'Да' }))
    await user.click(screen.getByRole('button', { name: 'Спросить' }))
    await user.keyboard('{Escape}')
    await user.click(screen.getByRole('button', { name: 'Спросить' }))
    await user.click(screen.getByRole('button', { name: 'Отмена' }))
    await waitFor(() => expect(answers).toEqual([true, false, false]))
  })

  it('useConfirm with onConfirm runs it inside the dialog and stays open on failure', async () => {
    const answers: boolean[] = []
    let fail = true
    const run = vi.fn(() => (fail ? Promise.reject(new TypeError('x')) : Promise.resolve()))
    const { user } = renderKit(<Runner answers={answers} run={run} />)
    await user.click(screen.getByRole('button', { name: 'Спросить' }))
    await user.click(screen.getByRole('button', { name: 'Удалить' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('нет связи с сервером')
    expect(screen.getByRole('alertdialog', { name: 'Удалить?' })).toBeInTheDocument()
    expect(answers).toEqual([])
    fail = false
    await user.click(screen.getByRole('button', { name: 'Удалить' }))
    await waitFor(() => expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument())
    await waitFor(() => expect(answers).toEqual([true]))
    expect(run).toHaveBeenCalledTimes(2)
  })
})

describe('MenuButton', () => {
  it('opens with the keyboard, moves with arrows and typeahead, acts and returns focus', async () => {
    const onEdit = vi.fn()
    const onDelete = vi.fn()
    const { user } = renderKit(
      <MenuButton label="Действия">
        <MenuItem id="edit" shortcut="E" onAction={onEdit}>
          Изменить
        </MenuItem>
        <MenuItem id="split" isDisabled hint="Нельзя разделить перевод">
          Разделить
        </MenuItem>
        <MenuSeparator />
        <MenuItem id="delete" tone="danger" onAction={onDelete}>
          Удалить…
        </MenuItem>
      </MenuButton>,
    )
    const trigger = screen.getByRole('button', { name: 'Действия' })
    expect(trigger).toHaveAttribute('aria-haspopup', 'true')
    await user.tab()
    await user.keyboard('{ArrowDown}')
    const menu = screen.getByRole('menu')
    const items = within(menu).getAllByRole('menuitem')
    expect(items.map((i) => i.textContent)).toEqual([
      'ИзменитьE',
      'РазделитьНельзя разделить перевод',
      'Удалить…',
    ])
    expect(items[0]).toHaveFocus()
    // The disabled item is skipped.
    await user.keyboard('{ArrowDown}')
    expect(items[2]).toHaveFocus()
    await user.keyboard('и')
    expect(items[0]).toHaveFocus()
    await user.keyboard('{Enter}')
    expect(onEdit).toHaveBeenCalledOnce()
    await waitFor(() => expect(screen.queryByRole('menu')).not.toBeInTheDocument())
    await waitFor(() => expect(trigger).toHaveFocus())
  })

  it('closes on Esc without acting; an icon-only trigger is named by label', async () => {
    const onAction = vi.fn()
    const { user } = renderKit(
      <MenuButton label="Ещё" iconOnly>
        <MenuItem id="a" onAction={onAction}>
          Архивировать
        </MenuItem>
      </MenuButton>,
    )
    const trigger = screen.getByRole('button', { name: 'Ещё' })
    await user.click(trigger)
    expect(screen.getByRole('menuitem', { name: 'Архивировать' })).toBeInTheDocument()
    await user.keyboard('{Escape}')
    await waitFor(() => expect(screen.queryByRole('menu')).not.toBeInTheDocument())
    await waitFor(() => expect(trigger).toHaveFocus())
    expect(onAction).not.toHaveBeenCalled()
  })

  it('a link item navigates in the app', async () => {
    const { user } = renderKit(
      <MenuButton label="Перейти">
        <MenuItem id="rules" href="/money/rules">
          Правила
        </MenuItem>
      </MenuButton>,
    )
    await user.click(screen.getByRole('button', { name: 'Перейти' }))
    await user.click(screen.getByRole('menuitem', { name: 'Правила' }))
    expect(screen.getByTestId('location')).toHaveTextContent('/money/rules')
  })

  it('checkbox items report their state', async () => {
    const { user } = renderKit(
      <MenuButton label="Колонки" selectionMode="multiple" defaultSelectedKeys={['date']}>
        <MenuItem id="date">Дата</MenuItem>
        <MenuItem id="who">Чья</MenuItem>
      </MenuButton>,
    )
    await user.click(screen.getByRole('button', { name: 'Колонки' }))
    expect(screen.getByRole('menuitemcheckbox', { name: 'Дата' })).toHaveAttribute(
      'aria-checked',
      'true',
    )
    await user.click(screen.getByRole('menuitemcheckbox', { name: 'Чья' }))
    expect(screen.getByRole('menuitemcheckbox', { name: 'Чья' })).toHaveAttribute(
      'aria-checked',
      'true',
    )
  })
})

describe('Popover', () => {
  it('is a labelled dialog that takes focus and gives it back on Esc', async () => {
    const { user } = renderKit(
      <PopoverTrigger>
        <Button>Справка</Button>
        <Popover label="§35a EStG">
          <p>20% от стоимости работы.</p>
          <a href="/help">Подробнее</a>
        </Popover>
      </PopoverTrigger>,
    )
    const trigger = screen.getByRole('button', { name: 'Справка' })
    await user.click(trigger)
    const dialog = screen.getByRole('dialog', { name: '§35a EStG' })
    expect(dialog).toContainElement(document.activeElement as HTMLElement)
    await user.keyboard('{Escape}')
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    await waitFor(() => expect(trigger).toHaveFocus())
  })
})

describe('Tooltip', () => {
  it('shows on keyboard focus, describes the trigger and hides on Esc', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    try {
      const { user } = renderKit(
        <Tooltip content="Сохраняет черновик">
          <Button>Сохранить</Button>
        </Tooltip>,
      )
      await user.tab()
      const tip = await screen.findByRole('tooltip')
      expect(tip).toHaveTextContent('Сохраняет черновик')
      expect(screen.getByRole('button', { name: 'Сохранить' })).toHaveAccessibleDescription(
        'Сохраняет черновик',
      )
      await user.keyboard('{Escape}')
      await act(() => vi.advanceTimersByTimeAsync(500))
      expect(screen.queryByRole('tooltip')).not.toBeInTheDocument()
    } finally {
      vi.useRealTimers()
    }
  })
})

describe('question', () => {
  it('splits a confirm text at the first question mark outside quotes', () => {
    expect(question('Удалить запись?')).toEqual({ title: 'Удалить запись?' })
    expect(question('Удалить конверт «Еда?»? Движения останутся.')).toEqual({
      title: 'Удалить конверт «Еда?»?',
      message: 'Движения останутся.',
    })
    expect(question('Delete the copy "a?.pdf"? Gone for good.')).toEqual({
      title: 'Delete the copy "a?.pdf"?',
      message: 'Gone for good.',
    })
    expect(question('Без вопроса.')).toEqual({ title: 'Без вопроса.' })
  })
})
