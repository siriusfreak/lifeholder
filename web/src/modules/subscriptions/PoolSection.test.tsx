import { screen, waitFor, within } from '@testing-library/react'
import type { UserEvent } from '@testing-library/user-event'
import { HttpResponse, http } from 'msw'
import { describe, expect, it } from 'vitest'
import { cancelIn, confirmIn } from '../../test/confirm.ts'
import { server, setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import type {
  Pool,
  PoolCandidate,
  PoolDebtList,
  Subscription,
  SubscriptionDetail,
} from './testTypes.ts'

setupMswServer()

// Participants' ids are UUIDs, as the request rules check.
const M1 = 'a1111111-1111-4111-8111-111111111111'
const M2 = 'b2222222-2222-4222-8222-222222222222'

const ME = '00000000-0000-0000-0000-000000000001'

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
    name: 'Spotify',
    display_name: 'Spotify',
    merchant: 'Spotify',
    category: 'streaming',
    amount: '18.00',
    currency: 'EUR',
    monthly: '18.00',
    cadence: 'monthly',
    variable: false,
    confidence: 0.95,
    terms: {
      min_term_months: 0,
      notice_value: 0,
      notice_month_end: false,
      renewal_months: 0,
      consumer_rules: true,
    },
    cancel_anytime: false,
    reminder_days: 14,
    calendar_reminder: false,
    notes: '',
    open_events: 0,
    created_at: '2026-01-05T10:00:00Z',
    updated_at: '2026-11-01T10:00:00Z',
    is_contract: false,
    contract: false,
    contract_docs: 0,
    pending_terms: 0,
    ...over,
  }
}

function detail(s: Subscription): SubscriptionDetail {
  return {
    subscription: s,
    charges: [],
    events: [],
    signals: [],
    documents: [],
    terms_suggestions: [],
  }
}

const empty: Pool = {
  subscription_id: 's1',
  editable: true,
  is_mine: true,
  owner_name: 'Вера',
  currency: 'EUR',
  cadence: 'monthly',
  amount: '18.00',
  monthly: '18.00',
  my_share: '18.00',
  my_monthly: '18.00',
  charged: '0.00',
  collected: '0.00',
  owed_to_me: '0.00',
  members: [],
  history: [],
}

const pool: Pool = {
  ...empty,
  my_share: '6.00',
  my_monthly: '6.00',
  charged: '54.00',
  collected: '24.00',
  owed_to_me: '12.00',
  members: [
    {
      is_owner: true,
      name: 'Вера',
      ibans: [],
      match_words: '',
      share_kind: 'equal',
      active: true,
      share_per_period: '6.00',
      due: '18.00',
      paid: '30.00',
      owes: '-12.00',
      periods_behind: 0,
      periods_ahead: 0,
    },
    {
      id: M1,
      is_owner: false,
      name: 'Аня',
      ibans: ['DE89370400440532013000'],
      match_words: 'Anna',
      share_kind: 'equal',
      joined_on: '2026-09-01',
      active: true,
      share_per_period: '6.00',
      due: '18.00',
      paid: '30.00',
      owes: '-12.00',
      last_paid_on: '2026-09-10',
      paid_until: '2027-02-04',
      periods_behind: 0,
      periods_ahead: 2,
    },
    {
      id: M2,
      is_owner: false,
      name: 'Борис',
      ibans: [],
      match_words: '',
      share_kind: 'fixed',
      share_value: '6.00',
      joined_on: '2026-09-01',
      active: true,
      share_per_period: '6.00',
      due: '18.00',
      paid: '6.00',
      owes: '12.00',
      paid_until: '2026-10-04',
      periods_behind: 2,
      periods_ahead: 0,
    },
  ],
  history: [
    {
      kind: 'charge',
      id: 'c3',
      date: '2026-11-05',
      amount: '18.00',
      source: 'bank',
      manual: false,
      parts: [
        { amount: '6.00' },
        { member_id: M1, amount: '6.00' },
        { member_id: M2, amount: '6.00' },
      ],
    },
    {
      kind: 'payment',
      id: 'p1',
      payment_id: 'p1',
      date: '2026-09-10',
      amount: '30.00',
      source: 'bank',
      direction: 'in',
      member_id: M1,
      booking_name: 'ANNA SCHAEFER',
      manual: false,
      parts: [],
    },
  ],
}

