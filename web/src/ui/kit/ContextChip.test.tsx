import { screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { ContextChip } from './ContextChip.tsx'
import { renderKit } from './testing.tsx'

describe('ContextChip', () => {
  it('names what its remove button takes away', async () => {
    const remove = vi.fn()
    const { user } = renderKit(<ContextChip label="Общие" onRemove={remove} />)
    expect(screen.getByText('Общие')).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Убрать «Общие»' }))
    expect(remove).toHaveBeenCalledOnce()
  })

  it('has no button when the context is fixed', () => {
    renderKit(<ContextChip label="Главная" />)
    expect(screen.queryByRole('button')).toBeNull()
  })
})
