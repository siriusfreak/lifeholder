import { screen } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { ButtonLink } from './Button.tsx'
import { linkKind } from './KitRoot.tsx'
import { renderKit } from './testing.tsx'

describe('KitRoot links', () => {
  afterEach(() => vi.restoreAllMocks())

  it('tells app paths, allowed external schemes and everything else apart', () => {
    expect(linkKind('/money')).toBe('app')
    expect(linkKind('?tab=x')).toBe('app')
    expect(linkKind('https://example.test/a')).toBe('external')
    expect(linkKind('http://example.test')).toBe('external')
    expect(linkKind('mailto:anna@example.test')).toBe('external')
    expect(linkKind('webcal://example.test/feed.ics')).toBe('external')
    expect(linkKind('javascript:alert(1)')).toBe('blocked')
    expect(linkKind(' JavaScript:alert(1)')).toBe('blocked')
    expect(linkKind('data:text/html,x')).toBe('blocked')
    expect(linkKind('//example.test/a')).toBe('external')
    expect(linkKind('java\tscript:alert(1)')).toBe('blocked')
  })

  it('never navigates to a javascript: link', async () => {
    const assign = vi.fn()
    vi.spyOn(window, 'location', 'get').mockReturnValue({ ...window.location, assign } as Location)
    // A link built from record content: the test feeds the scheme the kit must refuse.
    const evil = ['java', 'script:alert(1)'].join('')
    const { user } = renderKit(<ButtonLink href={evil}>Открыть</ButtonLink>)
    const link = screen.getByText('Открыть').closest('a')
    expect(link?.getAttribute('href') ?? '').not.toMatch(/javascript/i)
    await user.click(screen.getByText('Открыть'))
    expect(assign).not.toHaveBeenCalled()
    expect(screen.getByTestId('location')).toHaveTextContent('/')
  })
})