const candidate: PoolCandidate = {
  transaction_id: 't9',
  date: '2026-10-02',
  amount: '12.00',
  currency: 'EUR',
  name: 'Boris Klein',
  purpose: 'Abo',
  evidence: 3,
  member_id: M2,
  ambiguous: true,
  rejected: false,
}

function backend(s: Subscription, p: Pool, debts?: PoolDebtList) {
  const writes: { method: string; url: string; body: unknown }[] = []
  // What the server holds: a write answers with the full pool, and the refetch after it too.
  let current = p
  const record = async (request: Request) => {
    current = pool
    const u = new URL(request.url)
    const body = request.method === 'DELETE' ? null : await request.json()
    writes.push({ method: request.method, url: u.pathname + u.search, body })
  }
  server.use(
    http.get('*/api/subscriptions', () => HttpResponse.json({ items: [s] })),
    http.get('*/api/subscriptions/pools', () =>
      HttpResponse.json(debts ?? { items: [], totals: [] }),
    ),
    http.get('*/api/subscriptions/s1', () => HttpResponse.json(detail(s))),
    http.get('*/api/subscriptions/s1/pool', () => HttpResponse.json(current)),
    http.put('*/api/subscriptions/s1/pool/members', async ({ request }) => {
      await record(request)
      return HttpResponse.json(pool)
    }),
    http.post('*/api/subscriptions/s1/pool/payments', async ({ request }) => {
      await record(request)
      return HttpResponse.json(pool)
    }),
    http.delete('*/api/subscriptions/s1/pool/payments/:pid', async ({ request }) => {
      await record(request)
      return HttpResponse.json(pool)
    }),
    http.get('*/api/subscriptions/s1/pool/candidates', ({ request }) => {
      writes.push({ method: 'GET', url: new URL(request.url).search, body: null })
      return HttpResponse.json({ items: [candidate] })
    }),
    http.put('*/api/subscriptions/s1/pool/assign', async ({ request }) => {
      await record(request)
      return HttpResponse.json(pool)
    }),
  )
  return writes
}

// The drawer's «Участники» tab of the subscription in ?sub=.
async function poolTab(user: UserEvent): Promise<HTMLElement> {
  await user.click(await screen.findByRole('tab', { name: /Участники/ }, { timeout: 5000 }))
  return screen.findByTestId('subs-pool')
}

// A kit date field: its day segment, then the digits (dd mm yyyy in ru).
async function typeDate(user: UserEvent, field: HTMLElement, ddmmyyyy: string) {
  const [day] = within(field).getAllByRole('spinbutton')
  await user.click(day as HTMLElement)
  await user.keyboard(ddmmyyyy)
}

