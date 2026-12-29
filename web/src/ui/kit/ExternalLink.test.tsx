import { screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { ExternalLink, externalHref } from './ExternalLink.tsx'
import { renderKit } from './testing.tsx'

describe('ExternalLink', () => {
  it('shows the domain and opens only after the person confirmed the address', async () => {
    const open = vi.fn()
    const { user } = renderKit(
      <ExternalLink href="https://www.stadtwerke-berlin.de/tarife" open={open}>
        сайте
      </ExternalLink>,
    )
    const link = screen.getByRole('button', { name: 'сайте www.stadtwerke-berlin.de' })
    expect(link).toHaveAttribute('aria-haspopup', 'dialog')
    expect(link).toHaveTextContent('www.stadtwerke-berlin.de')
    expect(document.querySelector('a[href]')).toBeNull()
    await user.click(link)
    const dialog = screen.getByRole('alertdialog', { name: 'Открыть внешнюю ссылку?' })
    expect(dialog).toHaveTextContent('https://www.stadtwerke-berlin.de/tarife')
    // Focus starts on «Отмена»: Enter right away opens nothing.
    await user.keyboard('{Enter}')
    expect(open).not.toHaveBeenCalled()
    await user.click(link)
    await user.click(screen.getByRole('button', { name: 'Открыть' }))
    expect(open).toHaveBeenCalledWith('https://www.stadtwerke-berlin.de/tarife')
  })

  it('renders anything but http(s) as its text', () => {
    renderKit(<ExternalLink href={['javascript', 'alert(1)'].join(':')}>нажми</ExternalLink>)
    expect(screen.queryByRole('button')).toBeNull()
    expect(screen.getByText('нажми')).toBeInTheDocument()
    expect(externalHref('/inbox')).toBeNull()
    expect(externalHref('https://a.example/x')?.hostname).toBe('a.example')
  })
})
