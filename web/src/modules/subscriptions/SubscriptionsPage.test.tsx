import { screen, waitFor, within } from '@testing-library/react'
import type { UserEvent } from '@testing-library/user-event'
import { HttpResponse, http } from 'msw'
import { describe, expect, it } from 'vitest'
import { enumName } from '../../api/restShape.ts'
import { HistoryService, TableSchema } from '../../gen/lifeholder/history/v1/history_pb.ts'
import { Cadence, type Charge } from '../../gen/lifeholder/subscriptions/v1/subscriptions_pb.ts'
import { server, setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { switchLanguage } from '../../test/shell.ts'
import { createTestTransport } from '../../test/transport.ts'
import { daysUntil, displayName, monthly, priceHistory, withoutPrice } from './queries.ts'
import type { Signal, Subscription, SubscriptionDetail, Summary } from './testTypes.ts'

setupMswServer()

const ME = '00000000-0000-0000-0000-000000000001'
const SPOUSE = '00000000-0000-0000-0000-000000000002'

function iso(daysFromToday: number): string {
  const d = new Date()
  d.setDate(d.getDate() + daysFromToday)
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
}

function sub(over: Partial<Subscription>): Subscription {
  return {
    id: 's1',
    owner_id: ME,
    owner_name: 'Вера',
    is_mine: true,
    editable: true,
    visibility: 'private',
    status: 'active',
    origin: 'bank',
    name: 'Netflix',
    display_name: '',
    merchant: 'Netflix',
    category: 'streaming',
    account_id: 'acc1',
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
    name: 'PayPal',
    via_merchant: 'Spotify',
    status: 'suggested',
    visibility: 'household',
    amount: '10.99',
    monthly: '10.99',
    account_name: 'Gemeinschaftskonto ·5678',
    account_id: 'acc2',
    confidence: 0.71,
  }),
  sub({
    id: 's3',
    name: 'Vodafone GmbH',
    category: 'telecom',
    owner_id: SPOUSE,
    owner_name: 'Олег',
    is_mine: false,
    visibility: 'household',
    amount: '39.99',
    monthly: '39.99',
    cancel_by: iso(10),
    term_end: iso(100),
    open_events: 1,
    tax_hint: { kind: 'werbungskosten', share: '0.20' },
    account_id: 'acc2',
    account_name: 'Gemeinschaftskonto ·5678',
  }),
]

const summary: Summary = {
  monthly: '64.97',
  yearly: '779.64',
  shared_monthly: '50.98',
  active: 2,
  suggested: 1,
  open_events: 1,
  by_person: [
    { owner_id: ME, name: 'Вера', is_mine: true, monthly: '24.98', count: 2 },
    { owner_id: SPOUSE, name: 'Олег', is_mine: false, monthly: '39.99', count: 1 },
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
      name: 'Vodafone GmbH',
      kind: 'cancel_by',
      date: iso(10),
      amount: '39.99',
      currency: 'EUR',
      is_mine: false,
    },
  ],
}

const signals: Signal[] = [
  {
    id: 'g1',
    kind: 'trial_end',
    source: 'email',
    email_id: 'e1',
    sender: 'Disney+',
    subject: 'Dein Probemonat endet',
    received_on: iso(-1),
    amount: '9.99',
    effective_on: iso(6),
    is_mine: true,
  },
]

function detail(s: Subscription): SubscriptionDetail {
  return {
    subscription: s,
    charges: [
      {
        id: 'c1',
        source: 'bank',
        charged_on: '2026-08-05',
        amount: '12.99',
        visibility: 'private',
      },
      {
        id: 'c2',
        source: 'bank',
        charged_on: '2026-09-05',
        amount: '12.99',
        visibility: 'private',
      },
      {
        id: 'c3',
        source: 'bank',
        charged_on: '2026-10-05',
        amount: '13.99',
        visibility: 'private',
      },
    ],
    events: [
      {
        id: 'ev1',
        kind: 'price_changed',
        on: '2026-10-05',
        old_amount: '12.99',
        new_amount: '13.99',
        source: 'bank',
        status: 'open',
        is_mine: true,
      },
    ],
    signals: [
      {
        id: 'g2',
        kind: 'price_change',
        source: 'email',
        email_id: 'e2',
        sender: 'Netflix',
        subject: 'Preisanpassung',
        received_on: '2026-09-01',
        is_mine: true,
      },
    ],
    documents: [
      {
        document_id: 'd1',
        title: 'Vertrag Netflix',
        role: 'contract',
        visibility: 'private',
        is_mine: true,
        manual: true,
      },
    ],
    terms_suggestions: [],
  }
}

