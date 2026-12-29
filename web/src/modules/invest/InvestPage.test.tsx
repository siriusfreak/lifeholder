import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import { HttpResponse, http } from 'msw'
import { describe, expect, it } from 'vitest'
import type { components } from '../../api/gen/invest.ts'
import { fakeEventSourceFactory } from '../../test/fakeEventSource.ts'
import { openButton } from '../../test/lists.ts'
import { server, setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'

setupMswServer()

// The REST shapes of api/invest.yaml: the page reads lifeholder.invest.v1, which the test transport
// answers from these MSW handlers (test/restBacked.ts).
type S = components['schemas']
type Account = S['Account']
type AccountIncome = S['AccountIncome']
type BrokerEvent = S['BrokerEvent']
type IBKRConnection = S['IBKRConnection']
type IBKRConnectionItem = S['IBKRConnectionItem']
type Import = S['Import']
type InvestYear = S['InvestYear']
type Position = S['Position']
type Summary = S['Summary']

const YEAR = new Date().getFullYear()
const ME = '00000000-0000-0000-0000-000000000001'

const instrument = (over: Partial<Position['instrument']> = {}): Position['instrument'] => ({
  id: 'i1',
  isin: 'IE00BK5BQT80',
  name: 'Vanguard FTSE All-World Acc',
  kind: 'etf',
  fund_category: 'aktienfonds',
  teilfreistellung: '0.3',
  confirmed: true,
  is_mine: true,
  ...over,
})

const position = (over: Partial<Position> = {}): Position => ({
  id: 'p1',
  account_id: 'a1',
  broker: 'ibkr',
  account_label: 'IBKR U1234567',
  is_mine: true,
  visibility: 'private',
  instrument: instrument(),
  quantity: '142',
  cost_eur: '17408.00',
  unknown_cost_quantity: '0',
  value_eur: '19880.00',
  price_eur: '140',
  price_as_of: '2026-11-19',
  price_source: 'mark',
  lots: [],
  lot_notices: [],
  ...over,
})

const summary: Summary = {
  year: YEAR,
  value_eur: '48902.00',
  year_end: false,
  positions: 3,
  by_broker: [
    { broker: 'ibkr', value_eur: '31220.00' },
    { broker: 'trade_republic', value_eur: '17682.00' },
  ],
  by_account: [],
  valued_at_cost: 0,
  dividends_eur: '1184.00',
  foreign_tax_paid: '142.00',
  foreign_tax_creditable: '118.00',
  realized_eur: '2310.00',
  stock_losses: [
    { account_id: 'a2', label: 'Trade Republic', broker: 'trade_republic', amount: '1140.00' },
  ],
  exemption_ordered: '2000.00',
  exemption_used: '1600.00',
  exemption_allowance: '2000.00',
  foreign_funds: 2,
  vorabpauschale: [],
  warnings: ['missing_price:IE00BK5BQT80:2025'],
}

const trAccount: Account = {
  id: 'a2',
  owner_id: ME,
  is_mine: true,
  visibility: 'private',
  broker: 'trade_republic',
  account_ref: '',
  label: 'Trade Republic',
  domestic: true,
  base_currency: 'EUR',
  last_import_at: '2025-11-05T08:00:00Z',
  created_at: '2025-01-01T08:00:00Z',
}

const connItem = (over: Partial<IBKRConnectionItem> = {}): IBKRConnectionItem => ({
  id: 'c1',
  label: '',
  query_id: '987654',
  status: 'active',
  last_sync_at: '2026-11-20T05:05:00Z',
  accounts: [{ account_ref: 'U1234567', account_id: 'a1', label: 'IBKR U1234567' }],
  created_at: '2026-11-01T10:00:00Z',
  ...over,
})

const connected: IBKRConnection = {
  connected: true,
  query_id: '987654',
  status: 'active',
  last_sync_at: '2026-11-20T05:05:00Z',
  schedule: '06:05',
  connections: [connItem()],
}

// The overview of one connection with these fields, as the server sums it up.
const connectedWith = (over: Partial<IBKRConnectionItem>): IBKRConnection => ({
  ...connected,
  covered_from: over.covered_from ?? null,
  covered_to: over.covered_to ?? null,
  last_run: over.last_run ?? null,
  connections: [connItem(over)],
})

const imp = (over: Partial<Import> = {}): Import => ({
  id: 'im1',
  is_mine: true,
  visibility: 'private',
  source: 'tr_csv',
  status: 'done',
  filename: 'export.csv',
  added: 4,
  duplicates: 0,
  skipped: 2,
  created_at: '2026-11-20T08:00:00Z',
  ...over,
})

const yearRow = (over: Partial<InvestYear> = {}): InvestYear => ({
  year: YEAR,
  current: false,
  bought: '0.00',
  sold: '0.00',
  transfers_in: '0.00',
  transfers_out: '0.00',
  transfers_in_count: 0,
  transfers_out_count: 0,
  transfers_at_market: 0,
  transfers_unpriced: 0,
  vested: '0.00',
  vested_count: 0,
  vest_sold_to_cover: '0.00',
  vest_withheld: '0.00',
  dividends: '0.00',
  foreign_tax_paid: '0.00',
  realized: '0.00',
  vorabpauschale: '0.00',
  withheld: '0.00',
  exemption_used: '0.00',
  exemption_allowance: '1000.00',
  value_eur: '0.00',
  cost_eur: '0.00',
  positions: 0,
  at_cost: 0,
  ...over,
})

// Three years: the running one, a fully priced one and one valued at cost only.
const yearRows: InvestYear[] = [
  yearRow({
    year: YEAR,
    current: true,
    bought: '3000.00',
    sold: '500.00',
    transfers_in: '1000.00',
    transfers_out: '200.00',
    transfers_in_count: 2,
    transfers_out_count: 1,
    transfers_at_market: 1,
    dividends: '400.00',
    foreign_tax_paid: '60.00',
    realized: '120.00',
    value_eur: '15000.00',
    cost_eur: '12500.00',
    positions: 3,
  }),
  yearRow({
    year: YEAR - 1,
    bought: '5000.00',
    dividends: '200.00',
    realized: '-50.00',
    vorabpauschale: '12.00',
    withheld: '30.00',
    exemption_used: '150.00',
    value_eur: '11000.00',
    cost_eur: '10000.00',
    positions: 2,
  }),
  yearRow({
    year: YEAR - 2,
    bought: '5000.00',
    value_eur: '5000.00',
    cost_eur: '5000.00',
    positions: 1,
    at_cost: 1,
  }),
]

function serveBasics(opts: { positions?: Position[]; seen?: URL[] } = {}) {
  const seen = opts.seen ?? []
  server.use(
    http.get('*/api/invest/summary', ({ request }) => {
      seen.push(new URL(request.url))
      return HttpResponse.json(summary)
    }),
    http.get('*/api/invest/positions', ({ request }) => {
      seen.push(new URL(request.url))
      return HttpResponse.json({
        items: opts.positions ?? [
          position(),
          position({
            id: 'p2',
            broker: 'trade_republic',
            is_mine: false,
            instrument: instrument({
              id: 'i2',
              isin: 'US0378331005',
              name: 'Einzelaktie XYZ',
              kind: 'stock',
              fund_category: null,
              teilfreistellung: '0',
              is_mine: false,
            }),
            quantity: '40',
            cost_eur: '5610.00',
            value_eur: '4472.00',
          }),
        ],
      })
    }),
    http.get('*/api/invest/years', ({ request }) => {
      seen.push(new URL(request.url))
      return HttpResponse.json({ items: yearRows, withholding: true })
    }),
    http.get('*/api/invest/ibkr', () => HttpResponse.json(connected)),
    http.get('*/api/invest/accounts', () => HttpResponse.json({ items: [trAccount] })),
    http.get('*/api/invest/imports', () => HttpResponse.json({ items: [imp()] })),
  )
  return seen
}

describe('InvestPage', () => {
  it('shows the agent’s fund type plans with what the Teilfreistellung means', async () => {
    serveBasics()
    const { createTestTransport } = await import('../../test/transport.ts')
    const { ActionsService, RiskClass } = await import('../../components/decisions/queries.ts')
    const transport = createTestTransport((router) =>
      router.service(ActionsService, {
        listDecisions: (req) => {
          expect(req.kinds).toEqual(['invest.fund_type_set'])
          return {
            items: [
              {
                id: 'p1',
                kind: 'invest.fund_type_set',
                riskClass: RiskClass.C1,
                params: { instrument_id: 'i3', kind: 'fund', fund_category: 'mischfonds' },
                diff: [
                  {
                    entity: 'instrument',
                    id: 'i3',
                    label: 'Muster Multi Asset',
                    field: 'fund_category',
                    before: '',
                    after: 'mischfonds',
                  },
                  {
                    entity: 'instrument',
                    id: 'i3',
                    label: 'Muster Multi Asset',
                    field: 'confirmed',
                    before: 'false',
                    after: 'true',
                  },
                ],
                diffRecords: 1,
              },
            ],
          }
        },
      }),
    )
    renderApp({ path: '/plan/invest', transport })
    const plans = await screen.findByTestId('invest-proposals')
    expect(within(plans).getByText('Тип фонда · записей: 1')).toBeInTheDocument()
    expect(await within(plans).findByTestId('fund-type-lead')).toHaveTextContent(
      'Mischfonds: Teilfreistellung 15 % — эта доля дивидендов, прибыли и Vorabpauschale не облагается налогом',
    )
    expect(within(plans).getByText('Тип фонда (InvStG)')).toBeInTheDocument()
    expect(within(plans).getByText('Mischfonds (15 %)')).toBeInTheDocument()
    expect(within(plans).getByText('да')).toBeInTheDocument()
  })

  it('shows KPIs, positions, sources and tax notes like the artboard', async () => {
    serveBasics()
    renderApp({ path: '/invest' })
    const rows = await screen.findAllByTestId('position-row')
    expect(rows).toHaveLength(2)
    expect(rows[0]).toHaveTextContent('Vanguard FTSE All-World Acc')
    expect(rows[0]).toHaveTextContent('IE00BK5BQT80')
    expect(rows[0]).toHaveTextContent('IBKR · мой')
    expect(rows[0]).toHaveTextContent('Aktienfonds 30 %')
    expect(rows[0]).toHaveTextContent('+14,2 %')
    expect(rows[1]).toHaveTextContent('TR · партнёр')
    expect(rows[1]).toHaveTextContent('Aktie')
    expect(rows[1]).toHaveTextContent('−20,3 %')

    const kpis = screen.getByTestId('invest-kpis')
    expect(within(kpis).getByTestId('kpi-value')).toHaveTextContent(/48\s902,00\s€/)
    expect(within(kpis).getByTestId('kpi-value')).toHaveTextContent(
      /IBKR 31\s220,00\s€ · TR 17\s682,00\s€/,
    )
    expect(within(kpis).getByTestId('kpi-dividends')).toHaveTextContent(`Дивиденды ${YEAR}`)
    expect(within(kpis).getByTestId('kpi-dividends')).toHaveTextContent(
      /Quellensteuer 142,00\s€ · зачтено 118,00\s€/,
    )
    expect(within(kpis).getByTestId('kpi-realized')).toHaveTextContent(
      /убыток акций TR -1\s140,00\s€/,
    )
    expect(within(kpis).getByTestId('kpi-exemption')).toHaveTextContent(/1\s600 \/ 2\s000,00\s€/)

    expect(screen.getByTestId('source-ibkr')).toHaveTextContent('авто')
    expect(screen.getByTestId('source-tr')).toHaveTextContent('05.11.2025 · загрузите свежий')
    const notes = screen.getByTestId('invest-tax-notes')
    expect(notes).toHaveTextContent(`Vorabpauschale ${YEAR} для 2 фондов`)
    expect(notes).toHaveTextContent('Verlustbescheinigung до 15 декабря')
    expect(notes).toHaveTextContent('не хватает цен: 1')
  })

  it('sends the scope and classifies an unclassified security', async () => {
    const seen = serveBasics({
      positions: [
        position({
          instrument: instrument({ kind: 'other', fund_category: null, confirmed: false }),
        }),
      ],
    })
    let patched: unknown
    server.use(
      http.patch('*/api/invest/instruments/:id', async ({ request, params }) => {
        patched = { id: params.id, ...((await request.json()) as object) }
        return HttpResponse.json(instrument())
      }),
    )
    const { user } = renderApp({ path: '/invest?scope=mine' })
    // The row says the type is missing; the security's tab of its drawer sets it.
    const row = await screen.findByTestId('position-row')
    expect(within(row).getByTestId('position-unclassified')).toBeInTheDocument()
    expect(
      seen.some((u) => u.pathname.endsWith('/positions') && u.searchParams.get('scope') === 'mine'),
    ).toBe(true)
    await user.click(openButton(row))
    const drawer = await screen.findByTestId('position-drawer')
    await user.click(within(drawer).getByRole('tab', { name: /Бумага/ }))
    const select = await within(drawer).findByTestId('position-classify')
    await user.click(within(select).getByRole('button'))
    await user.click(await screen.findByRole('option', { name: 'ETF · Mischfonds (15 %)' }))
    await waitFor(() =>
      expect(patched).toEqual({ id: 'i1', kind: 'etf', fund_category: 'mischfonds' }),
    )
  })

  it('lists events with a kind filter and pagination', async () => {
    serveBasics()
    const seen: URL[] = []
    const ev = (id: string, over: Partial<BrokerEvent> = {}): BrokerEvent => ({
      id,
      account_id: 'a1',
      is_mine: true,
      visibility: 'private',
      kind: 'dividend',
      trade_date: '2026-02-15',
      instrument: instrument({ isin: 'US0378331005', name: 'Apple', kind: 'stock' }),
      currency: 'USD',
      amount: '2.50',
      amount_eur: '2.30',
      fee_eur: '0.00',
      tax_eur: '0.00',
      source: 'ibkr_flex',
      description: '',
      ...over,
    })
    server.use(
      http.get('*/api/invest/events', ({ request }) => {
        const url = new URL(request.url)
        seen.push(url)
        if (url.searchParams.get('cursor'))
          return HttpResponse.json({ items: [ev('e3', { kind: 'buy', amount_eur: '-1800.00' })] })
        return HttpResponse.json({
          items: [
            ev('e1'),
            ev('e2', { kind: 'withholding', amount_eur: '-0.35' }),
            ev('e4', {
              kind: 'interest',
              instrument: null,
              description:
                'Interest payment for payout collection 3f2b8c1e-0a4d-4e6f-9b7a-1c2d3e4f5a6b',
            }),
          ],
          next_cursor: 'c1',
        })
      }),
    )
    const { user, router } = renderApp({ path: '/invest' })
    await user.click(await screen.findByTestId('invest-view-events'))
    // A tab is an address of its own.
    await waitFor(() => expect(router.state.location.pathname).toBe('/plan/invest/events'))
    const rows = await screen.findAllByTestId('event-row')
    expect(rows[0]).toHaveTextContent('дивиденд')
    expect(rows[0]).toHaveTextContent('15.02.2026')
    expect(rows[0]).toHaveTextContent(/2,30\s€/)
    expect(rows[0]).toHaveTextContent(/2,50\s\$/)
    // A broker's own text loses its ids and stays on one line; the full text is on hover.
    const desc = within(rows[2] as HTMLElement).getByTestId('event-desc')
    expect(desc).toHaveTextContent(/^Interest payment for payout collection$/)
    expect(desc).toHaveAttribute('title', expect.stringContaining('3f2b8c1e'))
    await user.click(screen.getByTestId('events-more'))
    await waitFor(() => expect(screen.getAllByTestId('event-row')).toHaveLength(4))
    await user.click(within(screen.getByTestId('events-kind')).getByRole('button'))
    await user.click(await screen.findByRole('option', { name: 'продажа' }))
    await waitFor(() => expect(seen.at(-1)?.searchParams.get('kind')).toBe('sell'))
    // The events follow the page's year.
    expect(seen.at(-1)?.searchParams.get('year')).toBe(String(YEAR))
    await waitFor(() => expect(screen.getByTestId('period-prev')).toBeEnabled())
    await user.click(screen.getByTestId('period-prev'))
    await waitFor(() => expect(seen.at(-1)?.searchParams.get('year')).toBe(String(YEAR - 1)))
    expect(seen.at(-1)?.searchParams.get('kind')).toBe('sell')
  })

  it('reads every page of events: the year’s dividends and a link to an event further down', async () => {
    serveBasics()
    const ev = (id: string, over: Partial<BrokerEvent> = {}): BrokerEvent => ({
      id,
      account_id: 'a1',
      is_mine: true,
      visibility: 'private',
      kind: 'dividend',
      trade_date: `${YEAR}-02-15`,
      instrument: instrument({ isin: 'US0378331005', name: 'Apple', kind: 'stock' }),
      currency: 'EUR',
      amount: '10.00',
      amount_eur: '10.00',
      fee_eur: '0.00',
      tax_eur: '0.00',
      source: 'ibkr_flex',
      description: '',
      ...over,
    })
    server.use(
      http.get('*/api/invest/events', ({ request }) => {
        const url = new URL(request.url)
        // Two pages whatever the filter: the second one has the March dividend.
        if (url.searchParams.get('cursor'))
          return HttpResponse.json({ items: [ev('march', { trade_date: `${YEAR}-03-10` })] })
        return HttpResponse.json({ items: [ev('feb')], next_cursor: 'c1' })
      }),
    )
    const r = renderApp({ path: '/plan/invest/dividends' })
    // 10 € from each page.
    await waitFor(() => expect(screen.getAllByTestId('dividend-row')).toHaveLength(2))
    r.unmount()
    renderApp({ path: '/plan/invest/events?event=march' })
    const drawer = await screen.findByTestId('event-drawer')
    expect(drawer).toHaveTextContent('10.03.')
  })

  it('shows the income per account and saves a missing year-end price', async () => {
    serveBasics()
    const account: AccountIncome = {
      account: { ...trAccount, id: 'a1', broker: 'ibkr', label: 'IBKR U1234567', domestic: false },
      dividends: '100.00',
      interest: '3.21',
      stock_gains: '110.63',
      stock_losses: '0.00',
      other_gains: '0.00',
      other_losses: '0.00',
      foreign_tax_paid: '30.00',
      foreign_tax_creditable: '15.00',
      funds: [
        {
          category: 'aktienfonds',
          distributions: '0.00',
          vorabpauschale: '33.65',
          sale_result: '282.29',
          teilfreistellung: '0.3',
          taxable_after_exemption: '221.16',
        },
      ],
      withheld_total: '0.00',
      withheld_kapest: '0.00',
      withheld_soli: '0.00',
      withheld_kist: '0.00',
      withheld_split: false,
      exemption_order: '0.00',
      exemption_joint: false,
      exemption_used: '0.00',
      exemption_used_estimated: false,
      realized: '392.92',
      fees: '0.00',
      vorabpauschale: [
        {
          isin: 'IE00BK5BQT80',
          name: 'FTSE All-World',
          category: 'aktienfonds',
          for_year: 2025,
          basiszins: '0.0253',
          price_start: '100',
          price_end: '110',
          distribution: '0',
          per_unit: '1.771',
          units: '22',
          amount: '33.65',
        },
      ],
      warnings: [
        'missing_price:IE00BK5BQT80:2025',
        'oversold:US0378331005',
        'altbestand:DE0007164600',
        'fund_pre2018:IE00B4L5Y983',
      ],
    }
    let put: { url: string; body: unknown } | undefined
    const years: string[] = []
    server.use(
      http.get('*/api/invest/income', ({ request }) => {
        years.push(new URL(request.url).searchParams.get('year') ?? '')
        return HttpResponse.json({ year: YEAR, accounts: [account] })
      }),
      http.put('*/api/invest/instruments/:id/prices/:date', async ({ request }) => {
        put = { url: new URL(request.url).pathname, body: await request.json() }
        return new HttpResponse(null, { status: 204 })
      }),
    )
    const { user } = renderApp({ path: '/invest?view=income' })
    const card = await screen.findByTestId('income-account')
    expect(card).toHaveTextContent('иностранный брокер')
    expect(card).toHaveTextContent(/удержано 30,00\s€ · зачитывается 15,00\s€/)
    const funds = within(card).getByTestId('income-funds')
    expect(funds).toHaveTextContent('Anlage KAP-INV')
    expect(funds).toHaveTextContent('Aktienfonds 30 %')
    expect(funds).toHaveTextContent(/221,16\s€/)
    expect(within(card).getByTestId('income-vp')).toHaveTextContent(
      'Vorabpauschale 2025 (Basiszins 2.5 %',
    )
    const warnings = within(card).getByTestId('income-warnings')
    // Warnings name the security as the page does, the ISIN after it.
    expect(warnings).toHaveTextContent(
      'Нет цены Vanguard FTSE All-World Acc (IE00BK5BQT80) на начало или конец 2025',
    )
    expect(warnings).toHaveTextContent('Продано больше Einzelaktie XYZ (US0378331005)')
    expect(within(warnings).getByTestId('warn-altbestand')).toHaveTextContent(
      /DE0007164600\)?, купленные до 2009 года \(Altbestand\)/,
    )
    expect(within(warnings).getByTestId('warn-fund-pre2018')).toHaveTextContent('§56 InvStG')
    expect(years).toContain(String(YEAR))

    const form = within(card).getByTestId('price-form')
    await user.type(within(form).getByLabelText('Цена, €'), '110,5')
    await user.click(within(form).getByRole('button'))
    await waitFor(() =>
      expect(put).toEqual({
        url: '/api/invest/instruments/i1/prices/2025-12-31',
        body: { price_eur: '110.5' },
      }),
    )

    expect(screen.getByTestId('income-year')).toHaveTextContent(String(YEAR))
    expect(screen.getByTestId('invest-year')).toHaveTextContent(String(YEAR))
    await waitFor(() => expect(screen.getByTestId('period-prev')).toBeEnabled())
    await user.click(screen.getByTestId('period-prev'))
    await waitFor(() => expect(years.at(-1)).toBe(String(YEAR - 1)))
  })

  it('shows reclaimable Quellensteuer, VP checks, Verlustbescheinigung and the FSA split', async () => {
    serveBasics()
    const base: AccountIncome = {
      account: { ...trAccount, id: 'a1' },
      dividends: '1000.00',
      interest: '0.00',
      stock_gains: '0.00',
      stock_losses: '500.00',
      other_gains: '0.00',
      other_losses: '0.00',
      foreign_tax_paid: '350.00',
      foreign_tax_creditable: '150.00',
      funds: [],
      withheld_total: '120.00',
      withheld_kapest: '0.00',
      withheld_soli: '0.00',
      withheld_kist: '0.00',
      withheld_split: false,
      exemption_order: '1000.00',
      exemption_joint: true,
      exemption_used: '1000.00',
      exemption_used_estimated: true,
      realized: '-500.00',
      fees: '0.00',
      vorabpauschale: [],
      warnings: ['verlustbescheinigung:2026', 'wht_reclaim:CH0038863350'],
      withholding_reclaims: [
        {
          isin: 'CH0038863350',
          name: 'Nestlé',
          country: 'CH',
          payments: 1,
          gross: '1000.00',
          withheld: '350.00',
          rate: '0.35',
          treaty_rate: '0.15',
          reclaimable: '200.00',
          form: 'Formular 86',
          authority: 'ESTV',
          deadline: '2029-12-31',
        },
      ],
      vp_checks: [
        {
          isin: 'IE00BK5BQT80',
          name: 'FTSE All-World',
          category: 'aktienfonds',
          for_year: 2025,
          status: 'mismatch',
          basiszins: '0.0253',
          basiszins_verified: true,
          computed: '17.71',
          reported: '30.00',
          teilfreistellung: '0.3',
          taxable: '12.40',
          tax: '3.27',
        },
      ],
    }
    const sets: { url: string; body: unknown }[] = []
    server.use(
      http.get('*/api/invest/income', () =>
        HttpResponse.json({
          year: YEAR,
          accounts: [base],
          loss_certificates: [
            {
              account_id: 'a1',
              label: 'Trade Republic',
              pot: 'stock',
              loss: '500.00',
              offsettable: '500.00',
              tax_effect: '131.88',
              deadline: `${YEAR}-12-15`,
              deadline_passed: false,
              is_mine: true,
            },
          ],
          exemption: {
            year: YEAR,
            allowance: '2000.00',
            joint: true,
            ordered: '1000.00',
            used: '1000.00',
            tax_on_unused: '120.00',
            needs_change: true,
            over_allowance: false,
            applicable: true,
            accounts: [
              {
                account_id: 'a1',
                label: 'Trade Republic',
                current: '1000.00',
                joint: false,
                used: '1000.00',
                withheld: '120.00',
                expected: '1600.00',
                suggested: '2000.00',
                is_mine: true,
              },
            ],
          },
        }),
      ),
      http.put('*/api/invest/accounts/:id/exemptions/:year', async ({ request }) => {
        sets.push({ url: new URL(request.url).pathname, body: await request.json() })
        return new HttpResponse(null, { status: 204 })
      }),
    )
    const { user } = renderApp({ path: '/invest?view=income' })
    const card = await screen.findByTestId('income-account')
    expect(within(card).getByTestId('income-wht')).toHaveTextContent(
      /Nestlé: удержано 35 % вместо 15 % — можно вернуть 200,00\s€ через Formular 86 \(ESTV\), срок до 31\.12\.2029/,
    )
    expect(within(card).getByTestId('income-vp-checks')).toHaveTextContent(
      /брокер начислил 30,00\s€ за 2025, пересчёт даёт 17,71\s€/,
    )
    expect(within(card).getByTestId('income-warnings')).toHaveTextContent(
      `Verlustbescheinigung до 15.12.2026`,
    )
    const advice = screen.getByTestId('income-advice')
    expect(within(advice).getByTestId('income-loss')).toHaveTextContent(
      /Trade Republic: убыток \(акции\) 500,00\s€ .* налог ≈ 131,88\s€/,
    )
    const fsa = within(advice).getByTestId('income-fsa')
    expect(fsa).toHaveTextContent(/Freistellungsauftrag: 2\s000,00\s€ на пару/)
    expect(fsa).toHaveTextContent(/удержал ≈ 120,00\s€/)
    await user.click(within(fsa).getByTestId('fsa-apply'))
    // Nothing is written before the owner confirms; the order keeps its own joint flag.
    expect(sets).toEqual([])
    await user.click(within(fsa).getByTestId('fsa-confirm'))
    await waitFor(() =>
      expect(sets).toEqual([
        {
          url: `/api/invest/accounts/a1/exemptions/${YEAR}`,
          body: { amount: '2000.00', joint: false },
        },
      ]),
    )
  })

  it.each([
    ['a past year', false, '100.00', 'fsa-past'],
    ['a split the partner has to change first', true, '1000.00', 'fsa-blocked'],
  ])(
    'does not offer to apply the FSA split for %s',
    async (_, applicable, partnerCurrent, notice) => {
      serveBasics()
      const alloc = (id: string, current: string, suggested: string, mine: boolean) => ({
        account_id: id,
        label: id,
        current,
        joint: false,
        used: '0.00',
        withheld: '0.00',
        expected: '0.00',
        suggested,
        is_mine: mine,
      })
      server.use(
        http.get('*/api/invest/income', () =>
          HttpResponse.json({
            year: YEAR,
            accounts: [
              {
                account: { ...trAccount, id: 'mine' },
                dividends: '0.00',
                interest: '0.00',
                stock_gains: '0.00',
                stock_losses: '0.00',
                other_gains: '0.00',
                other_losses: '0.00',
                foreign_tax_paid: '0.00',
                foreign_tax_creditable: '0.00',
                funds: [],
                withheld_total: '0.00',
                withheld_kapest: '0.00',
                withheld_soli: '0.00',
                withheld_kist: '0.00',
                withheld_split: false,
                exemption_order: '1000.00',
                exemption_joint: false,
                exemption_used: '0.00',
                exemption_used_estimated: true,
                realized: '0.00',
                fees: '0.00',
                vorabpauschale: [],
                warnings: [],
              } satisfies AccountIncome,
            ],
            loss_certificates: [],
            exemption: {
              year: YEAR,
              allowance: '2000.00',
              joint: true,
              ordered: '2000.00',
              used: '0.00',
              tax_on_unused: '0.00',
              needs_change: true,
              over_allowance: false,
              applicable,
              accounts: [
                alloc('mine', '1000.00', '1900.00', true),
                alloc('partner', partnerCurrent, '100.00', false),
              ],
            },
          }),
        ),
      )
      renderApp({ path: '/invest?view=income' })
      const fsa = await screen.findByTestId('income-fsa')
      expect(within(fsa).getByTestId(notice)).toBeInTheDocument()
      expect(within(fsa).queryByTestId('fsa-apply')).toBeNull()
    },
  )

  it('uploads a TR CSV and a PDF from the import view', async () => {
    serveBasics()
    const posted: { path: string; account: FormDataEntryValue | null; name: string }[] = []
    const handler = (status: Import['status']) =>
      http.post('*/api/invest/imports/:kind', async ({ request, params }) => {
        // The upload itself goes to test/uploads.ts.
        if (params.kind === 'uploads') return undefined
        const form = await request.formData()
        const file = form.get('file') as File
        posted.push({ path: String(params.kind), account: form.get('account_id'), name: file.name })
        return HttpResponse.json(imp({ status, added: 4, duplicates: 1 }), {
          status: status === 'done' ? 201 : 202,
        })
      })
    server.use(handler('done'))
    const { user } = renderApp({ path: '/invest?view=import' })
    expect(await screen.findByTestId('import-row')).toHaveTextContent(
      'новых 4, повторов 0, пропущено 2',
    )
    await user.click(within(await screen.findByTestId('import-account')).getByRole('button'))
    await user.click(await screen.findByRole('option', { name: 'Trade Republic' }))
    // Straight import, without the preview (§9.66).
    await user.click(screen.getByTestId('broker-preview-toggle'))
    await user.upload(
      screen.getByTestId('import-input'),
      new File(['date,type,amount\n'], 'export.csv', { type: 'text/csv' }),
    )
    expect(await screen.findByTestId('import-upload-done')).toHaveTextContent('новых 4, уже было 1')
    expect(posted[0]).toEqual({ path: 'tr-csv', account: 'a2', name: 'export.csv' })

    server.use(handler('queued'))
    fireEvent.change(screen.getByTestId('import-input'), {
      target: { files: [new File(['%PDF-1.7'], 'abrechnung.pdf', { type: 'application/pdf' })] },
    })
    await waitFor(() =>
      expect(screen.getByTestId('import-upload-done')).toHaveTextContent('PDF принят'),
    )
    expect(posted[1]?.path).toBe('pdf')
  })

  it('previews a TR CSV and imports it without the trade a PDF booked already (§9.66)', async () => {
    serveBasics()
    const forms: FormData[] = []
    server.use(
      http.post('*/api/invest/imports/tr-csv/preview', () =>
        HttpResponse.json({
          account_id: 'a2',
          account_label: 'Trade Republic',
          new: 2,
          duplicate: 1,
          possible: 1,
          skipped: 2,
          events: [
            {
              index: 0,
              kind: 'buy',
              trade_date: '2026-01-10',
              isin: 'US0378331005',
              name: 'Einzelaktie XYZ',
              quantity: '40',
              amount_eur: '-4000.00',
              status: 'duplicate',
            },
            {
              index: 1,
              kind: 'dividend',
              trade_date: '2026-02-17',
              isin: 'IE00BK5BQT80',
              name: 'Xtrackers MSCI World',
              quantity: '0',
              amount_eur: '12.40',
              status: 'new',
              match_id: 'e9',
              match_source: 'broker_pdf',
            },
            {
              index: 2,
              kind: 'sell',
              trade_date: '2026-03-02',
              isin: 'US0378331005',
              name: 'Einzelaktie XYZ',
              quantity: '-20',
              amount_eur: '1800.00',
              status: 'new',
            },
          ],
        }),
      ),
      http.post('*/api/invest/imports/tr-csv', async ({ request }) => {
        forms.push(await request.formData())
        return HttpResponse.json(imp({ added: 1, duplicates: 1 }), { status: 201 })
      }),
    )
    const { user } = renderApp({ path: '/invest?view=import' })
    await user.upload(
      await screen.findByTestId('import-input'),
      new File(['date,type,amount\n'], 'export.csv', { type: 'text/csv' }),
    )
    const pv = await screen.findByTestId('broker-preview')
    expect(within(pv).getByTestId('bp-possible')).toHaveTextContent('уже есть из PDF: 1')
    const boxes = within(pv).getAllByTestId('bp-include')
    expect(boxes).toHaveLength(2)
    expect(within(boxes[0] as HTMLElement).getByRole('checkbox')).not.toBeChecked()
    await user.click(within(pv).getByTestId('bp-commit'))
    await waitFor(() => expect(forms).toHaveLength(1))
    expect(forms[0]?.get('skip_rows')).toBe('1')
    expect(await screen.findByTestId('import-upload-done')).toHaveTextContent('новых 1')
    expect(screen.queryByTestId('broker-preview')).toBeNull()
  })

  it('shows a run that never finished as failed, not as running', async () => {
    serveBasics()
    server.use(
      http.get('*/api/invest/imports', () =>
        HttpResponse.json({
          items: [
            imp({ source: 'ibkr_flex', status: 'failed', error_code: 'stalled', filename: '' }),
          ],
        }),
      ),
    )
    renderApp({ path: '/invest?view=import' })
    const row = await screen.findByTestId('import-row')
    expect(row).toHaveAttribute('data-status', 'failed')
    expect(row).toHaveTextContent('не завершилось — запустите загрузку ещё раз')
  })

  it('reports a rejected file in the UI language', async () => {
    serveBasics()
    server.use(
      http.post('*/api/invest/imports/tr-csv', () =>
        HttpResponse.json(
          { type: 'about:blank', title: 'Unprocessable', status: 422, code: 'bad_broker_file' },
          { status: 422 },
        ),
      ),
    )
    const { user } = renderApp({ path: '/invest?view=import' })
    await user.click(await screen.findByTestId('broker-preview-toggle'))
    await user.upload(
      await screen.findByTestId('import-input'),
      new File(['x'], 'x.csv', { type: 'text/csv' }),
    )
    expect(await screen.findByTestId('import-upload-error')).toHaveTextContent(
      'файл не похож на выгрузку брокера',
    )
  })

  it('starts an IBKR sync from the sources card', async () => {
    serveBasics()
    let synced = false
    server.use(
      http.post('*/api/invest/ibkr/sync', () => {
        synced = true
        return HttpResponse.json(
          { items: [imp({ source: 'ibkr_flex', status: 'queued' })] },
          { status: 202 },
        )
      }),
    )
    const { user } = renderApp({ path: '/invest' })
    await user.click(await screen.findByTestId('sources-sync'))
    expect(await screen.findByTestId('sources-sync-queued')).toBeInTheDocument()
    expect(synced).toBe(true)
  })

  it('shows what the last IBKR sync received and reloads the full history', async () => {
    serveBasics({
      positions: [
        position({
          instrument: instrument({ isin: 'US0378331005', name: 'Award Co', kind: 'stock' }),
          quantity: '0.00630000',
          cost_eur: '0.51',
          value_eur: '0.53',
        }),
      ],
    })
    let backfilled = false
    server.use(
      http.get('*/api/invest/ibkr', () =>
        HttpResponse.json(
          connectedWith({
            covered_from: '2025-01-01',
            covered_to: '2026-11-19',
            last_run: imp({
              source: 'ibkr_flex',
              filename: '',
              added: 3,
              duplicates: 1,
              skipped: 0,
              finished_at: '2026-11-20T05:06:00Z',
              details: {
                windows: 2,
                unavailable: 1,
                statements: 3,
                from: '2026-08-04',
                to: '2026-08-06',
                trades: { read: 1, skipped: 0 },
                cash: { read: 1, skipped: 0 },
                corporate: { read: 0, skipped: 0 },
                positions: 2,
                prices: 2,
                reconciled: 1,
              },
            }),
          }),
        ),
      ),
      http.post('*/api/invest/ibkr/backfill', () => {
        backfilled = true
        return HttpResponse.json(
          { items: [imp({ source: 'ibkr_flex', status: 'queued' })] },
          { status: 202 },
        )
      }),
    )
    const { user } = renderApp({ path: '/invest' })
    const row = (await screen.findAllByTestId('position-row'))[0]
    // A fractional share keeps its digits instead of rounding to 0.
    expect(row).toHaveTextContent('0,0063')
    const details = await screen.findByTestId('source-ibkr-details')
    expect(details).toHaveTextContent('Загружено: 01.01.2025 — 19.11.2026')
    expect(details).toHaveTextContent('3 выписок, 04.08.2026 — 06.08.2026')
    expect(details).toHaveTextContent('сделок 1, движений денег 1')
    expect(details).toHaveTextContent('новых записей 3, уже было 1')
    expect(details).toHaveTextContent('Сверено с позициями IBKR: 1')
    await user.click(screen.getByTestId('sources-backfill'))
    expect(await screen.findByTestId('sources-backfill-queued')).toBeInTheDocument()
    expect(backfilled).toBe(true)
  })

  it('says when IBKR had no activity in the range', async () => {
    serveBasics()
    server.use(
      http.get('*/api/invest/ibkr', () =>
        HttpResponse.json(
          connectedWith({
            covered_from: '2025-01-01',
            covered_to: '2026-11-20',
            last_run: imp({
              source: 'ibkr_flex',
              added: 0,
              duplicates: 0,
              skipped: 0,
              details: {
                windows: 1,
                unavailable: 0,
                statements: 5,
                from: '2026-11-13',
                to: '2026-11-20',
                trades: { read: 0, skipped: 0 },
                cash: { read: 0, skipped: 0 },
                corporate: { read: 0, skipped: 0 },
                positions: 0,
                prices: 0,
                reconciled: 0,
                notice: 'no_activity',
              },
            }),
          }),
        ),
      ),
    )
    renderApp({ path: '/invest' })
    expect(await screen.findByTestId('source-ibkr-notice')).toHaveTextContent(
      'IBKR не показал операций за этот период',
    )
  })

  it('says when holdings could not be checked against IBKR', async () => {
    serveBasics()
    server.use(
      http.get('*/api/invest/ibkr', () =>
        HttpResponse.json(
          connectedWith({
            covered_from: '2025-01-01',
            covered_to: '2026-11-20',
            last_run: imp({
              source: 'ibkr_flex',
              added: 0,
              duplicates: 0,
              skipped: 0,
              details: {
                windows: 1,
                unavailable: 0,
                statements: 5,
                from: '2026-11-13',
                to: '2026-11-20',
                trades: { read: 0, skipped: 0 },
                cash: { read: 0, skipped: 0 },
                corporate: { read: 0, skipped: 0 },
                positions: 0,
                prices: 0,
                reconciled: 0,
                notice: 'positions_unchecked',
              },
            }),
          }),
        ),
      ),
    )
    renderApp({ path: '/invest' })
    expect(await screen.findByTestId('source-ibkr-notice')).toHaveTextContent(
      'Open Positions с уровнем Summary',
    )
  })

  it('offers to connect IBKR when it is not connected', async () => {
    serveBasics()
    server.use(
      http.get('*/api/invest/ibkr', () =>
        HttpResponse.json({ connected: false, schedule: '06:05' }),
      ),
    )
    renderApp({ path: '/invest' })
    expect(await screen.findByTestId('sources-connect')).toHaveAttribute('href', '/settings')
    expect(screen.getByTestId('source-ibkr')).toHaveTextContent('не подключено')
  })

  it('refetches on invest events and shows load errors', async () => {
    let calls = 0
    serveBasics()
    server.use(
      http.get('*/api/invest/positions', () => {
        calls++
        return calls === 1
          ? HttpResponse.json({ items: [] })
          : HttpResponse.json({ items: [position()] })
      }),
    )
    const { factory, instances } = fakeEventSourceFactory()
    renderApp({ path: '/invest', createEventSource: factory })
    expect(await screen.findByTestId('positions-empty')).toBeInTheDocument()
    act(() => {
      instances[0]?.open()
      instances[0]?.emit('notice', {
        kind: 'invest.position_changed',
        subject_kind: 'position',
        subject_id: 'p1',
      })
    })
    expect(await screen.findByTestId('position-row')).toBeInTheDocument()
  })

  it('shows a summary error with retry', async () => {
    serveBasics()
    server.use(
      http.get('*/api/invest/summary', () =>
        HttpResponse.json({ type: 'about:blank', title: 'Internal', status: 500 }, { status: 500 }),
      ),
    )
    renderApp({ path: '/invest' })
    expect(await screen.findByTestId('invest-kpis-error')).toHaveTextContent('ошибка сервера')
  })
})