describe('«Участники» (складчина)', () => {
  it('sums up who owes what, how far each paid, and the history', async () => {
    const writes = backend(sub({ pool_members: 2 }), pool)
    const { user } = renderApp({ path: '/subscriptions?sub=s1' })
    const sec = await poolTab(user)
    const summary = await within(sec).findByTestId('subs-pool-summary')
    expect(summary).toHaveTextContent('Ваша доля: 6,00 € в месяц из 18,00 €')
    expect(within(summary).getByTestId('subs-pool-owed')).toHaveTextContent('Вам должны 12,00 €')
    const rows = within(summary).getAllByTestId('subs-pool-member')
    expect(rows).toHaveLength(3)
    expect(rows[0]).toHaveTextContent('Я')
    expect(rows[0]).toHaveTextContent('платит за подписку')
    expect(rows[1]).toHaveTextContent('Аня')
    expect(rows[1]).toHaveTextContent('оплачено вперёд: 12,00 €, периодов: 2')
    expect(rows[1]).toHaveTextContent('оплачено до 04.02.2027')
    expect(rows[2]).toHaveTextContent('должен(а) 12,00 €')
    expect(rows[2]).toHaveTextContent('фиксированно 6,00 €')
    const entries = within(sec).getAllByTestId('subs-pool-entry')
    expect(entries[0]).toHaveTextContent(
      'списание 18,00 €, платил(а): Я — доли: Я 6,00 €, Аня 6,00 €, Борис 6,00 €',
    )
    expect(entries[1]).toHaveTextContent(
      'Аня перевёл(а) 30,00 € (ANNA SCHAEFER, найдено автоматически)',
    )
    // The list says the subscription is shared, and unfolds the shares under its row.
    const row = await screen.findByTestId('subs-row')
    expect(row).toHaveTextContent('складчина · 2')
    await user.click(within(row).getByRole('button', { name: 'Показать подробности' }))
    expect(await screen.findByTestId('subs-pool-shares')).toHaveTextContent('Аня')
    // Not this payment: the credit is unassigned.
    await user.click(within(entries[1] as HTMLElement).getByTestId('subs-pool-entry-remove'))
    await waitFor(() => expect(writes).toHaveLength(1))
    expect(writes[0]).toMatchObject({
      method: 'DELETE',
      url: '/api/subscriptions/s1/pool/payments/p1',
    })
  })

  it('asks before deleting a cash entry, not before unassigning a bank one', async () => {
    const cash = {
      kind: 'payment' as const,
      id: 'p2',
      payment_id: 'p2',
      date: '2026-10-01',
      amount: '6.00',
      source: 'cash' as const,
      direction: 'in' as const,
      member_id: M1,
      manual: true,
      parts: [],
    }
    const writes = backend(sub({ pool_members: 2 }), { ...pool, history: [...pool.history, cash] })
    const { user } = renderApp({ path: '/subscriptions?sub=s1' })
    const sec = await poolTab(user)
    const entries = await within(sec).findAllByTestId('subs-pool-entry')
    const remove = within(entries[2] as HTMLElement).getByRole('button', { name: 'Удалить' })
    await user.click(remove)
    await cancelIn(user, /^Удалить запись о 6,00\s€ от 01\.10\.2026\?$/)
    expect(writes).toEqual([])
    await user.click(remove)
    await confirmIn(user, /^Удалить запись о 6,00\s€ от 01\.10\.2026\?$/, 'Удалить')
    await waitFor(() => expect(writes).toHaveLength(1))
    expect(writes[0]).toMatchObject({
      method: 'DELETE',
      url: '/api/subscriptions/s1/pool/payments/p2',
    })
  })

  it('deletes a subscription entered by hand only after the dialog', async () => {
    backend(sub({ origin: 'manual' }), empty)
    let deleted = false
    server.use(
      http.delete('*/api/subscriptions/s1', () => {
        deleted = true
        return new HttpResponse(null, { status: 204 })
      }),
    )
    const { user } = renderApp({ path: '/subscriptions?sub=s1' })
    const drawer = await screen.findByTestId('subs-drawer', {}, { timeout: 5000 })
    const del = await within(drawer).findByTestId('subs-act-delete')
    await user.click(del)
    await cancelIn(user, 'Удалить подписку «Spotify»?')
    expect(deleted).toBe(false)
    await user.click(del)
    await confirmIn(
      user,
      'Удалить подписку «Spotify»?',
      'Удалить',
      'Платежи в банке останутся; складчина по ней удалится вместе с ней.',
    )
    await waitFor(() => expect(deleted).toBe(true))
  })

  it('sets up the participants with a percentage share and an IBAN', async () => {
    const writes = backend(sub({}), empty)
    const { user } = renderApp({ path: '/subscriptions?sub=s1' })
    const sec = await poolTab(user)
    expect(sec).toHaveTextContent('Делите подписку')
    await user.click(within(sec).getByTestId('subs-pool-setup'))
    const form = await screen.findByRole('dialog', { name: /Настроить складчину/ })
    const save = within(form).getByRole('button', { name: /^Сохранить/ })
    const first = () => within(form).getAllByTestId('subs-pool-row')[0] as HTMLElement
    await user.type(within(first()).getByLabelText(/^Имя/), 'Аня')
    await user.type(within(first()).getByLabelText(/^IBAN/), 'de89 3704 0044 0532 0130 00')
    await user.click(within(first()).getByRole('button', { name: /Доля/ }))
    await user.click(await screen.findByRole('option', { name: 'процент' }))
    expect(save).toBeDisabled()
    await user.type(within(first()).getByLabelText(/^Процент/), '30')
    await user.click(within(form).getByTestId('subs-pool-f-add'))
    const second = within(form).getAllByTestId('subs-pool-row')[1] as HTMLElement
    await user.type(within(second).getByLabelText(/^Имя/), 'Борис')
    await typeDate(user, within(second).getByRole('group', { name: /С какого дня/ }), '01102026')
    await user.click(save)
    await waitFor(() => expect(writes).toHaveLength(1))
    expect(writes[0]).toMatchObject({ method: 'PUT', url: '/api/subscriptions/s1/pool/members' })
    expect(writes[0]?.body).toEqual({
      members: [
        {
          name: 'Аня',
          ibans: ['DE89370400440532013000'],
          match_words: '',
          share_kind: 'percent',
          share_value: '30',
        },
        { name: 'Борис', match_words: '', share_kind: 'equal', joined_on: '2026-10-01' },
      ],
    })
    // The saved pool shows in the tab.
    expect(await within(sec).findByTestId('subs-pool-summary')).toBeInTheDocument()
  })

  it('changes a share from the next charge, or for the past too when asked', async () => {
    const writes = backend(sub({ pool_members: 2 }), pool)
    const { user } = renderApp({ path: '/subscriptions?sub=s1' })
    const sec = await poolTab(user)
    const edit = async () => {
      await user.click(await within(sec).findByTestId('subs-pool-edit'))
      const form = await screen.findByRole('dialog', { name: 'Участники' })
      const boris = within(form).getAllByTestId('subs-pool-row')[1] as HTMLElement
      return { form, boris }
    }
    const { form, boris } = await edit()
    expect(within(form).queryByRole('checkbox', { name: /Пересчитать/ })).not.toBeInTheDocument()
    const value = within(boris).getByLabelText(/^Сумма за списание/)
    await user.clear(value)
    await user.type(value, '7')
    expect(boris).toHaveTextContent('Иначе новая доля действует со следующего списания')
    await user.click(within(form).getByRole('button', { name: /^Сохранить/ }))
    await waitFor(() => expect(writes).toHaveLength(1))
    const one = writes[0]?.body as { members: Record<string, unknown>[] }
    expect(one.members[1]).toMatchObject({ id: M2, share_kind: 'fixed', share_value: '7' })
    expect(one.members[1]).not.toHaveProperty('share_since')

    const again = await edit()
    const v2 = within(again.boris).getByLabelText(/^Сумма за списание/)
    await user.clear(v2)
    await user.type(v2, '7')
    await user.click(within(again.boris).getByRole('checkbox', { name: /Пересчитать/ }))
    await user.click(within(again.form).getByRole('button', { name: /^Сохранить/ }))
    await waitFor(() => expect(writes).toHaveLength(2))
    const two = writes[1]?.body as { members: Record<string, unknown>[] }
    expect(two.members[1]).toMatchObject({ id: M2, share_value: '7', share_since: '2026-09-01' })
    expect(two.members[0]).not.toHaveProperty('share_since')
  })

  it('records cash given back', async () => {
    const writes = backend(sub({ pool_members: 2 }), pool)
    const { user } = renderApp({ path: '/subscriptions?sub=s1' })
    const sec = await poolTab(user)
    await user.click(await within(sec).findByTestId('subs-pool-pay'))
    const form = await screen.findByRole('dialog', { name: /Платёж/ })
    await user.click(within(form).getByRole('button', { name: /Кто/ }))
    await user.click(await screen.findByRole('option', { name: 'Борис' }))
    await user.click(within(form).getByRole('button', { name: /Что/ }))
    await user.click(await screen.findByRole('option', { name: 'я вернул(а) деньги' }))
    const amount = within(form).getByLabelText(/^Сумма/)
    await user.clear(amount)
    await user.type(amount, '2,50')
    await typeDate(user, within(form).getByRole('group', { name: /Когда/ }), '15112026')
    await user.click(within(form).getByRole('button', { name: /^Сохранить/ }))
    await waitFor(() => expect(writes).toHaveLength(1))
    expect(writes[0]?.body).toEqual({
      member_id: M2,
      kind: 'cash',
      direction: 'out',
      amount: '2.50',
      paid_on: '2026-11-15',
    })
  })

  it('assigns an ambiguous transfer by hand or marks it as not for this pool', async () => {
    const writes = backend(sub({ pool_members: 2 }), pool)
    const { user } = renderApp({ path: '/subscriptions?sub=s1' })
    const sec = await poolTab(user)
    await user.click(await within(sec).findByTestId('subs-pool-find'))
    const item = await within(sec).findByTestId('subs-pool-candidate')
    expect(item).toHaveTextContent('Boris Klein')
    expect(item).toHaveTextContent('неоднозначно')
    expect(within(item).getByRole('button', { name: /Кто/ })).toHaveTextContent('Борис')
    await user.click(within(item).getByTestId('subs-pool-assign'))
    await waitFor(() => expect(writes.filter((w) => w.method === 'PUT')).toHaveLength(1))
    expect(writes.find((w) => w.method === 'PUT')?.body).toEqual({
      transaction_id: 't9',
      member_id: M2,
    })
    await user.click(
      within(await within(sec).findByTestId('subs-pool-candidate')).getByTestId('subs-pool-reject'),
    )
    await waitFor(() => expect(writes.filter((w) => w.method === 'PUT')).toHaveLength(2))
    // No participant: not for this pool.
    expect(writes.filter((w) => w.method === 'PUT')[1]?.body).toEqual({ transaction_id: 't9' })
    await user.click(within(sec).getByRole('checkbox', { name: /Показать все/ }))
    await waitFor(() => expect(writes.some((w) => w.url === '?all=true')).toBe(true))
  })

  it('offers nothing on a subscription the caller may not edit and nobody shares', async () => {
    backend(sub({ is_mine: false, editable: false }), { ...empty, editable: false, is_mine: false })
    const { user } = renderApp({ path: '/subscriptions?sub=s1' })
    const sec = await poolTab(user)
    expect(within(sec).queryByTestId('subs-pool-setup')).not.toBeInTheDocument()
  })
})

