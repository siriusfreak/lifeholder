import { screen, waitFor, within } from '@testing-library/react'
import { HttpResponse, http } from 'msw'
import { describe, expect, it } from 'vitest'
import type { components } from '../../api/gen/settle.ts'
import { cancelIn, confirmIn } from '../../test/confirm.ts'
import { meInEnglish } from '../../test/identity.ts'
import { server, setupMswServer, testMe } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import settleModule from './index.ts'
import { counted, monthStart } from './queries.ts'

setupMswServer()

// The REST shape of the overview: the page reads lifeholder.settle.v1, which the test transport
// answers from these MSW handlers (test/restBacked.ts).
type Overview = components['schemas']['Overview']

const ME = testMe.id
const SPOUSE = '00000000-0000-0000-0000-000000000002'
const J1 = '00000000-0000-4000-8000-00000000c001'
const P1 = '00000000-0000-4000-8000-00000000c002'
const E1 = '00000000-0000-4000-8000-00000000c003'
const E2 = '00000000-0000-4000-8000-00000000c004'
const T1 = '00000000-0000-4000-8000-00000000c005'

const overview = (over: Partial<Overview> = {}): Overview => ({
  settings: {
    mode: 'fixed',
    fixed_user_id: SPOUSE,
    fixed_pct: '60.00',
    categories: ['groceries', 'housing'],
    counted_categories: ['groceries', 'housing'],
    start_month: '2026-11-01',
    effective_start_month: '2026-11-01',
    threshold: '20.00',
    configured: true,
  },
  members: [
    {
      id: ME,
      name: 'Вера',
      me: true,
      share_pct: '40.00',
      income_known: false,
      checked_at: '2026-11-21T08:50:00Z',
    },
    { id: SPOUSE, name: 'Олег', me: false, share_pct: '60.00', income_known: false },
  ],
  share_reason: 'fixed',
  balance: { amount: '400.00', debtor_id: ME, creditor_id: SPOUSE, settled: false },
  proposal: {
    amount: '400.00',
    debtor_id: ME,
    creditor_id: SPOUSE,
    joint_account_id: J1,
    joint_account_name: 'Gemeinsam',
    joint_amount: '666.67',
  },
  months: [
    {
      month: '2026-11-01',
      total: '1000.00',
      members: [
        {
          member_id: ME,
          costs: '0.00',
          deposits: '0.00',
          paid: '0.00',
          share: '400.00',
          delta: '-400.00',
        },
        {
          member_id: SPOUSE,
          costs: '1000.00',
          deposits: '0.00',
          paid: '1000.00',
          share: '600.00',
          delta: '400.00',
        },
      ],
      categories: [{ member_id: SPOUSE, category_key: 'groceries', amount: '1000.00', count: 3 }],
    },
  ],
  entries: [
    {
      id: E1,
      kind: 'transfer',
      source: 'bank',
      payer_id: ME,
      payee_id: SPOUSE,
      amount: '50.00',
      day: '2026-11-05',
      note: '',
      mine: true,
      counted: true,
      voided: false,
    },
    {
      id: E2,
      kind: 'transfer',
      source: 'bank',
      payer_id: ME,
      payee_id: SPOUSE,
      amount: '50.00',
      day: '2026-11-06',
      note: '',
      mine: false,
      counted: false,
      voided: false,
    },
  ],
  accounts: [
    { id: J1, name: 'Gemeinsam', owner_id: SPOUSE, mine: false, mode: 'joint' },
    { id: P1, name: 'Мой общий', owner_id: ME, mine: true, mode: 'joint' },
  ],
  ...over,
})

// withoutProposal is the overview of a settled household (no settle-up proposed).
function withoutProposal(over: Partial<Overview>): Overview {
  const { proposal: _, ...rest } = overview(over)
  return rest
}