interface Seen {
  lists: URLSearchParams[]
  details: string[]
  writes: { method: string; url: string; body: unknown }[]
}

function useBackend(): Seen {
  const seen: Seen = { lists: [], details: [], writes: [] }
  const record = async (request: Request) => {
    const body = request.headers.get('content-type') ? await request.json() : null
    seen.writes.push({ method: request.method, url: new URL(request.url).pathname, body })
  }
  server.use(
    http.get('*/api/subscriptions', ({ request }) => {
      const q = new URL(request.url).searchParams
      seen.lists.push(q)
      const status = q.get('status')
      return HttpResponse.json({ items: status ? items.filter((s) => s.status === status) : items })
    }),
    http.get('*/api/subscriptions/summary', () => HttpResponse.json(summary)),
    http.get('*/api/subscriptions/pools', () => HttpResponse.json({ items: [], totals: [] })),
    http.get('*/api/subscriptions/signals', () => HttpResponse.json({ items: signals })),
    http.get('*/api/subscriptions/:id', ({ params }) => {
      seen.details.push(String(params.id))
      return HttpResponse.json(detail(items.find((s) => s.id === params.id) ?? sub({})))
    }),
    http.patch('*/api/subscriptions/signals/:id', async ({ request }) => {
      await record(request)
      return new HttpResponse(null, { status: 204 })
    }),
    http.patch('*/api/subscriptions/:id', async ({ request, params }) => {
      await record(request)
      return HttpResponse.json(items.find((s) => s.id === params.id) ?? sub({}))
    }),
    http.put('*/api/subscriptions/:id/terms', async ({ request }) => {
      await record(request)
      return HttpResponse.json(sub({ cancel_by: '2027-10-14', term_end: '2028-01-14' }))
    }),
    http.post('*/api/subscriptions/:id/terms/extract', async ({ request }) => {
      await record(request)
      return HttpResponse.json({
        terms: {
          contract_start: '2025-02-01',
          min_term_months: 24,
          notice_value: 1,
          notice_unit: 'months',
          notice_month_end: false,
          renewal_months: 0,
          consumer_rules: true,
          source: 'document',
        },
        cancel_anytime: false,
        quote: 'Mindestlaufzeit 24 Monate',
        provider: 'anthropic',
        model: 'claude',
      })
    }),
    http.post('*/api/subscriptions', async ({ request }) => {
      await record(request)
      return HttpResponse.json(sub({ id: 's9', name: 'Disney+' }), { status: 201 })
    }),
    http.post('*/api/subscriptions/detect', async ({ request }) => {
      await record(request)
      return new HttpResponse(null, { status: 202 })
    }),
  )
  return seen
}

// A kit Select: its button (named by its label), then the option.
async function pick(user: UserEvent, label: RegExp, option: string | RegExp) {
  await user.click(screen.getByRole('button', { name: label }))
  await user.click(await screen.findByRole('option', { name: option }))
}

const rowOf = (name: string) => {
  const found = screen.getAllByTestId('subs-row').find((r) => r.textContent?.includes(name))
  if (!found) throw new Error(`no row ${name}`)
  return found
}

