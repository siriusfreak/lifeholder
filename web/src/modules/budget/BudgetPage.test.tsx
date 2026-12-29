import { screen, waitFor, within } from '@testing-library/react'
import { HttpResponse, http } from 'msw'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { components } from '../../api/gen/budget.ts'
import type { components as Finance } from '../../api/gen/finance.ts'
import { cancelIn, confirmIn } from '../../test/confirm.ts'
import { meInEnglish } from '../../test/identity.ts'
import { server, setupMswServer, testMe } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { chooseScope } from '../../test/shell.ts'
import { periodMonth, probeDate } from './queries.ts'

setupMswServer()

type Overview = components['schemas']['Overview']

const E1 = '00000000-0000-4000-8000-0000000000e1'
const E2 = '00000000-0000-4000-8000-0000000000e2'
const P1 = '00000000-0000-4000-8000-0000000000f1'
const P2 = '00000000-0000-4000-8000-0000000000f2'
const M1 = '00000000-0000-4000-8000-0000000000d1'
const A1 = '00000000-0000-4000-8000-0000000000a1'
const A2 = '00000000-0000-4000-8000-0000000000a2'

const categories: Finance['schemas']['Category'][] = [
  {
    key: 'groceries',
    kind: 'expense',
    name_de: 'Lebensmittel',
    name_ru: 'Продукты',
    name_en: 'Groceries',
  },
  {
    key: 'groceries.supermarket',
    parent: 'groceries',
    kind: 'expense',
    name_de: 'Supermarkt',
    name_ru: 'Супермаркет',
    name_en: 'Supermarket',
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

function overview(over: Partial<Overview> = {}): Overview {
  return {
    settings: {
      period_mode: 'payday',
      anchor_day: 27,
      payday_person: 'partner',
      learned_on: '2026-11-01',
      saved: true,
    },
    period: {
      start: '2026-10-27',
      end: '2026-11-27',
      last_day: '2026-11-26',
      days: 31,
      days_left: 6,
      prev_date: '2026-10-26',
      next_date: '2026-11-27',
    },
    today: '2026-11-21',
    envelopes: [
      {
        id: E1,
        category_key: 'groceries',
        amount: '400.00',
        rollover: true,
        source: 'shared',
        is_shared: true,
        is_mine: false,
        carry: '50.00',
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
        source: 'mine',
        is_shared: false,
        is_mine: true,
        carry: '0.00',
        limit: '100.00',
        spent: '120.00',
        remaining: '-20.00',
        percent: 120,
        level: 'over',
      },
    ],
    pots: [
      {
        id: P1,
        name: 'Urlaub',
        target: '2000.00',
        target_date: '2027-06-30',
        account_id: A2,
        account_name: 'Tagesgeld ·1234',
        is_shared: false,
        is_mine: true,
        archived: false,
        saved_known: true,
        saved: '600.00',
        progress: 30,
        monthly_need: '175.00',
        months_left: 8,
        done: false,
        moves: [],
      },
      {
        id: P2,
        name: 'Weihnachten',
        target: '500.00',
        is_shared: true,
        is_mine: true,
        archived: false,
        saved_known: true,
        saved: '150.00',
        progress: 30,
        monthly_need: '0.00',
        done: false,
        moves: [{ id: M1, day: '2026-11-01', amount: '150.00', note: 'Start', is_mine: true }],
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
    accounts: [
      { id: A1, name: 'Mein Konto', kind: 'checking', is_shared: false, is_mine: true },
      { id: A2, name: 'Tagesgeld ·1234', kind: 'savings', is_shared: false, is_mine: true },
    ],
    totals: { budgeted: '550.00', spent: '500.00', monthly_need: '175.00' },
    ...over,
  }
}

describe('budget period anchor', () => {
  it('asks three days after the anchor day and names a period by the month it starts in', () => {
    expect(probeDate(2026, 11, 1)).toBe('2026-11-04')
    expect(probeDate(2026, 10, 27)).toBe('2026-10-30')
    // 31 → the month's last day; the probe may fall in the next month, before its own start.
    expect(probeDate(2026, 11, 31)).toBe('2026-12-03')
    expect(periodMonth('2026-10-27', 27)).toEqual({ year: 2026, month: 10 })
    // A pay day on a Sunday moved the start back into the month before.
    expect(periodMonth('2026-10-30', 1)).toEqual({ year: 2026, month: 11 })
    expect(periodMonth('2026-11-27', 30)).toEqual({ year: 2026, month: 11 })
  })
})

describe('BudgetPage', () => {
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(new Date('2026-11-21T09:00:00'))
    server.use(http.get('*/api/finance/categories', () => HttpResponse.json(categories)))
  })
  afterEach(() => vi.useRealTimers())

  it('shows the anchored period, the figures, the envelopes in their groups, the allowance and pots', async () => {
    const asked: string[] = []
    server.use(
      http.get('*/api/budget/overview', ({ request }) => {
        asked.push(new URL(request.url).searchParams.get('date') ?? '')
        return HttpResponse.json(overview())
      }),
    )
    const { user, router } = renderApp({ path: '/plan/budget' })
    // The pay day is the 27th: the picker names the period by its days.
    expect(await screen.findByTestId('budget-period-picker')).toHaveTextContent(
      /27 окт – 26 нояб 2026/,
    )
    const kpis = screen.getByTestId('budget-kpis')
    expect(kpis).toHaveTextContent(/550,00/)
    expect(kpis).toHaveTextContent('91 % плана')
    expect(kpis).toHaveTextContent(/на 6 дн\., до 26\.11\.2026/)

    const list = screen.getByTestId('budget-envelopes')
    await waitFor(() => expect(list).toHaveTextContent('Продукты'))
    expect(list).toHaveTextContent('Общие')
    expect(list).toHaveTextContent('Только мои')
    const rows = within(list).getAllByTestId('budget-envelope')
    expect(rows[0]).toHaveTextContent('с прошлых периодов 50,00 €')
    expect(rows[1]).toHaveTextContent('Кафе и рестораны')
    expect(rows[1]).toHaveTextContent('120 %')
    expect(within(rows[1] as HTMLElement).getByRole('progressbar')).toHaveAttribute(
      'aria-valuenow',
      '100',
    )
    expect(screen.getByTestId('budget-allowance-of')).toHaveTextContent('75,50 € из 200,00 €')
    expect(screen.getByTestId('budget-allowance-partner')).toHaveTextContent('Партнёр не делится')
    const pots = screen.getAllByTestId('budget-pot')
    expect(pots[0]).toHaveTextContent('600,00 € из 2 000,00 €')
    expect(pots[0]).toHaveTextContent('175,00 € в месяц до 30.06.2027')

    // The previous period: October's, asked three days after its anchor.
    await user.click(screen.getByRole('button', { name: 'Предыдущий период' }))
    await waitFor(() => expect(asked).toContain('2026-09-30'))
    expect(router.state.location.search).toBe('?period=2026-09')
    // The current one writes nothing.
    await user.click(screen.getByRole('button', { name: 'Следующий период' }))
    await waitFor(() => expect(router.state.location.search).toBe(''))
  })

  it('goes one period ahead at most, keeps the URL to that and names the server’s days', async () => {
    server.use(
      http.get('*/api/budget/overview', () =>
        HttpResponse.json(
          // A pay day on Sunday 25.10 moved the period's start back to Friday 23.10.
          overview({
            period: { ...overview().period, start: '2026-10-23', last_day: '2026-11-24' },
          }),
        ),
      ),
    )
    const { user, router } = renderApp({ path: '/plan/budget' })
    const picker = await screen.findByTestId('budget-period-picker')
    await waitFor(() => expect(picker).toHaveTextContent(/23 окт – 24 нояб 2026/))
    // On the 21st the period from the 27th is still October's: November is one ahead, December none.
    const next = screen.getByRole('button', { name: 'Следующий период' })
    await user.click(next)
    await waitFor(() => expect(router.state.location.search).toBe('?period=2026-11'))
    expect(screen.getByRole('button', { name: 'Следующий период' })).toBeDisabled()
    for (const bad of ['2030-01', 'garbage', '2026-13']) {
      const r = renderApp({ path: `/plan/budget?period=${bad}` })
      await waitFor(() => expect(r.router.state.location.search).toBe(''))
      r.unmount()
    }
  })

  it('opens an envelope with its bookings linking to Деньги, and edits and deletes it', async () => {
    const asked: URLSearchParams[] = []
    const updated: Record<string, unknown>[] = []
    const deleted: string[] = []
    server.use(
      http.get('*/api/budget/overview', () => HttpResponse.json(overview())),
      http.get('*/api/finance/transactions', ({ request }) => {
        asked.push(new URL(request.url).searchParams)
        return HttpResponse.json({
          items: [
            {
              id: '00000000-0000-4000-8000-00000000b001',
              owner_id: testMe.id,
              is_mine: true,
              visibility: 'private',
              account_id: A1,
              account_name: 'Mein Konto',
              booking_date: '2026-11-12',
              amount: { amount: '-42.10', currency: 'EUR' },
              counterparty: 'Bistro Muster',
              display_name: 'Bistro Muster',
              receipt_count: 0,
              purpose: '',
              merchant: '',
              category: 'dining',
              needs_review: false,
              is_transfer: false,
              source: 'csv',
              created_at: '2026-11-12T10:00:00Z',
            },
          ],
          next_cursor: null,
        })
      }),
      http.put('*/api/budget/envelopes/:id', async ({ request, params }) => {
        updated.push({ id: params.id, ...((await request.json()) as object) })
        return HttpResponse.json(overview().envelopes[1])
      }),
      http.delete('*/api/budget/envelopes/:id', ({ params }) => {
        deleted.push(String(params.id))
        return new HttpResponse(null, { status: 204 })
      }),
    )
    const { user, router } = renderApp({ path: `/plan/budget?env=${E2}` })
    const drawer = await screen.findByTestId('budget-env-drawer')
    expect(within(drawer).getByRole('heading', { name: 'Кафе и рестораны' })).toBeInTheDocument()
    expect(drawer).toHaveTextContent('перерасход 20,00 €')
    const tx = await within(drawer).findByTestId('budget-env-tx')
    expect(tx).toHaveTextContent('Bistro Muster')
    expect(tx.getAttribute('href')).toContain(
      'open=transaction%3A00000000-0000-4000-8000-00000000b001',
    )
    // A private envelope that counts the caller's own accounts asks for those, in the period.
    expect(asked[0]?.get('scope')).toBe('mine')
    expect(asked[0]?.get('category')).toBe('dining')
    expect(asked[0]?.get('from')).toBe('2026-10-27')
    expect(asked[0]?.get('to')).toBe('2026-11-26')

    await user.click(within(drawer).getByTestId('budget-env-edit'))
    const limit = await screen.findByLabelText(/^Лимит на период/)
    await user.clear(limit)
    await user.type(limit, '130')
    await user.click(screen.getByTestId('budget-envelope-form-save'))
    await waitFor(() =>
      expect(updated.at(-1)).toMatchObject({ id: E2, amount: '130', source: 'mine' }),
    )

    await user.click(within(drawer).getByTestId('budget-envelope-delete'))
    await cancelIn(user, 'Удалить конверт «Кафе и рестораны»?')
    expect(deleted).toEqual([])
    await user.click(within(drawer).getByTestId('budget-envelope-delete'))
    await confirmIn(user, 'Удалить конверт «Кафе и рестораны»?', 'Удалить')
    await waitFor(() => expect(deleted).toEqual([E2]))
    await waitFor(() => expect(router.state.location.search).toBe(''))
  })

  it('a partner’s private envelope is not the caller’s to edit', async () => {
    server.use(http.get('*/api/budget/overview', () => HttpResponse.json(overview())))
    const env = overview().envelopes[0]
    if (!env) throw new Error('fixture')
    server.use(
      http.get('*/api/budget/overview', () =>
        HttpResponse.json(
          overview({ envelopes: [{ ...env, is_shared: false, is_mine: false, source: 'mine' }] }),
        ),
      ),
      http.get('*/api/finance/transactions', () =>
        HttpResponse.json({ items: [], next_cursor: null }),
      ),
    )
    renderApp({ path: `/plan/budget?env=${E1}` })
    const drawer = await screen.findByTestId('budget-env-drawer')
    expect(drawer).toHaveTextContent('Это конверт партнёра')
    expect(within(drawer).queryByTestId('budget-env-edit')).toBeNull()
    expect(screen.queryByTestId('budget-envelope-edit')).toBeNull()
  })

  it('saves the allowance, puts money into a pot and deletes a move after the dialog', async () => {
    const allowances: unknown[] = []
    const moves: unknown[] = []
    const deleted: string[] = []
    server.use(
      http.get('*/api/budget/overview', () => HttpResponse.json(overview())),
      http.put('*/api/budget/allowance', async ({ request }) => {
        allowances.push(await request.json())
        return HttpResponse.json(overview().allowance)
      }),
      http.post('*/api/budget/pots/:id/moves', async ({ request, params }) => {
        moves.push({ id: params.id, ...((await request.json()) as object) })
        return HttpResponse.json(overview().pots[1]?.moves[0], { status: 201 })
      }),
      http.delete('*/api/budget/pots/:id/moves/:move', ({ params }) => {
        deleted.push(`${params.id}/${params.move}`)
        return new HttpResponse(null, { status: 204 })
      }),
    )
    const { user } = renderApp({ path: '/plan/budget' })
    await user.click(await screen.findByTestId('budget-allowance-edit'))
    await user.click(
      await screen.findByRole('checkbox', { name: 'Показывать партнёру итог «X из Y»' }),
    )
    await user.click(screen.getByTestId('budget-allowance-form-save'))
    await waitFor(() =>
      expect(allowances.at(-1)).toMatchObject({ amount: '200.00', share_total: true }),
    )

    // The linked pot holds its account's balance; the virtual one takes moves.
    const pots = screen.getAllByTestId('budget-pot')
    await user.click(within(pots[0] as HTMLElement).getByRole('button'))
    const first = await screen.findByTestId('budget-pot-drawer')
    expect(first).toHaveTextContent('баланс счёта «Tagesgeld ·1234»')
    expect(within(first).queryByTestId('budget-pot-move')).toBeNull()
    await user.click(within(first).getByRole('button', { name: 'Следующая запись' }))
    const drawer = await screen.findByTestId('budget-pot-drawer')
    await waitFor(() => expect(drawer).toHaveTextContent('Weihnachten'))
    await user.click(within(drawer).getByTestId('budget-pot-move'))
    await user.type(await screen.findByLabelText(/^Сумма, €/), '25')
    await user.click(screen.getByTestId('budget-move-form-save'))
    await waitFor(() => expect(moves).toContainEqual({ id: P2, amount: '25' }))

    await user.click(within(drawer).getByRole('button', { name: 'Удалить движение' }))
    await confirmIn(user, /^Удалить движение на 150,00\s€ от 01\.11\.2026\?$/, 'Удалить')
    await waitFor(() => expect(deleted).toEqual([`${P2}/${M1}`]))
  })

  it('sets the period up in «⚙ Настроить», not on the page', async () => {
    const settings: unknown[] = []
    server.use(
      http.get('*/api/budget/overview', () => HttpResponse.json(overview())),
      http.put('*/api/budget/settings', async ({ request }) => {
        settings.push(await request.json())
        return HttpResponse.json(overview().settings)
      }),
    )
    const { user, router } = renderApp({ path: '/plan/budget' })
    await screen.findByTestId('budget-envelopes')
    expect(screen.queryByTestId('budget-settings')).toBeNull()
    await user.click(screen.getByTestId('hub-configure'))
    expect(new URLSearchParams(router.state.location.search).get('configure')).toBe('period')
    const set = await screen.findByTestId('budget-settings')
    expect(within(set).getByTestId('budget-payday')).toHaveTextContent('27-е')
    await user.click(within(set).getByTestId('budget-settings-save'))
    await waitFor(() =>
      expect(settings).toContainEqual({
        period_mode: 'payday',
        anchor_day: 27,
        payday_person: 'partner',
      }),
    )
  })

  it('offers the hub’s «⚙ Настроить» on Бюджет and Прогноз only, each with its own part', async () => {
    server.use(http.get('*/api/budget/overview', () => HttpResponse.json(overview())))
    const r = renderApp({ path: '/plan/forecast' })
    expect(await screen.findByTestId('hub-configure')).toHaveAttribute(
      'href',
      expect.stringContaining('configure=thresholds'),
    )
    r.unmount()
    renderApp({ path: '/plan/settle' })
    expect(await screen.findByTestId('hub-tabs')).toBeInTheDocument()
    expect(screen.queryByTestId('hub-configure')).toBeNull()
  })

  it('shows the partner total in English and the empty states', async () => {
    meInEnglish()
    server.use(
      http.get('*/api/budget/overview', () => {
        const { allowance: _, ...rest } = overview({ envelopes: [], pots: [] })
        return HttpResponse.json({
          ...rest,
          settings: { period_mode: 'month', anchor_day: 1, saved: false },
          period: {
            start: '2026-11-01',
            end: '2026-12-01',
            last_day: '2026-11-30',
            days: 30,
            days_left: 10,
            prev_date: '2026-10-31',
            next_date: '2026-12-01',
          },
          partner_allowance: {
            amount: '150.00',
            spent: '160.00',
            percent: 106,
            level: 'over',
            period_start: '2026-11-01',
            period_end: '2026-12-01',
            updated_at: '2026-11-20T07:45:00Z',
          },
        })
      }),
    )
    renderApp({ path: '/plan/budget', locale: 'en' })
    expect(await screen.findByTestId('budget-envelopes')).toHaveTextContent('No envelopes yet')
    // A calendar month is named as one.
    expect(screen.getByTestId('budget-period-picker')).toHaveTextContent('November 2026')
    expect(screen.getByTestId('budget-pots')).toHaveTextContent('No pots yet')
    expect(screen.getByTestId('budget-allowance-mine')).toHaveTextContent('No allowance set')
    const partner = screen.getByTestId('budget-allowance-partner')
    expect(partner).toHaveTextContent('€160.00 of €150.00')
    expect(partner).toHaveTextContent('period 01/11/2026 – 30/11/2026')
  })

  it('narrows the envelopes and the totals to Мои / Общие', async () => {
    server.use(http.get('*/api/budget/overview', () => HttpResponse.json(overview())))
    const { user } = renderApp({ path: '/plan/budget' })
    const list = await screen.findByTestId('budget-envelopes')
    const all = within(list).getAllByTestId('budget-envelope').length
    await chooseScope(user, /Общие/)
    await waitFor(() =>
      expect(within(list).getAllByTestId('budget-envelope').length).toBeLessThan(all),
    )
    expect(list).not.toHaveTextContent('Только мои')
    // The figures are the shared envelopes' only: 450 planned, 380 spent.
    const kpis = screen.getByTestId('budget-kpis')
    expect(kpis).toHaveTextContent(/450,00/)
    expect(kpis).toHaveTextContent(/380,00/)
    expect(screen.queryByTestId('budget-allowance')).toBeNull()
    await chooseScope(user, /Мои/)
    await waitFor(() => expect(list).not.toHaveTextContent('Общие'))
    expect(screen.getByTestId('budget-allowance')).toBeInTheDocument()
  })

  it('shows the agent’s envelope plans in the module’s words, with the limit against the spending', async () => {
    server.use(http.get('*/api/budget/overview', () => HttpResponse.json(overview())))
    const { createTestTransport } = await import('../../test/transport.ts')
    const { ActionsService, RiskClass } = await import('../../components/decisions/queries.ts')
    const transport = createTestTransport((router) =>
      router.service(ActionsService, {
        listDecisions: (req) => {
          expect(req.kinds).toEqual(['budget.change'])
          return {
            items: [
              {
                id: 'p1',
                kind: 'budget.change',
                riskClass: RiskClass.C2,
                params: {
                  changes: [
                    { envelope_id: E1, amount: '450.00' },
                    { envelope_id: E2, amount: '150.00', rollover: true },
                  ],
                },
                diff: [
                  {
                    entity: 'budget_envelope',
                    id: E1,
                    label: 'Продукты',
                    field: 'amount',
                    before: '400.00',
                    after: '450.00',
                    shared: true,
                  },
                  {
                    entity: 'budget_envelope',
                    id: E2,
                    label: 'Кафе и рестораны',
                    field: 'rollover',
                    before: 'false',
                    after: 'true',
                  },
                ],
                diffRecords: 2,
              },
            ],
          }
        },
      }),
    )
    renderApp({ path: '/plan/budget', transport })
    const plans = await screen.findByTestId('budget-proposals')
    expect(within(plans).getByText('Бюджет · конвертов: 2')).toBeInTheDocument()
    const lead = await within(plans).findByTestId('envelope-lead')
    await waitFor(() =>
      expect(lead).toHaveTextContent(
        /Продукты: лимит 400,00\s€ → 450,00\s€ · в этом периоде потрачено 380,00\s€/,
      ),
    )
    expect(lead).toHaveTextContent(
      /Кафе и рестораны: лимит 100,00\s€ → 150,00\s€ · остаток переносится в следующий период · в этом периоде потрачено 120,00\s€/,
    )
    expect(within(plans).getByText('Лимит в период')).toBeInTheDocument()
    expect(within(plans).getByText('Перенос остатка')).toBeInTheDocument()
    expect(within(plans).getByText('включён')).toBeInTheDocument()
    // The diff's limits as money, never the server's decimal strings.
    expect(plans).not.toHaveTextContent('400.00')
  })

  it('puts «Сейчас» beside the budget as the accounts’ balances, today’s expected charge apart', async () => {
    server.use(http.get('*/api/budget/overview', () => HttpResponse.json(overview())))
    const { createTestTransport } = await import('../../test/transport.ts')
    const { ForecastService } = await import('../money/forecast/queries.ts')
    const eur = (amount: string) => ({ amount, currency: 'EUR' })
    const pt = (date: string, amount: string) => ({ date, balance: eur(amount) })
    const transport = createTestTransport((router) =>
      router.service(ForecastService, {
        getForecast: () => ({
          today: '2026-11-20',
          until: '2026-11-22',
          accounts: [{ id: 'a1', name: 'Girokonto', balance: eur('555.79'), currency: 'EUR' }],
          // A receipt of 117 € is not booked yet: the line has it from today on.
          total: [
            pt('2026-11-20', '438.79'),
            pt('2026-11-21', '438.79'),
            pt('2026-11-22', '400.00'),
          ],
          now: eur('555.79'),
          dueIn: eur('0.00'),
          dueOut: eur('-117.00'),
          in: eur('0.00'),
          out: eur('-155.79'),
        }),
      }),
    )
    renderApp({ path: '/plan/budget', transport })
    const card = await screen.findByTestId('budget-aside-forecast')
    expect(await within(card).findByTestId('budget-aside-due')).toHaveTextContent(
      /^ожидается списаний: 117,00\s€$/,
    )
    expect(within(card).getByText('Сейчас').nextElementSibling).toHaveTextContent(/^555,79\s€$/)
  })
})
