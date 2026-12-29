import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createMemoryRouter, RouterProvider } from 'react-router'
import { describe, expect, it, vi } from 'vitest'
import { I18nProvider } from '../../i18n/I18nProvider.tsx'
import { type CitationLookup, Markdown, parseBlocks, safeHref } from './markdown.tsx'

const DOC = '0b5c6a3e-1111-4222-8333-944445555666'

function renderMd(source: string, cite: CitationLookup = () => undefined) {
  const router = createMemoryRouter([
    {
      path: '/',
      element: (
        <div data-testid="md">
          <Markdown source={source} cite={cite} />
        </div>
      ),
    },
  ])
  render(
    <I18nProvider initialLocale="ru">
      <RouterProvider router={router} />
    </I18nProvider>,
  )
  return screen.getByTestId('md')
}

describe('Markdown', () => {
  it('renders the answer structure of the artboard', () => {
    const md = renderMd(
      [
        'В 2026 году на ремонт ушло **2 140,00 €**:',
        '',
        '| Счёт | Сумма |',
        '|---|---:|',
        `| Malermeister Krüger [[document:${DOC}]] | 860,00 € |`,
        '',
        '- первая *позиция*',
        '- вторая с `кодом`',
        '',
        '1. раз',
        '2. два',
        '',
        '### Итог',
        '> цитата',
        '```',
        '**не жирный**',
        '```',
      ].join('\n'),
      (key) =>
        key === `document:${DOC}`
          ? { n: 1, title: 'RE 2026-311', url: '/documents?doc=1' }
          : undefined,
    )
    expect(md.querySelector('strong')).toHaveTextContent('2 140,00 €')
    expect(md.querySelectorAll('table td')).toHaveLength(2)
    const cite = screen.getByTestId('chat-cite')
    expect(cite).toHaveTextContent('1')
    expect(cite).toHaveAttribute('href', '/documents?doc=1')
    expect(cite).toHaveAttribute('title', 'RE 2026-311')
    expect(md.querySelectorAll('ul li')).toHaveLength(2)
    expect(md.querySelector('em')).toHaveTextContent('позиция')
    expect(md.querySelector('li code')).toHaveTextContent('кодом')
    expect(md.querySelectorAll('ol li')).toHaveLength(2)
    expect(md.querySelector('h3')).toHaveTextContent('Итог')
    expect(md.querySelector('blockquote')).toHaveTextContent('цитата')
    expect(md.querySelector('pre code')).toHaveTextContent('**не жирный**')
  })

  it('never renders HTML or unsafe links from untrusted text', () => {
    const md = renderMd(
      [
        '<img src=x onerror="alert(1)"><script>alert(2)</script>',
        '[click](javascript:alert(3)) [data](data:text/html,x) [proto](//evil.example/x)',
        '[ok](https://example.org/a) [inside](/documents?doc=2)',
        `Unresolved [[email:${DOC}]] marker.`,
      ].join('\n\n'),
    )
    expect(md.querySelector('img')).toBeNull()
    expect(md.querySelector('script')).toBeNull()
    expect(md).toHaveTextContent('<img src=x onerror="alert(1)">')
    // Only the in-app path is a link; the external one waits for a confirmation.
    const links = [...md.querySelectorAll('a')].map((a) => a.getAttribute('href'))
    expect(links).toEqual(['/documents?doc=2'])
    expect(screen.getByRole('button', { name: 'ok example.org' })).toBeInTheDocument()
    for (const text of ['click', 'data', 'proto']) expect(md).toHaveTextContent(text)
    expect(md).not.toHaveTextContent('click)')
    // A citation that does not resolve for the viewer disappears completely.
    expect(md).toHaveTextContent('Unresolved marker.')
    expect(md).not.toHaveTextContent('email:')
  })

  it('opens an external link only after confirming, and never links one with a query', async () => {
    const user = userEvent.setup()
    const open = vi.spyOn(window, 'open').mockImplementation(() => null)
    const md = renderMd(
      [
        'Тариф на [сайте](https://www.stadtwerke-berlin.de/tarife).',
        'Подробнее [здесь](https://evil.example/collect?q=DE89370400440532013000) и [тут](https://evil.example/#DE89).',
      ].join('\n\n'),
    )
    // The injected exfiltration links are text with their address, not links or buttons.
    expect(md.querySelector('a')).toBeNull()
    expect(md).toHaveTextContent('здесь (https://evil.example/collect?q=DE89370400440532013000)')
    expect(screen.queryByRole('button', { name: /evil/ })).toBeNull()
    await user.click(screen.getByRole('button', { name: 'сайте www.stadtwerke-berlin.de' }))
    expect(open).not.toHaveBeenCalled()
    await user.click(screen.getByRole('button', { name: 'Открыть' }))
    expect(open).toHaveBeenCalledWith(
      'https://www.stadtwerke-berlin.de/tarife',
      '_blank',
      'noopener,noreferrer',
    )
    open.mockRestore()
  })

  it('keeps escaped characters literal', () => {
    const md = renderMd('\\*not italic\\* and \\[not\\](a link)')
    expect(md.querySelector('em')).toBeNull()
    expect(md.querySelector('a')).toBeNull()
    expect(md).toHaveTextContent('*not italic* and [not](a link)')
  })
})

describe('parseBlocks', () => {
  it('splits paragraphs and keeps list continuations', () => {
    expect(parseBlocks('a\nb\n\n- x\n  more\n- y')).toEqual([
      { t: 'p', text: 'a\nb' },
      { t: 'ul', items: ['x\nmore', 'y'] },
    ])
  })
})

describe('safeHref', () => {
  it.each([
    ['https://a.example/x', 'https://a.example/x'],
    ['https://a.example/x?q=1', 'https://a.example/x?q=1'],
    ['http://a.example', 'http://a.example/'],
    ['/inbox/shipments?shipment=1', '/inbox/shipments?shipment=1'],
    ['javascript:alert(1)', null],
    ['//evil.example', null],
    ['mailto:a@b.c', null],
  ])('%s', (input, want) => {
    expect(safeHref(input)?.href ?? null).toBe(want)
  })
})