describe('Subscriptions page', () => {
  it('shows the agent’s subscription plans with what each does and the new name in full', async () => {
    useBackend()
    const { createTestTransport } = await import('../../test/transport.ts')
    const { ActionsService, RiskClass } = await import('../../components/decisions/queries.ts')
    const transport = createTestTransport((router) =>
      router.service(ActionsService, {
        listDecisions: (req) => {
          expect(req.kinds).toEqual(['subscriptions.change'])
          return {
            items: [
              {
                id: 'p1',
                kind: 'subscriptions.change',
                riskClass: RiskClass.C1,
                params: {
                  items: [
                    { id: 's2', op: 'confirm' },
                    { id: 's3', op: 'ignore' },
                    // The agent's text, maybe from a statement line: plain text, never a link.
                    { id: 's1', op: 'rename', name: 'Netflix https://pay.example' },
                  ],
                },
                diff: [
                  {
                    entity: 'subscription',
                    id: 's2',
                    field: 'status',
                    before: 'suggested',
                    after: 'active',
                  },
                  {
                    entity: 'subscription',
                    id: 's1',
                    field: 'name',
                    before: 'Netflix',
                    after: 'Netflix https://pay.example',
                    freeText: true,
                  },
                ],
                diffRecords: 3,
              },
            ],
          }
        },
      }),
    )
    renderApp({ path: '/subscriptions', transport })
    const plans = await screen.findByTestId('subs-proposals', {}, { timeout: 5000 })
    const lead = await within(plans).findByTestId('subs-change-lead')
    expect(lead).toHaveTextContent('Подтвердить подписку · 1')
    expect(lead).toHaveTextContent('Не подписка · 1')
    expect(lead).toHaveTextContent('Переименовать в «Netflix https://pay.example»')
    expect(within(lead).queryByRole('link')).toBeNull()
    expect(within(plans).getByText('активна')).toBeInTheDocument()
  })

  it('shows KPIs, what needs action, the calendar and the list, and confirms a suggestion', async () => {
    const seen = useBackend()
    const { user } = renderApp({ path: '/subscriptions' })
    // The first render loads the lazy route.
    const kpis = await screen.findByTestId('subs-kpis', {}, { timeout: 5000 })
    expect(kpis).toHaveTextContent('64,97')
    expect(kpis).toHaveTextContent('ждут подтверждения (не в сумме): 1')
    // The yearly figure lists each person's yearly amount (39,99 € a month → 479,88 € a year).
    expect(kpis).toHaveTextContent('Олег: 479,88')
    expect(kpis).toHaveTextContent('Вера: 299,76')
    expect(kpis).toHaveTextContent('Vodafone GmbH')
    // The charge in 5 days and the last day to cancel in 10: in the month shown first, or one of
    // them in the next month when the 10 days cross into it.
    const cal = screen.getByTestId('subs-calendar')
    let seenItems = within(cal).queryAllByTestId('subs-strip-item').length
    const next = within(cal).getByTestId('subs-cal-next')
    if (seenItems < 2 && !next.hasAttribute('disabled')) {
      await user.click(next)
      seenItems += within(cal).queryAllByTestId('subs-strip-item').length
    }
    expect(seenItems).toBe(2)
    const actions = await screen.findByTestId('subs-actions')
    expect(actions).toHaveTextContent('Vodafone GmbH — предупреждений: 1')
    expect(actions).toHaveTextContent('Vodafone GmbH — расторгнуть')

    const rows = await screen.findAllByTestId('subs-row')
    expect(rows).toHaveLength(3)
    // Suggestions first, with their decision; the merchant behind PayPal from the receipt; the
    // spouse's shared one says whose it is.
    expect(rows[0]).toHaveTextContent('Spotify · PayPal')
    expect(rows[0]).toHaveTextContent('общая')
    expect(rowOf('Vodafone')).toHaveTextContent('у Олег')
    expect(rowOf('Vodafone')).toHaveTextContent('предупреждений: 1')
    expect(within(rowOf('Netflix')).queryByTestId('subs-confirm')).toBeNull()
    await user.click(within(rows[0] as HTMLElement).getByTestId('subs-confirm'))
    await waitFor(() =>
      expect(seen.writes).toContainEqual({
        method: 'PATCH',
        url: '/api/subscriptions/s2',
        body: { status: 'active' },
      }),
    )
  })

  it('shows no next charge for a cancelled subscription', async () => {
    server.use(
      http.get('*/api/subscriptions', () =>
        HttpResponse.json({
          items: [
            sub({ status: 'cancelled', next_charge: '2025-03-05', cancelled_on: '2025-02-20' }),
          ],
        }),
      ),
      http.get('*/api/subscriptions/summary', () => HttpResponse.json(summary)),
      http.get('*/api/subscriptions/pools', () => HttpResponse.json({ items: [], totals: [] })),
      http.get('*/api/subscriptions/signals', () => HttpResponse.json({ items: [] })),
    )
    renderApp({ path: '/subscriptions?show=ended' })
    const [row] = await screen.findAllByTestId('subs-row', {}, { timeout: 5000 })
    expect(row).not.toHaveTextContent('05.03.2025')
    expect(row).toHaveTextContent('отменена')
  })

  it('switches between running, new and ended ones and filters by category in the URL', async () => {
    useBackend()
    const { user, router } = renderApp({ path: '/subscriptions' })
    await screen.findAllByTestId('subs-row', {}, { timeout: 5000 })
    await user.click(screen.getByRole('radio', { name: /Новые/ }))
    await waitFor(() => expect(router.state.location.search).toContain('show=new'))
    await waitFor(() => expect(screen.getAllByTestId('subs-row')).toHaveLength(1))
    await user.click(screen.getByRole('radio', { name: 'Активные' }))
    await waitFor(() => expect(screen.getAllByTestId('subs-row')).toHaveLength(3))
    await pick(user, /Категория/, 'Связь и интернет')
    await waitFor(() => expect(router.state.location.search).toContain('category=telecom'))
    await waitFor(() => expect(screen.getAllByTestId('subs-row')).toHaveLength(1))
    expect(screen.getByTestId('subs-row')).toHaveTextContent('Vodafone GmbH')
  })

  it('opens the drawer: price history, alerts, terms from a document, tax mark', async () => {
    const seen = useBackend()
    const { user, router } = renderApp({ path: '/subscriptions' })
    await screen.findAllByTestId('subs-row', {}, { timeout: 5000 })
    await user.click(within(rowOf('Netflix')).getByRole('button', { name: /^Netflix/ }))
    await waitFor(() =>
      expect(new URLSearchParams(router.state.location.search).get('open')).toBe('subscription:s1'),
    )
    const drawer = await screen.findByTestId('subs-detail')
    expect(within(drawer).getByTestId('subs-alerts-list')).toHaveTextContent('Подорожание')
    expect(within(drawer).getByTestId('subs-mail')).toHaveTextContent('Preisanpassung')
    expect(within(drawer).getByTestId('subs-doc-link')).toHaveAttribute(
      'href',
      '/papers/documents/d1',
    )
    expect(within(drawer).getByTestId('subs-deadline')).toHaveTextContent('Условия не заданы')
    await user.click(screen.getByRole('tab', { name: /Платежи/ }))
    expect(await screen.findByTestId('subs-history')).toHaveTextContent('12,99')
    await user.click(screen.getByRole('tab', { name: /Основное/ }))

    // Read the terms from the linked contract, review, save (a FormDrawer).
    await user.click(await screen.findByTestId('subs-terms-open'))
    const terms = await screen.findByRole('dialog', { name: 'Срок договора и расторжение' })
    await user.click(within(terms).getAllByTestId('subs-extract')[0] as HTMLElement)
    expect(await within(terms).findByTestId('subs-suggestion')).toHaveTextContent(
      'Mindestlaufzeit 24 Monate',
    )
    expect(within(terms).getByLabelText(/^Mindestlaufzeit/)).toHaveValue('24')
    await user.click(within(terms).getByRole('button', { name: /^Сохранить/ }))
    await waitFor(() =>
      expect(seen.writes.find((w) => w.url === '/api/subscriptions/s1/terms')?.body).toEqual({
        min_term_months: 24,
        notice_value: 1,
        consumer_rules: true,
        contract_start: '2025-02-01',
        notice_unit: 'months',
        source: 'document',
        document_id: 'd1',
      }),
    )
    expect(seen.writes).toContainEqual({
      method: 'POST',
      url: '/api/subscriptions/s1/terms/extract',
      body: { document_id: 'd1' },
    })

    // The tax mark is one of the fields «Изменить» changes.
    await user.click(screen.getByTestId('subs-edit-open'))
    const edit = await screen.findByRole('dialog', { name: /Изменить «Netflix»/ })
    await pick(user, /Учитывать как/, /^Vorsorgeaufwand/)
    await user.click(within(edit).getByRole('button', { name: /^Сохранить/ }))
    await waitFor(() =>
      expect(seen.writes).toContainEqual({
        method: 'PATCH',
        url: '/api/subscriptions/s1',
        body: { tax_kind: 'vorsorge' },
      }),
    )
  })

  it('shows the subscription’s «История» in its tab (§9.55)', async () => {
    useBackend()
    const asked: string[] = []
    const transport = createTestTransport((r) =>
      r.service(HistoryService, {
        getRecordHistory: (req) => {
          asked.push(`${enumName(TableSchema, req.table)}/${req.id}`)
          return { items: [] }
        },
      }),
    )
    const { user } = renderApp({
      path: '/obligations/subscriptions?open=subscription:s1',
      transport,
    })
    await screen.findByTestId('subs-detail', {}, { timeout: 5000 })
    await user.click(screen.getByRole('tab', { name: /История/ }))
    expect(await screen.findByTestId('history-empty')).toBeInTheDocument()
    expect(asked).toEqual(['subscriptions/s1'])
  })

  it('creates a subscription from a mail signal and hides another', async () => {
    const seen = useBackend()
    const { user, router } = renderApp({ path: '/subscriptions' })
    const actions = await screen.findByTestId('subs-actions', {}, { timeout: 5000 })
    const item = (await within(actions).findAllByTestId('action-item')).find((x) =>
      x.textContent?.includes('Disney+'),
    ) as HTMLElement
    expect(item).toHaveTextContent('Dein Probemonat endet')
    await user.click(within(item).getByRole('button', { name: 'Создать подписку' }))
    await waitFor(() => expect(router.state.location.search).toContain('signal=g1'))
    const form = await screen.findByRole('dialog', { name: 'Новая подписка' })
    await waitFor(() => expect(within(form).getByLabelText(/^Название/)).toHaveValue('Disney+'))
    expect(within(form).getByLabelText(/^Сумма/)).toHaveValue('9,99')
    await user.click(within(form).getByRole('button', { name: /^Добавить/ }))
    await waitFor(() =>
      expect(
        seen.writes.find((w) => w.method === 'POST' && w.url === '/api/subscriptions')?.body,
      ).toMatchObject({ name: 'Disney+', amount: '9.99', cadence: 'monthly', signal_id: 'g1' }),
    )
    await waitFor(() => expect(router.state.location.search).toContain('open=subscription%3As9'))
    // The form closes as the drawer opens: ?add=1 and the signal leave the URL with it.
    expect(router.state.location.search).not.toContain('add=')
    expect(router.state.location.search).not.toContain('signal=')
    await waitFor(() =>
      expect(screen.queryByRole('dialog', { name: 'Новая подписка' })).not.toBeInTheDocument(),
    )

    await user.click(within(item).getByRole('button', { name: 'Скрыть' }))
    await waitFor(() =>
      expect(seen.writes).toContainEqual({
        method: 'PATCH',
        url: '/api/subscriptions/signals/g1',
        body: { dismissed: true },
      }),
    )
  })

  it('says on the row when a contract can end and explains how subscriptions are found', async () => {
    useBackend()
    server.use(
      http.get('*/api/subscriptions', () =>
        HttpResponse.json({
          items: [
            sub({ id: 'a1', name: 'Muster Fitness', cancel_anytime: true, term_end: iso(40) }),
            sub({ id: 'a2', name: 'Muster Strom', cancel_by: iso(60), term_end: iso(90) }),
          ],
        }),
      ),
    )
    const { user } = renderApp({ path: '/subscriptions' })
    await screen.findAllByTestId('subs-row', {}, { timeout: 5000 })
    expect(rowOf('Muster Fitness')).toHaveTextContent('расторгнуть в любой момент')
    expect(rowOf('Muster Strom')).toHaveTextContent(/расторгнуть до \d{2}\.\d{2}\.\d{4}/)
    await user.click(screen.getByTestId('subs-help'))
    expect(await screen.findByText(/Gläubiger-ID и мандату SEPA/)).toBeInTheDocument()
  })

  it('does not save a German-typed «1.200» as 1,20 €', async () => {
    const seen = useBackend()
    const { user } = renderApp({ path: '/subscriptions?add=1' })
    const form = await screen.findByRole('dialog', { name: 'Новая подписка' }, { timeout: 5000 })
    await user.type(within(form).getByLabelText(/^Название/), 'Muster Zeitung')
    await user.type(within(form).getByLabelText(/^Сумма/), '1.200')
    await user.click(within(form).getByRole('button', { name: /^Добавить/ }))
    expect(await within(form).findByText('Проверьте значение')).toBeInTheDocument()
    expect(seen.writes.filter((w) => w.method === 'POST')).toEqual([])
  })

  it('merges a duplicate with a preview and splits a merged one off', async () => {
    const seen = useBackend()
    const anthropicMail = sub({
      id: 's7',
      name: 'Anthropic, PBC',
      origin: 'mail',
      status: 'suggested',
      amount: '59.50',
      merged_into: 's1',
    })
    server.use(
      http.get('*/api/subscriptions/s1', () =>
        HttpResponse.json({ ...detail(sub({ merged_count: 1 })), merged: [anthropicMail] }),
      ),
      http.post('*/api/subscriptions/:id/merge', async ({ request }) => {
        const body = (await request.json()) as { other_id: string; dry_run?: boolean }
        seen.writes.push({ method: 'POST', url: new URL(request.url).pathname, body })
        return HttpResponse.json({
          survivor: items[1],
          absorbed: sub({}),
          status: 'active',
          copies: ['terms', 'notes'],
          charges: 0,
          signals: 1,
          documents: 1,
          applied: body.dry_run !== true,
        })
      }),
      http.post('*/api/subscriptions/:id/split', ({ request }) => {
        seen.writes.push({ method: 'POST', url: new URL(request.url).pathname, body: null })
        return new HttpResponse(null, { status: 204 })
      }),
    )
    const { user, router } = renderApp({ path: '/subscriptions?sub=s1' })
    const drawer = await screen.findByTestId('subs-detail', {}, { timeout: 5000 })
    const merged = await within(drawer).findByTestId('subs-merged-list')
    expect(merged).toHaveTextContent('Anthropic, PBC')
    await user.click(within(merged).getByTestId('subs-split'))
    await waitFor(() =>
      expect(seen.writes).toContainEqual({
        method: 'POST',
        url: '/api/subscriptions/s7/split',
        body: null,
      }),
    )

    await user.click(within(drawer).getByTestId('subs-merge-open'))
    const form = await screen.findByRole('dialog', { name: 'Объединить с…' })
    await user.click(within(form).getByRole('button', { name: /С какой подпиской/ }))
    // Same amount first; the spouse's shared one is offered too (both may edit it).
    await waitFor(() => expect(screen.getAllByRole('option')).toHaveLength(2))
    await user.click(screen.getByRole('option', { name: /Spotify · PayPal/ }))
    const preview = await within(form).findByTestId('subs-merge-preview')
    expect(preview).toHaveTextContent('Останется «Spotify · PayPal»')
    expect(preview).toHaveTextContent('писем 1, документов 1')
    expect(preview).toHaveTextContent('Статус после объединения: активна')
    expect(preview).toHaveTextContent('Перенесётся: условия Kündigung, заметки')
    expect(seen.writes).toContainEqual({
      method: 'POST',
      url: '/api/subscriptions/s1/merge',
      body: { other_id: 's2', dry_run: true },
    })
    const loaded = seen.details.length
    await user.click(within(form).getByRole('button', { name: /^Объединить/ }))
    await waitFor(() =>
      expect(seen.writes).toContainEqual({
        method: 'POST',
        url: '/api/subscriptions/s1/merge',
        body: { other_id: 's2' },
      }),
    )
    // The kept one opens. Wait for its load too: a request sent after the test ends meets the next
    // test's handlers.
    await waitFor(() => expect(router.state.location.search).toContain('subscription%3As2'))
    await waitFor(() => expect(seen.details.slice(loaded)).toContain('s2'))
  })

  it('shows the merge badge in the list and offers split on a merged one', async () => {
    useBackend()
    server.use(
      http.get('*/api/subscriptions', () =>
        HttpResponse.json({ items: [sub({ merged_count: 2 })] }),
      ),
      http.get('*/api/subscriptions/s7', () =>
        HttpResponse.json(detail(sub({ id: 's7', merged_into: 's1', origin: 'mail' }))),
      ),
    )
    renderApp({ path: '/subscriptions?sub=s7' })
    const rows = await screen.findAllByTestId('subs-row', {}, { timeout: 5000 })
    expect(rows[0]).toHaveTextContent('объединено: 2')
    const drawer = await screen.findByTestId('subs-detail')
    expect(await within(drawer).findByTestId('subs-merged-into')).toHaveTextContent(
      'объединена с другой',
    )
    expect(within(drawer).getByTestId('subs-split-self')).toBeInTheDocument()
    expect(within(drawer).queryByTestId('subs-merge-open')).toBeNull()
  })
})

