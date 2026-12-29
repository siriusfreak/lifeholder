import { screen, waitFor, within } from '@testing-library/react'
import { HttpResponse, http } from 'msw'
import { describe, expect, it } from 'vitest'
import type { components } from '../../api/gen/subscriptions.ts'
import { server, setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'

type Subscription = components['schemas']['Subscription']
type SubscriptionDetail = components['schemas']['SubscriptionDetail']
type Summary = components['schemas']['Summary']

// The main scenario of «Подписки» and «Договоры», written before the pages move to the record
// tracker (stage 4): the list with its amounts and the monthly total, a suggestion confirmed from
// its row, a subscription opened in its drawer (by a click and by an old ?sub= link), and the
// contracts register with the last day to cancel. The backend is the REST API's MSW handlers, so
// the scenario holds for the old pages and for the rewritten ones alike.

setupMswServer()

const ANNA = '00000000-0000-0000-0000-000000000001'
const BORIS = '00000000-0000-0000-0000-000000000002'

function iso(daysFromToday: number): string {
  const d = new Date()
  d.setDate(d.getDate() + daysFromToday)
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
}

function sub(over: Partial<Subscription>): Subscription {
  return {
    id: 's1',
    owner_id: ANNA,
    owner_name: 'Анна',
    is_mine: true,
    editable: true,
    visibility: 'private',
    status: 'active',
    origin: 'bank',
    name: 'Netflix',
    display_name: '',
    merchant: 'Netflix',
    category: 'streaming',
    account_id: 'a1',
    account_name: 'Girokonto ·1234',
    amount: '13.99',
    currency: 'EUR',
    monthly: '13.99',
    cadence: 'monthly',
    variable: false,
    confidence: 0.9,
    next_charge: iso(5),
    last_charge: iso(-25),
    first_charge: '2026-01-05',
    terms: {
      min_term_months: 0,
      notice_value: 0,
      notice_month_end: false,
      renewal_months: 0,
      consumer_rules: true,
    },
    cancel_anytime: false,
    reminder_days: 14,
    calendar_reminder: true,
    notes: '',
    open_events: 0,
    created_at: '2026-11-01T10:00:00Z',
    updated_at: '2026-11-01T10:00:00Z',
    is_contract: false,
    contract: false,
    contract_docs: 0,
    pending_terms: 0,
    ...over,
  }
}

const items: Subscription[] = [
  sub({}),
  sub({
    id: 's2',
    name: 'Muster Musik',
    merchant: 'Muster Musik',
    status: 'suggested',
    visibility: 'household',
    amount: '10.99',
    monthly: '10.99',
    confidence: 0.71,
  }),
  sub({
    id: 's3',
    name: 'Muster Telekom',
    merchant: 'Muster Telekom GmbH',
    category: 'telecom',
    owner_id: BORIS,
    owner_name: 'Борис',
    is_mine: false,
    visibility: 'household',
    amount: '39.99',
    monthly: '39.99',
    cancel_by: iso(10),
    term_end: iso(100),
    is_contract: true,
    contract_number: 'V-123',
  }),
]

const summary: Summary = {
  monthly: '64.97',
  yearly: '779.64',
  shared_monthly: '50.98',
  active: 2,
  suggested: 1,
  open_events: 0,
  by_person: [
    { owner_id: ANNA, name: 'Анна', is_mine: true, monthly: '24.98', count: 2 },
    { owner_id: BORIS, name: 'Борис', is_mine: false, monthly: '39.99', count: 1 },
  ],
  upcoming: [
    {
      subscription_id: 's1',
      name: 'Netflix',
      kind: 'charge',
      date: iso(5),
      amount: '13.99',
      currency: 'EUR',
      is_mine: true,
    },
  ],
  deadlines: [
    {
      subscription_id: 's3',
      name: 'Muster Telekom',
      kind: 'cancel_by',
      date: iso(10),
      amount: '39.99',
      currency: 'EUR',
      is_mine: false,
    },
  ],
}

function detail(s: Subscription): SubscriptionDetail {
  return {
    subscription: s,
    charges: [
      {
        id: 'c1',
        source: 'bank',
        charged_on: '2026-09-05',
        amount: s.amount,
        visibility: 'private',
      },
      {
        id: 'c2',
        source: 'bank',
        charged_on: '2026-10-05',
        amount: s.amount,
        visibility: 'private',
      },
    ],
    events: [],
    signals: [],
    documents: [],
    terms_suggestions: [],
  }
}

function useBackend() {
  const patches: { id: string; body: unknown }[] = []
  server.use(
    http.get('*/api/subscriptions', () => HttpResponse.json({ items })),
    http.get('*/api/subscriptions/summary', () => HttpResponse.json(summary)),
    http.get('*/api/subscriptions/contracts', () =>
      HttpResponse.json({
        items: items.filter((s) => s.is_contract),
        monthly: '39.99',
        yearly: '479.88',
        due_soon: 1,
      }),
    ),
    http.get('*/api/subscriptions/:id', ({ params }) => {
      const s = items.find((x) => x.id === params.id)
      return s
        ? HttpResponse.json(detail(s))
        : HttpResponse.json({ code: 'not_found', title: 'Not Found', status: 404 }, { status: 404 })
    }),
    http.patch('*/api/subscriptions/:id', async ({ request, params }) => {
      patches.push({ id: String(params.id), body: await request.json() })
      return HttpResponse.json({
        ...(items.find((x) => x.id === params.id) ?? sub({})),
        status: 'active',
      })
    }),
  )
  return patches
}

const row = (name: string) => {
  const found = screen.getAllByTestId('subs-row').find((r) => r.textContent?.includes(name))
  if (!found) throw new Error(`no row ${name}`)
  return found
}

describe('Подписки: main scenario', () => {
  it('lists the subscriptions, confirms a suggestion and opens one in its drawer', async () => {
    const patches = useBackend()
    const { user } = renderApp({ path: '/obligations/subscriptions' })
    await screen.findAllByTestId('subs-row', {}, { timeout: 5000 })
    for (const name of ['Netflix', 'Muster Musik', 'Muster Telekom'])
      expect(row(name)).toBeVisible()
    expect(row('Netflix')).toHaveTextContent('13,99')
    expect(row('Muster Telekom')).toHaveTextContent('39,99')
    // The monthly total is on the page.
    expect(screen.getAllByText(/64,97/).length).toBeGreaterThan(0)

    await user.click(within(row('Muster Musik')).getByRole('button', { name: 'Подтвердить' }))
    await waitFor(() => expect(patches).toContainEqual({ id: 's2', body: { status: 'active' } }))

    await user.click(within(row('Netflix')).getByRole('button', { name: /Netflix/ }))
    const drawer = await screen.findByTestId('subs-drawer')
    expect(await within(drawer).findByRole('heading', { level: 2, name: /Netflix/ })).toBeVisible()
    expect(drawer).toHaveTextContent('13,99')
  })

  it('opens a subscription from an old ?sub= link', async () => {
    useBackend()
    renderApp({ path: '/subscriptions?sub=s3' })
    const drawer = await screen.findByTestId('subs-drawer', {}, { timeout: 5000 })
    expect(
      await within(drawer).findByRole('heading', { level: 2, name: /Muster Telekom/ }),
    ).toBeVisible()
  })
})

describe('Договоры: main scenario', () => {
  it('lists the contracts with the last day to cancel and opens one', async () => {
    useBackend()
    const { user } = renderApp({ path: '/subscriptions/contracts' })
    const rows = await screen.findAllByTestId('contracts-row', {}, { timeout: 5000 })
    expect(rows).toHaveLength(1)
    const first = rows[0] as HTMLElement
    expect(first).toHaveTextContent('Muster Telekom')
    expect(first).toHaveTextContent('№ V-123')
    expect(first).toHaveTextContent('расторгнуть до')
    await user.click(within(first).getByRole('button', { name: /Muster Telekom/ }))
    const drawer = await screen.findByTestId('subs-drawer')
    expect(
      await within(drawer).findByRole('heading', { level: 2, name: /Muster Telekom/ }),
    ).toBeVisible()
  })
})
