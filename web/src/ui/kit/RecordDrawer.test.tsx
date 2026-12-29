import { screen, waitFor, within } from '@testing-library/react'
import { useState } from 'react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { RecordDrawer } from './RecordDrawer.tsx'
import { renderKit } from './testing.tsx'

type Tab = 'main' | 'history'

function Host({
  onPrev,
  onNext,
  onClose = () => undefined,
}: {
  onPrev?: () => void
  onNext?: () => void
  onClose?: () => void
}) {
  const [tab, setTab] = useState<Tab>('main')
  const [open, setOpen] = useState(true)
  return (
    <RecordDrawer
      open={open}
      onClose={() => {
        setOpen(false)
        onClose()
      }}
      kind="Транзакция"
      icon="card"
      title="Muster GmbH"
      amount="−480,00 €"
      meta={<span>24.11.2026</span>}
      tabs={[
        { id: 'main', label: 'Основное', render: () => <p>Категория</p> },
        { id: 'history', label: 'История', count: 4, render: () => <p>Изменения</p> },
      ]}
      tab={tab}
      onTabChange={setTab}
      nav={{ onPrev, onNext, index: 1, total: 15, more: true }}
      footer={<button type="button">Сохранить</button>}
    />
  )
}

function setWidth(w: number) {
  Object.defineProperty(window, 'innerWidth', { configurable: true, value: w })
  window.dispatchEvent(new Event('resize'))
}

describe('RecordDrawer', () => {
  afterEach(() => setWidth(1024))

  it('is a dialog named by the title, with the kind, position, tabs and footer', async () => {
    setWidth(1440)
    const prev = vi.fn()
    const { user } = renderKit(<Host onPrev={prev} />)
    const dialog = await screen.findByRole('dialog', { name: 'Muster GmbH' })
    expect(within(dialog).getByText('Транзакция')).toBeInTheDocument()
    expect(within(dialog).getByText('−480,00 €')).toBeInTheDocument()
    expect(within(dialog).getByText('2 из 15+')).toBeInTheDocument()
    // Docked: the page stays usable, the dialog is not modal.
    expect(dialog).toHaveAttribute('aria-modal', 'false')
    expect(within(dialog).getByText('Категория')).toBeInTheDocument()
    expect(within(dialog).queryByText('Изменения')).toBeNull()

    await user.click(within(dialog).getByRole('tab', { name: /История/ }))
    expect(within(dialog).getByText('Изменения')).toBeInTheDocument()
    expect(within(dialog).queryByText('Категория')).toBeNull()

    await user.click(within(dialog).getByRole('button', { name: 'Предыдущая запись' }))
    expect(prev).toHaveBeenCalledOnce()
    // No next handler: the arrow is there, but disabled.
    expect(within(dialog).getByRole('button', { name: 'Следующая запись' })).toBeDisabled()
    expect(within(dialog).getByRole('button', { name: 'Сохранить' })).toBeInTheDocument()
  })

  it('covers the page below 1280px, shows Esc and closes with it', async () => {
    setWidth(1024)
    const close = vi.fn()
    const { user } = renderKit(<Host onClose={close} />)
    const dialog = await screen.findByRole('dialog', { name: 'Muster GmbH' })
    expect(dialog).toHaveAttribute('aria-modal', 'true')
    expect(dialog).toHaveAttribute('data-mode', 'overlay')
    expect(within(dialog).getByText('Esc')).toBeInTheDocument()
    await user.keyboard('{Escape}')
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(close).toHaveBeenCalledOnce()
  })

  it('rises from the bottom on a phone, without key hints', async () => {
    setWidth(390)
    renderKit(<Host />)
    const dialog = await screen.findByRole('dialog', { name: 'Muster GmbH' })
    expect(dialog).toHaveAttribute('data-side', 'bottom')
    expect(within(dialog).queryByText('J')).toBeNull()
    expect(within(dialog).queryByText('Esc')).toBeNull()
  })
})
