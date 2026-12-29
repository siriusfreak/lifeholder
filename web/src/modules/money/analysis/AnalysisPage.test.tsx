import { screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import type { components } from '../../../api/gen/reports.ts'
import { ListScope } from '../../../gen/lifeholder/common/v1/scope_pb.ts'
import { FeeKind, FeeService, HintCode } from '../../../gen/lifeholder/fees/v1/fees_pb.ts'
import { FxService } from '../../../gen/lifeholder/fx/v1/fx_pb.ts'
import { PriceService } from '../../../gen/lifeholder/prices/v1/prices_pb.ts'
import {
  type GetReviewRequest,
  GetReviewResponseSchema,
  ReportService,
} from '../../../gen/lifeholder/reports/v1/reports_pb.ts'
import { meInEnglish } from '../../../test/identity.ts'
import { setupMswServer } from '../../../test/msw.ts'
import { renderApp } from '../../../test/renderApp.tsx'
import { fromRest } from '../../../test/rest.ts'
import { createTestTransport } from '../../../test/transport.ts'
import { financeServer, type RestCategory } from '../financeTestServer.ts'

setupMswServer()

type Review = components['schemas']['Review']

const categories: RestCategory[] = [
  { key: 'housing', kind: 'expense', name_de: 'Wohnen', name_ru: 'Жильё', name_en: 'Housing' },
  {
    key: 'groceries',
    kind: 'expense',
    name_de: 'Lebensmittel',
    name_ru: 'Продукты',
    name_en: 'Groceries',
  },
  {
    key: 'income.salary',
    kind: 'income',
    name_de: 'Gehalt',
    name_ru: 'Зарплата',
    name_en: 'Salary',
  },
]

function review(over: Partial<Review> = {}): Review {
  return {
    period: '2026-10',
    kind: 'month',
    from: '2026-10-01',
    to: '2026-10-31',
    scope: 'all',
    partial: false,
    totals: {
      income: '3000.00',
      spending: '1600.00',
      invested: '300.00',
      saved: '1400.00',
      rate: 46.7,
      covered: true,
    },
    previous: {
      income: '3000.00',
      spending: '1450.00',
      invested: '300.00',
      saved: '1550.00',
      covered: true,
      rate: 51.7,
    },
    last_year: {
      income: '0.00',
      spending: '0.00',
      invested: '0.00',
      saved: '0.00',
      covered: false,
    },
    income: [{ key: 'income.salary', amount: '3000.00', count: 1 }],
    spending: [
      { key: 'housing', amount: '1200.00', count: 1, previous: '1200.00' },
      { key: 'groceries', amount: '400.00', count: 9, previous: '250.00' },
    ],
    changes: [
      { key: 'groceries', against: 'previous', amount: '400.00', base: '250.00', delta: '150.00' },
    ],
    unusual: [
      {
        kind: 'booking',
        key: 'groceries',
        amount: '220.00',
        baseline: '45.00',
        transaction_id: '11111111-1111-1111-1111-111111111111',
        date: '2026-10-07',
        name: 'REWE',
      },
    ],
    merchants: [{ name: 'REWE', amount: '400.00', count: 9 }],
    subscriptions: {
      new: [
        {
          id: '22222222-2222-2222-2222-222222222222',
          name: 'Spotify',
          category: 'streaming',
          cadence: 'monthly',
          status: 'active',
          amount: '10.99',
          on: '2026-10-03',
          is_mine: true,
          is_shared: false,
        },
      ],
      changed: [],
      cancelled: [],
      monthly: '54.98',
      active: 4,
    },
    months: [],
    payroll: [],
    sankey: {
      nodes: [
        { id: 'hub', kind: 'hub', key: '', column: 1, value: '3000.00' },
        {
          id: 'income:income.salary',
          kind: 'income',
          key: 'income.salary',
          column: 0,
          value: '3000.00',
        },
        { id: 'category:housing', kind: 'category', key: 'housing', column: 2, value: '1200.00' },
        {
          id: 'category:groceries',
          kind: 'category',
          key: 'groceries',
          column: 2,
          value: '400.00',
        },
        { id: 'invested', kind: 'invested', key: '', column: 2, value: '300.00' },
        { id: 'kept', kind: 'kept', key: '', column: 2, value: '1100.00' },
      ],
      links: [
        { source: 'income:income.salary', target: 'hub', value: '3000.00' },
        { source: 'hub', target: 'category:housing', value: '1200.00' },
        { source: 'hub', target: 'category:groceries', value: '400.00' },
        { source: 'hub', target: 'invested', value: '300.00' },
        { source: 'hub', target: 'kept', value: '1100.00' },
      ],
    },
    ...over,
  }
}

// reports.v1, fees.v1, prices.v1 and fx.v1 of one test, with the categories of finance.v1.
function analysis(answer: (req: GetReviewRequest) => Review = () => review()) {
  const seen: GetReviewRequest[] = []
  const finance = financeServer({ categories })
  const transport = createTestTransport((router) => {
    finance.routes(router)
    router.service(ReportService, {
      getReview: (req) => {
        seen.push(req)
        return fromRest(GetReviewResponseSchema, answer(req))
      },
    })
    router.service(FeeService, {
      getFees: () => ({
        total: { paid: { amount: '96.32', currency: 'EUR' }, count: 5 },
        categories: [
          { kind: FeeKind.ATM, paid: { amount: '7.90', currency: 'EUR' }, count: 2 },
          { kind: FeeKind.FX, paid: { amount: '3.12', currency: 'EUR' }, count: 1 },
        ],
        hints: [
          {
            id: 'h1',
            code: HintCode.ATM,
            accountLabel: 'Musterbank',
            paid: { amount: '7.90', currency: 'EUR' },
            saving: { amount: '94.80', currency: 'EUR' },
          },
        ],
      }),
    })
    router.service(PriceService, {
      listPriceProducts: (req) => {
        expect(req.months).toBe(12)
        return {
          items: [
            {
              key: 'butter',
              name: 'Butter 250 g',
              shops: ['REWE'],
              periodChangePct: '20.1',
              firstPrice: { amount: '1.99', currency: 'EUR' },
              last: { unitPrice: { amount: '2.39', currency: 'EUR' }, shop: 'REWE' },
            },
            { key: 'same', name: 'Wasser', shops: ['Aldi'], periodChangePct: '0' },
          ],
          summaries: { everyday: { inflationPct: '4.2' } },
        }
      },
    })
    router.service(FxService, {
      getFxStatus: () => ({ enabled: true, latestDay: '2026-11-24', currencies: ['USD'] }),
    })
  })
  return { seen, transport }
}

describe('Деньги → Анализ', () => {
  it('shows the month: figures with the fees, the flow, categories against the previous month, changes, unusual and subscriptions', async () => {
    const { seen, transport } = analysis()
    const { user, router } = renderApp({ path: '/money/analysis?period=2026-10', transport })
    expect(await screen.findByTestId('review-period')).toHaveTextContent('Октябрь 2026')
    const kpis = await screen.findByRole('group', { name: 'Анализ' })
    expect(kpis).toHaveTextContent(/3\s000,00/)
    expect(kpis).toHaveTextContent('46,7')
    expect(kpis).toHaveTextContent(/\+150,00/)
    // The fees of the year are a key figure too.
    expect(kpis).toHaveTextContent('96,32')
    // What went into investments and its change ride under «Осталось».
    expect(within(kpis).getByTestId('kpi-invested')).toHaveTextContent(
      /вложено 300,00\s€, \+?0,00\s€ к прошлому периоду/,
    )
    expect(screen.getByTestId('sankey')).toBeInTheDocument()
    expect(screen.getAllByTestId('sankey-band')).toHaveLength(5)
    const spending = screen.getByTestId('review-spending')
    await waitFor(() => expect(within(spending).getByText('Продукты')).toBeInTheDocument())
    // Groceries: 25 % of the spending, +150 against September.
    const row = within(spending).getByText('Продукты').closest('tr') as HTMLElement
    expect(row).toHaveTextContent('25%')
    expect(row).toHaveTextContent(/\+150,00/)
    expect(within(screen.getByTestId('review-changes')).getByText('Продукты')).toBeInTheDocument()
    expect(screen.getByTestId('review-unusual')).toHaveTextContent('REWE')
    expect(screen.getByTestId('review-subs')).toHaveTextContent('Spotify')
    expect(seen[0]).toMatchObject({ period: '2026-10', scope: ListScope.ALL })

    // The fees, the prices and the ECB rates beside it.
    expect(await screen.findByTestId('analysis-fees')).toHaveTextContent('Снятие наличных')
    expect(screen.getByTestId('analysis-fee-hint')).toHaveTextContent('Musterbank: 7,90 €')
    const prices = await screen.findByTestId('analysis-prices')
    expect(prices).toHaveTextContent('Butter 250 g')
    expect(prices).toHaveTextContent('+20%')
    expect(prices).not.toHaveTextContent('Wasser')
    expect(await screen.findByTestId('analysis-fx')).toHaveTextContent('данные на 24.11.2026')

    // The flow as a table, and last year instead of the previous month: both in the URL.
    await user.click(screen.getByRole('radio', { name: 'Таблица' }))
    expect(await screen.findByTestId('review-flow-table')).toHaveTextContent('Жильё')
    await user.click(screen.getByRole('radio', { name: 'к прошлому году' }))
    await waitFor(() =>
      expect(router.state.location.search).toBe('?period=2026-10&flow=table&vs=last_year'),
    )
    expect(within(row).queryByText(/\+150,00/)).toBeNull()

    // Previous month.
    await user.click(screen.getByRole('button', { name: 'Раньше' }))
    await waitFor(() => expect(seen.map((r) => r.period)).toContain('2026-09'))
  })

  it('switches to the year and shows months and gross → net pay in English', async () => {
    meInEnglish()
    const { seen, transport } = analysis((req) =>
      req.period.length === 4 ? yearReview(req.period) : review(),
    )
    const { user } = renderApp({ path: '/money/analysis?period=2025-12', locale: 'en', transport })
    expect(await screen.findByTestId('review-period')).toHaveTextContent('December 2025')
    await user.click(screen.getByRole('radio', { name: 'Year' }))
    await waitFor(() => expect(seen.map((r) => r.period)).toContain('2025'))
    expect(await screen.findByTestId('review-months')).toBeInTheDocument()
    expect(screen.getByTestId('review-payroll')).toHaveTextContent('60,000.00')
    expect(screen.getByTestId('review-payroll')).toHaveTextContent('of which in shares')
    await user.click(screen.getByRole('radio', { name: 'Table' }))
    const table = within(screen.getByTestId('review-sankey')).getByRole('table')
    expect(within(table).getAllByText('Shares · EquatePlus')).toHaveLength(1)
    expect(within(table).getByText('Net pay not on these accounts')).toBeInTheDocument()
  })

  it('draws salary paid back as money given back, not as spending under an income name', async () => {
    const { transport } = analysis(() =>
      review({
        totals: {
          income: '-1500.00',
          spending: '500.00',
          invested: '0.00',
          saved: '-2000.00',
          covered: true,
        },
        income: [
          { key: 'income.other', amount: '900.00', count: 1 },
          { key: 'income.salary', amount: '-2400.00', count: 1 },
        ],
        spending: [{ key: 'housing', amount: '500.00', count: 1 }],
        changes: [],
        unusual: [],
        sankey: {
          nodes: [
            {
              id: 'income:income.other',
              kind: 'income',
              key: 'income.other',
              column: 0,
              value: '900.00',
            },
            { id: 'reserves', kind: 'reserves', key: '', column: 0, value: '2000.00' },
            { id: 'hub', kind: 'hub', key: '', column: 1, value: '2900.00' },
            {
              id: 'category:housing',
              kind: 'category',
              key: 'housing',
              column: 2,
              value: '500.00',
            },
            {
              id: 'income_back:income.salary',
              kind: 'income_back',
              key: 'income.salary',
              column: 2,
              value: '2400.00',
            },
          ],
          links: [
            { source: 'income:income.other', target: 'hub', value: '900.00' },
            { source: 'reserves', target: 'hub', value: '2000.00' },
            { source: 'hub', target: 'category:housing', value: '500.00' },
            { source: 'hub', target: 'income_back:income.salary', value: '2400.00' },
          ],
        },
      }),
    )
    renderApp({ path: '/money/analysis?period=2026-10', transport })
    expect(await screen.findByTestId('review-income-back')).toBeInTheDocument()
    await waitFor(() =>
      expect(screen.getAllByText('Отдано обратно: Зарплата').length).toBeGreaterThan(0),
    )
  })

  it('asks for the household scope and explains it; old addresses land here', async () => {
    const { seen, transport } = analysis(() => review({ scope: 'household' }))
    const { router } = renderApp({ path: '/review?period=2026-10&scope=household', transport })
    expect(await screen.findByText(/Только общее/)).toBeInTheDocument()
    await waitFor(() => expect(seen[0]?.scope).toBe(ListScope.HOUSEHOLD))
    expect(router.state.location.pathname).toBe('/money/analysis')
  })
})

function yearReview(p: string): Review {
  return review({
    period: p,
    kind: 'year',
    months: [{ month: `${p}-01-01`, income: '3000.00', spending: '1600.00', invested: '0.00' }],
    payroll: [
      {
        is_mine: true,
        gross: '60000.00',
        taxes: '9000.00',
        social: '12000.00',
        bav: '0.00',
        net: '39000.00',
        shares: '11055.00',
        plan: 'equateplus',
      },
    ],
    sankey: {
      nodes: [
        { id: 'gross:a', kind: 'gross', key: '', is_mine: true, column: 0, value: '60000.00' },
        { id: 'deduction:taxes', kind: 'deduction', key: 'taxes', column: 1, value: '9000.00' },
        { id: 'deduction:social', kind: 'deduction', key: 'social', column: 1, value: '12000.00' },
        {
          id: 'income:income.salary',
          kind: 'income',
          key: 'income.salary',
          column: 1,
          value: '39000.00',
        },
        { id: 'shares', kind: 'shares', key: 'equateplus', column: 2, value: '11055.00' },
        { id: 'deduction:unbooked', kind: 'deduction', key: 'unbooked', column: 2, value: '45.00' },
        { id: 'hub', kind: 'hub', key: '', column: 2, value: '27900.00' },
        { id: 'kept', kind: 'kept', key: '', column: 3, value: '27900.00' },
      ],
      links: [
        { source: 'gross:a', target: 'deduction:taxes', value: '9000.00' },
        { source: 'gross:a', target: 'deduction:social', value: '12000.00' },
        { source: 'gross:a', target: 'income:income.salary', value: '39000.00' },
        { source: 'income:income.salary', target: 'shares', value: '11055.00' },
        { source: 'income:income.salary', target: 'deduction:unbooked', value: '45.00' },
        { source: 'income:income.salary', target: 'hub', value: '27900.00' },
        { source: 'hub', target: 'kept', value: '27900.00' },
      ],
    },
  })
}
