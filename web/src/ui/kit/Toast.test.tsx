import { act, screen, waitFor, within } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { Button } from './Button.tsx'
import { toast, toastQueue, useUndo } from './Toast.tsx'
import { renderKit } from './testing.tsx'

afterEach(() => act(() => toastQueue.clear()))

function Page({ undo, onExpire }: { undo: () => void; onExpire: () => void }) {
  const show = useUndo()
  return (
    <Button onPress={() => show({ message: 'Подписка удалена', undo, onExpire, timeout: 5000 })}>
      Удалить
    </Button>
  )
}

describe('toast', () => {
  it('shows in the notifications region with its actions and a close button', async () => {
    const onView = vi.fn()
    const { user } = renderKit(<p>страница</p>)
    act(() => {
      toast({
        message: 'Агент изменил 12 транзакций',
        detail: 'Claude · утвердила Анна',
        tone: 'agent',
        actions: [{ label: 'Посмотреть', onAction: onView }],
      })
    })
    // KitRoot loads the region as its own chunk, so it may arrive a moment after the toast.
    const region = await screen.findByRole('region', { name: 'Уведомления' })
    const item = await within(region).findByRole('alertdialog', {
      name: 'Агент изменил 12 транзакций',
    })
    expect(item).toHaveAccessibleDescription('Claude · утвердила Анна')
    await user.click(within(item).getByRole('button', { name: 'Посмотреть' }))
    expect(onView).toHaveBeenCalledOnce()
    await waitFor(() => expect(within(region).queryByRole('alertdialog')).not.toBeInTheDocument())
  })

  it('an error has no timer and is closed from the keyboard', async () => {
    const { user } = renderKit(<Button>до</Button>)
    act(() => {
      toast({ message: 'Не удалось сохранить', tone: 'danger' })
    })
    const item = screen.getByRole('alertdialog', { name: 'Не удалось сохранить' })
    const close = within(item).getByRole('button', { name: 'Закрыть' })
    for (let i = 0; i < 5 && document.activeElement !== close; i++) await user.tab()
    expect(close).toHaveFocus()
    await user.keyboard('{Enter}')
    await waitFor(() => expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument())
  })
})

describe('useUndo', () => {
  it('«Отменить» undoes and does not commit', async () => {
    const undo = vi.fn()
    const onExpire = vi.fn()
    const { user } = renderKit(<Page undo={undo} onExpire={onExpire} />)
    await user.click(screen.getByRole('button', { name: 'Удалить' }))
    await user.click(screen.getByRole('button', { name: 'Отменить' }))
    expect(undo).toHaveBeenCalledOnce()
    await waitFor(() => expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument())
    expect(onExpire).not.toHaveBeenCalled()
  })

  it('commits when the toast times out', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    try {
      const undo = vi.fn()
      const onExpire = vi.fn()
      const { user } = renderKit(<Page undo={undo} onExpire={onExpire} />)
      await user.click(screen.getByRole('button', { name: 'Удалить' }))
      expect(screen.getByRole('alertdialog', { name: 'Подписка удалена' })).toBeInTheDocument()
      await act(() => vi.advanceTimersByTimeAsync(5100))
      expect(onExpire).toHaveBeenCalledOnce()
      expect(undo).not.toHaveBeenCalled()
    } finally {
      vi.useRealTimers()
    }
  })
})
