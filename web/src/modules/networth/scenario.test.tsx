import { screen, waitFor, within } from '@testing-library/react'
import { HttpResponse, http } from 'msw'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { components } from '../../api/gen/networth.ts'
import { server, setupMswServer, testMe } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'

// The main scenario of «Капитал», written before the page moves to lifeholder.networth.v1 and the
// global Мои / Общие / Все (stage 5): the net worth with its assets and debts, the accounts and the
// instalment purchase it is made of, the monthly history, and an asset entered by hand. The backend
// is the REST API's MSW handlers and every step reads the screen as a person does, so it holds for
// the old page and the rewritten one alike.

setupMswServer()

type S = components['schemas']

const ME = testMe.id
const PARTNER = '00000000-0000-0000-0000-000000000002'
const zero = {
  cash: '0.00',
  savings: '0.00',
  broker: '0.00',
  assets: '0.00',
  receivables: '0.00',
  liabilities: '0.00',
  assets_total: '0.00',
  net: '0.00',
}
const base = {
  mine: true,
  include_household: false,
  covered: false,
  estimated: false,
  unreliable: false,
  held: true,
}

const overview: S['Overview'] = {
  view: 'mine',
  as_of: '2026-11-21',
  totals: {
    ...zero,
    cash: '1000.00',
    savings: '10000.00',
    liabilities: '300.00',
    assets_total: '11000.00',
    net: '10700.00',
  },
  opt_in: zero,
  partner_opt_in: '0.00',
  members: [],
  household: [
    { user_id: ME, name: 'Anna', me: true },
    { user_id: PARTNER, name: 'Boris', me: false },
  ],
  items: [
    {
      ...base,
      kind: 'bank',
      id: '00000000-0000-4000-8000-00000000a001',
      name: 'Gemeinschaftskonto',
      detail: 'Sparkasse',
      sub_kind: 'checking',
      shared: true,
      value: '2000.00',
      class: 'cash',
      my_pct: '50.00',
      my_value: '1000.00',
      shares: [
        { user_id: ME, pct: '50.00' },
        { user_id: PARTNER, pct: '50.00' },
      ],
    },
    {
      ...base,
      kind: 'bank',
      id: '00000000-0000-4000-8000-00000000a002',
      name: 'Tagesgeld',
      detail: 'Muster Bank',
      sub_kind: 'savings',
      shared: false,
      value: '10000.00',
      class: 'savings',
      my_pct: '100.00',
      my_value: '10000.00',
      shares: [],
    },
    {
      ...base,
      kind: 'liability',
      id: '00000000-0000-4000-8000-00000000a003',
      name: 'Sofa',
      detail: 'Klarna',
      sub_kind: 'installment',
      shared: false,
      value: '-300.00',
      class: 'liabilities',
      my_pct: '100.00',
      my_value: '-300.00',
      shares: [],
      paid: 2,
      behind: 0,
      installments: 3,
      installment: '150.00',
      debt_free_on: '2026-12-01',
      effective_rate: '0.00',
    },
  ],
  history: [
    {
      month: '2026-10-01',
      as_of: '2026-10-31',
      assets: '10500.00',
      liabilities: '450.00',
      net: '10050.00',
      estimated: false,
    },
    {
      month: '2026-11-01',
      as_of: '2026-11-21',
      assets: '11000.00',
      liabilities: '300.00',
      net: '10700.00',
      estimated: false,
    },
  ],
  terms: [],
  suggestions: [],
  exposure: [],
  excluded: 0,
  estimated: false,
  pending: false,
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

describe('Капитал: main scenario', () => {
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(new Date('2026-11-21T09:00:00'))
  })
  afterEach(() => vi.useRealTimers())

  it('shows the net worth, what it is made of and its history, and adds an asset', async () => {
    const created: Record<string, unknown>[] = []
    server.use(
      http.get('*/api/networth', () => HttpResponse.json(overview)),
      http.post('*/api/networth/assets', async ({ request }) => {
        created.push((await request.json()) as Record<string, unknown>)
        return HttpResponse.json({ id: '00000000-0000-4000-8000-00000000a009' }, { status: 201 })
      }),
    )
    const { user } = renderApp({ path: '/plan/networth' })

    // The figures: net worth, assets, debts.
    expect((await screen.findAllByText('Чистый капитал')).length).toBeGreaterThan(0)
    expect(screen.getAllByText(/10\s700,00\s€/).length).toBeGreaterThan(0)
    expect(screen.getAllByText(/11\s000,00\s€/).length).toBeGreaterThan(0)
    expect(screen.getAllByText(/300,00\s€/).length).toBeGreaterThan(0)
    // What it is made of: the shared account (my half), the savings and the instalment purchase.
    expect(screen.getAllByText('Gemeinschaftskonto').length).toBeGreaterThan(0)
    expect(screen.getAllByText('Tagesgeld').length).toBeGreaterThan(0)
    expect(screen.getAllByText('Sofa').length).toBeGreaterThan(0)
    expect(screen.getAllByText(/оплачено 2 из 3/).length).toBeGreaterThan(0)
    // The history by month (the chart's code may load after the page).
    expect(
      (await screen.findAllByRole('img', { name: 'Капитал по месяцам' })).length,
    ).toBeGreaterThan(0)

    // A car entered by hand. The old page shows the form; the new one opens it from a button.
    const open = screen.queryByRole('button', { name: 'Добавить актив' })
    if (open) await user.click(open)
    const value = await screen.findByLabelText(/^Стоимость/)
    const form = value.closest('form') as HTMLElement
    await user.type(within(form).getByLabelText(/^Название/), 'Golf')
    await user.type(value, '8000')
    await user.click(submitOf(form, 'Добавить'))
    await waitFor(() =>
      expect(created.at(-1)).toMatchObject({ kind: 'car', name: 'Golf', value: '8000' }),
    )
  })
})
