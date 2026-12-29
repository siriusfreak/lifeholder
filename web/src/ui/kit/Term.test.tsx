import { act, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { Term } from './Term.tsx'
import { renderKit } from './testing.tsx'

describe('Term', () => {
  it('keeps the term in the pack language and explains it on keyboard focus', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    try {
      const { user } = renderKit(
        <p>
          Сдайте{' '}
          <Term lang="de" explanation="Приложение для доходов по найму.">
            Anlage N
          </Term>{' '}
          до срока.
        </p>,
      )
      const term = screen.getByText('Anlage N')
      expect(term).toHaveAttribute('lang', 'de')
      await user.tab()
      expect(term).toHaveFocus()
      const tip = await screen.findByRole('tooltip')
      expect(tip).toHaveTextContent('Приложение для доходов по найму.')
      expect(term).toHaveAccessibleDescription('Приложение для доходов по найму.')
      await user.keyboard('{Escape}')
      await act(() => vi.advanceTimersByTimeAsync(500))
      expect(screen.queryByRole('tooltip')).not.toBeInTheDocument()
    } finally {
      vi.useRealTimers()
    }
  })

  it('is plain text without an explanation', async () => {
    const { user } = renderKit(
      <p>
        <Term lang="de">Freistellungsauftrag</Term>
      </p>,
    )
    const term = screen.getByText('Freistellungsauftrag')
    expect(term).toHaveAttribute('lang', 'de')
    expect(term).not.toHaveAttribute('tabindex')
    await user.tab()
    expect(term).not.toHaveFocus()
  })
})
