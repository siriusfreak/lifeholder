import { screen, within } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { BulkBar } from './BulkBar.tsx'
import { renderKit } from './testing.tsx'

describe('BulkBar', () => {
  it('is a toolbar with the count, its actions and a clear button', async () => {
    const accept = vi.fn()
    const clear = vi.fn()
    const { user } = renderKit(
      <BulkBar
        count={2}
        meta="C1 · 4 изм."
        actions={[
          { label: 'Принять 2', primary: true, shortcut: '⌘↵', onPress: accept },
          { label: 'Отклонить…', onPress: vi.fn(), isDisabled: true },
        ]}
        onClear={clear}
      />,
    )
    const bar = screen.getByRole('toolbar', { name: 'Действия с выбранным' })
    expect(within(bar).getByText('Выбрано 2')).toBeInTheDocument()
    expect(within(bar).getByText('C1 · 4 изм.')).toBeInTheDocument()
    await user.click(within(bar).getByRole('button', { name: /Принять 2/ }))
    expect(accept).toHaveBeenCalledOnce()
    expect(within(bar).getByRole('button', { name: 'Отклонить…' })).toBeDisabled()
    await user.click(within(bar).getByRole('button', { name: 'Снять выбор' }))
    expect(clear).toHaveBeenCalledOnce()
  })

  it('lifts the toasts by its height while it is up', () => {
    const { unmount } = renderKit(<BulkBar count={1} actions={[]} onClear={vi.fn()} />)
    // jsdom lays nothing out, so the height is 0; the property is what the toasts read.
    expect(document.documentElement.style.getPropertyValue('--kit-bulk-lift')).toBe('0px')
    unmount()
    expect(document.documentElement.style.getPropertyValue('--kit-bulk-lift')).toBe('')
  })
})