describe('InvestPage years', () => {
  it("the year picker drives the KPIs and never shows today's value for a past year", async () => {
    const seen = serveBasics()
    server.use(
      http.get('*/api/invest/summary', ({ request }) => {
        const url = new URL(request.url)
        seen.push(url)
        const y = Number(url.searchParams.get('year'))
        if (y === YEAR - 1)
          return HttpResponse.json({
            ...summary,
            year: y,
            year_end: true,
            value_eur: '11000.00',
            positions: 2,
            valued_at_cost: 1,
          })
        if (y === YEAR - 2)
          return HttpResponse.json({
            ...summary,
            year: y,
            year_end: true,
            value_eur: '5000.00',
            by_broker: [{ broker: 'ibkr', value_eur: '5000.00' }],
            positions: 1,
            valued_at_cost: 1,
          })
        return HttpResponse.json(summary)
      }),
    )
    const { user, router } = renderApp({ path: '/invest' })
    const kpis = await screen.findByTestId('invest-kpis')
    expect(within(kpis).getByTestId('kpi-value-label')).toHaveTextContent(/^Стоимость$/)
    expect(within(kpis).getByTestId('kpi-exemption')).toHaveTextContent(
      `Sparer-Pauschbetrag ${YEAR}`,
    )

    const picker = screen.getByTestId('invest-year')
    expect(picker).toHaveTextContent(String(YEAR))
    expect(screen.queryByTestId('positions-today')).not.toBeInTheDocument()
    // The picker offers the years with data only.
    await user.click(picker)
    expect(await screen.findByTestId(`period-year-${YEAR - 2}`)).toBeInTheDocument()
    expect(screen.queryByTestId(`period-year-${YEAR - 3}`)).not.toBeInTheDocument()
    await user.click(screen.getByTestId(`period-year-${YEAR - 1}`))
    expect(new URLSearchParams(router.state.location.search).get('year')).toBe(String(YEAR - 1))
    await waitFor(() =>
      expect(screen.getByTestId('kpi-value-label')).toHaveTextContent(
        `Стоимость на 31.12.${YEAR - 1}`,
      ),
    )
    expect(screen.getByTestId('kpi-value')).toHaveTextContent(/11\s000,00\s€/)
    expect(screen.getByTestId('kpi-value-split')).toHaveTextContent('без цены на конец года: 1')
    expect(screen.getByTestId('kpi-dividends')).toHaveTextContent(`Дивиденды ${YEAR - 1}`)
    expect(screen.getByTestId('kpi-exemption')).toHaveTextContent(`Sparer-Pauschbetrag ${YEAR - 1}`)
    // The positions list stays today's and says so under a past year.
    expect(await screen.findByTestId('positions-today')).toHaveTextContent(
      `Стоимость на 31.12.${YEAR - 1}`,
    )

    // Without any year-end price the card says cost basis, not value.
    await user.click(screen.getByTestId('period-prev'))
    await waitFor(() =>
      expect(screen.getByTestId('kpi-value-label')).toHaveTextContent(
        `Себестоимость на 31.12.${YEAR - 2}`,
      ),
    )
    expect(screen.getByTestId('kpi-value-split')).toHaveTextContent('цен на конец года нет')
    // The first year with data: no step further back.
    expect(screen.getByTestId('period-prev')).toBeDisabled()
    expect(
      seen.some(
        (u) => u.pathname.endsWith('/summary') && u.searchParams.get('year') === String(YEAR - 2),
      ),
    ).toBe(true)
  })

  it('lists every year with totals and opens a year', async () => {
    const seen = serveBasics()
    const { user, router } = renderApp({ path: '/invest?view=years&scope=household' })
    const table = await screen.findByTestId('years-table')
    expect(
      seen.some(
        (u) => u.pathname.endsWith('/years') && u.searchParams.get('scope') === 'household',
      ),
    ).toBe(true)
    const rows = within(table).getAllByTestId(/^years-row-/)
    expect(rows.map((r) => r.dataset.testid)).toEqual([
      `years-row-${YEAR}`,
      `years-row-${YEAR - 1}`,
      `years-row-${YEAR - 2}`,
    ])
    const cur = screen.getByTestId(`years-row-${YEAR}`)
    expect(cur).toHaveTextContent('сейчас')
    // Net invested 2 500 with its parts under it.
    expect(screen.getByTestId(`years-net-${YEAR}`)).toHaveTextContent(
      /^2\s500,00\s€куплено 3\s000,00\s€продано 500,00\s€$/,
    )
    expect(cur).toHaveTextContent(/Quellensteuer 60,00\s€/)
    expect(cur).toHaveTextContent(/\+120,00\s€/)
    // Shares that came by transfer: 1 000 in, 200 out, one at the day's market price.
    const tr = screen.getByTestId(`years-transfers-${YEAR}`)
    expect(tr).toHaveTextContent(/^1\s000,00\s€выбыло 200,00\s€по рыночной цене: 1$/)
    // 15 000 − 11 000 = +4 000, of which 2 500 + 1 000 − 200 = 3 300 new money.
    expect(screen.getByTestId(`years-change-${YEAR}`)).toHaveTextContent(/\+4\s000,00\s€/)
    expect(screen.getByTestId(`years-change-${YEAR}`)).toHaveTextContent(/без вложений \+700,00\s€/)
    // No columns of their own for buys, sales or the Vorabpauschale (under the tax withheld).
    expect(within(table).queryByText('Покупки')).not.toBeInTheDocument()
    expect(within(table).queryByText('Vorabpauschale')).not.toBeInTheDocument()
    const last = screen.getByTestId(`years-row-${YEAR - 1}`)
    expect(last).toHaveTextContent(/-50,00\s€/)
    expect(last).toHaveTextContent(/150 €из 1\s000 €/) // Pauschbetrag used of the allowance
    expect(last).toHaveTextContent(/30,00\s€Vorabpauschale 12,00\s€/) // withheld, VP under it
    expect(screen.getByTestId(`years-transfers-${YEAR - 1}`)).toHaveTextContent(/^—$/)
    // The previous year end was at cost only: no change.
    expect(screen.getByTestId(`years-change-${YEAR - 1}`)).toHaveTextContent(/^—$/)
    expect(screen.getByTestId(`years-value-${YEAR - 2}`)).toHaveTextContent('по цене покупки')
    const total = screen.getByTestId('years-total')
    expect(total).toHaveTextContent('Итого')
    expect(total).toHaveTextContent(/куплено 13\s000,00\s€/)
    expect(total).toHaveTextContent(/12\s500,00\s€/) // net invested
    // The Pauschbetrag is per year: no sum.
    expect(
      within(total).getByTitle('Pauschbetrag действует в каждом году отдельно'),
    ).toHaveTextContent('—')
    expect(total).toHaveTextContent(/600,00\s€/) // dividends
    expect(total).toHaveTextContent(/\+70,00\s€/) // realized

    await user.click(screen.getByTestId(`years-open-${YEAR - 1}`))
    // A year opens its taxes.
    await waitFor(() => expect(router.state.location.pathname).toBe('/plan/invest/taxes'))
    const params = new URLSearchParams(router.state.location.search)
    expect(params.get('year')).toBe(String(YEAR - 1))
    expect(params.get('scope')).toBe('household')
  })

  it('hides the withheld column without a domestic account', async () => {
    serveBasics()
    server.use(
      http.get('*/api/invest/years', () =>
        HttpResponse.json({ items: [yearRows[0], yearRows[1]], withholding: false }),
      ),
    )
    renderApp({ path: '/invest?view=years' })
    const table = await screen.findByTestId('years-table')
    expect(within(table).queryByText('Удержано налога')).not.toBeInTheDocument()
    expect(within(table).getByText('Vorabpauschale')).toBeInTheDocument()
  })

  it('leaves out the Vorabpauschale column when no year has one', async () => {
    serveBasics()
    server.use(
      http.get('*/api/invest/years', () =>
        HttpResponse.json({ items: [yearRows[0]], withholding: false }),
      ),
    )
    renderApp({ path: '/invest?view=years' })
    const table = await screen.findByTestId('years-table')
    expect(within(table).queryByText('Vorabpauschale')).not.toBeInTheDocument()
  })

  it('says when transferred shares have no price and leaves the change without new money open', async () => {
    serveBasics()
    server.use(
      http.get('*/api/invest/years', () =>
        HttpResponse.json({
          items: [
            yearRow({
              year: YEAR,
              current: true,
              bought: '100.00',
              transfers_in: '500.00',
              transfers_in_count: 2,
              transfers_unpriced: 1,
              value_eur: '9000.00',
              positions: 2,
            }),
            yearRow({ year: YEAR - 1, value_eur: '8000.00', positions: 1, bought: '8000.00' }),
          ],
          withholding: false,
        }),
      ),
    )
    renderApp({ path: '/invest?view=years' })
    const tr = await screen.findByTestId(`years-transfers-${YEAR}`)
    expect(tr).toHaveTextContent(/^500,00\s€без цены: 1$/)
    const change = screen.getByTestId(`years-change-${YEAR}`)
    expect(change).toHaveTextContent(/^\+1\s000,00\s€без вложений —$/)
    expect(within(change).getByTitle(/нет цены/)).toBeInTheDocument()
  })

  it('shows an empty state without trades', async () => {
    serveBasics()
    server.use(
      http.get('*/api/invest/years', () => HttpResponse.json({ items: [], withholding: false })),
    )
    renderApp({ path: '/invest?view=years' })
    expect(await screen.findByTestId('years-empty')).toHaveTextContent('Сделок пока нет.')
  })
})

