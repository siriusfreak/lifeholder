import { screen, waitFor, within } from '@testing-library/react'
import { HttpResponse, http } from 'msw'
import { describe, expect, it } from 'vitest'
import { server, setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { financeServer } from './financeTestServer.ts'

setupMswServer()

// Деньги has five tabs (PLAN §3 Этап 3): Транзакции · Чеки и счета · На проверке · Счета · Анализ.
// The other places money had — its nine old tabs, the ?view= sections, the old ?tx= and ?month=
// parameters, the pages that became sections — keep working: each lands on its page today.
const OLD: readonly (readonly [from: string, to: string])[] = [
  ['/money?tx=t1', '/money?open=transaction%3At1'],
  ['/money?month=2026-10', '/money?period=2026-10'],
  ['/money?month=2026-10&tx=t1', '/money?period=2026-10&open=transaction%3At1'],
  ['/money?view=transactions', '/money'],
  ['/money?view=receipts', '/money/receipts'],
  ['/money?view=review', '/money/review'],
  ['/money?view=categories', '/money/review?kind=groups'],
  ['/money?view=stories', '/money/review?kind=stories&stories=all'],
  ['/money?view=accounts', '/money/accounts'],
  ['/money?view=rules', '/money?configure=rules'],
  ['/money?view=views', '/money/views'],
  ['/money?view=forecast', '/plan/forecast'],
  ['/money?view=overview', '/money/analysis'],
  ['/money?view=v42', '/money/views?view=v42'],
  ['/money/forecast', '/plan/forecast'],
  ['/review', '/money/analysis'],
  ['/fees', '/money/analysis/fees'],
  ['/prices', '/money/analysis/prices'],
  ['/cash', '/money/accounts'],
  ['/cash?new=1', '/money/accounts?add=cash'],
  // The tabs that stay: their addresses do not change.
  ['/money/receipts', '/money/receipts'],
  ['/money/review', '/money/review'],
  // The category check and the stories are kinds of the one queue.
  ['/money/categories', '/money/review?kind=groups'],
  ['/money/stories', '/money/review?kind=stories&stories=all'],
  ['/money/stories?scope=all', '/money/review?scope=all&kind=stories&stories=all'],
  ['/money/accounts', '/money/accounts'],
  // The rules are a part of «⚙ Настроить», a drawer over Транзакции.
  ['/money/rules', '/money?configure=rules'],
  ['/money/views', '/money/views'],
]

describe('Деньги: old addresses', () => {
  it.each(OLD)('%s lands on %s', async (from, to) => {
    const { transport } = financeServer()
    const { router } = renderApp({ path: from, transport })
    await waitFor(() =>
      expect(router.state.location.pathname + router.state.location.search).toBe(to),
    )
  })

  it('has five tabs, and «⚙ Настроить» opens the drawer of rules, views and the review', async () => {
    const prefs: unknown[] = []
    server.use(
      http.get('*/api/reports/prefs', () => HttpResponse.json({ monthly_task: false })),
      http.put('*/api/reports/prefs', async ({ request }) => {
        prefs.push(await request.json())
        return HttpResponse.json({ monthly_task: true })
      }),
    )
    const { transport } = financeServer({
      summary: { review: 3 },
      views: [
        {
          id: '11111111-1111-1111-1111-111111111111',
          module: 'bookings',
          name: 'Amazon > 50 €',
          filter: {},
          pinned: true,
          is_mine: true,
          visibility: 'private',
          created_at: '2026-11-01T00:00:00Z',
        },
      ],
    })
    const { user, router } = renderApp({ path: '/money/analysis?scope=all', transport })
    const bar = await screen.findByRole('navigation', { name: /^Разделы: / })
    await waitFor(() =>
      expect(
        within(bar)
          .getAllByRole('link')
          .filter((a) => a.dataset.testid !== 'hub-configure')
          .map((a) => a.textContent?.replace(/\d+$/, '')),
      ).toEqual(['Транзакции', 'Чеки и счета', 'На проверке', 'Счета', 'Анализ']),
    )
    await user.click(screen.getByTestId('hub-configure'))
    // Over the page it was opened on.
    await waitFor(() =>
      expect(router.state.location.pathname + router.state.location.search).toBe(
        '/money/analysis?scope=all&configure=rules',
      ),
    )
    const drawer = await screen.findByTestId('money-configure')
    const tabs = within(drawer).getByRole('tablist', { name: 'Что настроить' })
    expect(
      within(tabs)
        .getAllByRole('tab')
        .map((x) => x.textContent),
    ).toEqual(['Правила', 'Виды', 'Без автокатегорий', 'Обзор месяца'])
    expect(await within(drawer).findByTestId('rule-new')).toBeInTheDocument()

    await user.click(within(tabs).getByRole('tab', { name: 'Виды' }))
    expect(await within(drawer).findByTestId('configure-view')).toHaveTextContent('★ Amazon > 50 €')
    expect(within(drawer).getByRole('link', { name: 'Открыть' })).toHaveAttribute(
      'href',
      '/money/views?view=11111111-1111-1111-1111-111111111111',
    )

    await user.click(within(tabs).getByRole('tab', { name: 'Обзор месяца' }))
    await user.click(await within(drawer).findByTestId('configure-monthly-task'))
    await waitFor(() => expect(prefs).toEqual([{ monthly_task: true }]))

    await user.keyboard('{Escape}')
    await waitFor(() => expect(router.state.location.search).toBe('?scope=all'))
  })
})
