import { screen, waitFor, within } from '@testing-library/react'
import { HttpResponse, http } from 'msw'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { components } from '../../api/gen/budget.ts'
import type { components as Finance } from '../../api/gen/finance.ts'
import { server, setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'

// The main scenario of «Бюджет», written before the page moves to lifeholder.budget.v1 and the
// mockup (stage 5): the period with its envelopes (one over its limit), the allowance and a pot,
// a limit changed, an envelope added and the previous period opened. The backend is the REST
// API's MSW handlers and every step reads the screen as a person does (texts, labels, buttons), so
// it holds for the old page and the rewritten one alike.

setupMswServer()

type S = components['schemas']

const E1 = '00000000-0000-4000-8000-0000000000e1'
const E2 = '00000000-0000-4000-8000-0000000000e2'

const categories: Finance['schemas']['Category'][] = [
  {
    key: 'groceries',
    kind: 'expense',
    name_de: 'Lebensmittel',
    name_ru: 'Продукты',
    name_en: 'Groceries',
  },
  {
    key: 'dining',
    kind: 'expense',
    name_de: 'Essen gehen',
    name_ru: 'Кафе и рестораны',
    name_en: 'Eating out',
  },
  { key: 'income', kind: 'income', name_de: 'Einkommen', name_ru: 'Доходы', name_en: 'Income' },
]

const overview: S['Overview'] = {
  settings: { period_mode: 'month', anchor_day: 1, saved: true },
  period: {
    start: '2026-11-01',
    end: '2026-12-01',
    last_day: '2026-11-30',
    days: 30,
    days_left: 10,
    prev_date: '2026-10-31',
    next_date: '2026-12-01',
  },
  today: '2026-11-21',
  envelopes: [
    {
      id: E1,
      category_key: 'groceries',
      amount: '450.00',
      rollover: false,
      source: 'shared',
      is_shared: true,
      is_mine: true,
      carry: '0.00',
      limit: '450.00',
      spent: '380.00',
      remaining: '70.00',
      percent: 84,
      level: 'warn',
    },
    {
      id: E2,
      category_key: 'dining',
      amount: '100.00',
      rollover: false,
      source: 'shared',
      is_shared: true,
      is_mine: true,
      carry: '0.00',
      limit: '100.00',
      spent: '123.00',
      remaining: '-23.00',
      percent: 123,
      level: 'over',
    },
  ],
  pots: [
    {
      id: '00000000-0000-4000-8000-0000000000f1',
      name: 'Urlaub',
      target: '2000.00',
      is_shared: true,
      is_mine: true,
      archived: false,
      saved_known: true,
      saved: '600.00',
      progress: 30,
      monthly_need: '0.00',
      done: false,
      moves: [],
    },
  ],
  allowance: {
    amount: '200.00',
    account_ids: [],
    share_total: false,
    spent: '75.50',
    remaining: '124.50',
    percent: 37,
    level: 'ok',
  },
  accounts: [],
  totals: { budgeted: '550.00', spent: '503.00', monthly_need: '0.00' },
}

// The button that sends a form: inside it (the old page) or tied to it by form= (a FormDrawer's
// footer), named as the person reads it.
function submitOf(form: HTMLElement, name: string): HTMLElement {
  const inside = within(form).queryByRole('button', { name })
  if (inside) return inside
  const tied = screen
    .getAllByRole('button', { name })
    .find((b) => b.getAttribute('form') === form.id)
  if (!tied) throw new Error(`no «${name}» button for the form`)
  return tied
}

describe('Бюджет: main scenario', () => {
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(new Date('2026-11-21T09:00:00'))
  })
  afterEach(() => vi.useRealTimers())

  it('shows the envelopes, changes a limit, adds an envelope and opens the previous period', async () => {
    const asked: string[] = []
    const updated: Record<string, unknown>[] = []
    const created: Record<string, unknown>[] = []
    server.use(
      http.get('*/api/budget/overview', ({ request }) => {
        asked.push(new URL(request.url).searchParams.get('date') ?? '')
        return HttpResponse.json(overview)
      }),
      http.get('*/api/finance/categories', () => HttpResponse.json(categories)),
      http.put('*/api/budget/envelopes/:id', async ({ request, params }) => {
        updated.push({ id: params.id, ...((await request.json()) as object) })
        return HttpResponse.json(overview.envelopes[0])
      }),
      http.post('*/api/budget/envelopes', async ({ request }) => {
        created.push((await request.json()) as Record<string, unknown>)
        return HttpResponse.json(overview.envelopes[0], { status: 201 })
      }),
    )
    const { user } = renderApp({ path: '/plan/budget' })

    // The envelopes: what each has spent and what is left, the overspent one too.
    expect((await screen.findAllByText(/Продукты/)).length).toBeGreaterThan(0)
    expect(screen.getAllByText(/380,00/).length).toBeGreaterThan(0)
    expect(screen.getAllByText(/70,00/).length).toBeGreaterThan(0)
    expect(screen.getAllByText(/Кафе и рестораны/).length).toBeGreaterThan(0)
    expect(screen.getAllByText(/23,00/).length).toBeGreaterThan(0)
    // The allowance and the pot.
    expect(screen.getAllByText(/75,50\s€ из 200,00\s€/).length).toBeGreaterThan(0)
    expect(screen.getAllByText(/Urlaub/).length).toBeGreaterThan(0)
    expect(screen.getAllByText(/600,00\s€ из 2\s000,00\s€/).length).toBeGreaterThan(0)

    // The limit of the first envelope (Продукты) goes up to 500 €.
    await user.click(screen.getAllByRole('button', { name: /^Изменить/ })[0] as HTMLElement)
    const limit = await screen.findByDisplayValue(/^450[.,]00$/)
    await user.clear(limit)
    await user.type(limit, '500')
    const form = limit.closest('form') as HTMLElement
    await user.click(submitOf(form, 'Сохранить'))
    await waitFor(() => expect(updated.at(-1)).toMatchObject({ id: E1, amount: '500' }))

    // A new shared envelope for the first expense category.
    await waitFor(() => expect(form).not.toBeInTheDocument())
    await user.click(screen.getByText('Новый конверт'))
    const amount = await screen.findByLabelText(/^Лимит на период/)
    await user.type(amount, '250')
    await user.click(submitOf(amount.closest('form') as HTMLElement, 'Добавить'))
    await waitFor(() =>
      expect(created.at(-1)).toMatchObject({
        category_key: 'groceries',
        amount: '250',
        is_shared: true,
      }),
    )

    // The previous period: a day of October.
    await user.click(screen.getByRole('button', { name: 'Предыдущий период' }))
    await waitFor(() => expect(asked.some((d) => d.startsWith('2026-10'))).toBe(true))
  })
})