const categories = [
  {
    key: 'groceries',
    kind: 'expense',
    name_de: 'Lebensmittel',
    name_ru: 'Продукты',
    name_en: 'Groceries',
  },
  { key: 'housing', kind: 'expense', name_de: 'Wohnen', name_ru: 'Жильё', name_en: 'Housing' },
  { key: 'leisure', kind: 'expense', name_de: 'Freizeit', name_ru: 'Досуг', name_en: 'Leisure' },
  { key: 'income', kind: 'income', name_de: 'Einkommen', name_ru: 'Доходы', name_en: 'Income' },
]

describe('SettlePage', () => {
  it('names an adjustment in the caller’s favour «в вашу пользу»', async () => {
    const base = overview()
    const adj = (payer: string, payee: string, id: string) => ({
      ...base.entries[0],
      id,
      kind: 'adjustment',
      source: 'manual',
      payer_id: payer,
      payee_id: payee,
    })
    server.use(
      http.get('*/api/settle', () =>
        HttpResponse.json({ ...base, entries: [adj(ME, SPOUSE, E1), adj(SPOUSE, ME, E2)] }),
      ),
    )
    renderApp({ modules: [settleModule], path: '/plan/settle' })
    await waitFor(() => expect(screen.getAllByTestId('settle-entry')).toHaveLength(2))
    const titles = screen.getAllByTestId('settle-entry').map((e) => e.textContent ?? '')
    expect(titles.some((x) => x.includes('Поправка в вашу пользу'))).toBe(true)
    expect(titles.some((x) => x.includes('Поправка в пользу Олег'))).toBe(true)
    expect(titles.some((x) => x.includes('в пользу Вы'))).toBe(false)
  })

  it('shows the categories both chose and a start the other member has not agreed to yet', async () => {
    const base = overview()
    server.use(
      http.get('*/api/settle', () =>
        HttpResponse.json(
          overview({
            settings: {
              ...base.settings,
              categories: ['groceries', 'leisure'],
              counted_categories: ['groceries'],
              start_month: '2026-06-01',
              effective_start_month: '2026-11-01',
            },
            entries: base.entries.slice(0, 1).map((e) => ({ ...e, counted: false, voided: true })),
          }),
        ),
      ),
      http.get('*/api/finance/categories', () => HttpResponse.json(categories)),
    )
    const { user } = renderApp({ modules: [settleModule], path: '/plan/settle' })
    // The category names come with finance's list.
    await waitFor(() =>
      expect(screen.getByTestId('settle-counted')).toHaveTextContent(
        'Считаются сейчас (выбраны обоими): Продукты',
      ),
    )
    expect(screen.getByTestId('settle-counted')).not.toHaveTextContent('Досуг')
    expect(screen.getByTestId('settle-start-pending')).toHaveTextContent(/ноябр/)
    // A voided bank transfer stays listed, counts nowhere and cannot be removed again.
    const entry = screen.getByTestId('settle-entry')
    expect(entry).toHaveTextContent('не считается')
    await user.click(within(entry).getByRole('button', { name: /Вы → Олег/ }))
    const drawer = await screen.findByTestId('settle-entry-drawer')
    expect(drawer).toHaveTextContent('не считается: отмечен как не расчёт между вами')
    expect(within(drawer).queryByTestId('settle-entry-remove')).toBeNull()
  })

  it('shows who owes whom and the settle-up; saves the split and records things', async () => {
    const calls: { method: string; url: string; body: unknown }[] = []
    const record = async (request: Request) => {
      const text = await request.text()
      calls.push({
        method: request.method,
        url: new URL(request.url).pathname,
        body: text ? JSON.parse(text) : null,
      })
    }
    server.use(
      http.get('*/api/settle', () => HttpResponse.json(overview())),
      http.get('*/api/finance/categories', () => HttpResponse.json(categories)),
      http.get('*/api/settle/bookings', ({ request }) => {
        expect(new URL(request.url).searchParams.get('month')).toMatch(/^\d{4}-\d{2}-01$/)
        return HttpResponse.json({
          items: [
            {
              id: T1,
              day: '2026-11-03',
              name: 'REWE',
              account_name: 'Giro',
              amount: '-42.00',
              category_key: 'groceries',
              role: 'cost',
              counted: '42.00',
              override: 'auto',
            },
          ],
        })
      }),
      http.put('*/api/settle/settings', async ({ request }) => {
        await record(request)
        return HttpResponse.json(overview().settings)
      }),
      http.post('*/api/settle/entries', async ({ request }) => {
        await record(request)
        return HttpResponse.json(overview().entries[0], { status: 201 })
      }),
      http.put('*/api/settle/accounts/:id', async ({ request }) => {
        await record(request)
        return new HttpResponse(null, { status: 204 })
      }),
      http.put('*/api/settle/bookings/:id/override', async ({ request }) => {
        await record(request)
        return new HttpResponse(null, { status: 204 })
      }),
      http.post('*/api/settle/check', async ({ request }) => {
        await record(request)
        return new HttpResponse(null, { status: 202 })
      }),
    )
    const { user } = renderApp({ modules: [settleModule], path: '/plan/settle' })
    expect(await screen.findByTestId('settle-headline')).toHaveTextContent('Вы должны Олег: 400,00')
    expect(screen.queryByTestId('settle-unconfigured')).toBeNull()
    expect(screen.getByTestId('settle-proposal')).toHaveTextContent('Перевести 400,00 € — Олег')
    expect(screen.getByTestId('settle-joint')).toHaveTextContent('666,67')
    expect(screen.getByTestId('settle-shares')).toHaveTextContent('Вы: 40 %')
    expect(screen.getByTestId('settle-shares')).toHaveTextContent('Олег: 60 %')
    await waitFor(() =>
      expect(screen.getByTestId('settle-counted')).toHaveTextContent('Продукты, Жильё'),
    )
    expect(screen.queryByTestId('settle-start-pending')).toBeNull()
    const month = screen.getByTestId('settle-month')
    expect(month).toHaveTextContent(/1\s000,00/)
    expect(month).toHaveTextContent('Продукты')
    const entries = screen.getAllByTestId('settle-entry')
    expect(entries[1]).toHaveTextContent('учтён у супруга')
    // The other member's account is read-only; the own one has a mode select.
    const accounts = screen.getAllByTestId('settle-account')
    expect(within(accounts[0] as HTMLElement).queryByTestId('settle-account-mode')).toBeNull()
    await user.click(within(accounts[1] as HTMLElement).getByRole('button', { name: /Мой общий/ }))
    await user.click(await screen.findByRole('option', { name: 'Мой, виден супругу' }))
    await waitFor(() =>
      expect(calls.some((c) => c.url === `/api/settle/accounts/${P1}`)).toBe(true),
    )
    expect(calls.find((c) => c.url === `/api/settle/accounts/${P1}`)?.body).toEqual({
      mode: 'payer',
    })

    // Split, in its FormDrawer: 70 % for Олег and one more category.
    await user.click(screen.getByTestId('settle-split-edit'))
    const split = await screen.findByTestId('settle-split-form')
    const pct = within(split).getByLabelText('Доля, %')
    await user.clear(pct)
    await user.type(pct, '70')
    const leisure = within(split)
      .getAllByTestId('settle-cat')
      .find((b) => b.textContent === 'Досуг')
    if (!leisure) throw new Error('no leisure chip')
    await user.click(leisure)
    await user.click(within(split).getByRole('button', { name: 'Сохранить' }))
    await waitFor(() => expect(calls.some((c) => c.url === '/api/settle/settings')).toBe(true))
    expect(calls.find((c) => c.url === '/api/settle/settings')?.body).toEqual({
      mode: 'fixed',
      fixed_user_id: SPOUSE,
      fixed_pct: '70',
      categories: ['groceries', 'housing', 'leisure'],
      start_month: '2026-11-01',
      threshold: '20',
    })
    await waitFor(() => expect(screen.queryByTestId('settle-split-form')).toBeNull())

    // Mark the proposal as paid in cash.
    const actions = screen.getByTestId('settle-actions')
    await user.click(within(actions).getByRole('button', { name: /Отметить/ }))
    await waitFor(() => expect(calls.some((c) => c.url === '/api/settle/entries')).toBe(true))
    expect(calls.find((c) => c.url === '/api/settle/entries')?.body).toMatchObject({
      kind: 'transfer',
      payer_id: ME,
      payee_id: SPOUSE,
      amount: '400.00',
    })

    // An adjustment in Олег's favour.
    await user.click(screen.getByTestId('settle-add'))
    const form = await screen.findByTestId('settle-adjust')
    await user.click(within(form).getByRole('button', { name: /В чью пользу/ }))
    await user.click(await screen.findByRole('option', { name: 'Олег' }))
    await user.type(within(form).getByLabelText('Сумма, €'), '25,50')
    await user.type(within(form).getByLabelText(/Заметка/), 'Подарок')
    await user.click(within(form).getByRole('button', { name: 'Сохранить' }))
    await waitFor(() => expect(calls.filter((c) => c.url === '/api/settle/entries').length).toBe(2))
    expect(calls.filter((c) => c.url === '/api/settle/entries')[1]?.body).toMatchObject({
      kind: 'adjustment',
      payer_id: SPOUSE,
      payee_id: ME,
      amount: '25.50',
      note: 'Подарок',
    })

    // My bookings: only mine, with an override.
    await user.click(screen.getByText('Мои покупки за месяц'))
    const booking = await screen.findByTestId('settle-booking')
    expect(booking).toHaveTextContent('REWE')
    expect(booking).toHaveTextContent('общий расход')
    await user.click(within(booking).getByRole('button', { name: /Как считать/ }))
    await user.click(await screen.findByRole('option', { name: 'не считать' }))
    await waitFor(() =>
      expect(calls.find((c) => c.url === `/api/settle/bookings/${T1}/override`)?.body).toEqual({
        mode: 'exclude',
      }),
    )
    await user.click(within(actions).getByRole('button', { name: /Проверить сейчас/ }))
    await waitFor(() => expect(calls.some((c) => c.url === '/api/settle/check')).toBe(true))
  })

  it('removes an own bank transfer only after the dialog says what stays', async () => {
    const removed: string[] = []
    server.use(
      http.get('*/api/settle', () => HttpResponse.json(overview())),
      http.get('*/api/finance/categories', () => HttpResponse.json(categories)),
      http.delete('*/api/settle/entries/:id', ({ params }) => {
        removed.push(String(params.id))
        return new HttpResponse(null, { status: 204 })
      }),
    )
    const { user } = renderApp({ modules: [settleModule], path: `/plan/settle?entry=${E1}` })
    const drawer = await screen.findByTestId('settle-entry-drawer')
    const button = within(drawer).getByRole('button', { name: 'Удалить' })
    await user.click(button)
    await cancelIn(user, /^Удалить запись на 50,00\s€ от 05\.11\.2026\?$/)
    expect(removed).toEqual([])
    await user.click(button)
    await confirmIn(
      user,
      /^Удалить запись на 50,00\s€ от 05\.11\.2026\?$/,
      'Удалить',
      'Перевод останется в банке, но больше не будет учитываться во взаиморасчёте.',
    )
    await waitFor(() => expect(removed).toEqual([E1]))
  })

  it('opens only own entries for removal', async () => {
    server.use(http.get('*/api/settle', () => HttpResponse.json(overview())))
    renderApp({ modules: [settleModule], path: `/plan/settle?entry=${E2}` })
    const drawer = await screen.findByTestId('settle-entry-drawer')
    expect(drawer).toHaveTextContent('учтён один раз')
    expect(within(drawer).queryByTestId('settle-entry-remove')).toBeNull()
  })

  it('says when all is square, in English, with the income split explained', async () => {
    meInEnglish()
    server.use(
      http.get('*/api/settle', () =>
        HttpResponse.json(
          withoutProposal({
            settings: { ...overview().settings, mode: 'income', configured: false },
            share_reason: 'income_missing',
            balance: { amount: '0.00', settled: true },
            months: [],
            entries: [],
            accounts: [],
          }),
        ),
      ),
    )
    renderApp({ modules: [settleModule], path: '/plan/settle', locale: 'en' })
    expect(await screen.findByTestId('settle-headline')).toHaveTextContent('All square')
    expect(screen.getByTestId('settle-split')).toHaveTextContent('no payslips for You, Олег')
    expect(screen.getByTestId('settle-months')).toHaveTextContent('No shared costs since')
    expect(screen.getByTestId('settle-accounts')).toHaveTextContent('No shared accounts')
    expect(screen.queryByTestId('settle-proposal')).toBeNull()
    expect(screen.getByTestId('settle-unconfigured')).toHaveTextContent('no transfer reminders')
  })

  // The settle gate (ADR 0008 §5): a household of one gets settle_needs_two_adults, and the page
  // says so instead of an error or an empty ledger.
  it('says settling up needs two adults in a household of one', async () => {
    server.use(
      http.get('*/api/settle', () =>
        HttpResponse.json(
          {
            type: 'about:blank',
            title: 'Conflict',
            status: 409,
            code: 'settle_needs_two_adults',
            detail: 'settling up needs a household of at least two adults',
          },
          { status: 409 },
        ),
      ),
    )
    renderApp({ modules: [settleModule], path: '/plan/settle' })
    expect(await screen.findByTestId('settle-gate')).toHaveTextContent('Нужны двое взрослых')
    expect(screen.queryByRole('alert')).toBeNull()
    expect(screen.queryByTestId('settle-tracker')).toBeNull()
    expect(screen.queryByTestId('settle-edit-split')).toBeNull()
    expect(screen.queryByTestId('settle-add')).toBeNull()
  })

  // N-way (ADR 0008 §5, H7): three adults see each member's balance, the plan of transfers, their
  // own due transfer as the settle-up, the fixed split as three shares, and an adjustment names at
  // whose expense it is.
  it('settles a household of three by the transfer plan', async () => {
    const THIRD = '00000000-0000-0000-0000-000000000003'
    const base = overview()
    const three = {
      ...withoutProposal({}),
      settings: {
        ...base.settings,
        fixed_user_id: ME,
        fixed_pct: '20.00',
        fixed_shares: [
          { member_id: ME, pct: '20.00' },
          { member_id: SPOUSE, pct: '50.00' },
          { member_id: THIRD, pct: '30.00' },
        ],
      },
      members: [
        { ...base.members[0], share_pct: '20.00', net: '-300.00' },
        { ...base.members[1], share_pct: '50.00', net: '310.00' },
        {
          id: THIRD,
          name: 'Ира',
          me: false,
          share_pct: '30.00',
          income_known: false,
          net: '-10.00',
        },
      ],
      balance: { amount: '0.00', settled: false },
      transfers: [
        { payer_id: ME, payee_id: SPOUSE, amount: '300.00', due: true },
        { payer_id: THIRD, payee_id: SPOUSE, amount: '10.00', due: false },
      ],
    } as unknown as Overview
    const calls: { url: string; body: unknown }[] = []
    server.use(
      http.get('*/api/settle', () => HttpResponse.json(three)),
      http.get('*/api/finance/categories', () => HttpResponse.json(categories)),
      http.put('*/api/settle/settings', async ({ request }) => {
        calls.push({ url: '/api/settle/settings', body: await request.json() })
        return HttpResponse.json(three.settings)
      }),
      http.post('*/api/settle/entries', async ({ request }) => {
        calls.push({ url: '/api/settle/entries', body: await request.json() })
        return HttpResponse.json(base.entries[0], { status: 201 })
      }),
    )
    const { user } = renderApp({ modules: [settleModule], path: '/plan/settle' })
    expect(await screen.findByTestId('settle-headline')).toHaveTextContent('Вы должны всего 300,00')
    expect(screen.getByTestId('settle-transfer')).toHaveTextContent('Перевести 300,00 € — Олег')
    expect(screen.queryByTestId('settle-proposal')).toBeNull()
    const plan = screen.getByTestId('settle-plan')
    expect(within(plan).getAllByTestId('settle-net')).toHaveLength(3)
    const ts = within(plan).getAllByTestId('settle-plan-transfer')
    expect(ts).toHaveLength(2)
    expect(ts[0]).toHaveTextContent('Вы → Олег')
    expect(ts[1]).toHaveTextContent('Ира → Олег')
    expect(ts[1]).toHaveTextContent('ниже порога')

    // Mark the due transfer as paid.
    await user.click(
      within(screen.getByTestId('settle-actions')).getByRole('button', { name: /Отметить/ }),
    )
    await waitFor(() => expect(calls.some((c) => c.url === '/api/settle/entries')).toBe(true))
    expect(calls.find((c) => c.url === '/api/settle/entries')?.body).toMatchObject({
      kind: 'transfer',
      payer_id: ME,
      payee_id: SPOUSE,
      amount: '300.00',
    })

    // The split: three shares; a sum other than 100 is refused before sending.
    await user.click(screen.getByTestId('settle-split-edit'))
    const split = await screen.findByTestId('settle-split-form')
    expect(within(split).getAllByTestId('settle-share')).toHaveLength(3)
    const ira = within(split).getByLabelText('Ира')
    await user.clear(ira)
    await user.type(ira, '29')
    await user.click(within(split).getByRole('button', { name: 'Сохранить' }))
    expect(await within(split).findByRole('alert')).toHaveTextContent('Доли в сумме 99 %')
    expect(calls.some((c) => c.url === '/api/settle/settings')).toBe(false)
    await user.clear(ira)
    await user.type(ira, '30')
    await user.click(within(split).getByRole('button', { name: 'Сохранить' }))
    await waitFor(() => expect(calls.some((c) => c.url === '/api/settle/settings')).toBe(true))
    const body = calls.find((c) => c.url === '/api/settle/settings')?.body as Record<
      string,
      unknown
    >
    expect(body.fixed_user_id).toBeUndefined()
    expect(body.fixed_shares).toEqual([
      { member_id: ME, pct: '20' },
      { member_id: SPOUSE, pct: '50' },
      { member_id: THIRD, pct: '30' },
    ])
    await waitFor(() => expect(screen.queryByTestId('settle-split-form')).toBeNull())

    // An adjustment in my favour at Ира's expense.
    await user.click(screen.getByTestId('settle-add'))
    const form = await screen.findByTestId('settle-adjust')
    await user.click(within(form).getByRole('button', { name: /За чей счёт/ }))
    await user.click(await screen.findByRole('option', { name: 'Ира' }))
    await user.type(within(form).getByLabelText('Сумма, €'), '12')
    await user.click(within(form).getByRole('button', { name: 'Сохранить' }))
    await waitFor(() => expect(calls.filter((c) => c.url === '/api/settle/entries').length).toBe(2))
    expect(calls.filter((c) => c.url === '/api/settle/entries')[1]?.body).toMatchObject({
      kind: 'adjustment',
      payer_id: ME,
      payee_id: THIRD,
      amount: '12',
    })
  })

  it('reads categories and months like the server', () => {
    expect(counted(['housing'], 'housing.rent')).toBe(true)
    expect(counted(['housing'], 'housingx')).toBe(false)
    expect(monthStart('2026-11-21')).toBe('2026-11-01')
  })
})