describe('same-merchant subscriptions', () => {
  // Several Patreon creators: the server names them apart (by the creator from the owner's
  // receipts, else by price); the bank's «Patreon* Membership» never shows twice.
  const patreon: Subscription[] = [
    sub({
      id: 'p1',
      name: 'Patreon* Membership',
      merchant: 'Patreon* Membership',
      display_name: 'Patreon · Musterkanal',
      product: 'Musterkanal',
      amount: '5.50',
      monthly: '5.50',
      visibility: 'household',
    }),
    sub({
      id: 'p2',
      name: 'Patreon* Membership',
      merchant: 'Patreon* Membership',
      display_name: 'Patreon · 9,00 € в месяц',
      amount: '9.00',
      monthly: '9.00',
      visibility: 'household',
    }),
    sub({
      id: 'p3',
      origin: 'mail',
      name: 'Patreon',
      merchant: 'Patreon',
      display_name: 'Patreon · Podcastwerk',
      amount: '54.00',
      monthly: '4.50',
      cadence: 'yearly',
    }),
  ]

  function patreonBackend() {
    server.use(
      http.get('*/api/subscriptions', () => HttpResponse.json({ items: patreon })),
      http.get('*/api/subscriptions/summary', () => HttpResponse.json(summary)),
      http.get('*/api/subscriptions/pools', () => HttpResponse.json({ items: [], totals: [] })),
      http.get('*/api/subscriptions/signals', () => HttpResponse.json({ items: [] })),
      http.get('*/api/subscriptions/:id', ({ params }) =>
        HttpResponse.json(detail(patreon.find((s) => s.id === params.id) ?? sub({}))),
      ),
    )
  }

  it('shows each creator under its own name, the price once, and its full name in the drawer', async () => {
    patreonBackend()
    const { user, router } = renderApp({ path: '/subscriptions' })
    const rows = await screen.findAllByTestId('subs-row', {}, { timeout: 5000 })
    expect(rows).toHaveLength(3)
    const shown = rows.map((r) => within(r).getByText(/^Patreon/).textContent)
    // The price-made name does not repeat the amount shown in its own column.
    expect(shown).toEqual(['Patreon', 'Patreon · Musterkanal', 'Patreon · Podcastwerk'])
    expect(rowOf('Patreon · Musterkanal')).toHaveTextContent('5,50')
    expect(screen.queryByText('Patreon* Membership')).toBeNull()
    const p2 = rows.find((r) => r.dataset.id === 'p2') as HTMLElement
    await user.click(within(p2).getByRole('button', { name: /^Patreon/ }))
    await waitFor(() => expect(router.state.location.search).toContain('subscription%3Ap2'))
    await screen.findByTestId('subs-detail')
    expect(screen.getByTestId('subs-drawer')).toHaveTextContent('Patreon · 9,00 € в месяц')
  })

  it('shows the monthly estimate in the drawer only when the charge has another period', async () => {
    patreonBackend()
    const { user } = renderApp({ path: '/subscriptions' })
    const rows = await screen.findAllByTestId('subs-row', {}, { timeout: 5000 })
    const open = async (id: string) => {
      const row = rows.find((r) => r.dataset.id === id) as HTMLElement
      await user.click(within(row).getByRole('button', { name: /^Patreon/ }))
      const facts = await screen.findByRole('region', { name: 'Сведения' })
      await waitFor(() => expect(facts).toHaveTextContent(id === 'p2' ? '9,00' : '54,00'))
      return within(facts).getByText('Сумма').nextElementSibling?.textContent?.replace(/\s/g, ' ')
    }
    // Monthly: the amount once, no «≈ … в месяц» repeating it.
    expect(await open('p2')).toBe('9,00 € в месяц')
    // Yearly: the charge and what it makes a month.
    expect(await open('p3')).toBe('54,00 € в год · ≈ 4,50 € в месяц')
  })

  it('asks for the names in the shown language and again after a switch', async () => {
    const langs: (string | null)[] = []
    patreonBackend()
    server.use(
      http.get('*/api/subscriptions', ({ request }) => {
        const lang = new URL(request.url).searchParams.get('lang')
        langs.push(lang)
        const en = patreon.map((x) =>
          x.id === 'p1' ? { ...x, display_name: 'Patreon · Musterkanal (en)' } : x,
        )
        return HttpResponse.json({ items: lang === 'en' ? en : patreon })
      }),
    )
    const { user } = renderApp({ path: '/subscriptions' })
    await screen.findByText('Patreon · Musterkanal', {}, { timeout: 5000 })
    expect(langs).toContain('ru')
    await switchLanguage(user, 'English')
    await screen.findByText('Patreon · Musterkanal (en)')
    expect(langs).toContain('en')
  })

  it('starts a rename from the shown name and sends no name when it is kept', async () => {
    const patches: unknown[] = []
    patreonBackend()
    server.use(
      http.patch('*/api/subscriptions/:id', async ({ request }) => {
        patches.push(await request.json())
        return HttpResponse.json(patreon[0])
      }),
    )
    const { user } = renderApp({ path: '/obligations/subscriptions?open=subscription:p1' })
    await user.click(await screen.findByTestId('subs-edit-open', {}, { timeout: 5000 }))
    const edit = await screen.findByRole('dialog', { name: /Изменить/ })
    expect(within(edit).getByLabelText(/^Название/)).toHaveValue('Patreon · Musterkanal')
    await user.type(within(edit).getByLabelText(/^Заметки/), 'x')
    await user.click(within(edit).getByRole('button', { name: /^Сохранить/ }))
    await waitFor(() => expect(patches).toEqual([{ notes: 'x' }]))
  })

  it('shows the price once in the merge picker', async () => {
    patreonBackend()
    const { user } = renderApp({ path: '/obligations/subscriptions?open=subscription:p1' })
    await user.click(await screen.findByTestId('subs-merge-open', {}, { timeout: 5000 }))
    const form = await screen.findByRole('dialog', { name: 'Объединить с…' })
    await user.click(within(form).getByRole('button', { name: /С какой подпиской/ }))
    const options = await screen.findAllByRole('option')
    const priced = options.find((o) => o.textContent?.startsWith('Patreon · 9,00'))
    expect(priced?.textContent).toBe('Patreon · 9,00 € в месяц · банк')
    const named = options.find((o) => o.textContent?.startsWith('Patreon · Podcastwerk'))
    expect(named?.textContent?.replace(/\s/g, ' ')).toBe(
      'Patreon · Podcastwerk · 54,00 € в год · почта',
    )
  })

  it('searches the shown name', async () => {
    patreonBackend()
    renderApp({ path: '/subscriptions?q=musterkanal' })
    await waitFor(() => expect(screen.getAllByTestId('subs-row')).toHaveLength(1), {
      timeout: 5000,
    })
    expect(screen.getByTestId('subs-row')).toHaveTextContent('Patreon · Musterkanal')
  })
})

