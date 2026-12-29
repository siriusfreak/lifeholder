import { screen, waitFor, within } from '@testing-library/react'
import { HttpResponse, http } from 'msw'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { components } from '../../api/gen/networth.ts'
import { cancelIn, confirmIn } from '../../test/confirm.ts'
import { server, setupMswServer, testMe } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { chooseScope } from '../../test/shell.ts'
import { wholeMoney } from './NetworthPage.tsx'
import { exposureRows, rest, sharePct } from './queries.ts'

setupMswServer()

type S = components['schemas']
type Overview = S['Overview']
type Item = S['Item']

const ME = testMe.id
const PARTNER = '00000000-0000-0000-0000-000000000002'
const JOINT = '00000000-0000-4000-8000-00000000a001'
const TG = '00000000-0000-4000-8000-00000000a002'
const SOFA = '00000000-0000-4000-8000-00000000a003'
const CAR = '00000000-0000-4000-8000-00000000a004'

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

const item = (over: Partial<Item>): Item => ({
  kind: 'bank',
  id: JOINT,
  name: 'Gemeinschaftskonto',
  detail: 'Muster Bank',
  sub_kind: 'checking',
  mine: true,
  shared: false,
  include_household: false,
  covered: false,
  estimated: false,
  unreliable: false,
  held: true,
  value: '0.00',
  class: 'cash',
  my_pct: '100.00',
  my_value: '0.00',
  shares: [],
  ...over,
})

function overview(over: Partial<Overview> = {}): Overview {
  return {
    view: 'mine',
    as_of: '2026-11-21',
    totals: {
      ...zero,
      cash: '1000.00',
      savings: '10000.00',
      assets: '8000.00',
      liabilities: '300.00',
      assets_total: '19000.00',
      net: '18700.00',
    },
    opt_in: zero,
    partner_opt_in: '0.00',
    members: [],
    household: [
      { user_id: ME, name: 'Anna', me: true },
      { user_id: PARTNER, name: 'Boris', me: false },
    ],
    items: [
      item({
        shared: true,
        value: '2000.00',
        my_pct: '50.00',
        my_value: '1000.00',
        shares: [
          { user_id: ME, pct: '50.00' },
          { user_id: PARTNER, pct: '50.00' },
        ],
      }),
      item({
        id: TG,
        name: 'Tagesgeld',
        sub_kind: 'savings',
        class: 'savings',
        value: '10000.00',
        my_value: '10000.00',
      }),
      item({
        kind: 'asset',
        id: CAR,
        name: 'Golf',
        detail: '',
        sub_kind: 'car',
        class: 'assets',
        value: '8000.00',
        my_value: '8000.00',
      }),
      item({
        kind: 'liability',
        id: SOFA,
        name: 'Sofa',
        detail: 'Klarna',
        sub_kind: 'installment',
        class: 'liabilities',
        value: '-300.00',
        my_value: '-300.00',
        paid: 2,
        behind: 1,
        installments: 3,
        installment: '150.00',
        debt_free_on: '2026-12-01',
        effective_rate: '0.00',
      }),
    ],
    history: [
      {
        month: '2026-10-01',
        as_of: '2026-10-31',
        assets: '18500.00',
        liabilities: '450.00',
        net: '18050.00',
        estimated: false,
      },
      {
        month: '2026-11-01',
        as_of: '2026-11-21',
        assets: '19000.00',
        liabilities: '300.00',
        net: '18700.00',
        estimated: true,
      },
    ],
    terms: [],
    suggestions: [
      {
        creditor: 'Ratenkauf Muster',
        match_text: 'Ratenkauf Muster',
        installment: '49.90',
        first_paid: '2026-09-15',
        last_paid: '2026-11-15',
        paid: 3,
        account_id: JOINT,
        shared: true,
      },
    ],
    exposure: [
      { currency: 'EUR', value: '18000.00', pct: '94.7' },
      { currency: 'USD', value: '700.00', pct: '3.7' },
      { currency: 'CHF', value: '300.00', pct: '1.6' },
    ],
    excluded: 0,
    estimated: false,
    pending: false,
    ...over,
  }
}

