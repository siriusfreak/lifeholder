import type { Meta, StoryObj } from '@storybook/react-vite'
import { useState } from 'react'
import { expect, fn, waitFor, within } from 'storybook/test'
import { Icon } from '../icons.tsx'
import { Button } from './Button.tsx'
import { ConfirmDialog, Dialog, DialogTrigger, useConfirm } from './Dialog.tsx'
import { inCompact, inDark } from './showcase/modes.ts'
import { TextField } from './TextField.tsx'

const meta = {
  title: 'Kit/Dialog',
  component: Dialog,
  args: {
    title: 'Новое правило',
    description: 'Правило назначит категорию всем похожим транзакциям.',
    size: 'md',
    tone: 'default',
    role: 'dialog',
  },
  render: (args) => (
    <DialogTrigger>
      <Button>Создать правило</Button>
      <Dialog
        {...args}
        footer={(close) => (
          <>
            <Button variant="ghost" onPress={close}>
              Отмена
            </Button>
            <Button variant="pri" onPress={close}>
              Создать
            </Button>
          </>
        )}
      >
        <TextField label="Название" defaultValue="REWE → Продукты" />
      </Dialog>
    </DialogTrigger>
  ),
} satisfies Meta<typeof Dialog>

export default meta
type Story = StoryObj<typeof meta>

// Focus moves into the dialog and stays there; Esc closes it and focus returns to the button.
export const Open: Story = {
  play: async ({ canvas, canvasElement, userEvent }) => {
    const body = within(canvasElement.ownerDocument.body)
    const trigger = canvas.getByRole('button', { name: 'Создать правило' })
    await userEvent.click(trigger)
    const dialog = await body.findByRole('dialog', { name: 'Новое правило' })
    await expect(dialog).toHaveAccessibleDescription(
      'Правило назначит категорию всем похожим транзакциям.',
    )
    await userEvent.keyboard('{Escape}')
    await waitFor(() => expect(trigger).toHaveFocus())
    await userEvent.click(trigger)
    await body.findByRole('dialog')
  },
}

export const OpenDark = inDark(Open)
export const OpenCompact = inCompact(Open)

function Confirm({ onConfirm }: { onConfirm: () => unknown }) {
  const [open, setOpen] = useState(false)
  return (
    <>
      <Button variant="danger-soft" onPress={() => setOpen(true)}>
        Удалить документ
      </Button>
      <ConfirmDialog
        isOpen={open}
        onOpenChange={setOpen}
        title="Удалить документ?"
        message="Скан и распознанные поля пропадут. Это нельзя отменить."
        confirmLabel="Удалить"
        icon={<Icon name="trash" size={18} />}
        onConfirm={onConfirm}
      />
    </>
  )
}

// An alertdialog; focus starts on «Отмена», so Enter right after opening deletes nothing.
export const Confirmation: StoryObj<typeof Confirm> = {
  args: { onConfirm: fn() },
  render: (args) => <Confirm {...args} />,
  play: async ({ args, canvas, canvasElement, userEvent }) => {
    const body = within(canvasElement.ownerDocument.body)
    await userEvent.click(canvas.getByRole('button', { name: 'Удалить документ' }))
    const dialog = await body.findByRole('alertdialog', { name: 'Удалить документ?' })
    await expect(within(dialog).getByRole('button', { name: 'Отмена' })).toHaveFocus()
    await userEvent.keyboard('{Enter}')
    await expect(args.onConfirm).not.toHaveBeenCalled()
    await userEvent.click(canvas.getByRole('button', { name: 'Удалить документ' }))
    await body.findByRole('alertdialog')
  },
}

export const ConfirmationDark = inDark(Confirmation)
export const ConfirmationCompact = inCompact(Confirmation)

function AskFirst() {
  const { confirm, dialog } = useConfirm()
  const [answer, setAnswer] = useState('—')
  return (
    <>
      <Button
        onPress={async () => {
          const ok = await confirm({
            title: 'Отменить подписку?',
            message: 'Письмо об отмене уйдёт в Netflix сегодня.',
            confirmLabel: 'Отменить подписку',
            cancelLabel: 'Оставить',
          })
          setAnswer(ok ? 'да' : 'нет')
        }}
      >
        Отменить подписку
      </Button>
      <output>Ответ: {answer}</output>
      {dialog}
    </>
  )
}

// useConfirm: `if (await confirm({…}))` instead of window.confirm.
export const UseConfirm: StoryObj = {
  render: () => <AskFirst />,
  play: async ({ canvas, canvasElement, userEvent }) => {
    const body = within(canvasElement.ownerDocument.body)
    await userEvent.click(canvas.getByRole('button', { name: 'Отменить подписку' }))
    const dialog = await body.findByRole('alertdialog', { name: 'Отменить подписку?' })
    await userEvent.click(within(dialog).getByRole('button', { name: 'Отменить подписку' }))
    await expect(await canvas.findByText('Ответ: да')).toBeInTheDocument()
  },
}