describe('subscription helpers', () => {
  it('leaves the price out of a name made of it', () => {
    const per = ['в неделю', 'в месяц', 'в год']
    expect(withoutPrice('Patreon · 5,50 € в месяц', '5,50 €', per)).toBe('Patreon')
    // The server writes no thousands grouping; the day that tells twins apart stays.
    expect(withoutPrice('Gym · 1234,50 € в год · 3-го', '1 234,50 €', per)).toBe('Gym · 3-го')
    expect(withoutPrice('Patreon · Musterkanal', '5,50 €', per)).toBe('Patreon · Musterkanal')
    expect(withoutPrice('Patreon · 6,95 € в месяц', '5,50 €', per)).toBe('Patreon · 6,95 € в месяц')
  })

  it('computes monthly amounts, names and price steps', () => {
    expect(monthly('120', Cadence.YEARLY)).toBe(10)
    expect(monthly('12', Cadence.WEEKLY)).toBe(52)
    expect(displayName({ name: 'PayPal', viaMerchant: 'Spotify', displayName: '' })).toBe(
      'Spotify · PayPal',
    )
    expect(
      displayName({ name: 'Patreon* Membership', displayName: 'Patreon · 5,50 € в месяц' }),
    ).toBe('Patreon · 5,50 € в месяц')
    expect(
      displayName({ name: 'Spotify AB · PayPal', viaMerchant: 'Spotify', displayName: '' }),
    ).toBe('Spotify AB · PayPal')
    const charge = (id: string, on: string, amount: string) =>
      ({ id, chargedOn: on, amount: { amount, currency: 'EUR' } }) as Charge
    const steps = priceHistory([
      charge('a', '2026-02-01', '9.99'),
      charge('b', '2026-01-01', '9.99'),
      charge('c', '2026-03-01', '12.99'),
    ])
    expect(steps).toEqual([
      { amount: '9.99', from: '2026-01-01', to: '2026-02-01', count: 2 },
      { amount: '12.99', from: '2026-03-01', to: '2026-03-01', count: 1 },
    ])
    expect(daysUntil('2026-11-25', new Date(2026, 10, 20))).toBe(5)
  })
})
