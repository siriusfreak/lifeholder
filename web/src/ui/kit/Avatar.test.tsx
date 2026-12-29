import { render, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { Avatar, toneAt } from './Avatar.tsx'
import { Kbd, KbdHints } from './Kbd.tsx'

describe('Avatar', () => {
  it('shows the first letter, decorative, in the member’s tone', () => {
    const { container } = render(
      <>
        <Avatar name=" борис" tone="b" size="sm" />
        <Avatar name="" />
      </>,
    )
    const [b, empty] = [...container.querySelectorAll('.kit-avatar')]
    expect(b).toHaveTextContent('Б')
    expect(b).toHaveAttribute('aria-hidden', 'true')
    expect(b).toHaveAttribute('data-tone', 'b')
    expect(b).toHaveAttribute('data-size', 'sm')
    expect(empty).toHaveTextContent('·')
  })
})

describe('toneAt', () => {
  it('gives members their palette tone by place, round again after five', () => {
    expect([0, 1, 2, 3, 4, 5, 6, -1].map(toneAt)).toEqual(['a', 'b', 'c', 'd', 'e', 'a', 'b', 'a'])
  })
})

describe('Kbd', () => {
  it('draws one cap per key, named by its label when given', () => {
    render(
      <>
        <Kbd keys={['G', 'M']} />
        <Kbd keys="Esc" label="Escape" />
        <KbdHints items={[{ keys: '↵', text: 'открыть' }]} />
      </>,
    )
    expect(document.querySelectorAll('kbd')).toHaveLength(4)
    expect(screen.getByLabelText('Escape')).toHaveTextContent('Esc')
    expect(screen.getByText('открыть')).toBeInTheDocument()
  })
})