// EquatePlus allocations and vests (§9.75), with invented figures.
describe('InvestPage · EquatePlus vests', () => {
  const vestCsv =
    '﻿"Plan","Instrument","Cost basis","Cost basis (unit)","Gain per unit","Gain per unit (unit)","Quantity","Tax amount (withheld)"\n' +
    '"Restricted Stock","Restricted Stock",0.00,"US$",120.0000,"US$","180","US$ 9,600.00"\n'

  it('detects an allocations download by its header', async () => {
    const { isAllocations } = await import('./EquatePlusFlow.tsx')
    expect(isAllocations(vestCsv)).toBe(true)
    expect(isAllocations('"Plan","Instrument","Quantity"\n"Share Plan Account","X","1"')).toBe(true)
    expect(isAllocations('Datum;Typ;Wert\n')).toBe(false)
  })

  it('previews a vest, lets the owner confirm the day and books it', async () => {
    serveBasics()
    const previews: FormData[] = []
    const books: FormData[] = []
    server.use(
      http.post('*/api/invest/imports/equateplus-csv/preview', async ({ request }) => {
        const form = await request.formData()
        previews.push(form)
        const date = (form.get('date') as string | null) ?? '2026-05-31'
        return HttpResponse.json({
          layout: 'vest_allocations',
          bookable: form.get('date') !== null,
          events: [
            {
              index: 0,
              kind: 'transfer_in',
              trade_date: date,
              isin: 'US00000EQP03',
              name: 'EXAMPLE WIDGETS INC',
              quantity: '180',
              amount_eur: '18000.00',
              status: 'new',
            },
            {
              index: 1,
              kind: 'sell',
              trade_date: date,
              isin: 'US00000EQP03',
              name: 'EXAMPLE WIDGETS INC',
              quantity: '80',
              amount_eur: '8000.00',
              status: 'new',
            },
          ],
          vest: {
            shares: '180',
            price: '120',
            currency: 'USD',
            tax_withheld: '9600.00',
            grants: 1,
            isin: 'US00000EQP03',
            name: 'EXAMPLE WIDGETS INC',
            match: {
              payslip_id: 'ps1',
              month: '2026-06',
              value_eur: '18000.00',
              sold_to_cover_eur: '8000.00',
              value_off: '0',
              score: '0',
            },
            candidates: [],
            ambiguous: false,
            date,
            date_source: form.get('date') ? 'given' : 'pattern',
            tax_paid: 'sold',
            sold_shares: '80',
            value_eur: '18000.00',
            tax_eur: '8000.00',
            notes: [],
          },
        })
      }),
      http.post('*/api/invest/imports/equateplus-csv', async ({ request }) => {
        books.push(await request.formData())
        return HttpResponse.json(
          imp({
            source: 'equateplus_csv',
            added: 2,
            plan: {
              linked: 0,
              notes: [],
              vest: {
                month: '2026-06',
                date: '2026-05-29',
                date_source: 'given',
                shares: '180',
                sold_shares: '80',
                tax_paid: 'sold',
              },
            },
          }),
          { status: 201 },
        )
      }),
    )
    const { user } = renderApp({ path: '/invest?view=import' })
    await user.upload(
      await screen.findByTestId('import-input'),
      new File([vestCsv], 'Allocations.csv', { type: 'text/csv' }),
    )
    const pv = await screen.findByTestId('eqp-preview')
    expect(within(pv).getByTestId('eqp-match')).toHaveTextContent('06.2026')
    expect(within(pv).getByTestId('eqp-match')).toHaveTextContent('Продано на налог')
    expect(within(pv).getByTestId('eqp-date')).toHaveValue('2026-05-31')
    expect(within(pv).getByTestId('eqp-date-source')).toHaveTextContent('проверьте')
    expect(within(pv).getByTestId('eqp-sold')).toHaveTextContent('80')
    fireEvent.change(within(pv).getByTestId('eqp-date'), { target: { value: '2026-05-29' } })
    await waitFor(() => expect(previews.some((f) => f.get('date') === '2026-05-29')).toBe(true))
    await user.click(within(pv).getByTestId('eqp-commit'))
    await waitFor(() => expect(books).toHaveLength(1))
    expect(books[0]?.get('date')).toBe('2026-05-29')
    expect(books[0]?.get('tax_paid')).toBe('sold')
    const done = await screen.findByTestId('import-upload-done')
    expect(done).toHaveTextContent('Вестинг 29.05.2026: 180 акций.')
    expect(done).toHaveTextContent('Продано на налог: 80.')
    expect(screen.queryByTestId('eqp-preview')).toBeNull()
  })

  it('shows vests in their own column and leaves them out of the gain', async () => {
    serveBasics()
    server.use(
      http.get('*/api/invest/years', () =>
        HttpResponse.json({
          items: [
            yearRow({
              year: YEAR,
              // An ordinary sale; the sell-to-cover sale is only under the vest, not in sold.
              sold: '1000.00',
              vested: '18000.00',
              vested_count: 1,
              vest_sold_to_cover: '8000.00',
              value_eur: '12000.00',
              positions: 1,
            }),
            yearRow({ year: YEAR - 1, value_eur: '0.00', positions: 0 }),
          ],
          withholding: false,
        }),
      ),
    )
    renderApp({ path: '/invest?view=years' })
    const v = await screen.findByTestId(`years-vested-${YEAR}`)
    expect(v).toHaveTextContent(/^18\s000,00\s€продано на налог 8\s000,00\s€$/)
    expect(screen.getByTestId(`years-vested-${YEAR - 1}`)).toHaveTextContent(/^—$/)
    expect(screen.getByTestId(`years-transfers-${YEAR}`)).toHaveTextContent(/^—$/)
    // The net invested holds the ordinary sale only, not the tax sale at vest.
    expect(screen.getByTestId(`years-net-${YEAR}`)).toHaveTextContent(
      /^-1\s000,00\s€продано 1\s000,00\s€$/,
    )
    expect(screen.getByRole('columnheader', { name: 'Вложено нетто' })).toHaveAttribute(
      'title',
      'Покупки минус продажи, без продаж на налог при вестинге',
    )
    // New money: −1 000 + (18 000 − 8 000) = 9 000 (the net vest); 12 000 − 9 000 = +3 000.
    expect(screen.getByTestId(`years-change-${YEAR}`)).toHaveTextContent(
      /без вложений \+3\s000,00\s€/,
    )
  })

  it('shows a sell-to-cover in the January after a December vest under the vest', async () => {
    serveBasics()
    server.use(
      http.get('*/api/invest/years', () =>
        HttpResponse.json({
          items: [
            yearRow({
              year: YEAR,
              vest_sold_to_cover: '8000.00',
              value_eur: '11000.00',
              positions: 1,
            }),
            yearRow({
              year: YEAR - 1,
              vested: '18000.00',
              vested_count: 1,
              value_eur: '18000.00',
              positions: 1,
            }),
          ],
          withholding: false,
        }),
      ),
    )
    renderApp({ path: '/invest?view=years' })
    const v = await screen.findByTestId(`years-vested-${YEAR}`)
    expect(v).toHaveTextContent(/^0,00\s€продано на налог 8\s000,00\s€$/)
    expect(screen.getByTestId(`years-net-${YEAR}`)).toHaveTextContent(/^0,00\s€$/)
    // 11 000 − 18 000 = −7 000; the 8 000 sold for the tax left: +1 000 from the market.
    expect(screen.getByTestId(`years-change-${YEAR}`)).toHaveTextContent(
      /без вложений \+1\s000,00\s€/,
    )
    expect(screen.getByTestId(`years-change-${YEAR - 1}`)).toHaveTextContent(/без вложений 0,00\s€/)
    expect(screen.getByTestId('years-total')).toHaveTextContent(/продано на налог 8\s000,00\s€/)
  })

  it('says when the lots the owner entered differ from the vests', async () => {
    serveBasics({
      positions: [
        position({
          lot_notices: [
            {
              event_id: 'e1',
              quantity: '125',
              own_cost_eur: '7000.00',
              vest_cost_eur: '7500.00',
              own_from: '2026-02-28',
              own_to: '2026-02-28',
              vest_from: '2026-02-28',
              vest_to: '2026-02-28',
            },
          ],
        }),
      ],
    })
    const { user } = renderApp({ path: '/invest' })
    const row = await screen.findByTestId('position-row')
    expect(within(row).getByTestId('position-lot-notice')).toBeInTheDocument()
    // The notice itself is in the position's drawer, with its fix.
    await user.click(openButton(row))
    const drawer = await screen.findByTestId('position-drawer')
    expect(drawer).toHaveTextContent(
      /Ваши лоты расходятся с вестингом: ваши 7\s000,00\s€, по вестингу 7\s500,00\s€ \(125 шт\.\)/,
    )
    expect(within(drawer).getByTestId('position-lot-notice-edit')).toBeInTheDocument()
  })
  it('previews the payslip value as the cost and refuses a vest another file booked', async () => {
    serveBasics()
    server.use(
      http.post('*/api/invest/imports/equateplus-csv/preview', () =>
        HttpResponse.json({
          layout: 'vest_allocations',
          bookable: false,
          events: [],
          vest: {
            shares: '145',
            price: '120',
            currency: 'USD',
            tax_withheld: '7200.00',
            grants: 1,
            isin: 'US00000EQP03',
            name: 'EXAMPLE WIDGETS INC',
            match: {
              payslip_id: 'ps3',
              month: '2026-09',
              value_eur: '15000.00',
              value_off: '0.033',
              score: '0.033',
            },
            candidates: [],
            ambiguous: false,
            date: '2026-08-31',
            date_source: 'given',
            tax_paid: 'payroll',
            sold_shares: '0',
            value_eur: '14500.00',
            tax_eur: '6000.00',
            basis_eur: '15000.00',
            basis_source: 'payslip',
            booked_from: {
              filename: 'CompletedTransactions_00000000.xlsx',
              date: '2026-09-02',
              shares: '150',
            },
            notes: ['vest_value_differs'],
          },
        }),
      ),
    )
    const { user } = renderApp({ path: '/invest?view=import' })
    await user.upload(
      await screen.findByTestId('import-input'),
      new File([vestCsv], 'Allocations_3.csv', { type: 'text/csv' }),
    )
    const pv = await screen.findByTestId('eqp-preview')
    expect(within(pv).getByTestId('eqp-basis')).toHaveTextContent(
      /Цена покупки — стоимость из расчётного листа: 15\s000,00\s€/,
    )
    expect(within(pv).getByTestId('eqp-booked-from')).toHaveTextContent(
      'Этот вестинг уже учтён из файла «CompletedTransactions_00000000.xlsx» (02.09.2026, 150 акций)',
    )
    expect(within(pv).getByTestId('eqp-commit')).toBeDisabled()
    expect(within(pv).getByTestId('eqp-note')).toHaveTextContent('стоимость из расчётного листа')
  })

  it('books the completed-transactions XLSX at once and lists what it booked', async () => {
    serveBasics()
    const books: FormData[] = []
    server.use(
      http.post('*/api/invest/imports/equateplus-csv', async ({ request }) => {
        books.push(await request.formData())
        return HttpResponse.json(
          imp({
            source: 'equateplus_csv',
            added: 4,
            duplicates: 2,
            plan: {
              linked: 1,
              notes: ['vest_date_moved', 'basis_plan_price'],
              vests: [
                {
                  month: '2026-03',
                  date: '2026-02-25',
                  date_source: 'plan',
                  shares: '225',
                  sold_shares: '100',
                  tax_paid: 'sold',
                  basis: 'payslip',
                  basis_eur: '13905.00',
                  sale_eur: '6000.00',
                  reference: 'TEST0001',
                },
                {
                  date: '2026-06-02',
                  date_source: 'plan',
                  shares: '180',
                  sold_shares: '80',
                  tax_paid: 'sold',
                  basis: 'plan',
                  basis_eur: '18000.00',
                  sale_eur: '8000.00',
                  moved_from: '2026-05-31',
                  reference: 'TEST0004',
                },
                {
                  date: '2026-09-02',
                  date_source: 'plan',
                  shares: '150',
                  sold_shares: '0',
                  tax_paid: 'payroll',
                  reference: 'TEST0005',
                  notes: ['vest_booked_elsewhere'],
                },
              ],
              transfers: [
                {
                  date: '2026-04-14',
                  date_source: 'plan',
                  shares: '125',
                  reference: 'TEST0003',
                  duplicate: false,
                },
              ],
            },
          }),
          { status: 201 },
        )
      }),
    )
    const { user } = renderApp({ path: '/invest?view=import' })
    await user.upload(
      await screen.findByTestId('import-input'),
      new File(['PK\u0003\u0004'], 'CompletedTransactions_00000000.xlsx', {
        type: 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet',
      }),
    )
    const done = await screen.findByTestId('import-upload-done')
    expect(books).toHaveLength(1)
    expect(screen.queryByTestId('eqp-preview')).toBeNull()
    const rows = within(done).getAllByTestId('plan-vest')
    expect(rows[0]).toHaveTextContent(
      /25\.02\.2026: 225 акций, цена покупки 13\s905,00\s€, продано на налог 100 за 6\s000,00\s€/,
    )
    expect(rows[1]).toHaveTextContent('(по цене плана, без расчётного листка)')
    expect(rows[1]).toHaveTextContent('дата перенесена с 31.05.2026')
    expect(rows[2]).toHaveTextContent('02.09.2026: 150 акций — не учтено')
    expect(within(done).getByTestId('plan-transfer')).toHaveTextContent(
      'Перевод 14.04.2026: 125 акций',
    )
    expect(done).toHaveTextContent('Связан с переводом в IBKR.')
    expect(done).toHaveTextContent('перенесён на дату из данных плана')
  })

  it('names the file that booked a vest already', async () => {
    serveBasics()
    server.use(
      http.post('*/api/invest/imports/equateplus-csv', () =>
        HttpResponse.json(
          {
            type: 'about:blank',
            title: 'Conflict',
            status: 409,
            code: 'vest_already_booked',
            errors: [{ field: 'file', message: 'Allocations_2.csv' }],
          },
          { status: 409, headers: { 'Content-Type': 'application/problem+json' } },
        ),
      ),
    )
    const { user } = renderApp({ path: '/invest?view=import' })
    await user.upload(
      await screen.findByTestId('import-input'),
      new File(['PK'], 'CompletedTransactions_00000000.xlsx'),
    )
    expect(await screen.findByTestId('import-upload-error')).toHaveTextContent(
      'этот вестинг уже учтён из файла «Allocations_2.csv»',
    )
  })

  it('loads the upcoming vests schedule and shows it apart from the value', async () => {
    serveBasics()
    const uploads: FormData[] = []
    const schedule = {
      items: [
        {
          date: '2027-02-15',
          shares: '60',
          plan: 'Restricted Stock',
          instrument_type: 'rsu',
          value_eur: '4800.00',
          value_source: 'price',
        },
        {
          date: '2027-05-15',
          shares: '60',
          plan: 'Restricted Stock',
          instrument_type: 'rsu',
          value_eur: '4800.00',
          value_source: 'price',
        },
        {
          date: '2027-08-15',
          shares: '35',
          plan: 'Restricted Stock',
          instrument_type: 'rsu',
          value_eur: '2800.00',
          value_source: 'price',
        },
      ],
      shares: '155',
      value_eur: '12400.00',
      unvalued: 0,
      past: 1,
      isin: 'US00000EQP03',
      price_eur: '80.00',
      price_date: '2026-11-18',
    }
    let stored = false
    server.use(
      http.get('*/api/invest/upcoming-vests', () =>
        HttpResponse.json(
          stored ? schedule : { items: [], shares: '0', value_eur: '0.00', unvalued: 0, past: 0 },
        ),
      ),
      http.post('*/api/invest/upcoming-vests', async ({ request }) => {
        uploads.push(await request.formData())
        stored = true
        return HttpResponse.json(schedule)
      }),
    )
    const { user } = renderApp({ path: '/invest?view=import' })
    await screen.findByTestId('import-input')
    expect(screen.queryByTestId('invest-upcoming')).toBeNull()
    await user.upload(
      screen.getByTestId('import-input'),
      new File(
        [
          '\uFEFF"Plan","Available from","Instrument type","Quantity","Current value","Current value (unit)"\n' +
            '"Restricted Stock","15 Feb 2027","restricted stock unit","60",5400.00,"€"\n',
        ],
        'UPCOMING_ASSET_AVAILABILITY.csv',
        { type: 'text/csv' },
      ),
    )
    expect(await screen.findByTestId('upcoming-upload-done')).toHaveTextContent(
      'График вестингов загружен: 3 предстоящих.',
    )
    expect(uploads).toHaveLength(1)
    const card = await screen.findByTestId('invest-upcoming')
    expect(within(card).getAllByTestId('upcoming-row')).toHaveLength(3)
    expect(within(card).getAllByTestId('upcoming-row')[0]).toHaveTextContent(
      /15\.02\.202760 акций4\s800,00\s€/,
    )
    expect(within(card).getByTestId('upcoming-total')).toHaveTextContent(/155 акций12\s400,00\s€/)
    expect(within(card).getByTestId('upcoming-note')).toHaveTextContent('в «Стоимость» не входят')
    expect(within(card).getByTestId('upcoming-basis')).toHaveTextContent(
      /по цене 80,00\s€ на 18\.11\.2026/,
    )
  })
})
