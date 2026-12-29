import type { Meta, StoryObj } from '@storybook/react-vite'
import { useEffect } from 'react'
import { expect, fn, within } from 'storybook/test'
import { Button } from './Button.tsx'
import { inCompact, inDark } from './showcase/modes.ts'
import { type ToastContent, toast, toastQueue, useUndo } from './Toast.tsx'

// The toasts go to the app's one queue, which the KitRoot of every story renders.

const SAMPLES: ToastContent[] = [
  { message: 'Сохранено', tone: 'ok' },
  {
    message: 'Применено 3 изменения',
    detail: 'Claude · утвердила Анна',
    tone: 'agent',
    actions: [{ label: 'Посмотреть', onAction: () => {} }],
  },
  { message: 'Выписка Musterbank обновится ночью', tone: 'info' },
  { message: 'Не удалось сохранить: нет сети', tone: 'danger' },
]

function Toasts({ items }: { items: readonly ToastContent[] }) {
  useEffect(() => {
    toastQueue.clear()
    // Ten minutes: the toasts stay while the story is looked at.
    const keys = items.map((c) => toast(c, { timeout: 600_000 }))
    return () => {
      for (const k of keys) toastQueue.close(k)
    }
  }, [items])
  return null
}

const meta = {
  title: 'Kit/Toast',
  component: Toasts,
  args: { items: SAMPLES.slice(0, 3) },
  parameters: { layout: 'fullscreen' },
} satisfies Meta<typeof Toasts>

export default meta
type Story = StoryObj<typeof meta>

export const Tones: Story = {
  play: async ({ canvasElement }) => {
    const body = within(canvasElement.ownerDocument.body)
    const region = await body.findByRole('region', { name: 'Уведомления' })
    await expect(await within(region).findAllByRole('alertdialog')).toHaveLength(3)
  },
}
export const TonesDark = inDark(Tones)
export const TonesCompact = inCompact(Tones)

// An error stays until it is closed.
export const Danger: Story = { args: { items: SAMPLES.slice(3) } }

function DeleteWithUndo({ onUndo }: { onUndo: () => void }) {
  const undo = useUndo()
  return (
    <Button
      variant="danger-soft"
      onPress={() =>
        undo({ message: 'Транзакция удалена', detail: 'REWE Markt · 03.10.', undo: onUndo })
      }
    >
      Удалить
    </Button>
  )
}

// useUndo: «Удалено · Отменить» for 10 s after an action.
export const Undo: StoryObj<typeof DeleteWithUndo> = {
  args: { onUndo: fn() },
  render: (args) => <DeleteWithUndo {...args} />,
  play: async ({ args, canvas, canvasElement, userEvent }) => {
    toastQueue.clear()
    const body = within(canvasElement.ownerDocument.body)
    await userEvent.click(canvas.getByRole('button', { name: 'Удалить' }))
    const region = await body.findByRole('region', { name: 'Уведомления' })
    await userEvent.click(await within(region).findByRole('button', { name: 'Отменить' }))
    await expect(args.onUndo).toHaveBeenCalledTimes(1)
  },
}