describe('NetworthPage', () => {
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(new Date('2026-11-21T09:00:00'))
  })
  afterEach(() => vi.useRealTimers())

  it('follows the shell scope instead of a switcher of its own', async () => {
    const views: string[] = []
    server.use(
      http.get('*/api/networth', ({ request }) => {
        const view = new URL(request.url).searchParams.get('view') ?? ''
        views.push(view)
        return HttpResponse.json(
          overview({
            view: view === 'mine' ? 'mine' : 'household',
            members: [
              {
                user_id: ME,
                name: 'Anna',
                me: true,
                shared: '1000.00',
                opt_in: '0.00',
                opt_in_known: true,
                net: '1000.00',
              },
            ],
          }),
        )
      }),
    )
    const { user } = renderApp({ path: '/plan/networth' })
    // «Все» is the caller's own view (their private items stay): the spouse's private items are
    // never summed, so it can add nothing to it.
    await screen.findByTestId('networth-kpis')
    expect(views.at(-1)).toBe('mine')
    expect(screen.queryByTestId('networth-view')).toBeNull()
    // «Общие» is the household's, with each member's part.
    await chooseScope(user, 'Общие')
    await waitFor(() => expect(views.at(-1)).toBe('household'))
    expect(await screen.findByTestId('networth-members')).toHaveTextContent('Anna')
    await chooseScope(user, 'Мои')
    await waitFor(() => expect(views.at(-1)).toBe('mine'))
    await waitFor(() => expect(screen.queryByTestId('networth-members')).toBeNull())
  })

  it('names the accounts the bank reports no balance for, also when nothing else is there', async () => {
    server.use(
      http.get('*/api/networth', () =>
        HttpResponse.json({
          ...overview({ items: [], excluded: 2 }),
          excluded_names: ['Sparkasse Giro', 'Muster Tagesgeld'],
        }),
      ),
    )
    renderApp({ path: '/plan/networth' })
    expect(await screen.findByTestId('networth-excluded')).toHaveTextContent(
      'Не учтены: Sparkasse Giro, Muster Tagesgeld',
    )
    expect(screen.getByTestId('networth-items')).toHaveTextContent(
      'по счетам Sparkasse Giro, Muster Tagesgeld банк не сообщил баланс',
    )
  })

  it('shows the figures, the classes with their sums, the history table and the currencies', async () => {
    server.use(http.get('*/api/networth', () => HttpResponse.json(overview())))
    renderApp({ path: '/plan/networth?scope=mine' })
    const kpis = await screen.findByTestId('networth-kpis')
    expect(kpis).toHaveTextContent(/18\s700,00/)
    // The month's change against the end of October.
    expect(kpis).toHaveTextContent(/\+650,00/)
    const list = screen.getByTestId('networth-items')
    for (const g of ['Счета', 'Сбережения', 'Имущество', 'Долги']) expect(list).toHaveTextContent(g)
    const rows = within(list).getAllByTestId('networth-item')
    // «Мои»: the caller's part of a shared account.
    expect(rows[0]).toHaveTextContent('50 %')
    expect(rows[0]).toHaveTextContent(/1\s000,00/)
    expect(rows[3]).toHaveTextContent('оплачено 2 из 3')
    expect(rows[3]).toHaveTextContent('просрочено 1')
    const table = screen.getByTestId('networth-history-table')
    expect(table).toHaveTextContent('оценка')
    expect(await screen.findByTestId('networth-line')).toBeInTheDocument()
    expect(screen.getByTestId('networth-exposure-USD')).toHaveTextContent('3,7 %')
    expect(screen.getByTestId('networth-exposure-other')).toHaveTextContent('Прочие (CHF)')
  })

  it('opens a shared account and saves the shares; a private one opts in', async () => {
    const shares: unknown[] = []
    const optIn: unknown[] = []
    server.use(
      http.get('*/api/networth', () => HttpResponse.json(overview())),
      http.put('*/api/networth/shares/:kind/:id', async ({ request, params }) => {
        shares.push({ ...params, ...((await request.json()) as object) })
        return new HttpResponse(null, { status: 204 })
      }),
      http.put('*/api/networth/opt-in/:kind/:id', async ({ request, params }) => {
        optIn.push({ ...params, ...((await request.json()) as object) })
        return new HttpResponse(null, { status: 204 })
      }),
    )
    const { user } = renderApp({ path: `/plan/networth?scope=mine&item=bank:${JOINT}` })
    const drawer = await screen.findByTestId('networth-drawer')
    expect(within(drawer).getByRole('heading', { name: 'Gemeinschaftskonto' })).toBeInTheDocument()
    const pct = within(drawer).getByLabelText('Ваша доля, %')
    await user.clear(pct)
    await user.type(pct, '70')
    expect(drawer).toHaveTextContent('Доля супруга(и): 30 %')
    await user.click(within(drawer).getByTestId('networth-shares-save'))
    await waitFor(() =>
      expect(shares.at(-1)).toMatchObject({
        kind: 'bank',
        id: JOINT,
        shares: [
          { user_id: ME, pct: '70' },
          { user_id: PARTNER, pct: '30' },
        ],
      }),
    )

    await user.click(within(drawer).getByRole('button', { name: 'Следующая запись' }))
    await waitFor(() => expect(drawer).toHaveTextContent('Tagesgeld'))
    await user.click(within(drawer).getByRole('switch', { name: 'Учитывать в семейном' }))
    await waitFor(() =>
      expect(optIn.at(-1)).toMatchObject({ kind: 'bank', id: TG, include_household: true }),
    )
  })

  it('shows a debt’s schedule, changes it and deletes it after the question', async () => {
    const updated: Record<string, unknown>[] = []
    const deleted: string[] = []
    server.use(
      http.get('*/api/networth', () => HttpResponse.json(overview())),
      http.get('*/api/networth/liabilities/:id', () =>
        HttpResponse.json({
          liability: {
            id: SOFA,
            mine: true,
            kind: 'installment',
            name: 'Sofa',
            creditor: 'Klarna',
            match_text: 'Klarna',
            principal: '900.00',
            annual_rate: '0',
            installments: 3,
            installment_amount: '300.00',
            first_due: '2026-10-01',
            shared: false,
            include_household: false,
            note: '',
          },
          installment: '300.00',
          effective_rate: '0.00',
          total_interest: '0.00',
          debt_free_on: '2026-12-01',
          matched: true,
          rows: [
            {
              n: 1,
              due: '2026-10-01',
              payment: '300.00',
              interest: '0.00',
              principal: '300.00',
              balance: '600.00',
              paid_on: '2026-10-01',
            },
            {
              n: 2,
              due: '2026-11-01',
              payment: '300.00',
              interest: '0.00',
              principal: '300.00',
              balance: '300.00',
            },
          ],
        }),
      ),
      http.put('*/api/networth/liabilities/:id', async ({ request, params }) => {
        updated.push({ id: params.id, ...((await request.json()) as object) })
        return HttpResponse.json({ id: SOFA })
      }),
      http.delete('*/api/networth/liabilities/:id', ({ params }) => {
        deleted.push(String(params.id))
        return new HttpResponse(null, { status: 204 })
      }),
    )
    const { user } = renderApp({ path: `/plan/networth?scope=mine&item=liability:${SOFA}` })
    const drawer = await screen.findByTestId('networth-drawer')
    await user.click(within(drawer).getByRole('tab', { name: /^График/ }))
    const schedule = await within(drawer).findByTestId('networth-schedule')
    expect(schedule).toHaveTextContent('01.10.2026')
    expect(schedule).toHaveTextContent('Оплачено')

    await user.click(within(drawer).getByTestId('networth-liability-edit'))
    const name = await screen.findByLabelText(/^Название/)
    await user.clear(name)
    await user.type(name, 'Sofa Wohnzimmer')
    await user.click(screen.getByTestId('networth-liability-form-save'))
    await waitFor(() =>
      expect(updated.at(-1)).toMatchObject({
        id: SOFA,
        kind: 'installment',
        name: 'Sofa Wohnzimmer',
        principal: '900.00',
        installments: 3,
        first_due: '2026-10-01',
      }),
    )

    await user.click(within(drawer).getByTestId('networth-delete'))
    await cancelIn(user, 'Удалить долг «Sofa»?')
    expect(deleted).toEqual([])
    await user.click(within(drawer).getByTestId('networth-delete'))
    await confirmIn(user, 'Удалить долг «Sofa»?', 'Удалить')
    await waitFor(() => expect(deleted).toEqual([SOFA]))
  })

  it('adds a suggested instalment purchase as a debt, filled in', async () => {
    const created: Record<string, unknown>[] = []
    server.use(
      http.get('*/api/networth', () => HttpResponse.json(overview())),
      http.post('*/api/networth/liabilities', async ({ request }) => {
        created.push((await request.json()) as Record<string, unknown>)
        return HttpResponse.json({ id: SOFA }, { status: 201 })
      }),
    )
    const { user } = renderApp({ path: '/plan/networth?scope=mine' })
    const strip = await screen.findByTestId('networth-suggestions')
    expect(strip).toHaveTextContent('Ratenkauf Muster')
    await user.click(within(strip).getByRole('button', { name: 'Добавить как долг' }))
    expect(await screen.findByLabelText(/^Название/)).toHaveValue('Ratenkauf Muster')
    await user.type(screen.getByLabelText(/^Сумма/), '600')
    await user.click(screen.getByTestId('networth-liability-form-save'))
    await waitFor(() =>
      expect(created.at(-1)).toMatchObject({
        name: 'Ratenkauf Muster',
        match_text: 'Ratenkauf Muster',
        principal: '600',
        annual_rate: '0',
        installment_amount: '49.90',
        first_due: '2026-09-15',
        shared: true,
      }),
    )
  })

  it('offers a rate on any own bank account, not only one classed as savings', async () => {
    server.use(
      http.get('*/api/networth', () =>
        HttpResponse.json(
          overview({ items: [item({ id: JOINT, value: '500.00', my_value: '500.00' })] }),
        ),
      ),
    )
    renderApp({ path: `/plan/networth?scope=mine&item=bank:${JOINT}` })
    const drawer = await screen.findByTestId('networth-drawer')
    expect(within(drawer).getByRole('tab', { name: /^Ставка/ })).toBeInTheDocument()
  })

  it('sets a savings account’s rate in its drawer', async () => {
    const terms: Record<string, unknown>[] = []
    server.use(
      http.get('*/api/networth', () => HttpResponse.json(overview())),
      http.put('*/api/networth/savings-terms/:id', async ({ request, params }) => {
        terms.push({ id: params.id, ...((await request.json()) as object) })
        return HttpResponse.json({ account_id: TG, rate: '3.5', note: '', shared: false })
      }),
    )
    const { user } = renderApp({ path: `/plan/networth?scope=mine&item=bank:${TG}` })
    const drawer = await screen.findByTestId('networth-drawer')
    await user.click(within(drawer).getByRole('tab', { name: /^Ставка/ }))
    expect(within(drawer).getByTestId('networth-term')).toHaveTextContent('Ставка не задана')
    await user.click(within(drawer).getByTestId('networth-term-edit'))
    await user.type(await screen.findByLabelText(/^Ставка, %/), '3,5')
    await user.click(screen.getByTestId('networth-term-form-save'))
    await waitFor(() => expect(terms.at(-1)).toMatchObject({ id: TG, rate: '3.5' }))
  })
})

describe('networth helpers', () => {
  it('reads a share, splits the rest exactly and drops whole cents', () => {
    expect(sharePct('70,5')).toBe('70.5')
    expect(sharePct('101')).toBeNull()
    expect(sharePct('-1')).toBeNull()
    expect(rest('70.5')).toBe('29.50')
    expect(rest('33.33')).toBe('66.67')
    expect(rest('100')).toBe('0')
    expect(wholeMoney('278 589,00 €')).toBe('278 589 €')
    expect(wholeMoney('€1,360.00')).toBe('€1,360')
    const rows = exposureRows(
      [
        { currency: 'USD', value: { amount: '700', currency: 'EUR' }, pct: '3.7' },
        { currency: 'EUR', value: { amount: '18000', currency: 'EUR' }, pct: '94.7' },
        { currency: 'GBP', value: { amount: '100', currency: 'EUR' }, pct: '0.5' },
        { currency: 'CHF', value: { amount: '200', currency: 'EUR' }, pct: '1.1' },
      ] as never,
      (l) => `other ${l}`,
    )
    expect(rows.map((r) => r.key)).toEqual(['EUR', 'USD', 'other'])
    expect(rows[2]).toMatchObject({ label: 'other GBP, CHF', value: 300 })
  })
})
