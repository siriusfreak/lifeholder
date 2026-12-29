import { screen, waitFor, within } from '@testing-library/react'
import { HttpResponse, http } from 'msw'
import { describe, expect, it } from 'vitest'
import { server, setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { hubTab } from '../../test/shell.ts'
import type { ContractList, Letter, Subscription, SubscriptionDetail } from './testTypes.ts'

setupMswServer()

const ME = '00000000-0000-0000-0000-000000000001'

function iso(daysFromToday: number): string {
  const d = new Date()
  d.setDate(d.getDate() + daysFromToday)
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
}

function contract(over: Partial<Subscription>): Subscription {
  return {
    id: 'c1',
    owner_id: ME,
    owner_name: 'Вера',
    is_mine: true,
    editable: true,
    visibility: 'household',
    status: 'active',
    origin: 'bank',
    name: 'Vattenfall Strom',
    display_name: 'Vattenfall Strom',
    merchant: 'Vattenfall Europe Sales GmbH',
    category: 'utilities',
    amount: '89.00',
    currency: 'EUR',
    monthly: '89.00',
    cadence: 'monthly',
    variable: false,
    confidence: 0.95,
    terms: {
      contract_start: '2025-01-01',
      min_term_months: 12,
      notice_value: 1,
      notice_unit: 'months',
      notice_month_end: false,
      renewal_months: 0,
      consumer_rules: true,
      source: 'document',
    },
    cancel_by: iso(20),
    term_end: iso(50),
    cancel_anytime: false,
    reminder_days: 14,
    calendar_reminder: true,
    notes: '',
    open_events: 0,
    created_at: '2026-11-01T10:00:00Z',
    updated_at: '2026-11-01T10:00:00Z',
    is_contract: true,
    contract: false,
    contract_number: 'V-123',
    contract_docs: 1,
    pending_terms: 0,
    ...over,
  }
}

// Without a deadline or a contract number.
function bare(s: Subscription): Subscription {
  const { cancel_by: _c, term_end: _t, contract_number: _n, ...rest } = s
  return rest
}

const items: Subscription[] = [
  contract({}),
  bare(
    contract({
      id: 'c2',
      name: 'HUK-COBURG Haftpflicht',
      display_name: 'HUK-COBURG Haftpflicht',
      category: 'insurance',
      amount: '60.00',
      monthly: '5.00',
      cadence: 'yearly',
      terms: {
        min_term_months: 0,
        notice_value: 0,
        notice_month_end: false,
        renewal_months: 0,
        consumer_rules: false,
      },
      pending_terms: 1,
    }),
  ),
  contract({
    id: 'c3',
    name: 'John Reed',
    display_name: 'John Reed',
    category: 'fitness',
    cancellation: { sent_on: iso(-3), via: 'letter', effective: iso(27) },
  }),
]

function detail(s: Subscription): SubscriptionDetail {
  return {
    subscription: s,
    charges: [],
    events: [],
    signals: [],
    documents: [
      {
        document_id: 'd1',
        title: 'Versicherungsschein',
        role: 'contract',
        visibility: 'household',
        is_mine: true,
        manual: false,
      },
    ],
    terms_suggestions:
      s.id === 'c2'
        ? [
            {
              id: 'g1',
              document_id: 'd1',
              document_title: 'Versicherungsschein',
              status: 'pending',
              terms: {
                contract_start: '2024-03-01',
                min_term_months: 12,
                notice_value: 3,
                notice_unit: 'months',
                notice_month_end: false,
                renewal_months: 12,
                consumer_rules: false,
              },
              cancel_anytime: false,
              deadline: { cancel_by: '2026-11-30', term_end: '2027-02-28', any_time: false },
              quote: 'Kündigungsfrist drei Monate',
              contract_number: 'HUK-42',
              customer_number: '',
              provider_name: 'HUK-COBURG',
              provider_address: 'HUK-COBURG\n96444 Coburg',
              is_mine: true,
              visibility: 'household',
            },
          ]
        : [],
  }
}

const letter: Letter = {
  sender: 'Вера Muster\nMusterstr. 1\n10115 Berlin',
  recipient: 'Vattenfall Europe Sales GmbH\n12345 Hamburg',
  place_date: 'Berlin, 20.11.2026',
  subject: 'Kündigung Vattenfall Strom\nVertragsnummer: V-123',
  body: 'Sehr geehrte Damen und Herren,\n\nhiermit kündige ich den oben genannten Vertrag fristgerecht zum 31.01.2027.',
  end: '2027-01-31',
  law: ['§ 309 Nr. 9 BGB'],
}

interface Seen {
  lists: URLSearchParams[]
  writes: { method: string; url: string; body: unknown }[]
}

function useBackend(): Seen {
  const seen: Seen = { lists: [], writes: [] }
  const record = async (request: Request) => {
    const body = request.headers.get('content-type') ? await request.json() : null
    seen.writes.push({ method: request.method, url: new URL(request.url).pathname, body })
  }
  server.use(
    http.get('*/api/subscriptions/contracts', ({ request }) => {
      const q = new URL(request.url).searchParams
      seen.lists.push(q)
      const cat = q.get('category')
      const list: ContractList = {
        items: cat ? items.filter((s) => s.category === cat) : items,
        monthly: '99.00',
        yearly: '1188.00',
        due_soon: 1,
      }
      return HttpResponse.json(list)
    }),
    http.get('*/api/subscriptions/:id', ({ params }) =>
      HttpResponse.json(detail(items.find((s) => s.id === params.id) ?? contract({}))),
    ),
    http.post('*/api/subscriptions/terms-suggestions/:id/accept', async ({ request }) => {
      await record(request)
      return HttpResponse.json(contract({ id: 'c2' }))
    }),
    http.post('*/api/subscriptions/:id/cancellation/letter', async ({ request }) => {
      await record(request)
      return HttpResponse.json(letter)
    }),
    http.post('*/api/subscriptions/:id/cancellation', async ({ request }) => {
      await record(request)
      return HttpResponse.json(contract({ cancellation: { sent_on: iso(0), via: 'letter' } }))
    }),
  )
  return seen
}

describe('Contracts page', () => {
  it('lists contracts with the next cancellation date and filters by type', async () => {
    const seen = useBackend()
    const { user, router } = renderApp({ path: '/subscriptions/contracts' })
    // The first render loads the lazy route.
    const rows = await screen.findAllByTestId('contracts-row', {}, { timeout: 5000 })
    expect(rows).toHaveLength(3)
    const row = (id: string) => rows.find((r) => r.dataset.id === id) as HTMLElement
    expect(screen.getByTestId('contracts-kpi-due')).toHaveTextContent('1')
    expect(within(row('c1')).getByTestId('contracts-end')).toHaveTextContent('расторгнуть до')
    expect(row('c1')).toHaveTextContent('№ V-123')
    // Terms waiting for review: the end column says so, without a second chip saying it again.
    expect(within(row('c2')).getByTestId('contracts-end')).toHaveTextContent(
      'условия из договора ждут проверки',
    )
    expect(within(row('c2')).queryByTestId('contracts-pending')).toBeNull()
    expect(within(row('c3')).getByTestId('contracts-end')).toHaveTextContent('Kündigung отправлена')
    // The register is grouped by the month its contracts can end; one without a date comes last.
    expect(rows.at(-1)).toBe(row('c2'))
    // The last days to cancel and the terms to review need action.
    const actions = screen.getByTestId('contracts-actions')
    expect(actions).toHaveTextContent('HUK-COBURG Haftpflicht: условия из договора ждут проверки')
    expect(hubTab('Договоры')).toHaveAttribute('aria-current', 'page')
    await user.click(screen.getByRole('button', { name: /Тип/ }))
    await user.click(await screen.findByRole('option', { name: 'Страховки' }))
    await waitFor(() => expect(router.state.location.search).toContain('category=insurance'))
    await waitFor(() => expect(seen.lists.at(-1)?.get('category')).toBe('insurance'))
    await waitFor(() => expect(screen.getAllByTestId('contracts-row')).toHaveLength(1))
  })

  it('accepts terms read from a linked contract', async () => {
    const seen = useBackend()
    const { user } = renderApp({ path: '/subscriptions/contracts?sub=c2' })
    const card = await screen.findByTestId('subs-terms-suggestion')
    expect(card).toHaveTextContent('Из документа «Versicherungsschein»')
    expect(card).toHaveTextContent('мин. срок 12 мес.')
    expect(card).toHaveTextContent('Coburg')
    expect(screen.getByTestId('subs-docs')).toHaveTextContent('привязан автоматически')
    await user.click(within(card).getByTestId('subs-suggestion-accept'))
    await waitFor(() =>
      expect(seen.writes).toContainEqual({
        method: 'POST',
        url: '/api/subscriptions/terms-suggestions/g1/accept',
        body: null,
      }),
    )
  })

  it('asks before a private suggestion goes onto a shared contract', async () => {
    useBackend()
    const accepted: string[] = []
    server.use(
      http.get('*/api/subscriptions/:id', ({ params }) => {
        if (params.id === 'contracts') return undefined
        const d = detail(items.find((s) => s.id === params.id) ?? contract({}))
        d.terms_suggestions = d.terms_suggestions.map((g) => ({ ...g, visibility: 'private' }))
        return HttpResponse.json(d)
      }),
      http.post('*/api/subscriptions/terms-suggestions/:id/accept', ({ request }) => {
        accepted.push(new URL(request.url).search)
        return HttpResponse.json(contract({ id: 'c2' }))
      }),
    )
    const { user } = renderApp({ path: '/subscriptions/contracts?sub=c2' })
    const card = await screen.findByTestId('subs-terms-suggestion', {}, { timeout: 5000 })
    expect(card).toHaveTextContent('видно только вам')
    await user.click(within(card).getByTestId('subs-suggestion-accept'))
    // The first click only warns: nothing is sent yet.
    expect(await screen.findByTestId('subs-suggestion-share-warning')).toHaveTextContent(
      'увидит и второй участник',
    )
    expect(accepted).toHaveLength(0)
    await user.click(screen.getByTestId('subs-suggestion-accept'))
    await waitFor(() => expect(accepted).toEqual(['?share=true']))
  })

  it('writes the Kündigung letter in German and records the sending', async () => {
    const seen = useBackend()
    const { user } = renderApp({ path: '/subscriptions/contracts?sub=c1' })
    expect(await screen.findByTestId('subs-312k')).toHaveTextContent('Verträge hier kündigen')
    await user.click(screen.getByTestId('subs-letter-open'))
    const sheet = await screen.findByTestId('subs-letter-sheet')
    expect(sheet).toHaveTextContent('hiermit kündige ich')
    expect(sheet).toHaveAttribute('lang', 'de')
    const form = screen.getByRole('dialog', { name: /Письмо о расторжении|Kündigung/ })
    await user.type(within(form).getByLabelText(/^Ваше имя/), 'Вера Muster')
    await user.click(within(form).getByRole('button', { name: /Причина/ }))
    await user.click(await screen.findByRole('option', { name: /^Повышение цены/ }))
    await user.click(within(form).getByRole('button', { name: /^Обновить письмо/ }))
    await waitFor(() =>
      expect(
        seen.writes.filter((w) => w.url.endsWith('/cancellation/letter')).at(-1)?.body,
      ).toMatchObject({
        sender_name: 'Вера Muster',
        reason: 'price_increase',
        place: 'Berlin',
      }),
    )
    await user.click(screen.getByTestId('subs-letter-sent'))
    await waitFor(() =>
      expect(seen.writes).toContainEqual({
        method: 'POST',
        url: '/api/subscriptions/c1/cancellation',
        // The end the server's letter names (for a price increase or a move, not the raw date).
        body: { sent_on: iso(0), via: 'letter', effective: '2027-01-31' },
      }),
    )
  })
})