describe('debts of shared subscriptions', () => {
  it('lists who owes money in «Требует действия» and opens the subscription', async () => {
    backend(sub({ pool_members: 2 }), pool, {
      items: [
        {
          subscription_id: 's1',
          subscription_name: 'Spotify',
          member_id: M2,
          name: 'Борис',
          owes: '12.00',
          currency: 'EUR',
          periods_behind: 2,
        },
      ],
      totals: [{ currency: 'EUR', amount: '12.00' }],
    })
    const { user, router } = renderApp({ path: '/subscriptions' })
    const actions = await screen.findByTestId('subs-actions', {}, { timeout: 5000 })
    const item = await within(actions).findByTestId('action-item')
    expect(item).toHaveTextContent('Spotify — Борис не вернул(а) долю')
    expect(item).toHaveTextContent('12,00')
    // The row says who is behind.
    expect(await screen.findByTestId('subs-row')).toHaveTextContent('Борис не вернул(а)')
    await user.click(within(item).getByRole('button', { name: 'Открыть' }))
    await waitFor(() => expect(router.state.location.search).toContain('subscription%3As1'))
  })

  it('needs no action while nobody owes anything', async () => {
    backend(sub({}), empty)
    renderApp({ path: '/subscriptions' })
    await screen.findAllByTestId('subs-row', {}, { timeout: 5000 })
    // The strip stays for «Проверить сейчас» and says all is done.
    expect(screen.getByTestId('subs-actions')).toHaveTextContent('всё сделано')
    expect(screen.queryByTestId('action-item')).not.toBeInTheDocument()
  })
})
