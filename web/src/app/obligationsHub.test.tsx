import { screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { setupMswServer } from '../test/msw.ts'
import { renderApp } from '../test/renderApp.tsx'

setupMswServer()

// «Обязательства» as PLAN §2.2 and obligations/obligations-subscriptions.html name it: eight tabs
// in this order, and every address its pages ever had — the sidebar items before the hubs and the
// sub-page «Договоры» of stage 2 — still opens the tab, with the query kept.

const TABS = [
  ['Подписки', '/obligations/subscriptions'],
  ['Договоры', '/obligations/contracts'],
  ['Аренда', '/obligations/rent'],
  ['Коммуналка', '/obligations/utilities'],
  ['Страхование', '/obligations/inventory'],
  ['Гарантии', '/obligations/warranty'],
  ['Долги нам', '/obligations/receivables'],
  ['Mahnungen', '/obligations/dunning'],
] as const

const OLD: readonly (readonly [from: string, to: string])[] = [
  ['/obligations', '/obligations/subscriptions'],
  ['/subscriptions', '/obligations/subscriptions'],
  ['/subscriptions/contracts', '/obligations/contracts'],
  ['/obligations/subscriptions/contracts', '/obligations/contracts'],
  ['/rent', '/obligations/rent'],
  ['/utilities', '/obligations/utilities'],
  ['/inventory', '/obligations/inventory'],
  ['/warranty', '/obligations/warranty'],
  ['/receivables', '/obligations/receivables'],
  ['/dunning', '/obligations/dunning'],
]

describe('Обязательства', () => {
  it('has the eight tabs of PLAN §2.2 in their order', async () => {
    renderApp({ path: '/obligations/subscriptions' })
    const tabs = await screen.findByTestId('hub-tabs')
    const links = within(tabs).getAllByRole('link')
    expect(links.map((l) => [l.textContent?.replace(/\d+$/, ''), l.getAttribute('href')])).toEqual(
      TABS.map(([name, path]) => [name, path]),
    )
  })

  it.each(OLD)('opens %s at %s, keeping the query', async (from, to) => {
    const { router } = renderApp({ path: `${from}?scope=mine` })
    await waitFor(() => expect(router.state.location.pathname).toBe(to))
    expect(router.state.location.search).toBe('?scope=mine')
    const tab = TABS.find(([, path]) => path === to)?.[0] ?? ''
    await waitFor(() =>
      expect(
        within(screen.getByTestId('hub-tabs')).getByRole('link', { name: new RegExp(`^${tab}`) }),
      ).toHaveAttribute('aria-current', 'page'),
    )
  })
})
