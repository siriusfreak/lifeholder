import { screen, waitFor, within } from '@testing-library/react'
import { useState } from 'react'
import { describe, expect, it } from 'vitest'
import { Button } from './Button.tsx'
import { Sheet } from './Sheet.tsx'
import { renderKit } from './testing.tsx'

function Host() {
  const [open, setOpen] = useState(false)
  return (
    <>
      <Button onPress={() => setOpen(true)}>Ещё</Button>
      <Sheet title="Все хабы" isOpen={open} onOpenChange={setOpen}>
        {(close) => <Button onPress={close}>Готово</Button>}
      </Sheet>
    </>
  )
}

describe('Sheet', () => {
  it('is a modal dialog named by its title that closes by its button, Esc and its content', async () => {
    const { user } = renderKit(<Host />)
    const trigger = screen.getByRole('button', { name: 'Ещё' })
    await user.click(trigger)
    const sheet = await screen.findByRole('dialog', { name: 'Все хабы' })
    expect(sheet).toHaveAttribute('aria-modal', 'true')
    await user.click(within(sheet).getByRole('button', { name: 'Закрыть' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    await waitFor(() => expect(trigger).toHaveFocus())

    await user.click(trigger)
    await screen.findByRole('dialog')
    await user.keyboard('{Escape}')
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())

    await user.click(trigger)
    await user.click(await screen.findByRole('button', { name: 'Готово' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  })
})
